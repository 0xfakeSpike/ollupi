package sqlite

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/sqlitedb"
	"github.com/ollupi/ollupi/skill"
	"github.com/ollupi/ollupi/store"
)

// Exercise both the historical role renames and the final merge into General.
func TestOldSubagentLaunchesNameTheirNewTool(t *testing.T) {
	home := t.TempDir()
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries[:26] {
		body, err := fs.ReadFile(migrations, "migrations/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		before["steps/"+e.Name()] = &fstest.MapFile{Data: body}
	}
	g, err := sqlitedb.Open(filepath.Join(home, "data", "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlitedb.Migrate(g, before, "steps"); err != nil {
		t.Fatal(err)
	}
	call := func(id, tool string) string {
		return `('th', '` + id + `', 't', 1, 1, 'toolCall', 'completed', '2026-11-03 00:00:00', '{"ID":"` + id + `","Kind":"toolCall","Call":{"Call":"c","Tool":"` + tool + `","Server":"subagents"}}')`
	}
	for _, q := range []string{
		`INSERT INTO users(id, name, created_at) VALUES ('u', 'Me', '2026-11-01 00:00:00')`,
		`INSERT INTO environments(id, user_id, name, provider, created_at, updated_at) VALUES ('here', 'u', 'This computer', 'local', '2026-11-02 00:00:00', '2026-11-02 00:00:00')`,
		`INSERT INTO workspaces(id, user_id, environment_id, name, root, created_at, updated_at) VALUES ('w', 'u', 'here', 'app', '/srv/app', '2026-11-03 00:00:00', '2026-11-03 00:00:00')`,
		`INSERT INTO threads(id, user_id, workspace_id, created_at, updated_at) VALUES ('th', 'u', 'w', '2026-11-03 00:00:00', '2026-11-03 00:00:00')`,
		`INSERT INTO items(thread_id, id, turn_id, seq, updated, kind, status, at, body) VALUES
        ('th', 'queued', 't', 2, 2, 'toolCall', 'pending', '2026-11-03 00:00:00',
        '{"ID":"queued","Kind":"toolCall","Status":"pending","Call":{"Call":"q","Tool":"explore-sub-agent","Server":"subagents"}}')`,
		`INSERT INTO skills(user_id, name, description, instructions, digest) VALUES ('u','only','D','I','1'), ('u','both','D','I','2')`,
		`INSERT INTO skill_roles VALUES ('u','only','explore-sub-agent'), ('u','both','explore-sub-agent'), ('u','both','general-sub-agent'), ('u','both','verify-sub-agent')`,
		`INSERT INTO items(thread_id, id, turn_id, seq, updated, kind, status, at, body) VALUES
        ('th', 'plan', 't', 1, 1, 'toolCall', 'completed', '2026-11-03 00:00:00',
        json_object('ID','plan','Kind','toolCall','Call',json_object('Call','p','Server','plan','Tool','update_plan','Arguments',
        '{"plan":[{"step":"explore","status":"pending"},{"id":"a","step":"find","owner":"explore","status":"pending"},{"id":"b","step":"check","owner":"verify","status":"pending"}]}' || '')))`,
		`INSERT INTO items(thread_id, id, turn_id, seq, updated, kind, status, at, body) VALUES ` +
			call("design", "design-sub-agent") + `, ` + call("research", "research-sub-agent") + `, ` + call("general", "general-sub-agent") + `, ` + call("read", "read_file"),
	} {
		if err := g.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	sqlitedb.Close(g)

	s := open(t, home)
	ids := func(tool string) []string {
		calls := read(t, s, func(r store.Reader) ([]conversation.Item, error) { return r.Calls("u", "w", tool) })
		out := []string{}
		for _, c := range calls {
			out = append(out, c.ID)
		}
		return out
	}
	got := ids("general-sub-agent")
	slices.Sort(got)
	if !slices.Equal(got, []string{"design", "general", "research"}) {
		t.Errorf("general-sub-agent launches: %v", got)
	}
	if got := ids("explore-sub-agent"); !slices.Equal(got, []string{"queued"}) {
		t.Errorf("only the unexecuted launch must retain its original tool: %v", got)
	}
	if got := ids("read_file"); len(got) != 1 {
		t.Errorf("another call was renamed: %v", got)
	}

	for name, want := range map[string][]string{"only": {"general-sub-agent"}, "both": {"general-sub-agent", "verify-sub-agent"}} {
		sk := read(t, s, func(r store.Reader) (skill.Skill, error) { return r.Skill("u", name) })
		if !slices.Equal(sk.Roles, want) {
			t.Errorf("%s roles: %v", name, sk.Roles)
		}
	}
	plans := read(t, s, func(r store.Reader) ([]conversation.Item, error) { return r.Calls("u", "w", "update_plan") })
	var args struct {
		Plan []struct{ ID, Step, Owner, Status string }
	}
	if len(plans) != 1 || json.Unmarshal([]byte(plans[0].Call.Arguments), &args) != nil || len(args.Plan) != 3 ||
		args.Plan[0].Step != "explore" || args.Plan[0].Owner != "" || args.Plan[1].ID != "a" || args.Plan[1].Owner != "general" || args.Plan[1].Status != "pending" || args.Plan[2].Owner != "verify" {
		t.Fatalf("migrated plan: %+v", args)
	}
}
