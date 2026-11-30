package endpoints

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// MigrateCloudflare imports the previous portable JSON if needed. The
// connection in SQLite wins if a previous migration was interrupted.
func (s *Store) MigrateCloudflare(home string) error {
	file := filepath.Join(home, "data", "cloudflare-sandbox.json")
	if err := privateFile(file); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	current, err := s.Get(Cloudflare)
	if err != nil {
		return err
	}
	if current != (Endpoint{}) && (current.Driver != Cloudflare || strings.TrimSpace(current.URL) == "" || strings.TrimSpace(current.Token) == "") {
		return errors.New("the saved Cloudflare sandbox endpoint is incomplete")
	}
	if current == (Endpoint{}) {
		legacy, err := readLegacy(file)
		if err != nil {
			return err
		}
		if _, err := s.db.Exec(`INSERT INTO sandbox_endpoints (id, driver, url, token) VALUES (?, ?, ?, ?)
			ON CONFLICT(id) DO NOTHING`, Cloudflare, Cloudflare, legacy.URL, legacy.Token); err != nil {
			return err
		}
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func readLegacy(path string) (Endpoint, error) {
	var saved struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Endpoint{}, err
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return Endpoint{}, errors.New("invalid JSON in cloudflare-sandbox.json")
	}
	address := strings.TrimSpace(saved.URL)
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		strings.ContainsAny(address, "?#") {
		return Endpoint{}, errors.New("cloudflare-sandbox.json needs an HTTPS bridge URL without credentials, a query, or a fragment")
	}
	token := strings.TrimSpace(saved.Token)
	if token == "" || len(token) > 4096 || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return Endpoint{}, errors.New("cloudflare-sandbox.json needs a valid bridge token")
	}
	return Endpoint{Driver: Cloudflare, URL: strings.TrimRight(endpoint.String(), "/"), Token: token}, nil
}
