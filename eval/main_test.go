package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ollupi/ollupi/internal/starters"
)

// Harbor tasks can start in a plain folder with no repository or remote.
func TestTaskDirectory(t *testing.T) {
	const instruction = "Contact test@example.com at 192.0.2.1"
	if os.Getenv("OLLUPI_TEST_CHILD") == "1" {
		os.Args = []string{os.Args[0], "-out", "items.json", "-atif-trajectory", "trajectory.json", "-reasoning-effort", "high"}
		main()
		return
	}
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The directory test also runs on CI without a runner checkout.
		// Only simulate metadata. No code runs in this stand-in.
		if strings.HasPrefix(r.URL.Path, "/v1/workspaces/") {
			switch strings.TrimPrefix(r.URL.Path, "/v1/workspaces/") {
			case "open":
				fmt.Fprintf(w, `{"Roots":[%q],"Summary":"test workspace"}`, dir)
			case "directory", "canonical":
				fmt.Fprintf(w, "%q", dir)
			case "close", "check":
				fmt.Fprint(w, "null")
			default:
				http.Error(w, "unsupported operation", 422)
			}
			return
		}
		if r.Method == http.MethodPost {
			var data map[string]any
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil || data["reasoning_effort"] != "high" {
				t.Error("missing requested reasoning effort")
			}
			if !strings.Contains(fmt.Sprint(data["messages"]), instruction) {
				t.Error("model did not receive the original email and IP in the task")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"id":"x","object":"chat.completion.chunk","created":1,"model":"fake","choices":[{"index":0,"delta":{"content":"task completed"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":2,"total_tokens":32}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTaskDirectory$")
	cmd.Dir = dir
	cmd.Env = []string{"OLLUPI_TEST_CHILD=1", "OLLUPI_REQUEST_METRICS=1", "OLLUPI_CONTEXT=1000000", "OLLUPI_OUTPUT=32768", "OLLUPI_BASE_URL=" + srv.URL, "OLLUPI_API_KEY=test", "OLLUPI_MODEL=fake", "OLLUPI_INSTRUCTION=" + instruction, "TMPDIR=" + t.TempDir(), "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if runtime.GOOS == "linux" {
		bin := os.Getenv("OLLUPI_LINUX_SANDBOX_BIN")
		if bin == "" {
			bin = filepath.Join(t.TempDir(), "metadata-only")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\necho "+srv.URL+"\nexec /bin/cat >/dev/null\n"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		cmd.Env = append(cmd.Env, "OLLUPI_LINUX_SANDBOX_BIN="+bin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "task completed") {
		t.Fatalf("eval: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "items.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved struct{ Tree taskCost }
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Tree != (taskCost{Responses: 1, Input: 30, Output: 2, Complete: true}) {
		t.Fatalf("saved cost: %+v", saved.Tree)
	}
	var trace trajectory
	traceData, err := os.ReadFile(filepath.Join(dir, "trajectory.json"))
	if err != nil || json.Unmarshal(traceData, &trace) != nil || trace.Schema != "ATIF-v1.7" || trace.Final.Output != 2 || trace.Steps[len(trace.Steps)-1].Effort != "high" {
		t.Fatal("invalid ATIF export")
	}
	metrics, err := os.ReadFile(filepath.Join(dir, "ollupi-requests.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(metrics)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"outcome":"started"`) || !strings.Contains(lines[1], `"outcome":"stop"`) || !strings.Contains(lines[1], `"max_tokens":32768`) || !strings.Contains(lines[1], `"output_tokens":2`) || strings.Contains(string(metrics), "task completed") {
		t.Fatalf("unexpected request metrics: %s", metrics)
	}
	// Check the actual model input from an empty task directory. No checkout
	// or user-installed skills are available to the child process.
	raw, err = os.ReadFile(filepath.Join(dir, "ollupi-prompts.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var request savedPrompt
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	pkgs, err := starters.Packages()
	if err != nil {
		t.Fatal(err)
	}
	system := strings.Join(request.System, "\n")
	_, directory, ok := strings.Cut(system, "# AVAILABLE SKILLS\n")
	if !ok {
		t.Fatal("missing starter skill directory")
	}
	for _, p := range pkgs {
		if p.ShortDescription == "" || !strings.Contains(directory, "- "+p.Name+": "+p.ShortDescription+"\n") {
			t.Errorf("starter skill %s missing its short description in the first request", p.Name)
		}
		if strings.Contains(directory, "- "+p.Name+": "+p.Description+"\n") {
			t.Errorf("full description for %s loaded before search", p.Name)
		}
		if strings.Contains(system, p.Instructions) {
			t.Errorf("instructions for %s loaded before activation", p.Name)
		}
	}
}

func TestHarborTaskSkills(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".agents", "skills")
	if pkgs, err := taskSkills(dir); err != nil || len(pkgs) != 0 {
		t.Fatalf("empty injection destination: %v %v", pkgs, err)
	}
	folder := filepath.Join(dir, "local-check")
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: local-check\ndescription: Check local outputs\n---\nRead the guide."), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "guide.txt"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(folder, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	pkgs, err := taskSkills(dir)
	if err != nil || len(pkgs) != 1 || pkgs[0].Name != "local-check" || len(pkgs[0].Files) != 1 || len(pkgs[0].Roles) != 2 {
		t.Fatalf("loaded packages: %v %v", pkgs, err)
	}
}
