// Command tbproxy forwards only the OpenAI routes used by a single CI trial.
// The upstream API credential stays on the runner, outside the task container.
package main

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

func handler(base *url.URL, token, key string) http.Handler {
	var single sync.Mutex
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL = &url.URL{Scheme: base.Scheme, Host: base.Host, Path: strings.TrimRight(base.Path, "/") + strings.TrimPrefix(p.In.URL.Path, "/v1")}
			p.Out.Host = base.Host
			p.Out.Header = http.Header{}
			p.Out.Header.Set("Content-Type", "application/json")
			p.Out.Header.Set("Accept", p.In.Header.Get("Accept"))
			if key != "" {
				p.Out.Header.Set("Authorization", "Bearer "+key)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "model endpoint unavailable", http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chat := r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions"
		models := r.Method == http.MethodGet && r.URL.Path == "/v1/models"
		if (!chat && !models) || token == "" || r.Header.Get("Authorization") != "Bearer "+token {
			http.NotFound(w, r)
			return
		}
		if chat {
			single.Lock()
			defer single.Unlock()
			if r.Context().Err() != nil {
				return
			}
		}
		proxy.ServeHTTP(w, r)
	})
}

func main() {
	base, err := url.Parse(os.Getenv("TB_BASE_URL"))
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		log.Fatal("TB_BASE_URL must be an HTTPS API base without credentials or query parameters")
	}
	addr := net.ParseIP(os.Getenv("TB_BRIDGE"))
	if addr == nil || !addr.IsPrivate() {
		log.Fatal("expected a private Docker bridge IP")
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(addr.String(), "0"))
	if err != nil {
		log.Fatal("cannot bind Docker bridge")
	}
	fmt.Printf("http://%s/v1\n", ln.Addr())
	srv := http.Server{Handler: handler(base, os.Getenv("TB_TOKEN"), os.Getenv("TB_API_KEY")), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.Serve(ln))
}
