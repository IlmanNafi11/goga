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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// schemaVersion is the version recorded in schema_migrations for schemaSQL.
// Keep internal/platform/schema.sql byte-identical to docs/architecture/schema.sql
// (TestSchemaMatchesDesign); a change there bumps this constant and ships as a
// new migration step, never as an edit of an applied one.
const schemaVersion = 10

// SeedAdmin is called once after Open by the composition root: it seeds the
// admin allowlist row from GOGA_BOOTSTRAP_ADMIN (email only, google_sub NULL).
// Idempotent: an existing row is never touched. It issues nothing — no API
// key, no credential (ADR-7: admin signs in with Google only).
func (d *DB) SeedAdmin(ctx context.Context, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return errors.New("platform: seed admin email is required")
	}
	ts := FormatTS(time.Now())
	if _, err := d.ExecContext(ctx,
		`INSERT INTO admins(email, created_at, updated_at)
		 VALUES(?, ?, ?) ON CONFLICT(email) DO NOTHING`,
		email, ts, ts); err != nil {
		return fmt.Errorf("platform: seed admin: %w", err)
	}
	return nil
}

// ErrNoRows is sql.ErrNoRows, re-exported so data owners can classify a
// missing row without importing database/sql themselves (arch-check R2).
var ErrNoRows = sql.ErrNoRows

// Tx is *sql.Tx, re-exported so data owners can pass transactions to helpers
// without importing database/sql themselves (arch-check R2).
type Tx = sql.Tx

// IsUniqueViolation reports whether err is a SQLite UNIQUE constraint error.
func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}

// TSLayout is the canonical timestamp layout stored in SQLite TEXT columns:
// UTC with milliseconds and a Z suffix.
const TSLayout = "2006-01-02T15:04:05.000Z"

// FormatTS formats t in the canonical UTC storage layout.
func FormatTS(t time.Time) string { return t.UTC().Format(TSLayout) }

// ParseTS parses a stored timestamp in TSLayout, falling back to RFC3339.
func ParseTS(s string) (time.Time, error) {
	for _, layout := range []string{TSLayout, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("platform: bad timestamp %q", s)
}

// InClause builds the placeholder list and arguments for an SQL IN (...) list:
// InClause(ids) returns "?,?,?" and []any{ids...}. An empty input yields ""
// and nil; callers short-circuit before the query (E11).
func InClause[T any](vals []T) (placeholders string, args []any) {
	if len(vals) == 0 {
		return "", nil
	}
	args = make([]any, len(vals))
	var b strings.Builder
	b.Grow(2*len(vals) - 1)
	for i, v := range vals {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('?')
		args[i] = v
	}
	return b.String(), args
}

// InClauseRows builds a row-value placeholder list: n groups of arity
// placeholders, e.g. InClauseRows(2, 2) = "(?, ?),(?, ?)". Used for
// "(a, b) IN (...)" queries.
func InClauseRows(n, arity int) string {
	if n <= 0 || arity <= 0 {
		return ""
	}
	unit := "(" + strings.Repeat("?, ", arity-1) + "?)"
	return strings.Repeat(unit+",", n-1) + unit
}

// Config is what Open needs. No defaults are silent: Path is required.
type Config struct {
	Path string // database file; created if missing
	// CountQueries wraps the driver connector in a statement counter so tests
	// can assert query counts (plan v16 K3). Off in production.
	CountQueries bool
}

// DB is the opened database. Boundary packages own their tables and use
// *sql.DB directly; platform owns the connection and the migration record.
type DB struct {
	*sql.DB
	path string
	// queries counts executed statements when the DB was opened with
	// OpenCounting (the test harness for query-count assertions); nil
	// otherwise.
	queries *atomic.Int64
}

// QueryCount reports how many statements this DB executed, or 0 when it was
// not opened with OpenCounting.
func (d *DB) QueryCount() int64 {
	if d.queries == nil {
		return 0
	}
	return d.queries.Load()
}

// Close checkpoints the WAL so the main file is complete, then closes.
func (d *DB) Close() error {
	_, _ = d.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return d.DB.Close()
}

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
	var (
		sqldb   *sql.DB
		counter *atomic.Int64
	)
	if cfg.CountQueries {
		connector, n, cerr := newCountingConnector(sqliteDSN(cfg.Path))
		if cerr != nil {
			return nil, fmt.Errorf("platform: open %s: %w", cfg.Path, cerr)
		}
		sqldb = sql.OpenDB(connector)
		counter = n
	} else {
		var err error
		sqldb, err = sql.Open("sqlite", sqliteDSN(cfg.Path))
		if err != nil {
			return nil, fmt.Errorf("platform: open %s: %w", cfg.Path, err)
		}
	}
	// One writer, one file: keep a small pool so WAL checkpoints stay governed.
	sqldb.SetMaxOpenConns(4)
	sqldb.SetMaxIdleConns(4)

	db := &DB{DB: sqldb, path: cfg.Path, queries: counter}
	if err := db.migrate(); err != nil {
		sqldb.Close()
		return nil, err
	}
	return db, nil
}

