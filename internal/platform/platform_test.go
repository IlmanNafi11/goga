package platform

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"modernc.org/sqlite"
)

func open(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(Config{Path: path})
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	return db
}

// tempDBPath returns a fresh temporary database path for one test. Tests
// that open the same file twice (idempotency, backup/restore, migrations)
// need the path, not a pre-opened handle.
func tempDBPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "goga.db")
}

// testDB opens a fresh temporary database for one test and closes it on
// cleanup. This package cannot use OpenTestDB: it is the package under
// test, and OpenTestDB is built on Open. The other packages use
// OpenTestDB directly (R12-10).
func testDB(t *testing.T) *DB {
	t.Helper()
	db := open(t, tempDBPath(t))
	t.Cleanup(func() { db.Close() })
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

// Fresh DB gets the full v8 schema (11 domain tables + schema_migrations)
// and the pragmas the data design depends on.
func TestOpenAppliesSchemaV3(t *testing.T) {
	db := testDB(t)

	tables := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if tables != 12 {
		t.Fatalf("tables = %d, want 12", tables)
	}
	for _, name := range []string{"users", "admins", "api_keys", "api_key_provider_models", "api_key_routing_rules", "providers", "connections", "provider_models", "routing_rules", "routing_rule_hops", "request_log", "schema_migrations"} {
		if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name); n != 1 {
			t.Errorf("missing table %s", name)
		}
	}
	if v := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version IN (1,2,3,4,5,6,7,8,9,10) AND name != '' AND applied_at LIKE '%Z'`); v != 10 {
		t.Errorf("schema_migrations v1..v10 rows = %d, want 10", v)
	}
	// ADR-10: virtual key columns on api_keys; expires_at nullable.
	for _, col := range []string{"name", "max_tokens", "max_tokens_period", "max_requests", "max_requests_period", "max_ips", "max_ips_period", "allowed_ips_json"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('api_keys') WHERE name = ?`, col); n != 1 {
			t.Errorf("api_keys.%s missing (ADR-10)", col)
		}
	}
	if n := count(t, db, `SELECT "notnull" FROM pragma_table_info('api_keys') WHERE name='expires_at'`); n != 0 {
		t.Errorf("api_keys.expires_at must be nullable (ADR-10)")
	}
	// ADR-8: connections.weight defaults to 10; provider_models exists.
	if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('connections') WHERE name = 'weight'`); n != 1 {
		t.Errorf("connections.weight missing (ADR-8)")
	}
	// ADR-9: routing tables exist and request_log carries the rule columns.
	for _, name := range []string{"routing_rules", "routing_rule_hops"} {
		if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name); n != 1 {
			t.Errorf("missing table %s (ADR-9)", name)
		}
	}
	for _, col := range []string{"routing_rule_id", "resolved_model"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('request_log') WHERE name = ?`, col); n != 1 {
			t.Errorf("request_log.%s missing (ADR-9)", col)
		}
	}
	// ADR-11: request_log carries the client IP and first-byte time, both nullable.
	for _, col := range []string{"client_ip", "ttft_ms"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('request_log') WHERE name = ?`, col); n != 1 {
			t.Errorf("request_log.%s missing (ADR-11)", col)
		}
		if n := count(t, db, `SELECT "notnull" FROM pragma_table_info('request_log') WHERE name = ?`, col); n != 0 {
			t.Errorf("request_log.%s must be nullable (ADR-11)", col)
		}
	}
	// ADR-6: users carry no IdP identity.
	if hasSub := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = 'auth0_sub'`); hasSub != 0 {
		t.Errorf("users.auth0_sub exists, want dropped")
	}
	// ADR-7: admins is an allowlist with google_sub; no password columns.
	for _, gone := range []string{"password_hash", "must_change_password", "auth0_sub"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('admins') WHERE name = ?`, gone); n != 0 {
			t.Errorf("admins.%s exists, want dropped (ADR-7)", gone)
		}
	}
	if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('admins') WHERE name = 'google_sub'`); n != 1 {
		t.Errorf("admins.google_sub missing")
	}
}

