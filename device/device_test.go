package device

import (
	"context"
	"testing"
)

func browser(id string, tools ...string) Device {
	p := Provider{ID: "browser", Description: "from " + id}
	for _, t := range tools {
		p.Tools = append(p.Tools, Tool{Name: t, InputSchema: map[string]any{"type": "object"}})
	}
	return Device{ID: id, Name: "Mac " + id, Providers: []Provider{p}}
}

func TestADeclarationNamesItsToolsOnceWithSchemasThatResolve(t *testing.T) {
	if err := browser("mac", "browser_navigate").Check(); err != nil {
		t.Fatal(err)
	}
	bad := []Device{
		{ID: "a mac"},
		browser("mac", "browser_navigate", "browser_navigate"),
		browser("mac", "browser navigate"),
		{ID: "mac", Providers: []Provider{{ID: "browser", Tools: []Tool{{Name: "x", InputSchema: map[string]any{"type": 3}}}}}},
	}
	for _, d := range bad {
		if err := d.Check(); err == nil {
			t.Errorf("%+v was taken", d)
		}
	}
}

func TestTheLastConnectedDeviceRunsACallUnlessOneIsPreferred(t *testing.T) {
	r := New()
	v0 := r.Version("u")
	leaveA := r.Connect("u", browser("a", "browser_navigate", "browser_tabs"))
	r.Connect("u", browser("b", "browser_navigate"))
	if r.Version("u") == v0 {
		t.Error("the version did not change")
	}
	if id, _, _ := r.Pick("u", "browser_navigate"); id != "b" {
		t.Errorf("picked %s", id)
	}
	if id, _, _ := r.Pick("u", "browser_navigate", "a"); id != "a" {
		t.Errorf("picked %s over the preferred a", id)
	}
	if id, _, _ := r.Pick("u", "browser_tabs", "b"); id != "a" {
		t.Errorf("picked %s, which does not declare the tool", id)
	}
	specs, _ := r.Providers("u")[0].Tools(context.Background())
	if len(specs) != 2 || !specs[0].Client {
		t.Errorf("the merged tools %+v", specs)
	}
	if _, desc := r.Providers("u")[0].Name(); desc != "from b" {
		t.Errorf("the provider is described %q", desc)
	}
	leaveA()
	leaveA()
	if _, _, ok := r.Pick("u", "browser_tabs"); ok {
		t.Error("a device that left still runs a call")
	}
	if _, _, ok := r.Pick("v", "browser_navigate"); ok {
		t.Error("another user's device runs a call")
	}
}
