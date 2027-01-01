# Goga

OpenAI-compatible gateway in front of one or more OpenAI-compatible providers,
as a single Go binary (Fiber + SQLite). Clients (opencode, claude code, codex)
point at Goga; provider changes happen behind it.

Design lives in [`docs/architecture/`](docs/architecture/architecture.md);
implementation units in [`tasks/plan.md`](tasks/plan.md).

## Run

```sh
# required
export GOGA_SECRET_KEY=$(openssl rand -hex 32)   # 32 bytes, hex or raw; encrypts provider secrets and signs sessions
# Keep it stable: changing or losing it leaves existing connection secrets
# undecryptable (they must be re-entered in the console after a change).
# Google sign-in (required to log in to the console; ADR-7)
export GOOGLE_CLIENT_ID=...          # OAuth client id from Google Cloud Console
export GOOGLE_CLIENT_SECRET=...      # OAuth client secret
export GOOGLE_REDIRECT_URI=http://127.0.0.1:8080/admin/api/auth/callback
# (or set GOGA_PUBLIC_URL=http://127.0.0.1:8080 and leave GOOGLE_REDIRECT_URI unset)
# optional
export GOGA_ADDR=127.0.0.1:8080 # listen address (default)
export GOGA_DB=goga.db        # SQLite file (default)
export GOGA_BOOTSTRAP_ADMIN=you@example.com  # seeds the admin allowlist (email only, once; skip if present)

go run ./cmd/goga
```

Admin sign-in (direct Google OAuth, ADR-7):

1. Register an OAuth client in Google Cloud Console with the authorized
   redirect URI `GOOGLE_REDIRECT_URI` (default
   `<GOGA_PUBLIC_URL>/admin/api/auth/callback`).
2. Set `GOGA_BOOTSTRAP_ADMIN` to the Google email that may use the console
   (the allowlist lives in the `admins` table; the seed only adds that row).
3. Open <http://127.0.0.1:8080/admin/> and click **Continue with Google**.
   A Google account whose verified email is in the allowlist is accepted; its
   `google_sub` is bound on first login, and anything else gets 403.

There is no password to set or reset. To allow another admin, insert their
lowercase Google email into `admins` (`INSERT INTO admins(email, created_at,
updated_at) VALUES ('other@example.com', '<RFC3339>', '<RFC3339>')`).
`GOGA_BOOTSTRAP_ADMIN` seeds an admin allowlist row only; it never issues an
API key and there is no bootstrap route.

Configure a provider in the console, then issue a client key from a user's
detail page. The plaintext key is shown once.

Client request:

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-goga-..." -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-4o-mini","messages":[{"role":"user","content":"halo"}]}'
```

## Docker

Pull a published image (linux/amd64 + linux/arm64):

```sh
# stable (built from main) or beta (built from staging)
docker pull ghcr.io/ilmannafi11/goga:stable
docker run --rm -d -p 8080:8080 \
  -e GOGA_SECRET_KEY=$(openssl rand -hex 32) \
  -e GOOGLE_CLIENT_ID=... -e GOOGLE_CLIENT_SECRET=... \
  -e GOOGLE_REDIRECT_URI=http://localhost:8080/admin/api/auth/callback \
  -v goga-data:/data ghcr.io/ilmannafi11/goga:stable
```

Channels: `beta` and `sha-<7>` from `staging`, `stable`, `latest` and `sha-<7>`
from `main`. `dev` never publishes. Rollback = run the previous `sha-<7>` tag.
Build locally instead: `docker buildx build --platform linux/amd64 --load -t goga .`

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

Flow: `dev` → PR → `staging` (publishes `beta`) → PR → `main` (publishes
`stable`/`latest`). CI runs `scripts/verify.sh` on push to `dev` and on PRs
into `staging`/`main`; `publish.yml` runs the same gate and the container smoke
before pushing to GHCR. Pipeline, tags and the one-time GitHub settings the
owner must set: [CI/CD](docs/architecture/ci-cd.md) · [ADR-14](docs/architecture/decisions/ADR-14-branch-gated-ci-ghcr.md).

- The Docker image listens on `0.0.0.0:8080` (distroless, nonroot). For
  anything beyond loopback, put it behind a reverse proxy: in v0.1.0 Goga has
  no TLS, no CORS allowlist and no rate limiting of its own.
