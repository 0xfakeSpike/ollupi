package redact

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

type category string

const (
	catPhone    category = "PHONE"
	catEmail    category = "EMAIL"
	catIDCard   category = "IDCARD"
	catBankCard category = "BANKCARD"
	catIP       category = "IP"
	catMAC      category = "MAC"
	catJWT      category = "JWT"
	catSecret   category = "SECRET"
)

type detector struct {
	category category
	priority int
	match    *regexp.Regexp
	validate func(string) bool
}

var detectors = []detector{
	{category: catSecret, priority: 100, match: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)},
	{category: catSecret, priority: 99, match: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{category: catSecret, priority: 99, match: regexp.MustCompile(`\bg(?:hp|ho|hu|hs|hr)_[A-Za-z0-9]{36}\b`)},
	{category: catSecret, priority: 99, match: regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{category: catSecret, priority: 99, match: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}`)},
	{category: catSecret, priority: 99, match: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{category: catSecret, priority: 98, match: regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{20,}=*`)},
	{category: catSecret, priority: 99, match: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)},
	{category: catJWT, priority: 95, match: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)},
	{category: catIDCard, priority: 90, match: regexp.MustCompile(`\b\d{17}[\dXx]\b`), validate: validIDCard},
	{category: catBankCard, priority: 89, match: regexp.MustCompile(`\b\d{13,19}\b`), validate: validBankCard},
	{category: catPhone, priority: 88, match: regexp.MustCompile(`\b1[3-9]\d{9}\b`)},
	{category: catEmail, priority: 80, match: regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)},
	{category: catIP, priority: 70, match: regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`), validate: validIPv4},
	{category: catMAC, priority: 70, match: regexp.MustCompile(`\b[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){5,}\b`),
		validate: func(s string) bool { return len(s) == len("00:00:00:00:00:00") }},
}

type Redactor struct {
	key     []byte
	reverse map[string]original
	masked  map[string]string
}

func New(key string) *Redactor {
	return &Redactor{key: []byte(key), reverse: map[string]original{}, masked: map[string]string{}}
}

func (r *Redactor) Mask(s string) string {
	if out, ok := r.masked[s]; ok {
		return out
	}
	out := r.mask(s)
	r.masked[s] = out
	return out
}

func (r *Redactor) mask(s string) string {
	spans := findSpans(s)
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for _, sp := range spans {
		b.WriteString(s[prev:sp.start])
		b.WriteString(r.placeholder(sp.category, sp.value))
		prev = sp.end
	}
	b.WriteString(s[prev:])
	return b.String()
}

func (r *Redactor) Restore(s string) string {
	return r.restore(s, false)
}

func (r *Redactor) RestoreJSON(s string) string {
	return r.restore(s, true)
}

type original struct {
	value, plain, json string
}

func originalOf(value string) original {
	quoted, _ := json.Marshal(value)
	o := original{value: value, plain: value, json: string(quoted[1 : len(quoted)-1])}
	if strings.Contains(value, "\\") {
		o.json = value
		var plain string
		if json.Unmarshal([]byte(`"`+value+`"`), &plain) == nil {
			o.plain = plain
		}
	}
	return o
}

var placeholders = regexp.MustCompile(`<[A-Z]+:[0-9a-f]{8,64}>|\\u003c[A-Z]+:[0-9a-f]{8,64}\\u003e`)

func (r *Redactor) restore(s string, inJSON bool) string {
	if len(r.reverse) == 0 || !strings.ContainsAny(s, "<\\") {
		return s
	}
	return placeholders.ReplaceAllStringFunc(s, func(match string) string {
		key, escaped := match, strings.HasPrefix(match, `\u003c`)
		if escaped {
			key = "<" + match[len(`\u003c`):len(match)-len(`\u003e`)] + ">"
		}
		o, ok := r.reverse[key]
		switch {
		case !ok:
			return match
		case escaped || inJSON:
			return o.json
		}
		return o.plain
	})
}

const maxPlaceholderLen = 64

type Stream struct {
	r       *Redactor
	pending string
}

func (r *Redactor) Stream() *Stream { return &Stream{r: r} }

func (s *Stream) Write(piece string) string {
	s.pending += piece

	cut := len(s.pending)
	if i := strings.LastIndexByte(s.pending, '<'); i >= 0 && !strings.Contains(s.pending[i:], ">") && len(s.pending)-i < maxPlaceholderLen {
		cut = i
	}
	out := s.r.Restore(s.pending[:cut])
	s.pending = s.pending[cut:]
	return out
}

func (s *Stream) Flush() string {
	out := s.r.Restore(s.pending)
	s.pending = ""
	return out
}

func Cuts(s string, spans [][2]int, head, tail int) (int, int) {
	for _, sp := range spans {
		start, end := utf8.RuneCountInString(s[:sp[0]]), utf8.RuneCountInString(s[:sp[1]])
		if start < head && head < end {
			head = start
		}
		if start < tail && tail < end {
			tail = end
		}
	}
	return head, tail
}

func Spans(s string) [][2]int {
	found := findSpans(s)
	out := make([][2]int, len(found))
	for i, sp := range found {
		out[i] = [2]int{sp.start, sp.end}
	}
	return out
}

func escapeView(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	b := []byte(s)
	for i := 0; i+1 < len(b); i++ {
		if b[i] == '\\' && strings.IndexByte(`ntrbf"/\\`, b[i+1]) >= 0 {
			b[i], b[i+1] = ' ', ' '
			i++
		}
	}
	return string(b)
}