// SeedAdmin inserts the first admin allowlist row (email only, no
// credential, google_sub NULL) and is idempotent: a second call never
// overwrites an existing row (ADR-7).
func TestSeedAdminIdempotent(t *testing.T) {
	db := testDB(t)

	ctx := context.Background()
	if err := db.SeedAdmin(ctx, "Admin@Example.com"); err != nil {
		t.Fatalf("SeedAdmin: %v", err)
	}
	if err := db.SeedAdmin(ctx, "admin@example.com"); err != nil {
		t.Fatalf("SeedAdmin again: %v", err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM admins`); n != 1 {
		t.Fatalf("admins = %d, want 1 (idempotent seed)", n)
	}
	var email string
	var sub *string
	if err := db.QueryRow(`SELECT email, google_sub FROM admins`).Scan(&email, &sub); err != nil {
		t.Fatal(err)
	}
	if email != "admin@example.com" || sub != nil {
		t.Fatalf("seed row = (%q, %v), want (admin@example.com, nil)", email, sub)
	}
}

func TestPragmasV2(t *testing.T) {
	db := testDB(t)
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

// Every connection in the pool must carry the pragmas, not just whichever
// one prepare() happened to run on. Four parallel db.Conn calls force four
// connections; each must report foreign_keys=1 and busy_timeout=5000.
func TestPragmasApplyToEveryPoolConnection(t *testing.T) {
	db := testDB(t)

	ctx := context.Background()
	conns := make([]*sql.Conn, 0, 4)
	for i := 0; i < 4; i++ {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("Conn %d: %v", i, err)
		}
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	for i, c := range conns {
		var fk int
		if err := c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", i, err)
		}
		if fk != 1 {
			t.Errorf("conn %d foreign_keys = %d, want 1", i, fk)
		}
		var busy int
		if err := c.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busy); err != nil {
			t.Fatalf("conn %d busy_timeout: %v", i, err)
		}
		if busy != 5000 {
			t.Errorf("conn %d busy_timeout = %d, want 5000", i, busy)
		}
	}
}

// K3: the counting DB reports exactly one hit per executed statement, across
// the pool, a transaction and a prepared statement.
func TestQueryCounter(t *testing.T) {
	db, err := Open(Config{Path: filepath.Join(t.TempDir(), "goga.db"), CountQueries: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	before := db.QueryCount()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT 1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if got := db.QueryCount() - before; got != 1 {
		t.Fatalf("one query counted %d, want 1", got)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE counter_probe(id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := db.QueryCount() - before; got != 2 {
		t.Fatalf("query + tx exec counted %d, want 2", got)
	}

	stmt, err := db.PrepareContext(ctx, `INSERT INTO counter_probe(id) VALUES(?)`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	if _, err := stmt.ExecContext(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := db.QueryCount() - before; got != 3 {
		t.Fatalf("query + tx + prepared stmt counted %d, want 3", got)
	}
}

// A DB opened without counting reports 0, so production code carries no cost.
func TestQueryCounterOffByDefault(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "goga.db"))
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT 1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if db.QueryCount() != 0 {
		t.Fatalf("QueryCount = %d without CountQueries, want 0", db.QueryCount())
	}
}

// Opening twice must not error nor duplicate the migration row (schema is
// CREATE ... IF NOT EXISTS and the version insert is conditional).
func TestOpenIdempotent(t *testing.T) {
	path := tempDBPath(t)
	open(t, path).Close()

	db := open(t, path)
	defer db.Close()
	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations`); n != 10 {
		t.Fatalf("migration rows = %d, want 10 (v1..v10)", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`); n != 12 {
		t.Fatalf("tables = %d, want 12", n)
	}
}

// Before re-applying a pending version over an existing DB, Open copies the
// file to <db>.bak-<version>; restoring that copy brings the data back.
func TestBackupBeforeMigrationAndRestore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")
	open(t, path).Close()

	// Seed a row and make the latest version look pending again (as an older
	// database would see it).
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	ts := "2026-12-21T00:00:00Z"
	if _, err := raw.Exec(`INSERT INTO admins(email, created_at, updated_at) VALUES('a@example.com',?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM schema_migrations WHERE version = 10`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db := open(t, path) // pending schema over existing data -> backup, then idempotent apply
	db.Close()

	bak := path + ".bak-10"
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	// Simulate damage after the migration, then roll back from the backup.
	raw, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM admins`); err != nil {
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
	if err := raw.QueryRow(`SELECT COUNT(*) FROM admins WHERE email = 'a@example.com'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("restored admins = %d, want 1", n)
	}
}

// A v2 database (with password columns and auth0_sub) migrates through v3
// and v4: admins keeps ids/emails, drops password columns and carries
// auth0_sub into google_sub; a .bak-4 backup (current schemaVersion) of the
// pre-migration file is written.
func TestMigrateV2toV3(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")
	buildV2Fixture(t, path)

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 3`); n != 1 {
		t.Fatalf("schema_migrations v3 = %d, want 1", n)
	}
	for _, gone := range []string{"password_hash", "must_change_password", "auth0_sub"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('admins') WHERE name = ?`, gone); n != 0 {
			t.Errorf("admins.%s still present after migration", gone)
		}
	}
	var email string
	var sub *string
	if err := db.QueryRow(`SELECT email, google_sub FROM admins WHERE id = 1`).Scan(&email, &sub); err != nil {
		t.Fatal(err)
	}
	if email != "admin@example.com" || sub == nil || *sub != "auth0|legacy" {
		t.Fatalf("migrated admin 1 = (%q, %v), want (admin@example.com, auth0|legacy)", email, sub)
	}
	var sub2 *string
	if err := db.QueryRow(`SELECT google_sub FROM admins WHERE id = 2`).Scan(&sub2); err != nil {
		t.Fatal(err)
	}
	if sub2 != nil {
		t.Fatalf("migrated admin 2 google_sub = %v, want NULL", *sub2)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM users WHERE email = 'dev@example.com'`); n != 1 {
		t.Errorf("users rows after migration = %d, want 1", n)
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
	}
}

// K11: the whole migration sequence runs on one pinned connection. The pool
// is forced to rotate: every connection reports itself invalid once it is
// checked back in, so an unpinned sequence would land its PRAGMA / BEGIN /
// COMMIT on different connections. The test asserts every statement ran on
// the same connection and that the pragmas are right afterwards.
func TestMigrateSingleConnection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")
	buildV2Fixture(t, path)

	tr := &connTracker{seen: map[int]bool{}}
	connector, err := sqlite.NewConnector(sqliteDSN(path))
	if err != nil {
		t.Fatalf("connector: %v", err)
	}
	db := &DB{DB: sql.OpenDB(&trackingConnector{Connector: connector, tr: tr}), path: path}
	defer db.Close()

	if err := db.migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(tr.ids) == 0 {
		t.Fatal("no statement was recorded")
	}
	if len(tr.seen) != 1 {
		t.Fatalf("migration used %d connections, want 1: %v", len(tr.seen), tr.ids)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 10`); n != 1 {
		t.Fatalf("schema_migrations v10 = %d, want 1", n)
	}
	// Every pooled connection still carries the pragmas.
	ctx := context.Background()
	conns := make([]*sql.Conn, 0, 4)
	for i := 0; i < 4; i++ {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("Conn %d: %v", i, err)
		}
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	for i, c := range conns {
		var fk int
		if err := c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", i, err)
		}
		if fk != 1 {
			t.Errorf("conn %d foreign_keys = %d, want 1", i, fk)
		}
	}
}

// buildV2Fixture writes a v2-shaped database (password columns, auth0_sub) at
// path, exactly as the v2 binary left it.
func buildV2Fixture(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	stmts := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), name TEXT, is_active INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE admins (
  id                   INTEGER PRIMARY KEY AUTOINCREMENT,
  email                TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  password_hash        TEXT,
  must_change_password INTEGER NOT NULL DEFAULT 1 CHECK (must_change_password IN (0,1)),
  auth0_sub            TEXT UNIQUE,
  created_at           TEXT    NOT NULL,
  updated_at           TEXT    NOT NULL,
  CHECK (password_hash IS NULL OR password_hash LIKE '$2%')
)`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')), expires_at TEXT NOT NULL, revoked_at TEXT, created_at TEXT NOT NULL, CHECK ((status = 'active') = (revoked_at IS NULL)))`,
		`CREATE TABLE providers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%' OR base_url LIKE 'http://localhost:%'), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE connections (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, secret_enc BLOB NOT NULL, secret_fingerprint TEXT NOT NULL, api_key_prefix TEXT NOT NULL CHECK (length(api_key_prefix) <= 16), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, secret_fingerprint))`,
		`CREATE TABLE request_log (request_id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE, provider_id INTEGER, connection_id INTEGER, endpoint TEXT NOT NULL, model TEXT NOT NULL, status INTEGER NOT NULL CHECK (status BETWEEN 200 AND 599), error_code TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 3), prompt_tokens INTEGER, completion_tokens INTEGER, latency_ms INTEGER NOT NULL CHECK (latency_ms >= 0), user_agent TEXT, started_at TEXT NOT NULL, CHECK (status = 200 OR error_code <> ''), CHECK (connection_id IS NULL OR provider_id IS NOT NULL))`,
		`INSERT INTO schema_migrations(version,name,applied_at) VALUES (1,'v1-initial','2026-12-21T00:00:00Z'), (2,'v2-admin-local-auth','2026-12-21T00:00:00Z')`,
		`INSERT INTO admins(email,password_hash,must_change_password,auth0_sub,created_at,updated_at) VALUES ('admin@example.com','$2a$10$` + "x" + strings.Repeat("y", 52) + `',0,'auth0|legacy','2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO admins(email,password_hash,must_change_password,auth0_sub,created_at,updated_at) VALUES ('second@example.com',NULL,1,NULL,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO users(email,name,is_active,created_at,updated_at) VALUES ('dev@example.com','Dev',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v2 db: %v", err)
		}
	}
}

// connTracker records which connection ran each migration statement. The
// pool is forced to rotate by trackingConn.IsValid returning false: each
// connection is discarded when checked back in, so an unpinned sequence
// would spread its PRAGMA / BEGIN / COMMIT across connections.
type connTracker struct {
	mu   sync.Mutex
	next int
	seen map[int]bool
	ids  []int
}

// trackingConnector hands out connections that report which connection ran a
// statement.
type trackingConnector struct {
	driver.Connector
	tr *connTracker
}

func (tc *trackingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := tc.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	tc.tr.mu.Lock()
	tc.tr.next++
	id := tc.tr.next
	tc.tr.mu.Unlock()
	return &trackingConn{Conn: conn, tr: tc.tr, id: id}, nil
}

// trackingConn records the connection id of every statement it executes.
type trackingConn struct {
	driver.Conn
	tr *connTracker
	id int
}

func (c *trackingConn) note() {
	c.tr.mu.Lock()
	c.tr.seen[c.id] = true
	c.tr.ids = append(c.tr.ids, c.id)
	c.tr.mu.Unlock()
}

func (c *trackingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.note()
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *trackingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.note()
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *trackingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *trackingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *trackingConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *trackingConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

// IsValid reports false so the pool discards the connection once it is
// checked back in, forcing every later statement onto a new connection.
func (c *trackingConn) IsValid() bool { return false }

// Unwrap exposes the wrapped conn so driver-level features still see through
// the wrapper.
func (c *trackingConn) Unwrap() driver.Conn { return c.Conn }

// A v3 database (connections without weight, no provider_models) migrates to
// v5: weight is added with default 10, provider_models and the routing tables
// are created, request_log gains the rule columns, and a .bak-5 backup of the
// pre-migration file is written (ADR-8, ADR-9).
func TestMigrateV3toV4(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), name TEXT, is_active INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE admins (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), google_sub TEXT UNIQUE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')), expires_at TEXT NOT NULL, revoked_at TEXT, created_at TEXT NOT NULL, CHECK ((status = 'active') = (revoked_at IS NULL)))`,
		`CREATE TABLE providers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%' OR base_url LIKE 'http://localhost:%'), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE connections (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, secret_enc BLOB NOT NULL, secret_fingerprint TEXT NOT NULL, api_key_prefix TEXT NOT NULL CHECK (length(api_key_prefix) <= 16), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, secret_fingerprint))`,
		`CREATE TABLE request_log (request_id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE, provider_id INTEGER, connection_id INTEGER, endpoint TEXT NOT NULL, model TEXT NOT NULL, status INTEGER NOT NULL CHECK (status BETWEEN 200 AND 599), error_code TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 3), prompt_tokens INTEGER, completion_tokens INTEGER, latency_ms INTEGER NOT NULL CHECK (latency_ms >= 0), user_agent TEXT, started_at TEXT NOT NULL, CHECK (status = 200 OR error_code <> ''), CHECK (connection_id IS NULL OR provider_id IS NOT NULL))`,
		`INSERT INTO schema_migrations(version,name,applied_at) VALUES (1,'v1-initial','2026-12-21T00:00:00Z'), (2,'v2-admin-local-auth','2026-12-21T00:00:00Z'), (3,'v3-google-signin','2026-12-26T00:00:00Z')`,
		`INSERT INTO providers(name,base_url,enabled,created_at,updated_at) VALUES ('openrouter','https://openrouter.ai/api/v1',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO connections(provider_id,secret_enc,secret_fingerprint,api_key_prefix,enabled,created_at,updated_at) VALUES (1,X'0102030405060708090a0b0c0d0e0f10','` + strings.Repeat("f", 64) + `','sk-or-v1-RED',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v3 db: %v", err)
		}
	}
	raw.Close()

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 4`); n != 1 {
		t.Fatalf("schema_migrations v4 = %d, want 1", n)
	}
	if n := count(t, db, `SELECT weight FROM connections WHERE id = 1`); n != 10 {
		t.Fatalf("connections.weight after migration = %d, want 10", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='provider_models'`); n != 1 {
		t.Fatalf("provider_models table missing after migration")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM connections WHERE api_key_prefix = 'sk-or-v1-RED'`); n != 1 {
		t.Fatalf("existing connection lost during migration")
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('routing_rules','routing_rule_hops')`); n != 2 {
		t.Fatalf("routing tables after migration = %d, want 2", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('request_log') WHERE name IN ('routing_rule_id','resolved_model')`); n != 2 {
		t.Fatalf("request_log routing columns after migration = %d, want 2", n)
	}
}

// A v4 database (8 tables, no routing tables, request_log without routing
// columns) migrates to v5: routing tables are created, request_log gains its
// two nullable columns, existing rows keep their values, and a .bak-5 backup
// is written (ADR-9).
func TestMigrateV4toV5(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), name TEXT, is_active INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE admins (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), google_sub TEXT UNIQUE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')), expires_at TEXT NOT NULL, revoked_at TEXT, created_at TEXT NOT NULL, CHECK ((status = 'active') = (revoked_at IS NULL)))`,
		`CREATE TABLE providers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%' OR base_url LIKE 'http://localhost:%'), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE connections (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, secret_enc BLOB NOT NULL, secret_fingerprint TEXT NOT NULL, api_key_prefix TEXT NOT NULL CHECK (length(api_key_prefix) <= 16), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, secret_fingerprint))`,
		`CREATE TABLE provider_models (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, model TEXT NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200), context_tokens INTEGER, input_cost_usd INTEGER, output_cost_usd INTEGER, cache_read_usd INTEGER, cache_write_usd INTEGER, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, model))`,
		`CREATE TABLE request_log (request_id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE, provider_id INTEGER, connection_id INTEGER, endpoint TEXT NOT NULL, model TEXT NOT NULL, status INTEGER NOT NULL CHECK (status BETWEEN 200 AND 599), error_code TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 3), prompt_tokens INTEGER, completion_tokens INTEGER, latency_ms INTEGER NOT NULL CHECK (latency_ms >= 0), user_agent TEXT, started_at TEXT NOT NULL, CHECK (status = 200 OR error_code <> ''), CHECK (connection_id IS NULL OR provider_id IS NOT NULL))`,
		`INSERT INTO schema_migrations(version,name,applied_at) VALUES (1,'v1-initial','2026-12-21T00:00:00Z'), (2,'v2-admin-local-auth','2026-12-21T00:00:00Z'), (3,'v3-google-signin','2026-12-26T00:00:00Z'), (4,'v4-provider-models-weight','2026-12-26T00:00:00Z')`,
		`INSERT INTO users(email,name,is_active,created_at,updated_at) VALUES ('dev@example.com','Dev',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO api_keys(user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at) VALUES (1,'` + strings.Repeat("a", 64) + `','sk-goga-7Qm2','active','2027-12-31T00:00:00Z',NULL,'2026-12-21T00:00:00Z')`,
		`INSERT INTO request_log(request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) VALUES ('req_OLD',1,1,1,1,'/v1/chat/completions','gpt-4o',200,'',1,8,2,412,NULL,'2026-12-21T09:00:00.000Z')`,
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v4 db: %v", err)
		}
	}
	raw.Close()

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 5`); n != 1 {
		t.Fatalf("schema_migrations v5 = %d, want 1", n)
	}
	for _, name := range []string{"routing_rules", "routing_rule_hops"} {
		if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name = ?`, name); n != 1 {
			t.Errorf("table %s missing after v4->v5 migration", name)
		}
	}
	for _, col := range []string{"routing_rule_id", "resolved_model"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('request_log') WHERE name = ?`, col); n != 1 {
			t.Errorf("request_log.%s missing after v4->v5 migration", col)
		}
	}
	if n := count(t, db, `SELECT COUNT(*) FROM request_log WHERE request_id = 'req_OLD' AND routing_rule_id IS NULL AND resolved_model IS NULL`); n != 1 {
		t.Errorf("existing request_log row not preserved with NULL routing columns")
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
	}
}

// A v5 database (api_keys with NOT NULL expires_at and no virtual key
// columns) migrates to v6: api_keys is rebuilt with name/limits/allowed IPs
// and nullable expires_at, existing keys keep id/prefix/hash/expiry, grant
// tables are created, and a .bak-10 backup is written (ADR-10).
func TestMigrateV5toV6(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), name TEXT, is_active INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE admins (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), google_sub TEXT UNIQUE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')), expires_at TEXT NOT NULL, revoked_at TEXT, created_at TEXT NOT NULL, CHECK ((status = 'active') = (revoked_at IS NULL)))`,
		`CREATE TABLE providers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%' OR base_url LIKE 'http://localhost:%'), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE connections (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, secret_enc BLOB NOT NULL, secret_fingerprint TEXT NOT NULL, api_key_prefix TEXT NOT NULL CHECK (length(api_key_prefix) <= 16), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, secret_fingerprint))`,
		`CREATE TABLE provider_models (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, model TEXT NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200), context_tokens INTEGER, input_cost_usd INTEGER, output_cost_usd INTEGER, cache_read_usd INTEGER, cache_write_usd INTEGER, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, model))`,
		`CREATE TABLE routing_rules (id INTEGER PRIMARY KEY AUTOINCREMENT, identifier TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(identifier) BETWEEN 1 AND 48 AND identifier = lower(identifier)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE routing_rule_hops (rule_id INTEGER NOT NULL REFERENCES routing_rules(id) ON DELETE CASCADE, position INTEGER NOT NULL CHECK (position >= 0), provider_id INTEGER NOT NULL, model TEXT NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY (rule_id, position))`,
		`CREATE TABLE request_log (request_id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE, provider_id INTEGER, connection_id INTEGER, endpoint TEXT NOT NULL, model TEXT NOT NULL, status INTEGER NOT NULL CHECK (status BETWEEN 200 AND 599), error_code TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 3), prompt_tokens INTEGER, completion_tokens INTEGER, latency_ms INTEGER NOT NULL CHECK (latency_ms >= 0), user_agent TEXT, started_at TEXT NOT NULL, routing_rule_id INTEGER, resolved_model TEXT, CHECK (status = 200 OR error_code <> ''), CHECK (connection_id IS NULL OR provider_id IS NOT NULL))`,
		`INSERT INTO schema_migrations(version,name,applied_at) VALUES (1,'v1-initial','2026-12-21T00:00:00Z'), (2,'v2-admin-local-auth','2026-12-21T00:00:00Z'), (3,'v3-google-signin','2026-12-26T00:00:00Z'), (4,'v4-provider-models-weight','2026-12-26T00:00:00Z'), (5,'v5-routing-rules','2026-12-27T00:00:00Z')`,
		`INSERT INTO users(email,name,is_active,created_at,updated_at) VALUES ('dev@example.com','Dev',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO api_keys(user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at) VALUES (1,'` + strings.Repeat("a", 64) + `','sk-goga-7Qm2','active','2027-12-31T00:00:00Z',NULL,'2026-12-21T00:00:00Z')`,
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v5 db: %v", err)
		}
	}
	raw.Close()

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 6`); n != 1 {
		t.Fatalf("schema_migrations v6 = %d, want 1", n)
	}
	for _, col := range []string{"name", "max_tokens", "max_tokens_period", "max_requests", "max_requests_period", "max_ips", "max_ips_period", "allowed_ips_json"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('api_keys') WHERE name = ?`, col); n != 1 {
			t.Errorf("api_keys.%s missing after v5->v6 migration", col)
		}
	}
	if n := count(t, db, `SELECT "notnull" FROM pragma_table_info('api_keys') WHERE name='expires_at'`); n != 0 {
		t.Errorf("api_keys.expires_at still NOT NULL after v5->v6 migration")
	}
	var name, prefix, exp string
	if err := db.QueryRow(`SELECT name, key_prefix, expires_at FROM api_keys WHERE id = 1`).Scan(&name, &prefix, &exp); err != nil {
		t.Fatal(err)
	}
	if name != "sk-goga-7Qm2" || prefix != "sk-goga-7Qm2" || exp != "2027-12-31T00:00:00Z" {
		t.Fatalf("migrated api_keys row = (%q,%q,%q), want name/prefix from key_prefix and expiry kept", name, prefix, exp)
	}
	for _, tbl := range []string{"api_key_provider_models", "api_key_routing_rules"} {
		if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name = ?`, tbl); n != 1 {
			t.Errorf("table %s missing after v5->v6 migration", tbl)
		}
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
	}
}

// A v6 database (request_log without client_ip/ttft_ms) migrates to v7 and v8: the
// two nullable columns are added, existing rows keep their values and read
// NULL for the new columns, the CHECK on ttft_ms rejects negative values, and
// a .bak-10 backup is written (ADR-11, v8 adds the p95 index).
func TestMigrateV6toV7(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), name TEXT, is_active INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE admins (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), google_sub TEXT UNIQUE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL DEFAULT 'key' CHECK (length(name) BETWEEN 1 AND 64), key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')), expires_at TEXT, revoked_at TEXT, max_tokens INTEGER CHECK (max_tokens IS NULL OR max_tokens > 0), max_tokens_period TEXT CHECK (max_tokens_period IS NULL OR max_tokens_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')), max_requests INTEGER CHECK (max_requests IS NULL OR max_requests > 0), max_requests_period TEXT CHECK (max_requests_period IS NULL OR max_requests_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')), max_ips INTEGER CHECK (max_ips IS NULL OR max_ips > 0), max_ips_period TEXT CHECK (max_ips_period IS NULL OR max_ips_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')), allowed_ips_json TEXT, created_at TEXT NOT NULL, updated_at TEXT, CHECK ((status = 'active') = (revoked_at IS NULL)), CHECK ((max_tokens IS NULL) = (max_tokens_period IS NULL)), CHECK ((max_requests IS NULL) = (max_requests_period IS NULL)), CHECK ((max_ips IS NULL) = (max_ips_period IS NULL)))`,
		`CREATE TABLE providers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%' OR base_url LIKE 'http://localhost:%'), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE connections (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, secret_enc BLOB NOT NULL, secret_fingerprint TEXT NOT NULL, api_key_prefix TEXT NOT NULL CHECK (length(api_key_prefix) <= 16), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, secret_fingerprint))`,
		`CREATE TABLE provider_models (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, model TEXT NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200), context_tokens INTEGER, input_cost_usd INTEGER, output_cost_usd INTEGER, cache_read_usd INTEGER, cache_write_usd INTEGER, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, model))`,
		`CREATE TABLE routing_rules (id INTEGER PRIMARY KEY AUTOINCREMENT, identifier TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(identifier) BETWEEN 1 AND 48 AND identifier = lower(identifier)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE routing_rule_hops (rule_id INTEGER NOT NULL REFERENCES routing_rules(id) ON DELETE CASCADE, position INTEGER NOT NULL CHECK (position >= 0), provider_id INTEGER NOT NULL, model TEXT NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY (rule_id, position))`,
		`CREATE TABLE request_log (request_id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE, provider_id INTEGER, connection_id INTEGER, endpoint TEXT NOT NULL, model TEXT NOT NULL, status INTEGER NOT NULL CHECK (status BETWEEN 200 AND 599), error_code TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 3), prompt_tokens INTEGER, completion_tokens INTEGER, latency_ms INTEGER NOT NULL CHECK (latency_ms >= 0), user_agent TEXT, started_at TEXT NOT NULL, routing_rule_id INTEGER, resolved_model TEXT, CHECK (status = 200 OR error_code <> ''), CHECK (connection_id IS NULL OR provider_id IS NOT NULL))`,
		`INSERT INTO schema_migrations(version,name,applied_at) VALUES (1,'v1-initial','2026-12-21T00:00:00Z'), (2,'v2-admin-local-auth','2026-12-21T00:00:00Z'), (3,'v3-google-signin','2026-12-26T00:00:00Z'), (4,'v4-provider-models-weight','2026-12-26T00:00:00Z'), (5,'v5-routing-rules','2026-12-27T00:00:00Z'), (6,'v6-virtual-keys','2026-12-27T00:00:00Z')`,
		`INSERT INTO users(email,name,is_active,created_at,updated_at) VALUES ('dev@example.com','Dev',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO api_keys(user_id,name,key_hash,key_prefix,status,expires_at,created_at,updated_at) VALUES (1,'laptop','` + strings.Repeat("a", 64) + `','sk-goga-7Qm2','active',NULL,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO request_log(request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) VALUES ('req_OLD',1,1,1,1,'/v1/chat/completions','gpt-4o',200,'',1,8,2,412,'opencode/1.0','2026-12-21T09:00:00.000Z')`,
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v6 db: %v", err)
		}
	}
	raw.Close()

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 7`); n != 1 {
		t.Fatalf("schema_migrations v7 = %d, want 1", n)
	}
	for _, col := range []string{"client_ip", "ttft_ms"} {
		if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('request_log') WHERE name = ?`, col); n != 1 {
			t.Errorf("request_log.%s missing after v6->v7 migration", col)
		}
	}
	if n := count(t, db, `SELECT COUNT(*) FROM request_log WHERE request_id = 'req_OLD' AND client_ip IS NULL AND ttft_ms IS NULL AND latency_ms = 412`); n != 1 {
		t.Errorf("existing request_log row not preserved with NULL enrichment columns")
	}
	if _, err := db.Exec(`INSERT INTO request_log(request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,latency_ms,started_at,ttft_ms) VALUES ('req_BAD',1,1,1,1,'/v1/chat/completions','m',200,'',1,1,'2026-12-21T09:00:00.000Z',-1)`); err == nil {
		t.Errorf("ttft_ms = -1 was accepted, want CHECK rejection")
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
	}
}

