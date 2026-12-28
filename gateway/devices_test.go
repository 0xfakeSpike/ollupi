package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/jsonrpc"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

func browserDevice(id string) InitializeParams {
	return InitializeParams{
		ClientInfo: ClientInfo{Name: "ollupi-desktop", Version: "test"},
		Device:     &DeviceInfo{ID: id, Name: "Mac " + id},
		Tools: []DeviceProvider{{ID: "browser", Description: "The app's browser.", Tools: []DeviceTool{
			{Name: "browser_navigate", Description: "Open a page.", Describe: true, Annotations: tool.Annotations{ReadOnlyHint: true},
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{"url": map[string]any{"type": "string"}}, "required": []string{"url"}}},
			{Name: "browser_screenshot", Description: "Take a picture.", InputSchema: map[string]any{"type": "object"}},
		}}},
	}
}

func TestADeviceRunsTheToolsItDeclaresAndAnswersTheCallsHandedToIt(t *testing.T) {
	ctx := context.Background()
	st, dial := serve(t)
	mac := dial("secret", browserDevice("mac1"))
	other := dial("secret", browserDevice("mac2"))
	plain := dial("secret")

	var tools ToolListResult
	plain.call("tool/list", Empty{}, &tools)
	if !slices.ContainsFunc(tools.Data, func(d ToolDescriptor) bool { return d.Name == "browser_navigate" && d.Provider == "browser" }) {
		t.Fatalf("the user's tools lack the device's: %+v", tools.Data)
	}
	if m := plain.reply("clientTool/list", Empty{}); m.Error == nil || m.Error.Code != errForbidden {
		t.Errorf("a connection from no device lists calls: %+v", m)
	}

	var started ThreadResult
	mac.call("thread/start", ThreadStartParams{Title: "shop"}, &started)
	var turn TurnResult
	mac.call("turn/start", TurnStartParams{ThreadID: started.Thread.ID, Input: []UserInput{{Type: "text", Text: "go"}}}, &turn)
	thread := started.Thread.ID
	deadline := time.Now().UTC().Add(time.Minute)
	err := st.Update(ctx, func(tx store.Tx) error {
		_, err := tx.Append(thread,
			conversation.Entry{Turn: turn.Turn.ID, Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ToolCall{Call: "x", Tool: "browser_navigate", Server: "browser", Arguments: `{"url":"shop.example"}`, Response: "r"}},
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ClientAsked{Stage: conversation.ClientDescribe, Device: "mac1", DeviceName: "Mac mac1", Deadline: deadline}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var listed ClientToolListResult
	mac.call("clientTool/list", Empty{}, &listed)
	if len(listed.Data) != 1 || listed.Data[0].Item.Client == nil || listed.Data[0].Item.Client.Stage != conversation.ClientDescribe {
		t.Fatalf("the device's calls %+v", listed.Data)
	}
	other.call("clientTool/list", Empty{}, &listed)
	if len(listed.Data) != 0 {
		t.Errorf("another device lists the call: %+v", listed.Data)
	}
	described := ClientToolDescribeParams{ThreadID: thread, ItemID: "c1", Text: "Open https://shop.example", Match: "shop.example"}
	if m := other.reply("clientTool/describe", described); m.Error == nil || m.Error.Code != errNoSuchRequest {
		t.Errorf("another device describes the call: %+v", m)
	}
	mac.call("clientTool/describe", described, &Empty{})
	if m := mac.reply("clientTool/describe", described); m.Error == nil || m.Error.Code != errNoSuchRequest {
		t.Errorf("the call is described twice: %+v", m)
	}

	err = st.Update(ctx, func(tx store.Tx) error {
		_, err := tx.Append(thread,
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ToolStarted{}},
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ClientAsked{Stage: conversation.ClientCall, Device: "mac1", DeviceName: "Mac mac1", Match: "shop.example", Deadline: deadline}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG"))
	mac.call("clientTool/result", ClientToolResultParams{ThreadID: thread, ItemID: "c1", Output: "the shop's front page",
		Files: []ClientToolFile{{Name: "../shot.png", MimeType: "image/png", Data: png}}}, &Empty{})
	var page ThreadPageResult
	plain.call("thread/read", ThreadPageParams{ThreadID: thread}, &page)
	call := page.Items[len(page.Items)-1]
	var output string
	json.Unmarshal(call.Result.Output, &output)
	if call.Status != conversation.Done || !strings.HasPrefix(output, "the shop's front page\n\nSaved ") || !strings.Contains(output, "/browser/shot.png (4 bytes, image/png)") {
		t.Fatalf("the call %s: %q", call.Status, output)
	}
}

func TestTheOperatorDeletesAUserButNotTheOneItActsAs(t *testing.T) {
	_, dial := serve(t)
	op := dial("operator")
	var made UserResult
	op.call("user/create", UserCreateParams{Name: "Guest"}, &made)
	if m := dial("secret").reply("user/delete", UserDeleteParams{ID: made.User.ID}); m.Error == nil || m.Error.Code != errForbidden {
		t.Errorf("a user deleted another: %+v", m)
	}
	if m := op.reply("user/delete", UserDeleteParams{ID: "u"}); m.Error == nil || m.Error.Code != jsonrpc.CodeInvalidParams {
		t.Errorf("the operator deleted the user it acts as: %+v", m)
	}
	op.call("user/delete", UserDeleteParams{ID: made.User.ID}, &Empty{})
	var users UserListResult
	op.call("user/list", Empty{}, &users)
	if len(users.Data) != 1 || users.Data[0].ID != "u" {
		t.Errorf("the users left %+v", users.Data)
	}
}

func TestAClientSendsASkillFolderForOllupiToRead(t *testing.T) {
	_, c := connect(t)
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	md := "---\nname: draw\ndescription: Draws.\nmetadata:\n  version: 2\n---\n\nDraw it.\n"
	var parsed SkillParseResult
	c.call("skill/parse", SkillParseParams{Folder: "draw", Files: []SkillFolderFile{
		{Path: "SKILL.md", Data: b64(md)}, {Path: "scripts/run.py", Data: b64("print(1)\n"), Executable: true},
		{Path: "logo.png", Data: b64("\x89PNG")}, {Path: ".git/HEAD", Data: b64("ref")},
	}}, &parsed)
	s := parsed.Skill
	if s.Name != "draw" || s.Version != "2" || s.Instructions != "Draw it." || len(s.Files) != 2 || !s.Files[0].Executable || s.Files[1].Data == nil || *s.Files[1].Data != b64("\x89PNG") || len(parsed.Skipped) != 0 {
		t.Fatalf("parsed %+v", parsed)
	}
	if m := c.reply("skill/parse", SkillParseParams{Folder: "other", Files: []SkillFolderFile{{Path: "SKILL.md", Data: b64(md)}}}); m.Error == nil || m.Error.Code != jsonrpc.CodeInvalidParams {
		t.Errorf("a folder named otherwise: %+v", m)
	}
}

func TestSkillResourceRoundTrip(t *testing.T) {
	_, c := connect(t)
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	files := []SkillFolderFile{{Path: "SKILL.md", Data: b64("\uFEFF---\nname: office\nshort_description: 编辑文档\ndescription: Edit documents.\n---\nRead the templates.")}}
	want := []SkillFile{
		{Path: "templates/comments.xml", Text: new("<note>批注</note>\r\n")},
		{Path: "schemas/office.XSD", Text: new("<schema/>")},
		{Path: "data.csv", Text: new("a,b\n1,2")},
		{Path: "example.ipynb", Text: new(`{"cells":[]}`)},
		{Path: "scripts/check.mjs", Text: new("export default 0"), Executable: true},
		{Path: "font.unknown", Data: new(b64("\x00\x01\xff\xfe"))},
		{Path: "template.dotx", Data: new(b64("PK\x03\x04\x00\xff"))},
		{Path: "noext", Data: new(b64("a\x00b")), Executable: true},
		{Path: "misleading.txt", Data: new(b64("\xff"))},
		{Path: "empty", Text: new("")},
	}
	for _, f := range want {
		var data string
		if f.Text != nil {
			data = b64(*f.Text)
		} else {
			data = *f.Data
		}
		files = append(files, SkillFolderFile{Path: f.Path, Data: data, Executable: f.Executable})
	}
	var parsed SkillParseResult
	c.call("skill/parse", SkillParseParams{Folder: "office", Files: files}, &parsed)
	if !reflect.DeepEqual(parsed.Skill.Files, want) || len(parsed.Skipped) != 0 {
		t.Fatalf("parsed %+v", parsed)
	}
	s := parsed.Skill
	set := SkillSetParams{Name: s.Name, Description: s.Description, ShortDescription: s.ShortDescription, Instructions: s.Instructions, Roles: []agent.Name{agent.FullMain}, Files: s.Files}
	var saved SkillResult
	c.call("skill/set", set, &saved)
	var read SkillReadResult
	c.call("skill/read", SkillNameParams{Name: s.Name}, &read)
	if s.ShortDescription != "编辑文档" || saved.Skill.ShortDescription != s.ShortDescription || read.Skill.ShortDescription != s.ShortDescription || read.Skill.Description != "Edit documents." {
		t.Fatal("skill descriptions did not survive parse, set and read")
	}
	if len(read.Files) != len(want) {
		t.Fatal(read.Files)
	}
	for _, f := range want {
		if !slices.ContainsFunc(read.Files, func(g SkillFile) bool { return reflect.DeepEqual(f, g) }) {
			t.Errorf("lost resource %+v", f)
		}
	}
	set.Files = read.Files
	var resaved SkillResult
	c.call("skill/set", set, &resaved)
	if saved.Skill.Digest != resaved.Skill.Digest {
		t.Error("read/set changed the skill digest")
	}
	for _, bad := range []SkillFile{
		{Path: "missing"},
		{Path: "ambiguous", Text: new(""), Data: new(b64("two"))},
		{Path: "invalid", Data: new("not base64!")},
		{Path: "../escape", Data: new(b64("\xff"))},
	} {
		set.Files = []SkillFile{bad}
		if m := c.reply("skill/set", set); m.Error == nil || m.Error.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("accepted %+v", bad)
		}
	}
}