func findSpans(s string) []span {
	var found []span
	view := escapeView(s)
	for _, d := range detectors {
		for _, loc := range d.match.FindAllStringIndex(view, -1) {
			v := s[loc[0]:loc[1]]
			if d.validate != nil && !d.validate(view[loc[0]:loc[1]]) {
				continue
			}
			found = append(found, span{start: loc[0], end: loc[1], priority: d.priority, category: d.category, value: v})
		}
	}
	if len(found) == 0 {
		return nil
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].start != found[j].start {
			return found[i].start < found[j].start
		}
		if found[i].priority != found[j].priority {
			return found[i].priority > found[j].priority
		}
		return found[i].end > found[j].end
	})
	kept := make([]span, 0, len(found))
	last := -1
	for _, sp := range found {
		if sp.start < last {
			continue
		}
		kept = append(kept, sp)
		last = sp.end
	}
	return kept
}

func (r *Redactor) placeholder(cat category, value string) string {
	mac := hmac.New(sha256.New, r.key)
	mac.Write([]byte(value))
	hexSum := hex.EncodeToString(mac.Sum(nil))
	for n := 8; ; n += 4 {
		p := fmt.Sprintf("<%s:%s>", cat, hexSum[:n])
		if existing, ok := r.reverse[p]; !ok || existing.value == value {
			r.reverse[p] = originalOf(value)
			return p
		}
	}
}

type span struct {
	start, end int
	priority   int
	category   category
	value      string
}

func validIDCard(s string) bool {
	if len(s) != 18 {
		return false
	}
	weights := [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	check := [...]byte{'1', '0', 'X', '9', '8', '7', '6', '5', '4', '3', '2'}
	sum := 0
	for i := 0; i < 17; i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
		sum += int(c-'0') * weights[i]
	}
	last := s[17]
	if last >= 'a' && last <= 'z' {
		last = last - 'a' + 'A'
	}
	return check[sum%11] == last
}

func validBankCard(s string) bool {
	if s[0] == '0' || s[0] == '1' {
		return false
	}
	sum := 0
	double := false
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
		d := int(c - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func validIPv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4()
}

// WithoutCredentials removes recognized credentials from a copy that will
// be persisted in another thread. Keep ordinary values (e.g. IPs) intact
// for comparison. No reversible mapping is saved with the copy.
func WithoutCredentials(s string) string {
	var b strings.Builder
	prev := 0
	for _, sp := range findSpans(s) {
		if sp.category != catSecret && sp.category != catJWT {
			continue
		}
		b.WriteString(s[prev:sp.start])
		b.WriteString("[credential omitted]")
		prev = sp.end
	}
	if prev == 0 {
		return s
	}
	b.WriteString(s[prev:])
	return b.String()
}
