# Verification harness

How to prove Goga actually works, as a user would, not just that its tests pass.
Entry point: `scripts/verify.sh` (the repo's one gate; `make verify` runs the
static part only).

Written for the next agent: every command here is runnable as written on this
checkout (Go 1.27+, `jq`, `python3`, `openssl`, `ss`, `curl`). Follow it
literally; nothing is illustrative.

## What a user touches

Goga is a single Go binary serving HTTP. Primary surface: the **admin console**
— a React/Vite/shadcn SPA at `/admin/` (routes `/admin/`, `/admin/providers`,
`/admin/routing-rules`, `/admin/virtual-keys`, `/admin/logs`, `/admin/login`)
and its API at `/admin/api` behind a `goga_session` cookie. Secondary surface:
the **OpenAI-compatible proxy** at `/v1/chat/completions`, which clients like
opencode or codex call with a user-issued API key. There is no CLI subcommand
and no desktop app; "driving" means HTTP requests with curl (and asserting the
served page bundle for UI labels).

## Launch

```sh
go build -o .verify/run/goga ./cmd/goga           # once per run
GOGA_ADDR=127.0.0.1:<free port> \
GOGA_DB=.verify/run/smoke/goga.db \
GOGA_SECRET_KEY=000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f \
GOGA_BOOTSTRAP_ADMIN=admin@example.com \
GOOGLE_CLIENT_ID=stub-google-client-id \
GOOGLE_CLIENT_SECRET=stub-google-client-secret \
GOOGLE_REDIRECT_URI=http://127.0.0.1:<port>/admin/api/auth/callback \
GOOGLE_AUTHORIZE_URL=https://accounts.google.com/o/oauth2/v2/auth \
GOOGLE_TOKEN_URL=http://127.0.0.1:<stub port>/token \
GOOGLE_JWKS_URL=http://127.0.0.1:<stub port>/jwks \
  .verify/run/goga &
```

- Data dir: start **empty** (`.verify/run/smoke/` is deleted first). The binary
  creates the SQLite file and applies the schema itself; there is no seed data.
  `GOGA_BOOTSTRAP_ADMIN` only seeds one `admins` allowlist row (email,
  `google_sub` NULL); it issues no key and there is no bootstrap route (ADR-6).
  Admin sign-in is direct Google OAuth (ADR-7) served by `.verify/stub-google.py`
  during harness runs.
- `GOGA_SECRET_KEY` must stay the same across restarts of the same DB: it
  encrypts provider connection secrets and signs the session cookie. The
  harness uses a fixed test key; never use it anywhere real.
- **Ready** means `GET /healthz` returns 200, not that a log line appeared.
  `v_launch` polls it for 15 s and also fails fast if the process died.
- Teardown: `kill -TERM <pid>` (the binary shuts down gracefully). The harness
  kills only the PID it started, never by process name.

Two instances can run side by side (separate port + separate DB file); the
harness runs one, since all drives are HTTP and serial.

## Doctor

Read-only "is this instance worth driving" check (`v_doctor` in
`.verify/lib.sh`), run after launch and after any failed drive:

- process alive (`kill -0 $PID`)
- `/healthz` answers 200
- the port is owned by our PID (`ss -ltnp`)
- the database file exists

It never writes and never mutates state.

## Drive

`.verify/smoke.sh` starts a stub Google server and a stub provider, launches
one instance, and runs the drives in `.verify/drives/` in this order (later
ones need earlier state):

| drive | feature | what it does |
|---|---|---|
| `f0-page.sh` | F0 | page, assets, SPA deep links, shell/route labels, traversal 404, no token/password prompt |
| `f1-admin-auth.sh` | F1 | Google start redirect (PKCE/state/nonce/query), bad state, missing state, denied, non-allowlisted 403, token-exchange failure, allowlisted login + cookie flags, re-login, logout; leaves the cookie jar |
| `f2-providers.sh` | F2 | create/list/get/update, empty provider, 422/409/404 shapes, disable → proxy 503 → re-enable → 200, delete 204 then 404 |
| `f3-chat.sh` | F3 | creates a user + key, then `POST /v1/chat/completions` (auth/body errors, non-stream, stream, `/v1/models`, unsupported endpoint 404, failover) |
| `f5-logs.sh` | F5 | `GET /admin/api/logs` with status/status_group/model/time filters, cursor, limit, 401 |
| `f6-dashboard.sh` | F6 | `GET /admin/api/dashboard` matches the log rows; 401 without session; bundle labels |
| `f7-routing-rules.sh` | F7 | creates models + a routing rule over them, `GET /v1/models` includes the rule identifier, chats via the rule identifier and checks the log row (`model`, `routing_rule_id`, `resolved_model`), probes the rule (O24), updates (O22) and deletes (O23) it |
| `f8-virtual-keys.sh` | F8 | create/list/get/update/revoke virtual keys; scoped `/v1/models`; allowed IP 403, scope 403 `model_not_allowed`, rate limit 429 `rate_limited`; rejection log rows |
| `f4-keys.sh` | F4 | user, issue/list/revoke keys, key works then is refused (and stays listed revoked), key is not a console session |

