package skill

import (
	"bytes"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCheckRefusesASkillOfNoRoleAndAFileOutsideIt(t *testing.T) {
	roles := []string{"full-main-agent", "code-sub-agent"}
	valid := func() Package {
		return Package{Name: "deploy", Description: "d", Instructions: "body", Roles: []string{"full-main-agent"},
			Files: []File{{Path: "docs/guide.md", Body: []byte("guide")}}}
	}
	if err := valid().Check(roles); err != nil {
		t.Fatalf("a valid skill: %v", err)
	}
	cases := map[string]func(*Package){
		"oversized summary": func(p *Package) { p.ShortDescription = strings.Repeat("字", maxDescriptionRunes+1) },
		"no role":           func(p *Package) { p.Roles = nil },
		"unknown role":      func(p *Package) { p.Roles = []string{"main-agent"} },
		"role twice":        func(p *Package) { p.Roles = []string{"code-sub-agent", "code-sub-agent"} },
		"bad name":          func(p *Package) { p.Name = "Deploy" },
		"blank":             func(p *Package) { p.Instructions = " \n" },
		"parent":            func(p *Package) { p.Files[0].Path = "../secret.md" },
		"absolute":          func(p *Package) { p.Files[0].Path = "/etc/passwd.txt" },
		"unclean":           func(p *Package) { p.Files[0].Path = "docs/../guide.md" },
		"instructions":      func(p *Package) { p.Files[0].Path = "SKILL.md" },
		"root":              func(p *Package) { p.Files[0].Path = "." },
		"cache":             func(p *Package) { p.Files[0].Path = ".digest" },
		"cache directory":   func(p *Package) { p.Files[0].Path = ".DIGEST/file" },
		"nul path":          func(p *Package) { p.Files[0].Path = "bad\x00path" },
		"twice":             func(p *Package) { p.Files = append(p.Files, p.Files[0]) },
		"too large":         func(p *Package) { p.Files[0].Body = []byte(strings.Repeat("a", MaxBytes)) },
	}
	for name, change := range cases {
		p := valid()
		change(&p)
		if err := p.Check(roles); err == nil {
			t.Errorf("%s: checked", name)
		}
	}
}

func TestDigestCoversShortDescriptionAndFiles(t *testing.T) {
	p := Package{Name: "deploy", Description: "d", Instructions: "body", Files: []File{{Path: "a.md", Body: []byte("a")}}}
	before := p.Skill().Digest
	p.ShortDescription = "Deploy"
	if p.Skill().Digest == before {
		t.Error("changing short_description should change the digest")
	}
	p.ShortDescription = ""
	p.Files[0].Body = []byte("b")
	if p.Skill().Digest == before {
		t.Error("a changed file left the digest")
	}
}

func TestFolderResourcesAreOpaque(t *testing.T) {
	data := make([]byte, 256)
	for i := range data {
		data[i] = byte(i)
	}
	folder := fstest.MapFS{
		Instructions:           {Data: []byte("---\nname: draw\ndescription: Draw.\n---\nUse the assets.")},
		"assets/font.woff2":    {Data: data},
		"assets/noext":         {Data: []byte{0xff, 0, 0xfe}, Mode: 0755},
		"assets/custom.future": {Data: []byte("中文")},
		"assets/image.png":     {Data: data},
		"assets/icon.txt":      {Data: data},
		".git/config":          {Data: []byte("hidden")},
		"link":                 {Mode: fs.ModeSymlink, Data: []byte("assets/image.png")},
	}
	p, skipped, err := Read(folder, "draw")
	if err != nil || !slices.Equal(skipped, []string{"link"}) || len(p.Files) != 5 {
		t.Fatalf("read %v %v %d", err, skipped, len(p.Files))
	}
	p.Roles = []string{"main"}
	if err := p.Check(p.Roles); err != nil {
		t.Fatal(err)
	}
	for _, f := range p.Files {
		want := folder[f.Path]
		if !bytes.Equal(f.Body, want.Data) || f.Executable != (want.Mode&0111 != 0) {
			t.Errorf("changed %s", f.Path)
		}
		if IsText(f.Body) != (f.Path == "assets/custom.future") {
			t.Errorf("text detection for %s", f.Path)
		}
	}
	folder["assets/huge"] = &fstest.MapFile{Data: make([]byte, MaxBytes+1)}
	if _, _, err := Read(folder, "draw"); err == nil {
		t.Fatal("oversized binary imported")
	}
}
