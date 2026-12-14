package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Harbor tasks can start in a plain folder with no repository or remote.
func TestTaskDirectory(t *testing.T) {
	if os.Getenv("OLLUPI_TEST_CHILD") == "1" {
		main()
		return
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"id":"x","object":"chat.completion.chunk","created":1,"model":"fake","choices":[{"index":0,"delta":{"content":"task completed"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTaskDirectory$")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"OLLUPI_TEST_CHILD=1", "OLLUPI_BASE_URL=" + srv.URL, "OLLUPI_API_KEY=test", "OLLUPI_MODEL=fake", "OLLUPI_INSTRUCTION=hello", "TMPDIR=" + t.TempDir(), "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "task completed") {
		t.Fatalf("eval: %v\n%s", err, out)
	}
}
