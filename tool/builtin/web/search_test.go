package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

func TestSearchThroughSandbox(t *testing.T) {
	for _, format := range []string{"rss", "json"} {
		endpoint := "https://www.bing.com/search"
		if format == "json" {
			endpoint = "https://search.example/search"
		}
		t.Setenv("OLLUPI_SEARCH_URL", endpoint)
		box := transportBox{transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Query().Get("format") != format || req.URL.Query().Get("q") != "a & b" {
				t.Fatal(req.URL)
			}
			page := httptest.NewRecorder()
			if format == "rss" {
				page.WriteString(`<rss><channel><item><title>A</title><link>https://example.net/a</link><description>summary</description></item><item><link>file:///etc</link></item></channel></rss>`)
			} else {
				page.WriteString(`{"results":[{"title":"A","content":"summary","url":"https://example.net/a"},{"url":"javascript:bad"}]}`)
			}
			resp := page.Result()
			resp.Request = req
			return resp, nil
		})}
		k, err := kit.New(t.Context(), nil, New(sandbox.Fixed(box)))
		if err != nil {
			t.Fatal(err)
		}
		c := tool.Call{Tool: SearchTool, Arguments: map[string]any{"query": "a & b"}}
		if pc, err := k.Content(t.Context(), c); err != nil || !strings.Contains(pc.Text, "a & b") {
			t.Fatal(pc, err)
		}
		res := k.Invoke(t.Context(), c)
		if res.Error != "" || strings.Count(string(res.Output), `"url"`) != 1 || !strings.Contains(string(res.Output), "summary") {
			t.Fatal(string(res.Output), res.Error)
		}
	}
}
