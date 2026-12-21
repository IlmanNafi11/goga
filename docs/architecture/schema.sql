-- Goga schema v2 — 2026-12-21 (ADR-6: admin lokal + tanpa bootstrap + users tanpa auth0_sub).
-- Sumber kebenaran bentuk: docs/architecture/data.md.
-- Owner: Access = users, api_keys, admins; Provider Registry = providers, connections;
-- Usage Log = request_log. platform membaca tabel schema_migrations; tidak ada yang lain menulisnya.
-- Semua timestamp TEXT RFC3339 UTC berakhiran 'Z' (millisecond untuk started_at).
-- platform memasang: journal_mode=WAL, busy_timeout=5000, foreign_keys=ON, synchronous=NORMAL.

CREATE TABLE IF NOT EXISTS schema_migrations (
  version    INTEGER PRIMARY KEY,
  name       TEXT    NOT NULL,
  applied_at TEXT    NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,   -- id tidak pernah dipakai ulang
  email      TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  name       TEXT,                                -- NULL: belum diisi admin
  is_active  INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)),
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
);

-- Admin = operator console (ADR-6). Row di-seed sekali saat startup dari
-- GOGA_BOOTSTRAP_ADMIN (email saja; skip bila row sudah ada). Row seed mulai
-- dengan must_change_password = 1 dan password_hash NULL; setelah auth/password
-- sukses, hash terisi (bcrypt, prefix $2) dan flag 0. auth0_sub opsional:
-- hanya terisi bila admin memakai login sekunder Auth0.
CREATE TABLE IF NOT EXISTS admins (
  id                   INTEGER PRIMARY KEY AUTOINCREMENT,
  email                TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  password_hash        TEXT,                   -- NULL: belum menyetel password (first login)
  must_change_password INTEGER NOT NULL DEFAULT 1 CHECK (must_change_password IN (0,1)),
  auth0_sub            TEXT UNIQUE,            -- NULL: login password lokal saja
  created_at           TEXT    NOT NULL,
  updated_at           TEXT    NOT NULL,
  CHECK (password_hash IS NULL OR password_hash LIKE '$2%')  -- bcrypt saja, bukan plaintext
);

CREATE TABLE IF NOT EXISTS api_keys (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  key_hash   TEXT    NOT NULL UNIQUE,             -- hex sha-256 raw key; plaintext tidak pernah disimpan
  key_prefix TEXT    NOT NULL,                    -- 12 karakter pertama, untuk tampilan console
  status     TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')),
  expires_at TEXT    NOT NULL,                    -- berlaku divalidasi saat request, bukan saat insert
  revoked_at TEXT,                                -- NULL: belum revoked
  created_at TEXT    NOT NULL,
  CHECK ((status = 'active') = (revoked_at IS NULL))  -- active <=> belum revoked (dua arah), data.md
);

CREATE TABLE IF NOT EXISTS providers (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
  base_url   TEXT    NOT NULL CHECK (base_url LIKE 'https://%' OR base_url LIKE 'http://localhost:%'),
  enabled    INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
);

CREATE TABLE IF NOT EXISTS connections (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  provider_id        INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  secret_enc         BLOB    NOT NULL,           -- AES-256-GCM; kunci dari GOGA_SECRET_KEY atau <db>.key (0600)
  secret_fingerprint TEXT    NOT NULL,           -- hex sha-256 plaintext; dedup, bukan rahasia
  api_key_prefix     TEXT    NOT NULL CHECK (length(api_key_prefix) <= 16),
  enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
  created_at         TEXT    NOT NULL,
  updated_at         TEXT    NOT NULL,
  UNIQUE (provider_id, secret_fingerprint)
);

CREATE TABLE IF NOT EXISTS request_log (
  request_id        TEXT PRIMARY KEY,           -- 'req_' + ULID; idempotensi UsageLog.Submit
  user_id           INTEGER NOT NULL REFERENCES users(id)    ON DELETE CASCADE, -- purge data pribadi
  api_key_id        INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
  provider_id       INTEGER,                    -- NULL: ditolak sebelum provider dipilih; tanpa FK (riwayat)
  connection_id     INTEGER,                    -- NULL: tanpa connection terpakai
  endpoint          TEXT    NOT NULL,
  model             TEXT    NOT NULL,
  status            INTEGER NOT NULL CHECK (status BETWEEN 200 AND 599),  -- status HTTP ke Client
  error_code        TEXT    NOT NULL DEFAULT '',-- '' = sukses; daftar kode di contracts.md
  attempts          INTEGER NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 3),
  prompt_tokens     INTEGER,                    -- NULL: provider tidak melaporkan usage
  completion_tokens INTEGER,                    -- NULL: idem
  latency_ms        INTEGER NOT NULL CHECK (latency_ms >= 0),
  user_agent        TEXT,                       -- NULL: client tidak mengirim User-Agent
  started_at        TEXT    NOT NULL,
  CHECK (status = 200 OR error_code <> ''),  -- non-200 wajib punya error_code; 200 boleh ber-error_code hanya untuk error mid-stream SSE
  CHECK (connection_id IS NULL OR provider_id IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS idx_rl_started      ON request_log (started_at);
CREATE INDEX IF NOT EXISTS idx_rl_user_started ON request_log (user_id, started_at);

-- Purge retensi 1 hari (Usage Log, tiap menit, batch):
-- DELETE FROM request_log WHERE request_id IN
--   (SELECT request_id FROM request_log WHERE started_at < :cutoff LIMIT 500);
-- Progress/verifikasi backfill apa pun: SELECT COUNT(*) FROM <t> WHERE <kolom baru> IS NULL;
