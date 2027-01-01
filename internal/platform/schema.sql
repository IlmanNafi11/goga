-- Goga schema v8 — 2026-12-29 (ADR-11: request_log + client_ip, ttft_ms; tambahan dari v6 ADR-10).
-- Sumber kebenaran bentuk: docs/architecture/data.md.
-- Owner: Access = users, api_keys, api_key_provider_models, api_key_routing_rules, admins;
-- Provider Registry = providers, connections, provider_models, routing_rules, routing_rule_hops;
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

-- Admin = operator console (ADR-7). Allowlist email di-seed sekali saat startup
-- dari GOGA_BOOTSTRAP_ADMIN (skip bila row email sudah ada). Tidak ada password
-- atau hash password. google_sub terikat saat login Google pertama sukses
-- (ID token verified); sesudahnya login hanya diterima untuk sub yang sama.
CREATE TABLE IF NOT EXISTS admins (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  email      TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  google_sub TEXT    UNIQUE,                  -- NULL: allowlisted, belum pernah login Google
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
);

-- Virtual key (ADR-10) = api_keys yang diperluas: name, expires_at nullable (NULL = Never),
-- tiga rate limit + reset period (NULL = unlimited; CHECK pasangan limit/period), dan allowed_ips_json.
-- Grants ada di api_key_provider_models / api_key_routing_rules di bawah; key tanpa grant = legacy unrestricted.
CREATE TABLE IF NOT EXISTS api_keys (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT    NOT NULL DEFAULT 'key' CHECK (length(name) BETWEEN 1 AND 64), -- nama virtual key; v6 backfill dari key_prefix
  key_hash   TEXT    NOT NULL UNIQUE,             -- hex sha-256 raw key; plaintext tidak pernah disimpan
  key_prefix TEXT    NOT NULL,                    -- 12 karakter pertama, untuk tampilan console
  status     TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')),
  expires_at TEXT,                                -- NULL = Never (ADR-10); selain itu RFC3339 UTC
  revoked_at TEXT,                                -- NULL: belum revoked
  max_tokens          INTEGER CHECK (max_tokens IS NULL OR max_tokens > 0),
  max_tokens_period   TEXT    CHECK (max_tokens_period IS NULL OR max_tokens_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')),
  max_requests        INTEGER CHECK (max_requests IS NULL OR max_requests > 0),
  max_requests_period TEXT    CHECK (max_requests_period IS NULL OR max_requests_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')),
  max_ips              INTEGER CHECK (max_ips IS NULL OR max_ips > 0),
  max_ips_period      TEXT    CHECK (max_ips_period IS NULL OR max_ips_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')),
  allowed_ips_json    TEXT,                       -- NULL = semua IP; array JSON string IP/CIDR
  created_at TEXT    NOT NULL,
  updated_at TEXT,                                  -- NULL = belum pernah diubah sejak dibuat; backfill v6 = created_at (ADR-10)
  CHECK ((status = 'active') = (revoked_at IS NULL)),  -- active <=> belum revoked (dua arah), data.md
  CHECK ((max_tokens IS NULL) = (max_tokens_period IS NULL)),    -- limit tanpa period tidak representable
  CHECK ((max_requests IS NULL) = (max_requests_period IS NULL)),
  CHECK ((max_ips IS NULL) = (max_ips_period IS NULL))
);

-- Grant scope virtual key ke provider model (ADR-10). provider_model_id tanpa FK ke
-- provider_models (milik Registry) agar hapus provider/model tidak menyentuh tabel Access;
-- grant yatim dianggap tidak ada saat resolusi. Divalidasi Console saat tulis.
CREATE TABLE IF NOT EXISTS api_key_provider_models (
  api_key_id        INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
  provider_model_id INTEGER NOT NULL,
  PRIMARY KEY (api_key_id, provider_model_id)
);

-- Grant scope virtual key ke routing rule (ADR-10). rule_id tanpa FK ke routing_rules (milik Registry).
CREATE TABLE IF NOT EXISTS api_key_routing_rules (
  api_key_id INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
  rule_id    INTEGER NOT NULL,
  PRIMARY KEY (api_key_id, rule_id)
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
  weight             INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100), -- porsi traffic antar key enabled provider yang sama (ADR-8)
  created_at         TEXT    NOT NULL,
  updated_at         TEXT    NOT NULL,
  UNIQUE (provider_id, secret_fingerprint)
);

-- Model yang dikonfigurasi manual per provider (ADR-8). Context dan biaya tidak pernah
-- di-auto-detect; NULL = '-' di UI; 0 adalah nilai nyata (gratis). Biaya = micro-USD per 1M token
-- (integer, 1 USD = 1_000_000 micro-USD) agar tidak ada float untuk uang.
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
);

-- Routing rule (ADR-9): alias client-facing `identifier` yang dipakai client di field model.
-- Target = hop position 0, fallback = hop position 1..N berurutan. Diisi manual oleh admin.
CREATE TABLE IF NOT EXISTS routing_rules (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  identifier TEXT    NOT NULL UNIQUE COLLATE NOCASE CHECK (length(identifier) BETWEEN 1 AND 48 AND identifier = lower(identifier)), -- regex [a-z0-9][a-z0-9.-]{0,47} ditegakkan di Go (ErrValidation)
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
);

-- Hop milik satu routing rule (ADR-9). provider_id sengaja TANPA FK ke providers: menghapus
-- provider tidak boleh menghapus target/fallback rule; hop dengan provider/model hilang dianggap
-- gagal saat resolusi dan proxy lanjut ke hop berikutnya. Validasi provider+model ada di Go saat tulis.
CREATE TABLE IF NOT EXISTS routing_rule_hops (
  rule_id    INTEGER NOT NULL REFERENCES routing_rules(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL CHECK (position >= 0), -- 0 = target, 1..N = fallback urut
  provider_id INTEGER NOT NULL,
  model      TEXT    NOT NULL COLLATE NOCASE CHECK (length(model) BETWEEN 1 AND 200),
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL,
  PRIMARY KEY (rule_id, position)
);

CREATE TABLE IF NOT EXISTS request_log (
  request_id        TEXT PRIMARY KEY,           -- 'req_' + ULID; idempotensi UsageLog.Submit
  user_id            INTEGER NOT NULL REFERENCES users(id)    ON DELETE CASCADE, -- purge data pribadi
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
  routing_rule_id   INTEGER,                    -- NULL: tanpa routing rule; terisi saat model cocok dengan routing_rules.identifier (ADR-9)
  resolved_model    TEXT,                       -- NULL: tidak ada hop yang menjawab; selain itu model provider konkret yang menjawab (ADR-9)
  client_ip         TEXT,                       -- NULL: IP tidak diketahui (baris lama / sebelum v7); selain itu IP peer socket (c.IP(), bukan X-Forwarded-For) (ADR-11)
  ttft_ms           INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0), -- NULL: tidak ada jawaban / sebelum first byte; selain itu ms dari awal request ke byte pertama provider (ADR-11)
  CHECK (status = 200 OR error_code <> ''),  -- non-200 wajib punya error_code; 200 boleh ber-error_code hanya untuk error mid-stream SSE
  CHECK (connection_id IS NULL OR provider_id IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS idx_rl_started      ON request_log (started_at);
CREATE INDEX IF NOT EXISTS idx_rl_user_started ON request_log (user_id, started_at);
-- p95 baca window (SummaryWindow): urutan latency_ms untuk window started_at
-- dilayani langsung oleh indeks ini, tanpa sortir+OFFSET penuh (v8).
CREATE INDEX IF NOT EXISTS idx_rl_latency_started ON request_log (latency_ms, started_at);
-- Filter status_group (O8) pada window started_at: partial index agar
-- status_group=error / success tidak memindai seluruh tabel (v9, plan v14 G7).
CREATE INDEX IF NOT EXISTS idx_rl_error   ON request_log (started_at, request_id) WHERE status <> 200 OR error_code <> '';
CREATE INDEX IF NOT EXISTS idx_rl_success ON request_log (started_at, request_id) WHERE status = 200 AND error_code = '';
-- Aggregate SummaryWindow (COUNT, SUM status, AVG latency, SUM token): semua
-- kolom yang dibaca ada di indeks ini, jadi window dihitung dari indeks tanpa
-- lookup per baris (v10, plan v15 H9).
CREATE INDEX IF NOT EXISTS idx_rl_cover ON request_log (started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens);
-- Filter model dan error_code (O8) pada window started_at: filter + urutan
-- halaman (started_at, request_id) dilayani satu indeks, tanpa sort temp
-- (v10, plan v15 H10).
CREATE INDEX IF NOT EXISTS idx_rl_model_started ON request_log (model, started_at, request_id);
CREATE INDEX IF NOT EXISTS idx_rl_error_code_started ON request_log (error_code, started_at, request_id);

-- Purge retensi 1 hari (Usage Log, tiap menit, batch):
-- DELETE FROM request_log WHERE request_id IN
--   (SELECT request_id FROM request_log WHERE started_at < :cutoff LIMIT 500);
-- Progress/verifikasi backfill apa pun: SELECT COUNT(*) FROM <t> WHERE <kolom baru> IS NULL;
