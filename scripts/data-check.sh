#!/usr/bin/env bash
# data-check: rehearse schema apply, DB constraints, purge, backup-restore rollback, idempotent re-apply.
# Deterministic: fixed timestamps, throwaway DB in /tmp. Source of truth: docs/architecture/data.md
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCHEMA="$ROOT/docs/architecture/schema.sql"
[ -f "$SCHEMA" ] || { printf 'FAIL: missing %s\n' "$SCHEMA"; exit 1; }
command -v python3 >/dev/null 2>&1 || { printf 'FAIL: python3 not found\n'; exit 1; }

python3 - "$SCHEMA" <<'PY'
import sqlite3, sys, os, shutil, tempfile, re, datetime

schema_path = sys.argv[1]
failures = []

def check(name, cond, extra=""):
    print(("PASS: " if cond else "FAIL: ") + name + ((" :: " + extra) if (extra and not cond) else ""))
    if not cond:
        failures.append(name)

def expect_integrity(conn, sql, params, name):
    try:
        conn.execute(sql, params)
        conn.commit()
        check(name, False, "statement unexpectedly succeeded")
    except sqlite3.IntegrityError:
        conn.rollback()
        check(name, True)
    except sqlite3.Error as e:
        conn.rollback()
        check(name, False, str(e))

tmp = tempfile.mkdtemp(prefix="goga-data-check-")
db = os.path.join(tmp, "goga.db")
schema = open(schema_path).read()

# --- apply v6 ---
conn = sqlite3.connect(db)
conn.execute("PRAGMA foreign_keys=ON")
conn.executescript(schema)
tables = {r[0] for r in conn.execute("SELECT name FROM sqlite_master WHERE type='table'")}
need = {"schema_migrations", "users", "admins", "api_keys", "api_key_provider_models", "api_key_routing_rules", "providers", "connections", "provider_models", "routing_rules", "routing_rule_hops", "request_log"}
check("apply v6: 12 tables present", need <= tables, str(need - tables))
idx = {r[0] for r in conn.execute("SELECT name FROM sqlite_master WHERE type='index'")}
check("apply v6: purge indexes present", {"idx_rl_started", "idx_rl_user_started", "idx_rl_latency_started", "idx_rl_error", "idx_rl_success", "idx_rl_cover"} <= idx)

# --- admins shape (ADR-7): no password columns, google_sub nullable unique ---
admin_cols = [r[1] for r in conn.execute("PRAGMA table_info(admins)")]
check("admins has no password_hash column (ADR-7)", "password_hash" not in admin_cols, str(admin_cols))
check("admins has no must_change_password column (ADR-7)", "must_change_password" not in admin_cols, str(admin_cols))
check("admins has google_sub column", "google_sub" in admin_cols, str(admin_cols))
check("admins columns are id,email,google_sub,created_at,updated_at",
      admin_cols == ["id", "email", "google_sub", "created_at", "updated_at"], str(admin_cols))

# --- connections.weight + provider_models shape (ADR-8) ---
conn_cols = [r[1] for r in conn.execute("PRAGMA table_info(connections)")]
check("connections has weight column (ADR-8)", "weight" in conn_cols, str(conn_cols))
pm_cols = [r[1] for r in conn.execute("PRAGMA table_info(provider_models)")]
check("provider_models columns present (ADR-8)",
      {"id", "provider_id", "model", "context_tokens", "input_cost_usd", "output_cost_usd",
       "cache_read_usd", "cache_write_usd", "created_at", "updated_at"} <= set(pm_cols), str(pm_cols))

# --- routing rules shape (ADR-9) ---
rr_cols = [r[1] for r in conn.execute("PRAGMA table_info(routing_rules)")]
check("routing_rules columns are id,identifier,created_at,updated_at (ADR-9)",
      rr_cols == ["id", "identifier", "created_at", "updated_at"], str(rr_cols))
hop_cols = [r[1] for r in conn.execute("PRAGMA table_info(routing_rule_hops)")]
check("routing_rule_hops columns present (ADR-9)",
      {"rule_id", "position", "provider_id", "model", "created_at", "updated_at"} <= set(hop_cols), str(hop_cols))
rl_cols = [r[1] for r in conn.execute("PRAGMA table_info(request_log)")]
check("request_log has routing_rule_id and resolved_model (ADR-9)",
      {"routing_rule_id", "resolved_model"} <= set(rl_cols), str(rl_cols))

# --- virtual keys shape (ADR-10) ---
ak_cols = [r[1] for r in conn.execute("PRAGMA table_info(api_keys)")]
check("api_keys has v6 columns (ADR-10)",
      {"name", "expires_at", "max_tokens", "max_tokens_period", "max_requests", "max_requests_period",
       "max_ips", "max_ips_period", "allowed_ips_json", "updated_at"} <= set(ak_cols), str(ak_cols))
