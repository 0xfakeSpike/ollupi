package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/skill"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

func setup(t *testing.T) (*Provider, *sqlite.Store, string) {
	t.Helper()
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := harnessbox.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { box.Close() })
	return New(st, func(context.Context, string, string) (sandbox.Box, error) { return box, nil }), st, box.Roots()[0]
}

func put(t *testing.T, st store.Store, user string, p skill.Package) {
	t.Helper()
	if err := st.Update(context.Background(), func(tx store.Tx) error {
		return errors.Join(tx.EnsureUser(user, account.NewEnvironment("This computer", "local", nil)), tx.PutSkill(user, p))
	}); err != nil {
		t.Fatal(err)
	}
}

func call(ts *Provider, role, name string, args map[string]any) (kit.Result, error) {
	return callAs(ts, "u", role, name, args)
}

func callAs(ts *Provider, user, role, name string, args map[string]any) (kit.Result, error) {
	return ts.Invoke(context.Background(), tool.Call{Caller: tool.Caller{User: user, Role: role}, Tool: name, Arguments: args})
}

func TestACallReachesOnlyItsUsersSkillsOfItsRole(t *testing.T) {
	ts, st, _ := setup(t)
	put(t, st, "u", skill.Package{Name: "deploy", Description: "How to deploy.", Instructions: "Deploy.", Roles: []string{"full-main-agent"},
		Files: []skill.File{{Path: "docs/guide.md", Body: []byte("guide")}}})
	put(t, st, "u", skill.Package{Name: "site-login", Description: "How to log in.", Instructions: "Log in.", Roles: []string{"explore-sub-agent"}})
	if _, err := call(ts, "full-main-agent", toolActivateSkill, map[string]any{"name": "deploy"}); err != nil {
		t.Errorf("a role's own skill: %v", err)
	}
	if _, err := call(ts, "explore-sub-agent", toolActivateSkill, map[string]any{"name": "deploy"}); err == nil {
		t.Error("the explore subagent activated a skill of the main agent")
	}
	if _, err := call(ts, "general-sub-agent", toolActivateSkill, map[string]any{"name": "deploy"}); err == nil {
		t.Error("the general subagent activated a skill given only to the main agent")
	}
	put(t, st, "v", skill.Package{Name: "review", Description: "How to review.", Instructions: "Review.", Roles: []string{"full-main-agent"}})
	if _, err := call(ts, "full-main-agent", toolActivateSkill, map[string]any{"name": "review"}); err == nil {
		t.Error("u activated a skill of v")
	}
	if _, err := callAs(ts, "v", "full-main-agent", toolActivateSkill, map[string]any{"name": "review"}); err != nil {
		t.Errorf("v's own skill: %v", err)
	}
	if _, err := call(ts, "explore-sub-agent", toolReadResource, map[string]any{"skill": "deploy", "path": "docs/guide.md"}); err == nil {
		t.Error("the explore subagent read a resource of the main agent")
	}
	listed, err := call(ts, "explore-sub-agent", toolListSkills, map[string]any{})
	if got := listed.Output.(map[string]any)["skills"].([]skill.Summary); err != nil || len(got) != 1 || got[0].Name != "site-login" {
		t.Errorf("the explore subagent's list: %+v %v", listed, err)
	}
	args := map[string]any{"skill": "deploy", "path": "docs/guide.md"}
	if _, err := call(ts, "full-main-agent", toolReadResource, args); err == nil {
		t.Fatal("a new conversation read a resource before activation")
	}
	caller := tool.Caller{User: "u", Role: "full-main-agent", ActiveSkills: []string{"deploy"}}
	page, err := ts.Invoke(context.Background(), tool.Call{Caller: caller, Tool: toolReadResource, Arguments: args})
	if err != nil || page.Output.(skill.ResourcePage).Text != "guide" {
		t.Errorf("the main agent's guide: %+v %v", page, err)
	}
}

