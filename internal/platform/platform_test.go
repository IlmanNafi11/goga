package platform

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func open(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(Config{Path: path})
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	return db
}

func count(t *testing.T, db *DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	return n
}

// Fresh DB gets the full v1 schema (6 domain tables + schema_migrations)
// and the pragmas the data design depends on.
func TestOpenAppliesSchemaV1(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "goga.db"))
	defer db.Close()

	tables := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if tables != 7 {
		t.Fatalf("tables = %d, want 7", tables)
	}
	for _, name := range []string{"users", "admins", "api_keys", "providers", "connections", "request_log", "schema_migrations"} {
		if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name); n != 1 {
			t.Errorf("missing table %s", name)
		}
	}
	if v := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 1 AND name != '' AND applied_at LIKE '%Z'`); v != 1 {
		t.Errorf("schema_migrations v1 row = %d, want 1", v)
	}

	var journal string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&journal); err != nil || journal != "wal" {
		t.Errorf("journal_mode = %q (err %v), want wal", journal, err)
	}
	var busy int
	if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil || busy != 5000 {
		t.Errorf("busy_timeout = %d (err %v), want 5000", busy, err)
	}
	if fk := count(t, db, `PRAGMA foreign_keys`); fk != 1 {
		t.Errorf("foreign_keys = %d, want 1", fk)
	}
}

// Opening twice must not error nor duplicate the migration row (schema is
// CREATE ... IF NOT EXISTS and the version insert is conditional).
func TestOpenIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "goga.db")
	open(t, path).Close()

	db := open(t, path)
	defer db.Close()
	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations`); n != 1 {
		t.Fatalf("migration rows = %d, want 1", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`); n != 7 {
		t.Fatalf("tables = %d, want 7", n)
	}
}

// Before re-applying a pending version over an existing DB, Open copies the
// file to <db>.bak-<version>; restoring that copy brings the data back.
func TestBackupBeforeMigrationAndRestore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")
	open(t, path).Close()

	// Seed a row and make v1 look pending again (as an older binary would see it).
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	ts := "2026-12-21T00:00:00Z"
	if _, err := raw.Exec(`INSERT INTO users(email, auth0_sub, created_at, updated_at) VALUES('a@example.com','auth0|a',?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM schema_migrations`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db := open(t, path) // pending v1 over existing data -> backup, then idempotent apply
	db.Close()

	bak := path + ".bak-1"
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	// Simulate damage after the migration, then roll back from the backup.
	raw, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM users`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(bak, path); err != nil {
		t.Fatal(err)
	}

	raw, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM users WHERE email = 'a@example.com'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("restored users = %d, want 1", n)
	}
}

// The runtime schema copy must match the design source of truth.
func TestSchemaMatchesDesign(t *testing.T) {
	design, err := os.ReadFile(filepath.Join("..", "..", "docs", "architecture", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if string(design) != string(runtime) {
		t.Fatal("internal/platform/schema.sql drifted from docs/architecture/schema.sql")
	}
}
