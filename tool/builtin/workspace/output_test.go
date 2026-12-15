package workspace

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/0xfakeSpike/ollupi/pkg/redact"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
)

func TestLongOutputKeepsItsEndsAndTheExitCode(t *testing.T) {
	const registryLimit = 1 << 20
	for _, tc := range []struct{ name, filler string }{
		{"text", "compiling one more file\n"},
		{"wide", "中文🌎"},
		{"escaped", "<a href=\"x\">\x00 \\"},
		{"binary", "\xff\xfe\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			long := "START" + strings.Repeat(tc.filler, 5<<20/len(tc.filler)) + "END"
			out := commandOutput(sandbox.Result{Stdout: long, Stderr: "the cause", ExitCode: 3, TimedOut: true}, &Prepared{Cwd: "/w", TimeoutSec: 9})
			if !strings.HasPrefix(out.Stdout, "START") || !strings.HasSuffix(out.Stdout, "END") || !strings.Contains(out.Stdout, "bytes of stdout were not kept") {
				t.Errorf("stdout lost an end: %q … %q", out.Stdout[:20], out.Stdout[len(out.Stdout)-20:])
			}
			if out.Stderr != "the cause" || out.ExitCode != 3 || out.TimedOutAfterSec != 9 || !out.Truncated {
				t.Errorf("stderr %q, exit code %d, limit %d, truncated %v", out.Stderr, out.ExitCode, out.TimedOutAfterSec, out.Truncated)
			}
			raw, err := json.Marshal(out)
			if err != nil || len(raw) > registryLimit || len(raw) < registryLimit/2 {
				t.Errorf("%d bytes of JSON, %v", len(raw), err)
			}
		})
	}
}

func TestBothStreamsShareTheRoom(t *testing.T) {
	long := strings.Repeat("x", 1000)
	for _, tc := range []struct {
		name     string
		out, err string
		cut      string
	}{
		{"both fit", long[:600], long[:400], ""},
		{"long stdout", long, long[:300], "stdout"},
		{"long stderr", long[:300], long, "stderr"},
		{"both long", long, long, "stdout stderr"},
	} {
		out, err, cut := keepStreams(tc.out, tc.err, 1000)
		if cut != (tc.cut != "") || (out != tc.out) != strings.Contains(tc.cut, "stdout") || (err != tc.err) != strings.Contains(tc.cut, "stderr") {
			t.Errorf("%s: %d and %d bytes kept, cut %v", tc.name, len(out), len(err), cut)
		}
	}
}

func TestACutNeverSplitsASecretOrARune(t *testing.T) {
	key := "sk-proj-" + strings.Repeat("aB3_", 12)
	for pad := range 80 {
		s := strings.Repeat(" ", 420+pad) + key + " " + strings.Repeat("中 ", 400) + key + strings.Repeat(" ", 420+pad)
		got, cut := keepEnds(s, "stdout", 1000)
		if !cut || !utf8.ValidString(got) {
			t.Fatalf("pad %d: cut %v, valid %v", pad, cut, utf8.ValidString(got))
		}
		if rest := strings.ReplaceAll(got, key, ""); strings.Contains(rest, "aB3_") || strings.Contains(rest, "sk-") {
			t.Fatalf("pad %d left part of a key", pad)
		}
	}
	if len(redact.Spans(key)) == 0 {
		t.Fatal("the key is not one the redactor knows")
	}
}
