// Package platform is the foundation: it opens the single SQLite file,
// applies the schema migrations and sets the pragmas the data design
// assumes. Source of truth: docs/architecture/data.md. It imports no
// other internal package (arch-check R2).
package platform

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// schemaVersion is the version recorded in schema_migrations for schemaSQL.
// Keep internal/platform/schema.sql byte-identical to docs/architecture/schema.sql
// (TestSchemaMatchesDesign); a change there bumps this constant and ships as a
// new migration step, never as an edit of an applied one.
const schemaVersion = 2

// SeedAdmin is called once after Open by the composition root: it seeds the
// first admin row from GOGA_BOOTSTRAP_ADMIN (email only). Idempotent: an
// existing row is never touched; a seeded row starts with
// must_change_password=1 and no password (first login sets it, ADR-6).
// It issues nothing — no API key, no credential.
func (d *DB) SeedAdmin(ctx context.Context, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return errors.New("platform: seed admin email is required")
	}
	ts := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := d.ExecContext(ctx,
		`INSERT INTO admins(email, must_change_password, created_at, updated_at)
		 VALUES(?, 1, ?, ?) ON CONFLICT(email) DO NOTHING`,
		email, ts, ts); err != nil {
		return fmt.Errorf("platform: seed admin: %w", err)
	}
	return nil
}

// ErrNoRows is sql.ErrNoRows, re-exported so data owners can classify a
// missing row without importing database/sql themselves (arch-check R2).
var ErrNoRows = sql.ErrNoRows

// Config is what Open needs. No defaults are silent: Path is required.
type Config struct {
	Path string // database file; created if missing
}

// DB is the opened database. Boundary packages own their tables and use
// *sql.DB directly; platform owns the connection and the migration record.
type DB struct {
	*sql.DB
	path string
}

// Close checkpoints the WAL so the main file is complete, then closes.
func (d *DB) Close() error {
	_, _ = d.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return d.DB.Close()
}

// Path returns the database file path.
func (d *DB) Path() string { return d.path }

// Open opens (creating if needed) the SQLite file, sets the pragmas
// (WAL, busy_timeout 5000, foreign_keys ON, synchronous NORMAL), backs up the
// file before applying a pending migration, then applies the schema
// idempotently and records the version.
func Open(cfg Config) (*DB, error) {
	if cfg.Path == "" {
		return nil, errors.New("platform: Config.Path is required")
	}
	if dir := filepath.Dir(cfg.Path); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("platform: create db dir: %w", err)
		}
	}
	sqldb, err := sql.Open("sqlite", cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("platform: open %s: %w", cfg.Path, err)
	}
	// One writer, one file: keep a small pool so WAL checkpoints stay governed.
	sqldb.SetMaxOpenConns(4)
	sqldb.SetMaxIdleConns(4)

	db := &DB{DB: sqldb, path: cfg.Path}
	if err := db.prepare(); err != nil {
		sqldb.Close()
		return nil, err
	}
	if err := db.migrate(); err != nil {
		sqldb.Close()
		return nil, err
	}
	return db, nil
}

func (d *DB) prepare() error {
	for _, p := range []string{
		`PRAGMA journal_mode=WAL`,
		`PRAGMA busy_timeout=5000`,
		`PRAGMA foreign_keys=ON`,
		`PRAGMA synchronous=NORMAL`,
	} {
		if _, err := d.Exec(p); err != nil {
			return fmt.Errorf("platform: %s: %w", p, err)
		}
	}
	return nil
}

