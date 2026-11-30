package sqlite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"gorm.io/gorm"
)

const deploymentSchema = "deployment"

func prepareDeployment(home string) (string, error) {
	path := filepath.Join(home, "data", "deployment.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	created, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		if err := created.Close(); err != nil {
			return "", err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must be a private file with mode 600", path)
	}
	return path, nil
}

// prepareCatalog makes the deployment copy durable before main's migration
// drops the old tables. The marker also prevents a copied store.sqlite from
// replacing a NAS deployment's already configured catalog.
func prepareCatalog(g *gorm.DB) error {
	if err := g.Exec("PRAGMA deployment.journal_mode=WAL").Error; err != nil {
		return err
	}
	return g.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`
CREATE TABLE IF NOT EXISTS deployment.deployment_migrations(name TEXT PRIMARY KEY NOT NULL);
CREATE TABLE IF NOT EXISTS deployment.providers (
  id text PRIMARY KEY,
  position integer NOT NULL UNIQUE,
  api text NOT NULL,
  base_url text NOT NULL DEFAULT '',
  api_key text NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS deployment.provider_models (
  provider_id text NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  position integer NOT NULL,
  name text NOT NULL,
  calls integer NOT NULL DEFAULT 0,
  thinking integer,
  images integer NOT NULL DEFAULT 0,
  limits text NOT NULL CHECK (json_valid(limits)),
  PRIMARY KEY (provider_id, name),
  UNIQUE (provider_id, position)
);
CREATE TABLE IF NOT EXISTS deployment.catalog_revision (
  id integer PRIMARY KEY CHECK (id = 1),
  seq integer NOT NULL
);
INSERT OR IGNORE INTO deployment.catalog_revision VALUES (1, 0);
`).Error; err != nil {
			return err
		}
		const migrated = "store.sqlite:catalog"
		var already bool
		if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM deployment.deployment_migrations WHERE name = ?)", migrated).Scan(&already).Error; err != nil {
			return err
		}
		if already {
			return nil
		}
		var legacy, configured int
		if err := tx.Raw("SELECT count(*) FROM main.sqlite_schema WHERE type = 'table' AND name IN ('providers', 'provider_models')").Scan(&legacy).Error; err != nil {
			return err
		}
		if legacy == 1 {
			return errors.New("legacy model catalog is missing a table")
		}
		if err := tx.Raw("SELECT count(*) FROM deployment.providers").Scan(&configured).Error; err != nil {
			return err
		}
		if legacy == 2 && configured == 0 {
			if err := tx.Exec(`
INSERT INTO deployment.providers(id, position, api, base_url, api_key)
  SELECT id, position, api, base_url, api_key FROM main.providers;
INSERT INTO deployment.provider_models(provider_id, position, name, calls, thinking, images, limits)
  SELECT provider_id, position, name, calls, thinking, images, limits FROM main.provider_models;
UPDATE deployment.catalog_revision SET seq = (SELECT seq FROM main.feed WHERE id = 1) WHERE id = 1;
`).Error; err != nil {
				return err
			}
		}
		return tx.Exec("INSERT INTO deployment.deployment_migrations(name) VALUES (?)", migrated).Error
	})
}

// alignCatalogRevision accounts for independent database imports and SQLite
// WAL recovery. Only the deployment's durable version describes its catalog;
// keep the main feed monotonic and align its cross-database snapshot witness.
func alignCatalogRevision(g *gorm.DB) error {
	return g.Transaction(func(tx *gorm.DB) error {
		var seq int64
		if err := tx.Raw("SELECT seq FROM deployment.catalog_revision WHERE id = 1").Scan(&seq).Error; err != nil {
			return err
		}
		if err := tx.Exec("UPDATE main.feed SET seq = ? WHERE id = 1 AND seq < ?", seq, seq).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO main.catalog_revision VALUES (1, ?)
			ON CONFLICT(id) DO UPDATE SET seq = excluded.seq WHERE catalog_revision.seq <> excluded.seq`, seq).Error
	})
}
