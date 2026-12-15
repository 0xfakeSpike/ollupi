package workspace

import (
	"fmt"
	"unicode/utf8"

	"github.com/0xfakeSpike/ollupi/pkg/redact"
)

const (
	// The registry cuts a result off at 1 MiB of JSON, which would lose the end
	// of the output and the exit code after it. Keep the streams below that,
	// with room for the other fields.
	maxStreamsBytes = 960 << 10
	// How far around a cut to look for a secret it would split.
	secretWindow = 16 << 10
)

// keepStreams shortens what a command printed so that the result fits. Either
// stream may use what the other leaves, and neither gets less than half.
func keepStreams(stdout, stderr string, limit int) (string, string, bool) {
	_, outSize := prefix(stdout, limit)
	_, errSize := prefix(stderr, limit)
	out, cutOut := keepEnds(stdout, "stdout", limit-min(errSize, limit/2))
	err, cutErr := keepEnds(stderr, "stderr", limit-min(outSize, limit/2))
	return out, err, cutOut || cutErr
}

// keepEnds drops the middle of a stream: a command says what it is doing at the
// start and how it ended at the end.
func keepEnds(s, stream string, limit int) (string, bool) {
	if n, _ := prefix(s, limit); n == len(s) {
		return s, false
	}
	head, _ := prefix(s, limit/2)
	tail := suffix(s, limit/2)
	head, _ = aroundSecret(s, head)
	_, tail = aroundSecret(s, tail)
	return s[:head] + fmt.Sprintf("\n[... %d bytes of %s were not kept; send large output to a file and read the part you need ...]\n",
		tail-head, stream) + s[tail:], true
}

// prefix is the length of the longest start of s that takes at most limit bytes
// as JSON, and the bytes it takes.
func prefix(s string, limit int) (n, size int) {
	for n < len(s) {
		r, width := utf8.DecodeRuneInString(s[n:])
		if size+jsonSize(r, width) > limit {
			break
		}
		n, size = n+width, size+jsonSize(r, width)
	}
	return n, size
}

// suffix is where the longest such end of s starts.
func suffix(s string, limit int) int {
	at := len(s)
	for size := 0; at > 0; {
		r, width := utf8.DecodeLastRuneInString(s[:at])
		if size += jsonSize(r, width); size > limit {
			break
		}
		at -= width
	}
	return at
}

// jsonSize is at least what encoding/json writes for a rune.
func jsonSize(r rune, width int) int {
	switch {
	case r < 0x20, r == '<', r == '>', r == '&', r == ' ', r == ' ', r == utf8.RuneError:
		if r == '\n' || r == '\t' || r == '\r' {
			return 2
		}
		return 6
	case r == '"', r == '\\':
		return 2
	}
	return width
}

// aroundSecret answers where a secret that a cut would split starts and ends,
// since half of one is no longer recognized and masked; otherwise the cut.
func aroundSecret(s string, cut int) (start, end int) {
	from := max(0, cut-secretWindow)
	for _, sp := range redact.Spans(s[from:min(len(s), cut+secretWindow)]) {
		if from+sp[0] < cut && cut < from+sp[1] {
			return from + sp[0], from + sp[1]
		}
	}
	return cut, cut
}