// migrate applies the schema and records the version. The DDL is
// CREATE ... IF NOT EXISTS, so re-applying is harmless; the version row is
// inserted only when absent. A pending version over an existing file is
// preceded by a file copy to <db>.bak-<version> (the rollback mechanism in
// data.md).
func (d *DB) migrate() error {
	applied, err := d.versionApplied(schemaVersion)
	if err != nil {
		return err
	}
	if applied {
		return nil
	}
	if hasData, err := d.hasTables(); err != nil {
		return err
	} else if hasData {
		if err := d.backup(schemaVersion); err != nil {
			return err
		}
	}
	for _, step := range []struct {
		version int
		name    string
		run     func() error
	}{
		{1, "v1-initial", func() error {
			_, err := d.Exec(schemaSQL)
			return err
		}},
		{2, "v2-admin-local-auth", d.migrateV1toV2},
	} {
		if step.version < schemaVersion || step.version == schemaVersion {
			if applied, err := d.versionApplied(step.version); err == nil && applied {
				continue
			}
			if err := step.run(); err != nil {
				return fmt.Errorf("platform: apply schema v%d: %w", step.version, err)
			}
			if _, err := d.Exec(
				`INSERT INTO schema_migrations(version, name, applied_at) SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version = ?)`,
				step.version, step.name, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), step.version,
			); err != nil {
				return fmt.Errorf("platform: record schema v%d: %w", step.version, err)
			}
		}
	}
	return nil
}

// migrateV1toV2 rebuilds `users` without auth0_sub and reshapes `admins`
// (data.md migration v1→v2). FKs are dropped for the swap and re-armed after,
// so the old rows keep pointing at the new tables.
func (d *DB) migrateV1toV2() error {
	steps := []string{
		`PRAGMA foreign_keys=OFF`,
		`BEGIN IMMEDIATE`,
		`CREATE TABLE users_v2 (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  email      TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  name       TEXT,
  is_active  INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)),
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
)`,
		`INSERT INTO users_v2(id, email, name, is_active, created_at, updated_at)
		 SELECT id, email, name, is_active, created_at, updated_at FROM users`,
		`DROP TABLE users`,
		`ALTER TABLE users_v2 RENAME TO users`,
		`CREATE TABLE admins_v2 (
  id                   INTEGER PRIMARY KEY AUTOINCREMENT,
  email                TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  password_hash        TEXT,
  must_change_password INTEGER NOT NULL DEFAULT 1 CHECK (must_change_password IN (0,1)),
  auth0_sub            TEXT UNIQUE,
  created_at           TEXT    NOT NULL,
  updated_at           TEXT    NOT NULL,
  CHECK (password_hash IS NULL OR password_hash LIKE '$2%')
)`,
		`INSERT INTO admins_v2(email, auth0_sub, must_change_password, created_at, updated_at)
		 SELECT lower(email), auth0_sub, 1, created_at, strftime('%Y-%m-%dT%H:%M:%S.000Z','now') FROM admins`,
		`DROP TABLE admins`,
		`ALTER TABLE admins_v2 RENAME TO admins`,
		`COMMIT`,
		`PRAGMA foreign_keys=ON`,
	}
	for _, s := range steps {
		if _, err := d.Exec(s); err != nil {
			_, _ = d.Exec(`ROLLBACK`)
			_, _ = d.Exec(`PRAGMA foreign_keys=ON`)
			return err
		}
	}
	return nil
}

func (d *DB) versionApplied(v int) (bool, error) {
	var n int
	err := d.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`,
	).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("platform: inspect schema_migrations: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	err = d.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, v).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("platform: read schema version: %w", err)
	}
	return n > 0, nil
}

func (d *DB) hasTables() (bool, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&n)
	return n > 0, err
}

// backup copies the database file (after a WAL checkpoint so the main file
// is complete) to <db>.bak-<version>.
func (d *DB) backup(version int) error {
	if _, err := d.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("platform: checkpoint before backup: %w", err)
	}
	src, err := os.Open(d.path)
	if err != nil {
		return fmt.Errorf("platform: open db for backup: %w", err)
	}
	defer src.Close()
	dstPath := fmt.Sprintf("%s.bak-%d", d.path, version)
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("platform: create backup: %w", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return fmt.Errorf("platform: copy backup: %w", err)
	}
	if err := dst.Close(); err != nil {
		return fmt.Errorf("platform: close backup: %w", err)
	}
	return nil
}
