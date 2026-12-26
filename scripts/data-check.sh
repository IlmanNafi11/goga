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

# --- apply v3 ---
conn = sqlite3.connect(db)
conn.execute("PRAGMA foreign_keys=ON")
conn.executescript(schema)
tables = {r[0] for r in conn.execute("SELECT name FROM sqlite_master WHERE type='table'")}
need = {"schema_migrations", "users", "admins", "api_keys", "providers", "connections", "request_log"}
check("apply v3: 7 tables present", need <= tables, str(need - tables))
idx = {r[0] for r in conn.execute("SELECT name FROM sqlite_master WHERE type='index'")}
check("apply v3: purge indexes present", {"idx_rl_started", "idx_rl_user_started"} <= idx)

# --- admins shape (ADR-7): no password columns, google_sub nullable unique ---
admin_cols = [r[1] for r in conn.execute("PRAGMA table_info(admins)")]
check("admins has no password_hash column (ADR-7)", "password_hash" not in admin_cols, str(admin_cols))
check("admins has no must_change_password column (ADR-7)", "must_change_password" not in admin_cols, str(admin_cols))
check("admins has google_sub column", "google_sub" in admin_cols, str(admin_cols))
check("admins columns are id,email,google_sub,created_at,updated_at",
      admin_cols == ["id", "email", "google_sub", "created_at", "updated_at"], str(admin_cols))

# --- seed (now = 2025-12-21T10:00Z) ---
now = "2025-12-21T10:00:00Z"
conn.execute("INSERT INTO users (email,name,is_active,created_at,updated_at) VALUES (?,?,?,?,?)",
             ("dev@example.com", None, 1, now, now))
conn.execute("INSERT INTO admins (email,google_sub,created_at,updated_at) VALUES (?,?,?,?)",
             ("admin@example.com", None, now, now))
conn.execute("INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at) VALUES (?,?,?,?,?,?,?)",
             (1, "a" * 64, "sk-goga-7Qm2", "active", "2026-12-31T00:00:00Z", None, now))
conn.execute("INSERT INTO providers (name,base_url,enabled,created_at,updated_at) VALUES (?,?,?,?,?)",
             ("openrouter", "https://openrouter.ai/api/v1", 1, now, now))
secret = bytes(range(1, 33))  # ciphertext-like: not ASCII 'sk-' plaintext
conn.execute("INSERT INTO connections (provider_id,secret_enc,secret_fingerprint,api_key_prefix,enabled,created_at,updated_at) VALUES (?,?,?,?,?,?,?)",
             (1, secret, "f" * 64, "sk-or-v1-RED", 1, now, now))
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
    "INSERT INTO api_keys (user_id,key_hash,key_prefix,status,expires_at,revoked_at,created_at) VALUES (1,?,'sk-goga-dup','active','2026-12-31T00:00:00Z',NULL,?)",
    ("a" * 64, now), "duplicate key_hash rejected by UNIQUE")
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

# --- idempotent re-apply on restored copy ---
try:
    c3.executescript(schema)
    check("re-apply schema idempotent on existing DB", True)
except sqlite3.Error as e:
    check("re-apply schema idempotent on existing DB", False, str(e))
c3.close()

shutil.rmtree(tmp)
print("data-check:", "OK" if not failures else "%d failure(s)" % len(failures))
sys.exit(1 if failures else 0)
PY
