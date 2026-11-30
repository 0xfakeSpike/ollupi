package endpoints

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
)

const legacyDatabase = "sandbox-settings.sqlite"

const importedLegacyEndpoints = `SELECT EXISTS (SELECT 1 FROM deployment_migrations WHERE name = ?)`

// The old database is read only and retained. Record a completed import in the
// same transaction as the copies so reopening cannot resurrect deleted rows.
func migrateEndpointDatabase(db *sql.DB, directory string) (err error) {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS deployment_migrations (name TEXT PRIMARY KEY NOT NULL)`); err != nil {
		return err
	}
	var imported bool
	if err := db.QueryRow(importedLegacyEndpoints, legacyDatabase).Scan(&imported); err != nil || imported {
		return err
	}
	source := filepath.Join(directory, legacyDatabase)
	if err := privateFile(source); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}

	// Open configures a one-connection pool; before it returns, no other
	// caller shares this attachment.
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(source), RawQuery: "mode=ro"}).String()
	if _, err := db.Exec(`ATTACH DATABASE ? AS legacy_sandbox`, uri); err != nil {
		return fmt.Errorf("attach previous sandbox settings: %w", err)
	}
	defer func() {
		if _, detachErr := db.Exec(`DETACH DATABASE legacy_sandbox`); detachErr != nil {
			err = errors.Join(err, detachErr)
		}
	}()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRow(importedLegacyEndpoints, legacyDatabase).Scan(&imported); err != nil || imported {
		return err
	}
	if err := copyPreviousSettings(tx); err != nil {
		return fmt.Errorf("import previous sandbox settings: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO deployment_migrations(name) VALUES (?)`, legacyDatabase); err != nil {
		return err
	}
	return tx.Commit()
}

func copyPreviousSettings(tx *sql.Tx) error {
	var endpoints, settings, root bool
	if err := tx.QueryRow(`SELECT
		EXISTS (SELECT 1 FROM legacy_sandbox.sqlite_schema WHERE type = 'table' AND name = 'sandbox_endpoints'),
		EXISTS (SELECT 1 FROM legacy_sandbox.sqlite_schema WHERE type = 'table' AND name = 'settings')`).
		Scan(&endpoints, &settings); err != nil {
		return err
	}
	if endpoints {
		if err := tx.QueryRow(`SELECT EXISTS (
			SELECT 1 FROM pragma_table_info('sandbox_endpoints', 'legacy_sandbox') WHERE name = 'root_path')`).Scan(&root); err != nil {
			return err
		}
		rootColumn := "NULL"
		if root {
			rootColumn = "root_path"
		}
		if _, err := tx.Exec(`INSERT INTO main.sandbox_endpoints (id, driver, url, token, root_path)
			SELECT id, driver, url, token, ` + rootColumn + ` FROM legacy_sandbox.sandbox_endpoints WHERE true
			ON CONFLICT(id) DO NOTHING`); err != nil {
			return err
		}
	}
	if settings {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS main.settings (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);
			INSERT INTO main.settings (key, value)
			SELECT key, value FROM legacy_sandbox.settings WHERE true
			ON CONFLICT(key) DO NOTHING`); err != nil {
			return err
		}
	}
	return nil
}
