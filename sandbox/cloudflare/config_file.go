package cloudflare

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// LoadConfig reads the portable bridge credential in the Ollupi data
// directory. A deployment without the file has no saved bridge.
func LoadConfig(home string) (Config, error) {
	name := filepath.Join(home, "data", "cloudflare-sandbox.json")
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return Config{}, errors.New("cloudflare-sandbox.json must be a private file with mode 600")
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return Config{}, err
	}
	var saved struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return Config{}, errors.New("invalid JSON in cloudflare-sandbox.json")
	}
	address := strings.TrimSpace(saved.URL)
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		strings.ContainsAny(address, "?#") {
		return Config{}, errors.New("cloudflare-sandbox.json needs an HTTPS bridge URL without credentials, a query, or a fragment")
	}
	token := strings.TrimSpace(saved.Token)
	if token == "" || len(token) > 4096 || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return Config{}, errors.New("cloudflare-sandbox.json needs a valid bridge token")
	}
	return Config{BaseURL: strings.TrimRight(endpoint.String(), "/"), APIKey: token}, nil
}