// A v7 database (request_log without the p95 index) migrates to v8: the
// composite index idx_rl_latency_started is created, existing rows are
// untouched, and a .bak-10 backup is written.
func TestMigrateV7toV8(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goga.db")

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), name TEXT, is_active INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE admins (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), google_sub TEXT UNIQUE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL DEFAULT 'key' CHECK (length(name) BETWEEN 1 AND 64), key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')), expires_at TEXT, revoked_at TEXT, max_tokens INTEGER CHECK (max_tokens IS NULL OR max_tokens > 0), max_tokens_period TEXT CHECK (max_tokens_period IS NULL OR max_tokens_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')), max_requests INTEGER CHECK (max_requests IS NULL OR max_requests > 0), max_requests_period TEXT CHECK (max_requests_period IS NULL OR max_requests_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')), max_ips INTEGER CHECK (max_ips IS NULL OR max_ips > 0), max_ips_period TEXT CHECK (max_ips_period IS NULL OR max_ips_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')), allowed_ips_json TEXT, created_at TEXT NOT NULL, updated_at TEXT, CHECK ((status = 'active') = (revoked_at IS NULL)), CHECK ((max_tokens IS NULL) = (max_tokens_period IS NULL)), CHECK ((max_requests IS NULL) = (max_requests_period IS NULL)), CHECK ((max_ips IS NULL) = (max_ips_period IS NULL)))`,
		`CREATE TABLE providers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%' OR base_url LIKE 'http://localhost:%'), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE connections (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, secret_enc BLOB NOT NULL, secret_fingerprint TEXT NOT NULL, api_key_prefix TEXT NOT NULL CHECK (length(api_key_prefix) <= 16), enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)), weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, secret_fingerprint))`,
		`CREATE TABLE provider_models (id INTEGER PRIMARY KEY AUTOINCREMENT, provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE, model TEXT NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200), context_tokens INTEGER, input_cost_usd INTEGER, output_cost_usd INTEGER, cache_read_usd INTEGER, cache_write_usd INTEGER, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (provider_id, model))`,
		`CREATE TABLE routing_rules (id INTEGER PRIMARY KEY AUTOINCREMENT, identifier TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(identifier) BETWEEN 1 AND 48 AND identifier = lower(identifier)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE routing_rule_hops (rule_id INTEGER NOT NULL REFERENCES routing_rules(id) ON DELETE CASCADE, position INTEGER NOT NULL CHECK (position >= 0), provider_id INTEGER NOT NULL, model TEXT NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200), created_at TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY (rule_id, position))`,
		`CREATE TABLE request_log (request_id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE, provider_id INTEGER, connection_id INTEGER, endpoint TEXT NOT NULL, model TEXT NOT NULL, status INTEGER NOT NULL CHECK (status BETWEEN 200 AND 599), error_code TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 3), prompt_tokens INTEGER, completion_tokens INTEGER, latency_ms INTEGER NOT NULL CHECK (latency_ms >= 0), user_agent TEXT, started_at TEXT NOT NULL, routing_rule_id INTEGER, resolved_model TEXT, client_ip TEXT, ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0), CHECK (status = 200 OR error_code <> ''), CHECK (connection_id IS NULL OR provider_id IS NOT NULL))`,
		`CREATE INDEX idx_rl_started ON request_log (started_at)`,
		`CREATE INDEX idx_rl_user_started ON request_log (user_id, started_at)`,
		`INSERT INTO schema_migrations(version,name,applied_at) VALUES (1,'v1-initial','2026-12-21T00:00:00Z'), (2,'v2-admin-local-auth','2026-12-21T00:00:00Z'), (3,'v3-google-signin','2026-12-26T00:00:00Z'), (4,'v4-provider-models-weight','2026-12-26T00:00:00Z'), (5,'v5-routing-rules','2026-12-27T00:00:00Z'), (6,'v6-virtual-keys','2026-12-27T00:00:00Z'), (7,'v7-log-enrichment','2026-12-27T00:00:00Z')`,
		`INSERT INTO users(email,name,is_active,created_at,updated_at) VALUES ('dev@example.com','Dev',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO api_keys(user_id,name,key_hash,key_prefix,status,expires_at,created_at,updated_at) VALUES (1,'laptop','` + strings.Repeat("a", 64) + `','sk-goga-7Qm2','active',NULL,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO request_log(request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) VALUES ('req_OLD',1,1,1,1,'/v1/chat/completions','gpt-4o',200,'',1,8,2,412,'opencode/1.0','2026-12-21T09:00:00.000Z')`,
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v7 db: %v", err)
		}
	}
	raw.Close()

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 8`); n != 1 {
		t.Fatalf("schema_migrations v8 = %d, want 1", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_rl_latency_started'`); n != 1 {
		t.Fatalf("idx_rl_latency_started missing after v7->v8 migration")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM request_log WHERE request_id = 'req_OLD' AND latency_ms = 412`); n != 1 {
		t.Errorf("existing request_log row not preserved")
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
	}
}

// A v8 database (request_log without the partial status_group indexes)
// migrates to v9: idx_rl_error and idx_rl_success are created, existing rows
// are untouched, and a .bak-10 backup is written (plan v14 G7).
func TestMigrateV8toV9(t *testing.T) {
	path := tempDBPath(t)
	open(t, path).Close()

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`DROP INDEX idx_rl_error`,
		`DROP INDEX idx_rl_success`,
		`DROP INDEX idx_rl_cover`,
		`DELETE FROM schema_migrations WHERE version IN (9, 10)`,
		`INSERT INTO users(email,name,is_active,created_at,updated_at) VALUES ('dev@example.com','Dev',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO api_keys(user_id,name,key_hash,key_prefix,status,expires_at,created_at,updated_at) VALUES (1,'laptop','` + strings.Repeat("b", 64) + `','sk-goga-8Qm2','active',NULL,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO request_log(request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,latency_ms,started_at) VALUES ('req_V8OLD',1,1,1,1,'/v1/chat/completions','gpt-4o',502,'provider_unavailable',1,412,'2026-12-21T09:00:00.000Z')`,
	} {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v8 db: %v", err)
		}
	}
	raw.Close()

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 9`); n != 1 {
		t.Fatalf("schema_migrations v9 = %d, want 1", n)
	}
	for _, name := range []string{"idx_rl_error", "idx_rl_success"} {
		if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name); n != 1 {
			t.Fatalf("%s missing after v8->v9 migration", name)
		}
	}
	if n := count(t, db, `SELECT COUNT(*) FROM request_log WHERE request_id = 'req_V8OLD' AND latency_ms = 412`); n != 1 {
		t.Errorf("existing request_log row not preserved")
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
	}
}