func TestActivatingASkillPutsItsFilesInTheSandboxOncePerVersion(t *testing.T) {
	ts, st, root := setup(t)
	deploy := skill.Package{Name: "deploy", Description: "How to deploy.", Instructions: "Deploy.", Roles: []string{"full-main-agent"},
		Files: []skill.File{{Path: "scripts/run.sh", Body: []byte("echo run"), Executable: true}}}
	put(t, st, "u", deploy)
	activated, err := call(ts, "full-main-agent", toolActivateSkill, map[string]any{"name": "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".ollupi", "skills", "deploy")
	if got := activated.Output.(map[string]any)["directory"]; got != dir {
		t.Errorf("the directory: %v", got)
	}
	script := filepath.Join(dir, "scripts", "run.sh")
	info, err := os.Stat(script)
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the script: %v %v", info, err)
	}

	if err := os.WriteFile(script, []byte("changed in the sandbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := call(ts, "full-main-agent", toolActivateSkill, map[string]any{"name": "deploy"}); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(script); string(body) != "changed in the sandbox" {
		t.Errorf("the same version was written again: %q", body)
	}

	deploy.Files[0].Body = []byte("echo run 2")
	put(t, st, "u", deploy)
	if _, err := call(ts, "full-main-agent", toolActivateSkill, map[string]any{"name": "deploy"}); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(script); string(body) != "echo run 2" {
		t.Errorf("a new version was not written: %q", body)
	}
}

func TestSkillSearchPagesOnlyVisibleDescriptions(t *testing.T) {
	ts, st, _ := setup(t)
	long := strings.Repeat("资料", 490)
	for _, name := range []string{"a", "b", "docs", "other"} {
		put(t, st, "u", skill.Package{Name: name, Description: "Office " + long, ShortDescription: "编辑文档", Roles: []string{"main"}, Instructions: "secret",
			Files: []skill.File{{Path: "schemas/word.xsd", Body: []byte("schema")}}})
	}
	put(t, st, "v", skill.Package{Name: "a", Description: "Office", Roles: []string{"main"}})
	put(t, st, "u", skill.Package{Name: "private", Description: "Office", Roles: []string{"sub"}})
	search := func(args map[string]any) map[string]any {
		t.Helper()
		res, err := call(ts, "main", toolListSkills, args)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(res.Output)
		for _, field := range []string{"resources", "secret", "schema", "version", "digest", "private", "编辑文档"} {
			if strings.Contains(string(raw), field) {
				t.Fatal("leaked", field)
			}
		}
		return res.Output.(map[string]any)
	}
	for i, want := range []string{"a", "b", "docs", "other"} {
		out := search(map[string]any{"query": " oFFice ", "offset": i})
		got := out["skills"].([]skill.Summary)
		if out["total"] != 4 || len(got) != 1 || got[0].Name != want || got[0].Description != "Office "+long {
			t.Fatalf("page %d: %v", i, out)
		}
		if i < 3 && out["next_offset"] != i+1 || i == 3 && out["next_offset"] != nil {
			t.Fatal("invalid continuation", out)
		}
	}
	if out := search(map[string]any{"query": "文档"}); out["total"] != 4 || out["skills"].([]skill.Summary)[0].Description != "Office "+long {
		t.Fatal("short-description search should return the full description")
	}
	if out := search(map[string]any{"query": "DOCS"}); out["total"] != 1 || out["next_offset"] != nil {
		t.Fatal(out)
	}
	if out := search(map[string]any{"offset": 10}); len(out["skills"].([]skill.Summary)) != 0 || out["next_offset"] != nil {
		t.Fatal(out)
	}
	if _, err := call(ts, "main", toolListSkills, map[string]any{"offset": -1}); err == nil {
		t.Fatal("accepted negative offset")
	}
}

func TestBinaryResourcesReachTheSandboxAndStayOutOfModelText(t *testing.T) {
	ts, st, _ := setup(t)
	body := []byte{0x50, 0x4b, 3, 4, 0, 0xff, 0x80, 0}
	p := skill.Package{Name: "office", Description: "Write documents.", Instructions: "Use the template.", Roles: []string{"main"},
		Files: []skill.File{{Path: "templates/base.dotx", Body: body}, {Path: "readme.custom", Body: []byte("用法")}}}
	put(t, st, "u", p)
	activate := func() {
		t.Helper()
		res, err := call(ts, "main", toolActivateSkill, map[string]any{"name": p.Name})
		if err != nil {
			t.Fatal(err)
		}
		dir := res.Output.(map[string]any)["directory"].(string)
		name := filepath.Join(dir, p.Files[0].Path)
		got, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(got, p.Files[0].Body) {
			t.Fatalf("binary file: %x %v", got, err)
		}
		if st, err := os.Stat(name); err != nil || st.Mode().Perm()&0111 != 0 {
			t.Fatal("resource became executable", err)
		}
	}
	activate()
	read := func(path string) (kit.Result, error) {
		return ts.Invoke(context.Background(), tool.Call{Caller: tool.Caller{User: "u", Role: "main", ActiveSkills: []string{p.Name}}, Tool: toolReadResource, Arguments: map[string]any{"skill": p.Name, "path": path}})
	}
	if res, err := read(p.Files[0].Path); err == nil || !strings.Contains(err.Error(), "sandbox") || res.Output != nil {
		t.Fatalf("binary returned as model text: %v %v", res, err)
	}
	if res, err := read(p.Files[1].Path); err != nil || res.Output.(skill.ResourcePage).Text != "用法" {
		t.Fatalf("custom text file: %v %v", res, err)
	}
	body[6]++
	put(t, st, "u", p)
	activate()
}