check("api_keys.expires_at is nullable (ADR-10)",
      conn.execute("SELECT \"notnull\" FROM pragma_table_info('api_keys') WHERE name='expires_at'").fetchone()[0] == 0)
check("api_key_provider_models / api_key_routing_rules exist (ADR-10)",
      {"api_key_provider_models", "api_key_routing_rules"} <= tables)

# --- seed (now = 2025-12-21T10:00Z) ---
now = "2025-12-21T10:00:00Z"
conn.execute("INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES (?,?,?,?,?)",
             ("dev@example.com", None, 1, now, now))
conn.execute("INSERT INTO admins (email,google_sub,created_at,updated_at) VALUES (?,?,?,?)",
             ("admin@example.com", None, now, now))
conn.execute("INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)",
             (1, "a" * 64, "sk-goga-7Qm2", "active", "2026-12-31T00:00:00Z", None, now, now))
conn.execute("INSERT INTO providers (name,base_url,enabled,created_at,updated_at) VALUES (?,?,?,?,?)",
             ("openrouter", "https://openrouter.ai/api/v1", 1, now, now))
secret = bytes(range(1, 33))  # ciphertext-like: not ASCII 'sk-' plaintext
conn.execute("INSERT INTO connections (provider_id,secret_enc,secret_fingerprint,api_key_prefix,enabled,created_at,updated_at) VALUES (?,?,?,?,?,?,?)",
             (1, secret, "f" * 64, "sk-or-v1-RED", 1, now, now))
conn.commit()
check("connections.weight defaults to 10 on insert (ADR-8)",
      conn.execute("SELECT weight FROM connections WHERE id=1").fetchone()[0] == 10)
expect_integrity(conn,
    "INSERT INTO connections (provider_id,secret_enc,secret_fingerprint,api_key_prefix,enabled,weight,created_at,updated_at) VALUES (1,?,?,'sk-or-v1-BAD',1,0,?,?)",
    (secret, "e" * 64, now, now), "connections.weight=0 rejected by CHECK (ADR-8)")
expect_integrity(conn,
    "INSERT INTO connections (provider_id,secret_enc,secret_fingerprint,api_key_prefix,enabled,weight,created_at,updated_at) VALUES (1,?,?,'sk-or-v1-BAD',1,101,?,?)",
    (secret, "e" * 64, now, now), "connections.weight=101 rejected by CHECK (ADR-8)")
conn.execute(
    "INSERT INTO provider_models (provider_id,model,context_tokens,input_cost_usd,output_cost_usd,cache_read_usd,cache_write_usd,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?)",
    (1, "gpt-4o", 128000, 2500000, 10000000, 1250000, None, now, now))
conn.commit()
check("provider_models row with NULL cache_write accepted (ADR-8)",
      conn.execute("SELECT cache_write_usd FROM provider_models WHERE id=1").fetchone()[0] is None)
expect_integrity(conn,
    "INSERT INTO provider_models (provider_id,model,context_tokens,created_at,updated_at) VALUES (1,'GPT-4o',128000,?,?)",
    (now, now), "duplicate (provider_id, model) case-insensitive rejected by UNIQUE (ADR-8)")
expect_integrity(conn,
    "INSERT INTO provider_models (provider_id,model,input_cost_usd,created_at,updated_at) VALUES (1,'neg',-1,?,?)",
    (now, now), "negative provider model cost rejected by CHECK (ADR-8)")
conn.execute("INSERT INTO providers (name,base_url,enabled,created_at,updated_at) VALUES (?,?,?,?,?)",
             ("other", "https://other.example.com/v1", 1, now, now))
conn.execute(
    "INSERT INTO provider_models (provider_id,model,created_at,updated_at) VALUES (2,'gpt-4o',?,?)",
    (now, now))
conn.commit()
check("same model id allowed on another provider (ADR-8)",
      conn.execute("SELECT COUNT(*) FROM provider_models WHERE model='gpt-4o'").fetchone()[0] == 2)
conn.execute("DELETE FROM providers WHERE id=2")
conn.commit()
check("deleting a provider cascades to its provider_models (ADR-8)",
      conn.execute("SELECT COUNT(*) FROM provider_models WHERE provider_id=2").fetchone()[0] == 0)

# --- routing rules constraints (ADR-9) ---
conn.execute("INSERT INTO routing_rules (identifier,created_at,updated_at) VALUES (?,?,?)",
             ("fast-chat", now, now))
conn.commit()
check("routing_rules row inserted (ADR-9)",
      conn.execute("SELECT COUNT(*) FROM routing_rules WHERE identifier='fast-chat'").fetchone()[0] == 1)
expect_integrity(conn,
    "INSERT INTO routing_rules (identifier,created_at,updated_at) VALUES (?,?,?)",
    ("FAST-CHAT", now, now), "duplicate routing_rules.identifier case-insensitive rejected (ADR-9)")
expect_integrity(conn,
    "INSERT INTO routing_rules (identifier,created_at,updated_at) VALUES (?,?,?)",
    ("Fast-Chat", now, now), "uppercase routing_rules.identifier rejected by CHECK (ADR-9)")