// A v9 database (request_log without the v10 indexes) migrates to v10:
// idx_rl_cover, idx_rl_model_started and idx_rl_error_code_started are
// created, existing rows are untouched, and a .bak-10 backup is written
// (plan v15 H9, H10).
func TestMigrateV9toV10(t *testing.T) {
	path := tempDBPath(t)
	open(t, path).Close()

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`DROP INDEX idx_rl_cover`,
		`DROP INDEX idx_rl_model_started`,
		`DROP INDEX idx_rl_error_code_started`,
		`DELETE FROM schema_migrations WHERE version = 10`,
		`INSERT INTO users(email,name,is_active,created_at,updated_at) VALUES ('dev@example.com','Dev',1,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO api_keys(user_id,name,key_hash,key_prefix,status,expires_at,created_at,updated_at) VALUES (1,'laptop','` + strings.Repeat("b", 64) + `','sk-goga-8Qm2','active',NULL,'2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`,
		`INSERT INTO request_log(request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,latency_ms,started_at) VALUES ('req_V9OLD',1,1,1,1,'/v1/chat/completions','gpt-4o',502,'provider_unavailable',1,412,'2026-12-21T09:00:00.000Z')`,
	} {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("build v9 db: %v", err)
		}
	}
	raw.Close()

	db := open(t, path)
	defer db.Close()

	if n := count(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 10`); n != 1 {
		t.Fatalf("schema_migrations v10 = %d, want 1", n)
	}
	for _, name := range []string{"idx_rl_cover", "idx_rl_model_started", "idx_rl_error_code_started"} {
		if n := count(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name); n != 1 {
			t.Fatalf("%s missing after v9->v10 migration", name)
		}
	}
	if n := count(t, db, `SELECT COUNT(*) FROM request_log WHERE request_id = 'req_V9OLD' AND latency_ms = 412`); n != 1 {
		t.Errorf("existing request_log row not preserved")
	}
	if _, err := os.Stat(path + ".bak-10"); err != nil {
		t.Fatalf("backup .bak-10 missing: %v", err)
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

// IsUniqueViolation recognises SQLite's UNIQUE constraint error text (both the
// modernc and legacy wording) and rejects nil / other errors.
func TestIsUniqueViolation(t *testing.T) {
	if IsUniqueViolation(nil) {
		t.Error("IsUniqueViolation(nil) = true, want false")
	}
	if IsUniqueViolation(context.Canceled) {
		t.Error("IsUniqueViolation(context.Canceled) = true, want false")
	}
	for _, msg := range []string{
		"constraint failed: UNIQUE constraint failed: providers.name (2067)",
		"UNIQUE constraint failed: api_keys.key_hash",
		"constraint failed: UNIQUE",
	} {
		if !IsUniqueViolation(errors.New(msg)) {
			t.Errorf("IsUniqueViolation(%q) = false, want true", msg)
		}
	}
}

// FormatTS/ParseTS round-trip the canonical millisecond UTC layout, accept
// RFC3339 on parse, and reject garbage.
func TestFormatParseTSRoundTrip(t *testing.T) {
	ts := time.Date(2026, 12, 27, 10, 0, 5, 123_000_000, time.UTC)
	got := FormatTS(ts)
	if got != "2026-12-27T10:00:05.123Z" {
		t.Fatalf("FormatTS = %q, want 2026-12-27T10:00:05.123Z", got)
	}
	parsed, err := ParseTS(got)
	if err != nil || !parsed.Equal(ts) {
		t.Fatalf("ParseTS(%q) = %v, %v; want %v", got, parsed, err, ts)
	}
	// Other zones are normalised to UTC.
	loc := time.FixedZone("WIB", 7*3600)
	parsed, err = ParseTS(ts.In(loc).Format(time.RFC3339Nano))
	if err != nil || !parsed.Equal(ts) {
		t.Fatalf("ParseTS RFC3339 = %v, %v; want %v", parsed, err, ts)
	}
	if _, err := ParseTS("not-a-timestamp"); err == nil {
		t.Fatal("ParseTS(garbage) = nil error, want error")
	}
}

// Relative paths (including ones with a space) must produce a DSN that
// modernc.org/sqlite accepts, and the pragmas must still be applied.
func TestOpenRelativePath(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("./sub", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("dir with space", 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path string
		want string
	}{
		{"goga.db", "goga.db"},
		{"./sub/x.db", filepath.Join("sub", "x.db")},
		{"dir with space/y.db", filepath.Join("dir with space", "y.db")},
	} {
		db, err := Open(Config{Path: tc.path})
		if err != nil {
			t.Fatalf("Open(%q): %v", tc.path, err)
		}
		var fk int
		if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
			db.Close()
			t.Fatalf("%s: pragma foreign_keys: %v", tc.path, err)
		}
		if fk != 1 {
			db.Close()
			t.Fatalf("%s: foreign_keys = %d, want 1", tc.path, fk)
		}
		db.Close()
		if _, err := os.Stat(tc.want); err != nil {
			t.Fatalf("%s: file not created at %s: %v", tc.path, tc.want, err)
		}
	}
}

// E11: InClause builds the placeholder list for "IN (...)" and the matching
// args; it replaces the hand-rolled placeholders/args loops duplicated across
// access and registry.
func TestInClause(t *testing.T) {
	if got, args := InClause([]int64{}); got != "" || len(args) != 0 {
		t.Fatalf("InClause(empty) = (%q, %v), want (\"\", nil)", got, args)
	}
	got, args := InClause([]int64{1, 2, 3})
	if got != "?,?,?" || len(args) != 3 || args[0] != int64(1) || args[2] != int64(3) {
		t.Fatalf("InClause([1 2 3]) = (%q, %v)", got, args)
	}
	got, args = InClause([]string{"a", "b"})
	if got != "?,?" || len(args) != 2 || args[1] != "b" {
		t.Fatalf("InClause([a b]) = (%q, %v)", got, args)
	}
}
