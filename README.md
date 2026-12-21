# Goga

OpenAI-compatible gateway in front of one or more OpenAI-compatible providers,
as a single Go binary (Fiber + SQLite). Clients (opencode, claude code, codex)
point at Goga; provider changes happen behind it.

Design lives in [`docs/architecture/`](docs/architecture/architecture.md);
implementation units in [`tasks/plan.md`](tasks/plan.md).

## Run

```sh
# required
export GOGA_SECRET_KEY=$(openssl rand -hex 32)   # 32 bytes, hex or raw; encrypts provider secrets
# Keep it stable: changing or losing it leaves existing connection secrets
# undecryptable (they must be re-entered in the console after a change).
# optional
export GOGA_ADDR=127.0.0.1:8080 # listen address (default)
export GOGA_DB=goga.db        # SQLite file (default)
export GOGA_BOOTSTRAP_ADMIN=you@example.com  # seeds the first admin (email only, once; skip if present)
export AUTH0_DOMAIN=tenant.eu.auth0.com      # optional secondary admin login via Auth0
export AUTH0_AUDIENCE=goga-api

go run ./cmd/goga
```

First admin login (once per deployment; the console shows this flow itself):

1. Open <http://127.0.0.1:8080/admin/>.
2. Log in with the seeded admin's email — no password yet, so the console
   asks for the first password (minimum 12 characters).
3. The password is stored hashed (bcrypt); it never leaves your browser
   except over HTTPS.

If the seeded admin's password is lost, delete the row directly in SQLite
(`DELETE FROM admins WHERE email = '…'`) and restart — the seed runs again.
`GOGA_BOOTSTRAP_ADMIN` seeds an admin row only; it never issues an API key
and there is no bootstrap route (ADR-6).

Configure a provider in the console (Provider → Tambah Provider), then issue
a client key from a user's detail page (Management User → Detail → Terbitkan
apikey). The plaintext key is shown once.

Client request:

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-goga-..." -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-4o-mini","messages":[{"role":"user","content":"halo"}]}'
```

## Docker

```sh
docker build -t goga .
docker run --rm -d -p 8080:8080 \
  -e GOGA_SECRET_KEY=$(openssl rand -hex 32) \
  -v goga-data:/data goga
```

Data (database + WAL) persists in the `/data` volume across restarts.

## Operate (no routine manual steps)

- Logs: request log is written asynchronously and purged automatically after
  1 day (batched), so the database does not grow unbounded.
- Keys: expired or revoked keys are rejected automatically; rotate by issuing a
  new key in the console and revoking the old one.
- Provider rotation: a failing connection (401/429/5xx/timeout) is cooled down
  and the request fails over automatically; no prober to maintain.
- Backup: stop the process (or copy after a WAL checkpoint) and copy
  `goga.db`. A pending migration first writes `goga.db.bak-<version>`.

## Develop

```sh
make verify   # arch/contract/data checks + go vet + full test suite
```

Requires Go 1.27+, `jq` and `python3` for the fitness scripts.

## Release

Current release: **v0.1.0** (2026-12-21). Pre-publish gate results and accepted
exceptions: [release review](docs/architecture/reviews/2026-12-21-release-v0.1.0.md).

- The Docker image listens on `0.0.0.0:8080` (distroless, nonroot). For
  anything beyond loopback, put it behind a reverse proxy: in v0.1.0 Goga has
  no TLS, no CORS allowlist and no rate limiting of its own.
