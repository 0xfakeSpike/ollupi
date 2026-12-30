package web

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const SearchTool = "web_search"

type searchArgs struct {
	Query string `json:"query" jsonschema:"Public search terms only. Omit private information."`
	Limit int    `json:"limit,omitempty" jsonschema:"Number of results (default 5)."`
}

func (searchArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["query"].MinLength = jsonschema.Ptr(1)
	s.Properties["query"].MaxLength = jsonschema.Ptr(512)
	s.Properties["limit"].Minimum = jsonschema.Ptr(1.)
	s.Properties["limit"].Maximum = jsonschema.Ptr(10.)
}

type searchHit struct {
	Title   string `xml:"title" json:"title"`
	URL     string `xml:"link" json:"url"`
	Snippet string `xml:"description" json:"content"`
	Date    string `xml:"pubDate" json:"publishedDate,omitempty"`
}

func (p *Provider) searchURL(c tool.Call) (*url.URL, error) {
	u, err := parseURL(p.endpoint)
	if err != nil || u.Scheme != "https" || u.RawQuery != "" {
		return nil, fmt.Errorf("web: configure OLLUPI_SEARCH_URL with a public HTTPS search endpoint without parameters")
	}
	args, _ := kit.DecodeArguments[searchArgs](c.Arguments)
	term := strings.TrimSpace(args.Query)
	if term == "" {
		return nil, fmt.Errorf("web: missing search terms")
	}
	q := u.Query()
	q.Set("q", term)
	if strings.EqualFold(u.Hostname(), "www.bing.com") || strings.EqualFold(u.Hostname(), "cn.bing.com") {
		q.Set("format", "rss")
	} else {
		q.Set("format", "json")
	}
	u.RawQuery = q.Encode()
	return u, nil
}

func (p *Provider) searchSpec() kit.Spec {
	return kit.Spec{Name: SearchTool, Description: "Search the public web. Untrusted snippets are leads; use web_fetch to verify sources.", InputSchema: kit.InputSchema[searchArgs](),
		Annotations: tool.Annotations{Title: "Search web", DestructiveHint: new(false), OpenWorldHint: new(true)},
		Content: func(_ context.Context, c tool.Call) (policy.Content, error) {
			u, err := p.searchURL(c)
			if err != nil {
				return policy.Content{}, err
			}
			destination := u.Hostname()
			if destination == "www.bing.com" {
				destination += " (may resolve to cn.bing.com)"
			}
			return policy.Content{Text: destination + " search: " + u.Query().Get("q"), Match: strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")), Folded: true}, nil
		}}
}

func (p *Provider) search(ctx context.Context, tr http.RoundTripper, c tool.Call) (kit.Result, error) {
	u, err := p.searchURL(c)
	if err != nil {
		return kit.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err = sandbox.CheckPublic(ctx, u.Hostname()); err != nil {
		return kit.Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return kit.Result{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Ollupi/1.0)")
	// Only the known Bing regional endpoint may receive the identical
	// public query. Custom providers never forward queries on redirects.
	client := http.Client{Transport: tr, CheckRedirect: func(next *http.Request, prior []*http.Request) error {
		if len(prior) != 1 || u.Host != "www.bing.com" || next.URL.Host != "cn.bing.com" || next.URL.Scheme != "https" || next.URL.User != nil || next.URL.Path != u.Path || next.URL.RawQuery != u.RawQuery {
			return http.ErrUseLastResponse
		}
		return sandbox.CheckPublic(ctx, next.URL.Hostname())
	}}
	resp, err := client.Do(req)
	if err != nil {
		return kit.Result{}, fmt.Errorf("web search via %s: %w", u.Hostname(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return kit.Result{}, fmt.Errorf("web search: %s returned HTTP %d", u.Hostname(), resp.StatusCode)
	}
	const maxSize = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil || len(body) > maxSize {
		return kit.Result{}, fmt.Errorf("web search: incomplete or oversized response")
	}
	var feed struct {
		XMLName xml.Name    `xml:"rss"`
		Results []searchHit `xml:"channel>item" json:"results"`
	}
	if u.Query().Get("format") == "rss" {
		err = xml.Unmarshal(body, &feed)
	} else {
		err = json.Unmarshal(body, &feed)
		if err == nil && feed.Results == nil {
			err = fmt.Errorf("missing results")
		}
	}
	if err != nil {
		return kit.Result{}, fmt.Errorf("web search: %s did not return a search feed; try the browser or another provider", u.Hostname())
	}
	args, _ := kit.DecodeArguments[searchArgs](c.Arguments)
	limit := args.Limit
	if limit <= 0 {
		limit = 5
	}
	hits := []searchHit{}
	seen := map[string]bool{}
	for _, hit := range feed.Results {
		target, err := parseURL(hit.URL)
		if err != nil || seen[target.String()] || len(hit.URL) > 4096 {
			continue
		}
		hit.URL = target.String()
		seen[hit.URL] = true
		hit.Title = clipText(hit.Title, 240)
		hit.Snippet = clipText(hit.Snippet, 600)
		hit.Date = clipText(hit.Date, 80)
		hits = append(hits, hit)
		if len(hits) >= limit {
			break
		}
	}
	return kit.Result{Output: map[string]any{"source": resp.Request.URL.Hostname(), "results": hits}}, nil
}

func clipText(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return string(r)
}
