package sqlitedb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func Open(path string) (*gorm.DB, error) {
	return open(path, "_txlock=immediate", 1, nil)
}

func OpenReader(path string, conns int) (*gorm.DB, error) {
	return open(path, "_txlock=deferred&_query_only=on", conns, nil)
}

// OpenAttached opens a writer and attaches an already provisioned SQLite
// file on every connection. The reader attaches the same file read-only.
func OpenAttached(path, schema, attached string) (*gorm.DB, error) {
	return open(path, "_txlock=immediate", 1, attachment(schema, attached, "rw"))
}

func OpenAttachedReader(path, schema, attached string, conns int) (*gorm.DB, error) {
	return open(path, "_txlock=deferred&_query_only=on", conns, attachment(schema, attached, "ro"))
}

func attachment(schema, path, mode string) func(*sqlite3.SQLiteConn) error {
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=" + mode}).String()
	return func(c *sqlite3.SQLiteConn) error {
		_, err := c.Exec("ATTACH DATABASE ? AS ?", []driver.Value{dsn, schema})
		return err
	}
}

type connector struct {
	driver *sqlite3.SQLiteDriver
	dsn    string
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}

func (c connector) Driver() driver.Driver { return c.driver }

func open(path, mode string, conns int, hook func(*sqlite3.SQLiteConn) error) (*gorm.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("storage: create directory of %s: %w", path, err)
	}
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(path),
		RawQuery: "_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on&" + mode,
	}).String()
	var pool *sql.DB
	dialect := sqlite.Config{DSN: dsn}
	if hook != nil {
		pool = sql.OpenDB(connector{driver: &sqlite3.SQLiteDriver{ConnectHook: hook}, dsn: dsn})
		pool.SetMaxOpenConns(conns)
		dialect.Conn = pool
	}
	g, err := gorm.Open(sqlite.New(dialect), &gorm.Config{
		Logger:  logger.Default.LogMode(logger.Silent),
		NowFunc: func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		if pool != nil {
			_ = pool.Close()
		}
		return nil, fmt.Errorf("storage: open %s: %w", path, err)
	}
	conn, err := g.DB()
	if err != nil {
		return nil, fmt.Errorf("storage: open %s: %w", path, err)
	}
	conn.SetMaxOpenConns(conns)
	return g, nil
}

func Close(g *gorm.DB) error {
	conn, err := g.DB()
	if err != nil {
		return err
	}
	return conn.Close()
}

func steps(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for i, e := range entries {
		if want := fmt.Sprintf("%04d_", i+1); !strings.HasPrefix(e.Name(), want) || !strings.HasSuffix(e.Name(), ".sql") {
			return nil, fmt.Errorf("migration %s: want %s<what>.sql", e.Name(), want)
		}
		sql, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, string(sql))
	}
	return out, nil
}

func Version(g *gorm.DB) (int, error) {
	var version int
	if err := g.Raw("PRAGMA user_version").Scan(&version).Error; err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return version, nil
}

func Migrate(g *gorm.DB, fsys fs.FS, dir string) error {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		return err
	}
	steps, err := steps(sub)
	if err != nil {
		return err
	}
	version, err := Version(g)
	if err != nil {
		return err
	}
	if version > len(steps) {
		return fmt.Errorf("the database is at schema version %d, from a newer version of this program; this one knows up to %d", version, len(steps))
	}
	if version == len(steps) {
		return nil
	}
	if err := g.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
		return fmt.Errorf("turn foreign keys off to migrate: %w", err)
	}
	for i := version; i < len(steps); i++ {
		if err := g.Transaction(func(tx *gorm.DB) error {
			var now int
			if err := tx.Raw("PRAGMA user_version").Scan(&now).Error; err != nil {
				return err
			}
			if now > i {
				return nil
			}
			if err := tx.Exec(steps[i]).Error; err != nil {
				return err
			}
			var broken []struct{ Table string }
			if err := tx.Raw("PRAGMA foreign_key_check").Scan(&broken).Error; err != nil {
				return err
			}
			if len(broken) > 0 {
				return fmt.Errorf("%d rows of %s refer to rows that do not exist", len(broken), broken[0].Table)
			}
			return tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)).Error
		}); err != nil {
			return fmt.Errorf("migrate to schema version %d: %w", i+1, err)
		}
	}
	if err := g.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		return fmt.Errorf("turn foreign keys back on after migrating: %w", err)
	}
	return nil
}
