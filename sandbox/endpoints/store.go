// Package endpoints stores the connection credentials for an Ollupi deployment.
package endpoints

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	_ "github.com/mattn/go-sqlite3"
)

const (
	// Database is the filename in Ollupi's data directory for shared deployment configuration.
	Database = "deployment.sqlite"

	Cloudflare = "cloudflare"
	Mac        = "mac"
	Linux      = "linux"

	MacJobs      = "mac-jobs"
	MacWorkspace = "mac-workspace"
)

type Endpoint struct {
	Driver   string
	URL      string
	Token    string
	RootPath string
}

type Store struct {
	db *sql.DB
}

func Open(home string) (*Store, error) {
	path := filepath.Join(home, "data", Database)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	created, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case err == nil:
		if err := created.Close(); err != nil {
			return nil, err
		}
	case !errors.Is(err, fs.ErrExist):
		return nil, err
	}
	if err := privateFile(path); err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rw&_busy_timeout=5000&_txlock=immediate"}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS sandbox_endpoints (
		id TEXT PRIMARY KEY NOT NULL,
		driver TEXT NOT NULL CHECK (length(driver) > 0),
		url TEXT NOT NULL CHECK (length(url) > 0),
		token TEXT NOT NULL CHECK (length(token) > 0),
		root_path TEXT
	)`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureRootPathColumn(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateEndpointDatabase(db, filepath.Dir(path)); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func ensureRootPathColumn(db *sql.DB) error {
	const hasColumn = `SELECT EXISTS (SELECT 1 FROM pragma_table_info('sandbox_endpoints') WHERE name = 'root_path')`
	var present bool
	if err := db.QueryRow(hasColumn).Scan(&present); err != nil || present {
		return err
	}
	// Serialize the migration with Desktop and any other starting process.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRow(hasColumn).Scan(&present); err != nil {
		return err
	}
	if !present {
		if _, err := tx.Exec(`ALTER TABLE sandbox_endpoints ADD COLUMN root_path TEXT`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Get(id string) (Endpoint, error) {
	var e Endpoint
	err := s.db.QueryRow(`SELECT driver, url, token, COALESCE(root_path, '') FROM sandbox_endpoints WHERE id = ?`, id).
		Scan(&e.Driver, &e.URL, &e.Token, &e.RootPath)
	if errors.Is(err, sql.ErrNoRows) {
		return Endpoint{}, nil
	}
	return e, err
}

// Put applies an explicitly provided endpoint. An unset root leaves the saved
// path in place when just the URL and token are being updated.
func (s *Store) Put(id string, e Endpoint) error {
	_, err := s.db.Exec(`INSERT INTO sandbox_endpoints (id, driver, url, token, root_path) VALUES (?, ?, ?, ?, NULLIF(?, ''))
		ON CONFLICT(id) DO UPDATE SET driver = excluded.driver, url = excluded.url, token = excluded.token,
			root_path = COALESCE(excluded.root_path, sandbox_endpoints.root_path)`, id, e.Driver, e.URL, e.Token, e.RootPath)
	return err
}

func privateFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New(filepath.Base(path) + " must be a private file with mode 600")
	}
	return nil
}