// sqliteDSN builds the modernc.org/sqlite DSN so every pooled connection
// applies the pragmas on open, not just the one prepare() ran on. The path
// is encoded as a file: URI so relative and spaced paths stay intact.
func sqliteDSN(path string) string {
	u := url.URL{Scheme: "file", Path: path, OmitHost: true}
	q := url.Values{}
	for _, p := range []string{
		"busy_timeout(5000)",
		"foreign_keys(1)",
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
	} {
		q.Add("_pragma", p)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// migrationStep is one schema step; run is only called when its version is
// not yet recorded in schema_migrations.
type migrationStep struct {
	version int
	name    string
	run     func() error
}

// migrate brings the database to schemaVersion and records each version.
// A fresh file gets schemaSQL (the current shape) and every version row.
// An existing file is copied to <db>.bak-<version> first (the rollback in
// data.md), then only the pending steps run in order.
//
// The whole sequence runs on one pinned *sql.Conn (plan v16 K11): a step's
// PRAGMA foreign_keys / BEGIN / COMMIT, and the helpers that inspect and
// record versions, must never land on a different pooled connection than the
// one the previous statement used.
func (d *DB) migrate() error {
	ctx := context.Background()
	conn, err := d.DB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("platform: pin migration connection: %w", err)
	}
	defer conn.Close()
	m := &migrator{ctx: ctx, conn: conn}
	if applied, err := m.versionApplied(schemaVersion); err != nil {
		return err
	} else if applied {
		return nil
	}
	hasData, err := m.hasTables()
	if err != nil {
		return err
	}
	steps := []migrationStep{
		{1, "v1-initial", func() error {
			return m.exec(schemaSQL)
		}},
		{2, "v2-admin-local-auth", m.migrateV1toV2},
		{3, "v3-google-signin", m.migrateV2toV3},
		{4, "v4-provider-models-weight", m.migrateV3toV4},
		{5, "v5-routing-rules", m.migrateV4toV5},
		{6, "v6-virtual-keys", m.migrateV5toV6},
		{7, "v7-log-enrichment", m.migrateV6toV7},
		{8, "v8-log-p95-index", m.migrateV7toV8},
		{9, "v9-log-status-partial-index", m.migrateV8toV9},
		{10, "v10-log-aggregate-filter-indexes", m.migrateV9toV10},
	}
	if !hasData {
		// Empty file: schema.sql already is the current shape; record every
		// version so later opens skip the historical steps.
		if err := m.exec(schemaSQL); err != nil {
			return fmt.Errorf("platform: apply schema: %w", err)
		}
		for _, step := range steps {
			if err := m.recordVersion(step.version, step.name); err != nil {
				return err
			}
		}
		return nil
	}
	// Checkpoint on the pinned connection so the backup reads a complete file.
	if err := m.exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("platform: checkpoint before backup: %w", err)
	}
	if err := d.backup(schemaVersion); err != nil {
		return err
	}
	for _, step := range steps {
		applied, err := m.versionApplied(step.version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := step.run(); err != nil {
			return fmt.Errorf("platform: apply schema v%d: %w", step.version, err)
		}
		if err := m.recordVersion(step.version, step.name); err != nil {
			return err
		}
	}
	return nil
}

// migrator runs every migration statement on one pinned connection (plan v16
// K11): a step's PRAGMA foreign_keys / BEGIN / COMMIT and the helpers that
// inspect and record versions must never land on a different pooled
// connection than the previous statement.
type migrator struct {
	ctx  context.Context
	conn *sql.Conn
}

func (m *migrator) exec(query string, args ...any) error {
	_, err := m.conn.ExecContext(m.ctx, query, args...)
	return err
}

func (m *migrator) queryRow(query string, args ...any) *sql.Row {
	return m.conn.QueryRowContext(m.ctx, query, args...)
}

func (m *migrator) recordVersion(version int, name string) error {
	if err := m.exec(
		`INSERT INTO schema_migrations(version, name, applied_at) SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version = ?)`,
		version, name, FormatTS(time.Now()), version,
	); err != nil {
		return fmt.Errorf("platform: record schema v%d: %w", version, err)
	}
	return nil
}

// migrateV1toV2 rebuilds `users` without auth0_sub and reshapes `admins`
// (data.md migration v1→v2). FKs are dropped for the swap and re-armed after,
// so the old rows keep pointing at the new tables.
// hasColumn reports whether table has a column named name.
func (m *migrator) hasColumn(table, name string) (bool, error) {
	var n int
	if err := m.queryRow(
		`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, name,
	).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// addColumnsIfMissing adds each (name, sql) pair to table when the column
// is absent; a no-op for columns that already exist (idempotent migrations).
func (m *migrator) addColumnsIfMissing(table string, cols []struct {
	name string
	sql  string
}) error {
	for _, col := range cols {
		has, err := m.hasColumn(table, col.name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if err := m.exec(col.sql); err != nil {
			return err
		}
	}
	return nil
}

func (m *migrator) migrateV1toV2() error {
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
		if err := m.exec(s); err != nil {
			_ = m.exec(`ROLLBACK`)
			_ = m.exec(`PRAGMA foreign_keys=ON`)
			return err
		}
	}
	return nil
}

// migrateV2toV3 reshapes `admins` for ADR-7: drops password_hash and
// must_change_password, renames auth0_sub to google_sub (data.md migration
// v2→v3). Ids and emails are preserved; FK-free table, so a plain rebuild.
func (m *migrator) migrateV2toV3() error {
	// A crash between the table swap and the schema_migrations insert leaves
	// a v3-shaped admins table with version 3 unrecorded; re-running is a
	// no-op once google_sub exists.
	if has, err := m.hasColumn("admins", "google_sub"); err != nil {
		return err
	} else if has {
		return nil
	}
	steps := []string{
		`PRAGMA foreign_keys=OFF`,
		`BEGIN IMMEDIATE`,
		`CREATE TABLE admins_v3 (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  email      TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  google_sub TEXT    UNIQUE,
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
)`,
		`INSERT INTO admins_v3(id, email, google_sub, created_at, updated_at)
		 SELECT id, lower(email), auth0_sub, created_at, updated_at FROM admins`,
		`DROP TABLE admins`,
		`ALTER TABLE admins_v3 RENAME TO admins`,
		`COMMIT`,
		`PRAGMA foreign_keys=ON`,
	}
	for _, s := range steps {
		if err := m.exec(s); err != nil {
			_ = m.exec(`ROLLBACK`)
			_ = m.exec(`PRAGMA foreign_keys=ON`)
			return err
		}
	}
	return nil
}

// migrateV3toV4 is additive (ADR-8): connections gains weight (default 10,
// 1..100) and provider_models is created. Idempotent: both steps are
// no-ops when the column/table already exist.
func (m *migrator) migrateV3toV4() error {
	if err := m.addColumnsIfMissing("connections", []struct {
		name string
		sql  string
	}{{"weight", `ALTER TABLE connections ADD COLUMN weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100)`}}); err != nil {
		return err
	}
	if err := m.exec(`
CREATE TABLE IF NOT EXISTS provider_models (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  provider_id      INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  model            TEXT    NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200),
  context_tokens   INTEGER CHECK (context_tokens IS NULL OR context_tokens > 0),
  input_cost_usd  INTEGER CHECK (input_cost_usd IS NULL OR input_cost_usd >= 0),
  output_cost_usd INTEGER CHECK (output_cost_usd IS NULL OR output_cost_usd >= 0),
  cache_read_usd  INTEGER CHECK (cache_read_usd IS NULL OR cache_read_usd >= 0),
  cache_write_usd INTEGER CHECK (cache_write_usd IS NULL OR cache_write_usd >= 0),
  created_at       TEXT    NOT NULL,
  updated_at       TEXT    NOT NULL,
  UNIQUE (provider_id, model)
)`); err != nil {
		return err
	}
	return nil
}

// migrateV4toV5 is additive (ADR-9): routing_rules + routing_rule_hops tables
// are created and request_log gains routing_rule_id + resolved_model. Idempotent:
// every step is a no-op when the table/column already exists.
func (m *migrator) migrateV4toV5() error {
	if err := m.exec(`
CREATE TABLE IF NOT EXISTS routing_rules (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  identifier TEXT    NOT NULL UNIQUE COLLATE NOCASE CHECK (length(identifier) BETWEEN 1 AND 48 AND identifier = lower(identifier)),
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
)`); err != nil {
		return err
	}
	if err := m.exec(`
CREATE TABLE IF NOT EXISTS routing_rule_hops (
  rule_id    INTEGER NOT NULL REFERENCES routing_rules(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL CHECK (position >= 0),
  provider_id INTEGER NOT NULL,
  model      TEXT    NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200),
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL,
  PRIMARY KEY (rule_id, position)
)`); err != nil {
		return err
	}
	if err := m.addColumnsIfMissing("request_log", []struct {
		name string
		sql  string
	}{
		{"routing_rule_id", `ALTER TABLE request_log ADD COLUMN routing_rule_id INTEGER`},
		{"resolved_model", `ALTER TABLE request_log ADD COLUMN resolved_model TEXT`},
	}); err != nil {
		return err
	}
	return nil
}

// migrateV5toV6 is ADR-10: api_keys gains name, nullable expires_at, three
// rate-limit pairs and allowed_ips_json; two grant tables are created. SQLite
// cannot relax NOT NULL on an existing column, so api_keys is rebuilt
// (expand/backfill/contract) with foreign_keys off during the swap. Idempotent:
// a table already shaped v6 is left untouched.
func (m *migrator) migrateV5toV6() error {
	if err := m.exec(`
CREATE TABLE IF NOT EXISTS api_key_provider_models (
  api_key_id        INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
  provider_model_id INTEGER NOT NULL,
  PRIMARY KEY (api_key_id, provider_model_id)
)`); err != nil {
		return err
	}
	if err := m.exec(`
CREATE TABLE IF NOT EXISTS api_key_routing_rules (
  api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
  rule_id    INTEGER NOT NULL,
  PRIMARY KEY (api_key_id, rule_id)
)`); err != nil {
		return err
	}
	if has, err := m.hasColumn("api_keys", "allowed_ips_json"); err != nil {
		return err
	} else if has {
		return nil
	}
	steps := []string{
		`PRAGMA foreign_keys=OFF`,
		`BEGIN IMMEDIATE`,
		`CREATE TABLE api_keys_v6 (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT    NOT NULL DEFAULT 'key' CHECK (length(name) BETWEEN 1 AND 64),
  key_hash   TEXT    NOT NULL UNIQUE,
  key_prefix TEXT    NOT NULL,
  status     TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')),
  expires_at TEXT,
  revoked_at TEXT,
  max_tokens          INTEGER CHECK (max_tokens IS NULL OR max_tokens > 0),
  max_tokens_period   TEXT    CHECK (max_tokens_period IS NULL OR max_tokens_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')),
  max_requests        INTEGER CHECK (max_requests IS NULL OR max_requests > 0),
  max_requests_period TEXT    CHECK (max_requests_period IS NULL OR max_requests_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')),
  max_ips              INTEGER CHECK (max_ips IS NULL OR max_ips > 0),
  max_ips_period      TEXT    CHECK (max_ips_period IS NULL OR max_ips_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')),
  allowed_ips_json    TEXT,
  created_at TEXT    NOT NULL,
  updated_at TEXT,
  CHECK ((status = 'active') = (revoked_at IS NULL)),
  CHECK ((max_tokens IS NULL) = (max_tokens_period IS NULL)),
  CHECK ((max_requests IS NULL) = (max_requests_period IS NULL)),
  CHECK ((max_ips IS NULL) = (max_ips_period IS NULL))
)`,
		`INSERT INTO api_keys_v6(id, user_id, name, key_hash, key_prefix, status, expires_at, revoked_at, created_at, updated_at)
		 SELECT id, user_id, substr(key_prefix, 1, 64), key_hash, key_prefix, status, expires_at, revoked_at, created_at, created_at FROM api_keys`,
		`DROP TABLE api_keys`,
		`ALTER TABLE api_keys_v6 RENAME TO api_keys`,
		`COMMIT`,
		`PRAGMA foreign_keys=ON`,
	}
	for _, s := range steps {
		if err := m.exec(s); err != nil {
			_ = m.exec(`ROLLBACK`)
			_ = m.exec(`PRAGMA foreign_keys=ON`)
			return err
		}
	}
	return nil
}

// migrateV6toV7 is ADR-11: request_log gains two nullable columns filled by
// the proxy — client_ip (peer socket IP, never X-Forwarded-For) and ttft_ms
// (ms from request start to the provider's first byte; NULL when no upstream
// answered). Additive expand only; old rows read NULL. Idempotent: a table
// already shaped v7 is left untouched.
// migrateV7toV8 adds the index behind SummaryWindow's p95 read. Ordering by
// latency_ms over a started_at window used to sort the whole window and OFFSET
// past it (#21: ~1 s at 1M rows); an index on (latency_ms, started_at) serves
// the same query in index order. Idempotent: CREATE INDEX IF NOT EXISTS.
func (m *migrator) migrateV7toV8() error {
	err := m.exec(`CREATE INDEX IF NOT EXISTS idx_rl_latency_started ON request_log (latency_ms, started_at)`)
	return err
}

// migrateV9toV10 adds the covering index behind SummaryWindow's aggregate and
// the composite indexes behind the model and error_code filters (plan v15
// H9, H10). Index-only, additive: CREATE INDEX IF NOT EXISTS.
func (m *migrator) migrateV9toV10() error {
	steps := []string{
		`CREATE INDEX IF NOT EXISTS idx_rl_cover ON request_log (started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens)`,
		`CREATE INDEX IF NOT EXISTS idx_rl_model_started ON request_log (model, started_at, request_id)`,
		`CREATE INDEX IF NOT EXISTS idx_rl_error_code_started ON request_log (error_code, started_at, request_id)`,
	}
	for _, s := range steps {
		if err := m.exec(s); err != nil {
			return err
		}
	}
	return nil
}

// migrateV8toV9 adds the two partial indexes behind O8's status_group filter.
// Filtering errors or successes over a started_at window used to scan the
// whole index and build a temp b-tree (#plan v14 G7: 17-25 ms at 100k rows);
// each partial index serves only its own predicate. Idempotent: CREATE INDEX
// IF NOT EXISTS.
func (m *migrator) migrateV8toV9() error {
	steps := []string{
		`CREATE INDEX IF NOT EXISTS idx_rl_error ON request_log (started_at, request_id) WHERE status <> 200 OR error_code <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_rl_success ON request_log (started_at, request_id) WHERE status = 200 AND error_code = ''`,
	}
	for _, s := range steps {
		if err := m.exec(s); err != nil {
			return err
		}
	}
	return nil
}

func (m *migrator) migrateV6toV7() error {
	return m.addColumnsIfMissing("request_log", []struct {
		name string
		sql  string
	}{
		{"client_ip", `ALTER TABLE request_log ADD COLUMN client_ip TEXT`},
		{"ttft_ms", `ALTER TABLE request_log ADD COLUMN ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0)`},
	})
}

func (m *migrator) versionApplied(v int) (bool, error) {
	var n int
	err := m.queryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`,
	).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("platform: inspect schema_migrations: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	err = m.queryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, v).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("platform: read schema version: %w", err)
	}
	return n > 0, nil
}

func (m *migrator) hasTables() (bool, error) {
	var n int
	err := m.queryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&n)
	return n > 0, err
}

// backup copies the database file to <db>.bak-<version>. The caller
// checkpoints the WAL on the pinned migration connection first, so the main
// file is complete when it is read here.
func (d *DB) backup(version int) error {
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
