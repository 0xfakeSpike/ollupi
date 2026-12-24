package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestRelay(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upstream" || r.Header.Get("Cookie") != "" || r.URL.RawQuery != "" {
			t.Error("unexpected upstream request")
		}
		io.WriteString(w, r.URL.Path)
	}))
	defer upstream.Close()
	base, _ := url.Parse(upstream.URL + "/api/v1/")
	relay := handler(base, "trial", "upstream")
	for _, tc := range []struct{ method, path, token, want string }{
		{"GET", "/v1/models", "trial", "/api/v1/models"},
		{"POST", "/v1/chat/completions", "trial", "/api/v1/chat/completions"},
		{"POST", "/v1/models", "trial", ""},
		{"GET", "/v1/models", "wrong", ""},
		{"GET", "/v1/other", "trial", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path+"?ignored=1", nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Cookie", "no")
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, req)
		if tc.want == "" && w.Code != 404 || tc.want != "" && (w.Code != 200 || w.Body.String() != tc.want) {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
}