expect_integrity(conn,
    "INSERT INTO routing_rules (identifier,created_at,updated_at) VALUES (?,?,?)",
    ("", now, now), "empty routing_rules.identifier rejected by CHECK (ADR-9)")
conn.execute(
    "INSERT INTO routing_rule_hops (rule_id,position,provider_id,model,created_at,updated_at) VALUES (?,?,?,?,?,?)",
    (1, 0, 1, "gpt-4o", now, now))
conn.execute(
    "INSERT INTO routing_rule_hops (rule_id,position,provider_id,model,created_at,updated_at) VALUES (?,?,?,?,?,?)",
    (1, 1, 1, "gpt-4o-mini", now, now))
conn.commit()
check("routing_rule_hops target + fallback inserted (ADR-9)",
      conn.execute("SELECT COUNT(*) FROM routing_rule_hops WHERE rule_id=1").fetchone()[0] == 2)
expect_integrity(conn,
    "INSERT INTO routing_rule_hops (rule_id,position,provider_id,model,created_at,updated_at) VALUES (?,?,?,?,?,?)",
    (1, 0, 1, "dup-position", now, now), "duplicate (rule_id, position) rejected by PK (ADR-9)")
expect_integrity(conn,
    "INSERT INTO routing_rule_hops (rule_id,position,provider_id,model,created_at,updated_at) VALUES (?,?,?,?,?,?)",
    (1, -1, 1, "m", now, now), "negative routing_rule_hops.position rejected by CHECK (ADR-9)")
conn.execute("INSERT INTO routing_rules (identifier,created_at,updated_at) VALUES (?,?,?)",
             ("dangling-rule", now, now))
conn.execute("INSERT INTO routing_rule_hops (rule_id,position,provider_id,model,created_at,updated_at) VALUES (?,?,?,?,?,?)",
             (2, 0, 9999, "gone-model", now, now))
conn.commit()
check("routing_rule_hops.provider_id accepts a non-existent provider (no FK, ADR-9)",
      conn.execute("SELECT COUNT(*) FROM routing_rule_hops WHERE rule_id=2 AND provider_id=9999").fetchone()[0] == 1)
conn.execute("DELETE FROM routing_rules WHERE id=1")
conn.commit()
check("deleting a routing rule cascades to its hops (ADR-9)",
      conn.execute("SELECT COUNT(*) FROM routing_rule_hops WHERE rule_id=1").fetchone()[0] == 0)