Stable handles used: HTTP paths and methods, HTTP status codes, JSON fields
(`.error.code`, `.rows[].status`, `.total_requests`), the `sk-goga-` key
prefix, `Set-Cookie` attributes, and UI strings/ids checked in the served
bundle (`Sign in to Goga`, `Continue with Google`, `Dashboard`, `Providers`,
`Routing rules`, `Virtual keys`, `Logs`, `Your session has expired. Sign in
again to continue.`, `Total requests`, `Store this key now. It will not be
shown again.`, ...). No coordinates, no tab order, no test-only endpoints:
everything is what a real client or browser calls.

Sessions between drives travel through the admin cookie jar
`.verify/run/cookies.txt` (`$V_JAR`); each drive that needs a proxy key issues
its own user and key. `v_login` in `lib.sh` signs in as the seeded admin
through the stub Google flow (start -> callback -> `goga_session`).

The stub provider (`.verify/stub-provider.py`) stands in for the external
provider: that is the production boundary already isolated behind `base_url`,
so mocking it there is legitimate. It answers `/v1/chat/completions` with a
fixed completion, or an SSE stream when `stream:true`.

Not driven (verified-unreachable): the real Google OAuth consent screen needs
external Google credentials; the harness drives the same Go code against
`.verify/stub-google.py` and unit tests drive it against an `httptest` fake
(`internal/console/auth_test.go`). The browser-rendered SPA is also not
driven by a headless browser: the harness checks the served page, assets and
bundle strings, and the React source is covered by Go tests in
`internal/console/ui_test.go`.

## Evidence

Each drive writes raw responses to `.verify/evidence/<run>/<feature>/` (the run
id is `smoke` by default, or `RUN_ID=...`): HTTP status codes, JSON bodies, the
SSE transcript, the page and its assets, headers (cookie flags, request id) and
the cookie jar copy. Evidence is written **outside** the instance dir, so
teardown cannot delete it; `smoke.sh` checks the evidence still exists before
it cleans up.

`.verify/evidence/` is **not committed** (`.gitignore`): every run rewrites
`request_id`, timestamps, the ephemeral `sk-goga-` key and the session cookie,
and the output is reproducible by re-running `scripts/verify.sh` (smoke run) or
the specific drive / `.verify/docker-smoke.sh` / `RUN_ID=...` command that
produced it. Evidence from a reviewed run should be saved outside git (e.g. a
CI artifact or `.audit/` log) and summarized in `docs/architecture/reviews/`;
git history stays free of generated captures.

What counts as proof: the real user path (curl to the real binary), both the
action and the resulting state (request, then the response and the line in
`request_log`/dashboard), and side effects checked where they are observable
(the request log row after a chat; the key being refused after revocation; the
proxy returning 503 after disabling a provider; the key not opening the
console). A response alone is not enough when the effect is stored.

## Cleanup

`smoke.sh` traps EXIT/INT/TERM and: stops the stub provider and stub Google,
sends SIGTERM to the goga PID it started (SIGKILL only if it ignores that for
10 s), and removes `.verify/run/` (binary, DB, logs, cookie jar). It never
touches `.verify/evidence/`.

## Helpers

- `.verify/lib.sh`: shared functions (`v_build`, `v_free_port`, `v_launch`,
  `v_doctor`, `v_stop`, `v_ev`, `v_check`, `v_check_contains`, `v_login`,
  `v_api`, `v_api_code`, `v_code`, `v_stub_provider`, `v_stub_google`,
  `v_stop_stub`, `v_stop_google`, `v_google_start`, `v_google_callback`).
  Sourced, not run. `v_api_code <method> <path> [json] <outfile>` prints the
  HTTP status and writes the body to `<outfile>`.
- `.verify/stub-provider.py <port>`: OpenAI-compatible stub provider.
- `.verify/stub-google.py <port> <client_id> <client_secret>`: stub Google OAuth
  token endpoint + JWKS (RS256 ID token signed with an openssl key).
- `.verify/smoke.sh`: the orchestrator (`bash .verify/smoke.sh`; called by
  `scripts/verify.sh` as the `smoke` stage).
- `.verify/drives/<feature>.sh <run-id>`: one drive each; they source `lib.sh`
  and inherit the instance state from `smoke.sh`.
- `.verify/docker-smoke.sh <run-id>`: optional container check (needs docker).

## Mutation proof (the harness can fail)

A harness that never fails proves nothing. Recorded proof that the smoke stage
detects a real regression:

- **Date:** 2026-12-26
- **Feature broken:** F2 providers (the smoke stage drives it).
- **Breakage:** in `internal/console/handlers.go`, `handleProviders` answered
  `GET /admin/api/providers` with an empty list instead of the stored
  providers: the list call was replaced by
  `return c.JSON(fiber.Map{"providers": []registry.ProviderView{}})`
  (the unit and e2e suites still pass under this breakage; only the smoke
  stage catches it).
- **Command:** `bash scripts/verify.sh` (exited 1)
- **Failing output (first lines):**

```
==> [smoke] .verify/smoke.sh
== smoke run smoke
...
== drive f2-providers
PASS: provider created -> 200 (200)
PASS: provider created (stub)
...
FAIL: provider listed: want 1, got 0
FAIL: connection prefix shown: want sk-provider-, got null
...
FAIL: only the main provider remains: want 1, got 0
drive failed: 3 check(s)
drive f2-providers FAILED
...
verify FAILED at stage: smoke
```

- **Restored:** the line was reverted and `bash scripts/verify.sh` exited 0
  (re-run after the revert: exit 0, `verify: OK (all stages)`).

The record expires when the harness changes: compare its date with
`git log -1 --format=%cs -- scripts/verify.sh .verify/`.