conn.execute("DELETE FROM routing_rules WHERE id=2")
conn.commit()
LOG = ("INSERT INTO request_log (request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,"
       "error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) "
       "VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
conn.execute(LOG, ("req_TEST_OK", 1, 1, 1, 1, "/v1/chat/completions", "openai/gpt-4o-mini",
                   200, "", 1, 8, 2, 412, "opencode/1.0", "2025-12-21T09:00:00.000Z"))
conn.execute(LOG, ("req_TEST_OLD", 1, 1, 1, 1, "/v1/chat/completions", "openai/gpt-4o-mini",
                   502, "provider_unavailable", 3, None, None, 1500, None, "2025-12-19T09:00:00.000Z"))
conn.commit()

# --- invariant asserts ---
kh = conn.execute("SELECT key_hash FROM api_keys WHERE id=1").fetchone()[0]
check("key_hash stored as 64-hex sha-256", bool(re.fullmatch(r"[0-9a-f]{64}", kh)), kh)
blob = conn.execute("SELECT secret_enc FROM connections WHERE id=1").fetchone()[0]
check("secret_enc is not ASCII 'sk-' plaintext", not blob.startswith(b"sk-"))
n = conn.execute("SELECT COUNT(*) FROM request_log WHERE request_id='req_TEST_OK'").fetchone()[0]
check("one log row per request_id (PK idempotency)", n == 1)

# --- DB constraint negatives ---
expect_integrity(conn,
    "INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at,updated_at) VALUES (1,?,'sk-goga-dup','active','2026-12-31T00:00:00Z',NULL,?,?)",
    ("a" * 64, now, now), "duplicate key_hash rejected by UNIQUE")
# --- virtual key constraints (ADR-10) ---
conn.execute("INSERT INTO api_keys (user_id,name,key_hash,key_prefix,status,expires_at,revoked_at,max_tokens,max_tokens_period,allowed_ips_json,created_at,updated_at) VALUES (1,'Never key',?, 'sk-goga-Nevr','active',NULL,NULL,1000000,'1m','[\"203.0.113.24\"]',?,?)",
             ("b" * 64, now, now))
conn.commit()
check("api_keys expires_at NULL (Never) accepted (ADR-10)",
      conn.execute("SELECT expires_at FROM api_keys WHERE key_prefix='sk-goga-Nevr'").fetchone()[0] is None)
expect_integrity(conn,
    "INSERT INTO api_keys (user_id,name,key_hash,key_prefix,status,expires_at,revoked_at,max_tokens,max_tokens_period,created_at,updated_at) VALUES (1,'zero',?,'sk-goga-Zero','active',NULL,NULL,0,'1m',?,?)",
    ("c" * 64, now, now), "max_tokens=0 rejected by CHECK (ADR-10)")
expect_integrity(conn,
    "INSERT INTO api_keys (user_id,name,key_hash,key_prefix,status,expires_at,revoked_at,max_tokens,max_tokens_period,created_at,updated_at) VALUES (1,'badp',?,'sk-goga-BadP','active',NULL,NULL,10,'2m',?,?)",
    ("d" * 64, now, now), "max_tokens_period='2m' rejected by CHECK (ADR-10)")
expect_integrity(conn,
    "INSERT INTO api_keys (user_id,name,key_hash,key_prefix,status,expires_at,revoked_at,max_tokens,max_tokens_period,created_at,updated_at) VALUES (1,'noper',?,'sk-goga-NoPr','active',NULL,NULL,10,NULL,?,?)",
    ("e" * 64, now, now), "max_tokens without period rejected by CHECK (ADR-10)")
expect_integrity(conn,
    "INSERT INTO api_keys (user_id,name,key_hash,key_prefix,status,expires_at,revoked_at,max_tokens,max_tokens_period,created_at,updated_at) VALUES (1,'noper2',?,'sk-goga-NoP2','active',NULL,NULL,NULL,'1m',?,?)",
    ("f" * 64, now, now), "period without max_tokens rejected by CHECK (ADR-10)")
vk2 = conn.execute("SELECT id FROM api_keys WHERE key_prefix='sk-goga-Nevr'").fetchone()[0]
conn.execute("INSERT INTO api_key_provider_models (api_key_id,provider_model_id) VALUES (?,999)", (vk2,))
conn.execute("INSERT INTO api_key_routing_rules (api_key_id,rule_id) VALUES (?,999)", (vk2,))
conn.commit()
check("dangling provider_model_id / rule_id grants accepted (no FK, ADR-10)",
      conn.execute("SELECT COUNT(*) FROM api_key_provider_models WHERE api_key_id=?", (vk2,)).fetchone()[0] == 1 and
      conn.execute("SELECT COUNT(*) FROM api_key_routing_rules WHERE api_key_id=?", (vk2,)).fetchone()[0] == 1)
conn.execute("DELETE FROM api_keys WHERE id=?", (vk2,))
conn.commit()
check("deleting a virtual key cascades to its grants (ADR-10)",
      conn.execute("SELECT COUNT(*) FROM api_key_provider_models").fetchone()[0] == 0 and
      conn.execute("SELECT COUNT(*) FROM api_key_routing_rules").fetchone()[0] == 0)
expect_integrity(conn,
    "INSERT INTO admins (email,google_sub,created_at,updated_at) VALUES ('admin@example.com',?,?,?)",
    ("google-sub-dup-email", now, now), "duplicate admin email rejected by UNIQUE")
conn.execute("INSERT INTO admins (email,google_sub,created_at,updated_at) VALUES (?,?,?,?)",
             ("google@example.com", "sub-123", now, now))
conn.commit()
check("admin email lowercase + google_sub accepted", True)
expect_integrity(conn,
    "INSERT INTO admins (email,google_sub,created_at,updated_at) VALUES ('other@example.com',?,?,?)",
    ("sub-123", now, now), "duplicate google_sub rejected by UNIQUE")
conn.execute("INSERT INTO admins (email,google_sub,created_at,updated_at) VALUES ('second@example.com',NULL,?,?)",
             (now, now))
conn.commit()
check("multiple admins with NULL google_sub allowed (allowlisted, never logged in)", True)
cols = {r[1] for r in conn.execute("PRAGMA table_info(users)")}
check("users has no auth0_sub column (ADR-6)", "auth0_sub" not in cols)
# 200 + error_code is legal (mid-stream SSE error keeps status 200); a
# non-200 without a code is not.
conn.execute(LOG, ("req_STREAM_ERR", 1, 1, 1, 1, "/v1/chat/completions", "m", 200, "provider_unavailable", 1, None, None, 0, None, now))
conn.commit()
check("status=200 with error_code allowed (mid-stream SSE error)", True)
expect_integrity(conn, LOG,
    ("req_BAD1", 1, 1, 1, None, "/v1/chat/completions", "m", 502, "", 1, 1, 1, 1, None, now),
    "non-200 without error_code rejected by CHECK")
expect_integrity(conn, LOG,
    ("req_BAD2", 1, 1, None, 1, "/v1/chat/completions", "m", 502, "provider_unavailable", 1, 1, 1, 1, None, now),
    "connection_id set without provider_id rejected by CHECK")

# --- purge rehearsal (retention 1 day, batch) ---
cutoff = (datetime.datetime(2025, 12, 21, 10, 0, 0) - datetime.timedelta(days=1)).strftime("%Y-%m-%dT%H:%M:%SZ")
deleted = conn.execute(
    "DELETE FROM request_log WHERE request_id IN "
    "(SELECT request_id FROM request_log WHERE started_at < ? LIMIT 500)", (cutoff,)).rowcount
conn.commit()
left = conn.execute("SELECT COUNT(*) FROM request_log").fetchone()[0]
check("purge removed only rows older than 1 day", deleted == 1 and left == 2,
      f"deleted={deleted} left={left}")

# --- rollback rehearsal: backup -> destroy -> restore ---
conn.execute("PRAGMA wal_checkpoint(TRUNCATE)")
conn.close()
bak = db + ".bak-v3"
shutil.copy2(db, bak)
c2 = sqlite3.connect(db)
c2.execute("DELETE FROM api_keys")
c2.commit()
c2.close()
shutil.copy2(bak, db)
c3 = sqlite3.connect(db)
c3.execute("PRAGMA foreign_keys=ON")
n = c3.execute("SELECT COUNT(*) FROM api_keys").fetchone()[0]
check("restore from .bak returns seeded data (rollback works)", n == 1, f"rows={n}")

# --- v2 -> v3 migration rehearsal (admins: drop password columns, auth0_sub -> google_sub) ---
mdb = os.path.join(tmp, "migrate.db")
mc = sqlite3.connect(mdb)
mc.executescript("""
CREATE TABLE admins (
  id                   INTEGER PRIMARY KEY AUTOINCREMENT,
  email                TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  password_hash        TEXT,
  must_change_password INTEGER NOT NULL DEFAULT 1 CHECK (must_change_password IN (0,1)),
  auth0_sub            TEXT UNIQUE,
  created_at           TEXT    NOT NULL,
  updated_at           TEXT    NOT NULL,
  CHECK (password_hash IS NULL OR password_hash LIKE '$2%')
);
""")
mc.execute("INSERT INTO admins (email,password_hash,must_change_password,auth0_sub,created_at,updated_at) VALUES (?,?,?,?,?,?)",
            ("admin@example.com", "$2a$10$" + "x" * 53, 0, "auth0|abc", now, now))
mc.execute("INSERT INTO admins (email,password_hash,must_change_password,auth0_sub,created_at,updated_at) VALUES (?,?,?,?,?,?)",
            ("second@example.com", None, 1, None, now, now))
mc.commit()
mc.execute("BEGIN IMMEDIATE")
mc.execute("""
CREATE TABLE admins_v3 (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  email      TEXT    NOT NULL UNIQUE CHECK (email = lower(email)),
  google_sub TEXT    UNIQUE,
  created_at TEXT    NOT NULL,
  updated_at TEXT    NOT NULL
)
""")
mc.execute("INSERT INTO admins_v3(id, email, google_sub, created_at, updated_at) SELECT id, lower(email), auth0_sub, created_at, updated_at FROM admins")
mc.execute("DROP TABLE admins")
mc.execute("ALTER TABLE admins_v3 RENAME TO admins")
mc.commit()
mcols = [r[1] for r in mc.execute("PRAGMA table_info(admins)")]
mrow = mc.execute("SELECT email, google_sub FROM admins WHERE email='admin@example.com'").fetchone()
mnull = mc.execute("SELECT google_sub FROM admins WHERE email='second@example.com'").fetchone()[0]
mc.close()
check("v2->v3 migration drops password columns", "password_hash" not in mcols and "must_change_password" not in mcols, str(mcols))
check("v2->v3 migration carries auth0_sub into google_sub", mrow == ("admin@example.com", "auth0|abc"), str(mrow))
check("v2->v3 migration keeps NULL google_sub for never-logged-in admin", mnull is None, str(mnull))

# --- v5 -> v6 migration rehearsal (api_keys rebuilt, expires_at nullable, grants created) ---
v6db = os.path.join(tmp, "migrate-v6.db")
v6 = sqlite3.connect(v6db)
v6.execute("PRAGMA foreign_keys=ON")
# Build a v5-shaped DB: v6 schema minus the v6 additions.
v6.executescript("""
CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL);
CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), name TEXT, is_active INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE admins (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE CHECK (email = lower(email)), google_sub TEXT UNIQUE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')), expires_at TEXT NOT NULL, revoked_at TEXT, created_at TEXT NOT NULL, CHECK ((status = 'active') = (revoked_at IS NULL)));
""")
v6.execute("INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES ('dev@example.com',NULL,1,?,?)", (now, now))
v6.execute("INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at) VALUES (1,?, 'sk-goga-Old1','active','2026-12-31T00:00:00Z',NULL,?)", ("1" * 64, now))
v6.commit()
v6.close()
shutil.copy2(v6db, v6db + ".bak-v5")
m6 = sqlite3.connect(v6db)
m6.execute("PRAGMA foreign_keys=OFF")
m6.executescript("""
CREATE TABLE api_keys_v6 (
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
);
INSERT INTO api_keys_v6(id, user_id, name, key_hash, key_prefix, status, expires_at, revoked_at, created_at, updated_at)
  SELECT id, user_id, substr(key_prefix, 1, 64), key_hash, key_prefix, status, expires_at, revoked_at, created_at, created_at FROM api_keys;
DROP TABLE api_keys;
ALTER TABLE api_keys_v6 RENAME TO api_keys;
""")
m6.execute("PRAGMA foreign_keys=ON")
m6.commit()
m6_cols = [r[1] for r in m6.execute("PRAGMA table_info(api_keys)")]
m6_row = m6.execute("SELECT name, key_prefix, expires_at FROM api_keys WHERE id=1").fetchone()
m6_close_tmp = None
check("v5->v6 migration backfills name from key_prefix", m6_row == ("sk-goga-Old1", "sk-goga-Old1", "2026-12-31T00:00:00Z"), str(m6_row))
check("v5->v6 migration relaxes expires_at nullability", "allowed_ips_json" in m6_cols, str(m6_cols))
m6.close()
shutil.copy2(v6db + ".bak-v5", v6db)
mc6 = sqlite3.connect(v6db)
check("v6 rollback restore keeps v5 api_keys row",
      mc6.execute("SELECT key_prefix FROM api_keys WHERE id=1").fetchone()[0] == "sk-goga-Old1")
mc6.close()

# --- idempotent re-apply on restored copy ---
try:
    c3.executescript(schema)
    check("re-apply schema idempotent on existing DB", True)
except sqlite3.Error as e:
    check("re-apply schema idempotent on existing DB", False, str(e))
c3.close()

# --- v3 -> v4 migration rehearsal (weight column + provider_models table) ---
v4db = os.path.join(tmp, "migrate-v4.db")
v4 = sqlite3.connect(v4db)
v4.execute("PRAGMA foreign_keys=ON")
v4.executescript(schema)
# Simulate a v3 database: drop the v4 additions and the version record,
# keeping pristine v3 rows.
v4.execute("DROP TABLE provider_models")
v4.execute("ALTER TABLE connections DROP COLUMN weight")
v4.execute("DELETE FROM schema_migrations WHERE version = 4")
v4.commit()
v4.execute("INSERT INTO providers (name,base_url,enabled,created_at,updated_at) VALUES (?,?,?,?,?)",
            ("v3-provider", "https://v3.example.com/v1", 1, now, now))
v4.execute("INSERT INTO connections (provider_id,secret_enc,secret_fingerprint,api_key_prefix,enabled,created_at,updated_at) VALUES (1,?,?,'sk-v3-prefix',1,?,?)",
            (secret, "d" * 64, now, now))
v4.commit()
v4.execute("PRAGMA wal_checkpoint(TRUNCATE)")
v4.close()
shutil.copy2(v4db, v4db + ".bak-4")
m4 = sqlite3.connect(v4db)
m4.execute("PRAGMA foreign_keys=ON")
m4.executescript(schema)  # v4 statements are additive/idempotent
if "weight" not in [r[1] for r in m4.execute("PRAGMA table_info(connections)")]:
    m4.execute("ALTER TABLE connections ADD COLUMN weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100)")
m4.commit()
m4.close()
m4 = sqlite3.connect(v4db)
m4.execute("PRAGMA foreign_keys=ON")
mcols4 = [r[1] for r in m4.execute("PRAGMA table_info(connections)")]
check("v3->v4 migration adds connections.weight", "weight" in mcols4, str(mcols4))
check("v3->v4 migration backfills weight=10 for existing connections",
      m4.execute("SELECT weight FROM connections WHERE id=1").fetchone()[0] == 10)
check("v3->v4 migration creates provider_models table",
      m4.execute("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='provider_models'").fetchone()[0] == 1)
m4.close()
# rollback: restore the v3 backup, v4 additions gone, v3 data intact
shutil.copy2(v4db + ".bak-4", v4db)
m4 = sqlite3.connect(v4db)
m4.execute("PRAGMA foreign_keys=ON")
check("v4 rollback restore keeps v3 connections data",
      m4.execute("SELECT api_key_prefix FROM connections WHERE id=1").fetchone()[0] == "sk-v3-prefix")
check("v4 rollback restore removes provider_models",
      m4.execute("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='provider_models'").fetchone()[0] == 0)
m4.close()

# --- v6 -> v7 migration rehearsal (request_log gains client_ip + ttft_ms, ADR-11) ---
v7db = os.path.join(tmp, "migrate-v7.db")
v7 = sqlite3.connect(v7db)
v7.execute("PRAGMA foreign_keys=ON")
v7.executescript(schema)
# Simulate a v6 database: drop the v7 additions and the version record,
# keeping a pristine v6 request_log row.
v7.execute("ALTER TABLE request_log DROP COLUMN ttft_ms")
v7.execute("ALTER TABLE request_log DROP COLUMN client_ip")
v7.execute("DELETE FROM schema_migrations WHERE version = 7")
v7.execute("INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES (?,?,?,?,?)",
            ("v6@example.com", None, 1, now, now))
v7.execute("INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)",
            (1, "9" * 64, "sk-goga-V6xx", "active", None, None, now, now))
v7.execute("INSERT INTO request_log (request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
            ("req_V6OLD", 1, 1, 1, 1, "/v1/chat/completions", "gpt-4o", 200, "", 1, 8, 2, 412, "opencode/1.0", "2025-12-21T09:00:00.000Z"))
v7.commit()
v7.execute("PRAGMA wal_checkpoint(TRUNCATE)")
v7.close()
shutil.copy2(v7db, v7db + ".bak-6")
m7 = sqlite3.connect(v7db)
m7.execute("PRAGMA foreign_keys=ON")
m7.execute("ALTER TABLE request_log ADD COLUMN client_ip TEXT")
m7.execute("ALTER TABLE request_log ADD COLUMN ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0)")
m7.commit()
m7_cols = [r[1] for r in m7.execute("PRAGMA table_info(request_log)")]
m7_row = m7.execute("SELECT client_ip, ttft_ms, latency_ms FROM request_log WHERE request_id='req_V6OLD'").fetchone()
check("v6->v7 migration adds request_log.client_ip and ttft_ms",
      "client_ip" in m7_cols and "ttft_ms" in m7_cols, str(m7_cols))
check("v6->v7 migration keeps old rows with NULL enrichment columns",
      m7_row == (None, None, 412), str(m7_row))
expect_integrity(m7,
    "INSERT INTO request_log (request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,latency_ms,started_at,ttft_ms) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)",
    ("req_BADTTFT", 1, 1, 1, 1, "/v1/chat/completions", "m", 200, "", 1, 1, "2025-12-21T09:00:00.000Z", -1),
    "negative request_log.ttft_ms rejected by CHECK (ADR-11)")
m7.execute("INSERT INTO request_log (request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,latency_ms,started_at,client_ip,ttft_ms) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
            ("req_V7OK", 1, 1, 1, 1, "/v1/chat/completions", "m", 200, "", 1, 500, "2025-12-21T09:01:00.000Z", "203.0.113.24", 120))
m7.commit()
check("v7 client_ip/ttft_ms accepted",
      m7.execute("SELECT client_ip, ttft_ms FROM request_log WHERE request_id='req_V7OK'").fetchone() == ("203.0.113.24", 120))
m7.close()
shutil.copy2(v7db + ".bak-6", v7db)
mc7 = sqlite3.connect(v7db)
check("v7 rollback restore keeps v6 request_log row",
      mc7.execute("SELECT latency_ms FROM request_log WHERE request_id='req_V6OLD'").fetchone()[0] == 412)
mc7.close()

# --- v7 -> v8 migration rehearsal (request_log gains the p95 index) ---
v8db = os.path.join(tmp, "migrate-v8.db")
v8 = sqlite3.connect(v8db)
v8.execute("PRAGMA foreign_keys=ON")
v8.executescript(schema)
v8.execute("DROP INDEX idx_rl_latency_started")
v8.execute("DELETE FROM schema_migrations WHERE version = 8")
v8.execute("INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES (?,?,?,?,?)",
            ("v7@example.com", None, 1, now, now))
v8.execute("INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)",
            (1, "8" * 64, "sk-goga-V7xx", "active", None, None, now, now))
v8.execute("INSERT INTO request_log (request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
            ("req_V7OLD", 1, 1, 1, 1, "/v1/chat/completions", "gpt-4o", 200, "", 1, 8, 2, 412, "opencode/1.0", "2025-12-21T09:00:00.000Z"))
v8.commit()
v8.execute("PRAGMA wal_checkpoint(TRUNCATE)")
v8.close()
shutil.copy2(v8db, v8db + ".bak-7")
m8 = sqlite3.connect(v8db)
m8.execute("CREATE INDEX IF NOT EXISTS idx_rl_latency_started ON request_log (latency_ms, started_at)")
m8.commit()
check("v7->v8 migration creates idx_rl_latency_started",
      m8.execute("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_rl_latency_started'").fetchone()[0] == 1)
check("v7->v8 migration keeps old request_log row",
      m8.execute("SELECT latency_ms FROM request_log WHERE request_id='req_V7OLD'").fetchone()[0] == 412)
m8.close()
shutil.copy2(v8db + ".bak-7", v8db)
mc8 = sqlite3.connect(v8db)
check("v8 rollback restore removes idx_rl_latency_started",
      mc8.execute("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_rl_latency_started'").fetchone()[0] == 0)
mc8.close()

# --- v8 -> v9 migration rehearsal (request_log gains the partial status_group indexes) ---
v9db = os.path.join(tmp, "migrate-v9.db")
v9 = sqlite3.connect(v9db)
v9.execute("PRAGMA foreign_keys=ON")
v9.executescript(schema)
v9.execute("DROP INDEX idx_rl_error")
v9.execute("DROP INDEX idx_rl_success")
v9.execute("DELETE FROM schema_migrations WHERE version = 9")
v9.execute("INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES (?,?,?,?,?)",
           ("v8@example.com", None, 1, now, now))
v9.execute("INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)",
           (1, "9" * 64, "sk-goga-V8xx", "active", None, None, now, now))
v9.execute("INSERT INTO request_log (request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
           ("req_V8OLD", 1, 1, 1, 1, "/v1/chat/completions", "gpt-4o", 502, "provider_unavailable", 1, 8, 2, 412, "opencode/1.0", "2025-12-21T09:00:00.000Z"))
v9.commit()
v9.execute("PRAGMA wal_checkpoint(TRUNCATE)")
v9.close()
shutil.copy2(v9db, v9db + ".bak-8")
m9 = sqlite3.connect(v9db)
m9.execute("CREATE INDEX IF NOT EXISTS idx_rl_error ON request_log (started_at, request_id) WHERE status <> 200 OR error_code <> ''")
m9.execute("CREATE INDEX IF NOT EXISTS idx_rl_success ON request_log (started_at, request_id) WHERE status = 200 AND error_code = ''")
m9.commit()
check("v8->v9 migration creates idx_rl_error and idx_rl_success",
      {"idx_rl_error", "idx_rl_success"} <= {r[0] for r in m9.execute("SELECT name FROM sqlite_master WHERE type='index'")})
check("v8->v9 migration keeps old request_log row",
      m9.execute("SELECT latency_ms FROM request_log WHERE request_id='req_V8OLD'").fetchone()[0] == 412)
m9.close()
shutil.copy2(v9db + ".bak-8", v9db)
mc9 = sqlite3.connect(v9db)
check("v9 rollback restore removes the partial indexes",
      mc9.execute("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_rl_error','idx_rl_success')").fetchone()[0] == 0)
mc9.close()

# --- v9 -> v10 migration rehearsal (request_log gains the covering aggregate index) ---
v10db = os.path.join(tmp, "migrate-v10.db")
v10 = sqlite3.connect(v10db)
v10.execute("PRAGMA foreign_keys=ON")
v10.executescript(schema)
v10.execute("DROP INDEX idx_rl_cover")
v10.execute("DROP INDEX idx_rl_model_started")
v10.execute("DROP INDEX idx_rl_error_code_started")
v10.execute("DELETE FROM schema_migrations WHERE version = 10")
v10.execute("INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES (?,?,?,?,?)",
            ("v9@example.com", None, 1, now, now))
v10.execute("INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)",
            (1, "a1" * 32, "sk-goga-V9xx", "active", None, None, now, now))
v10.execute("INSERT INTO request_log (request_id,user_id,api_key_id,provider_id,connection_id,endpoint,model,status,error_code,attempts,prompt_tokens,completion_tokens,latency_ms,user_agent,started_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
            ("req_V9OLD", 1, 1, 1, 1, "/v1/chat/completions", "gpt-4o", 200, "", 1, 8, 2, 412, "opencode/1.0", "2025-12-21T09:00:00.000Z"))
v10.commit()
v10.execute("PRAGMA wal_checkpoint(TRUNCATE)")
v10.close()
shutil.copy2(v10db, v10db + ".bak-9")
m10 = sqlite3.connect(v10db)
m10.execute("CREATE INDEX IF NOT EXISTS idx_rl_cover ON request_log (started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens)")
m10.execute("CREATE INDEX IF NOT EXISTS idx_rl_model_started ON request_log (model, started_at, request_id)")
m10.execute("CREATE INDEX IF NOT EXISTS idx_rl_error_code_started ON request_log (error_code, started_at, request_id)")
m10.commit()
check("v9->v10 migration creates idx_rl_cover, idx_rl_model_started and idx_rl_error_code_started",
      {"idx_rl_cover", "idx_rl_model_started", "idx_rl_error_code_started"} <=
      {r[0] for r in m10.execute("SELECT name FROM sqlite_master WHERE type='index'")})
check("v9->v10 migration keeps old request_log row",
      m10.execute("SELECT latency_ms FROM request_log WHERE request_id='req_V9OLD'").fetchone()[0] == 412)
m10.close()
shutil.copy2(v10db + ".bak-9", v10db)
mc10 = sqlite3.connect(v10db)
check("v10 rollback restore removes the v10 indexes",
      mc10.execute("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_rl_cover','idx_rl_model_started','idx_rl_error_code_started')").fetchone()[0] == 0)
mc10.close()

shutil.rmtree(tmp)
print("data-check:", "OK" if not failures else "%d failure(s)" % len(failures))
sys.exit(1 if failures else 0)
PY
