# F1 Admin auth and console session

An operator gets into the console with direct Google sign-in (no password).
Source: ADR-7, `internal/console/{console,handlers,auth}.go`,
`internal/access/access.go` (admin part), `internal/platform/platform.go`
(allowlist seed), `internal/console/ui/src/pages/SignIn.tsx`,
`internal/console/ui/src/lib/auth.tsx`.

## Sub-features

- Seeding: at startup `GOGA_BOOTSTRAP_ADMIN=<email>` inserts one `admins`
  allowlist row (lowercased email only, `google_sub` NULL), skipped if the
  email exists. It issues no credential.
- `GET /admin/api/auth/google` (O9): creates state + nonce + PKCE code
  verifier, stores them in a signed 10-minute `goga_oauth_state` cookie
  (`HttpOnly`, `SameSite=Lax`, `Path=/`, `Max-Age=600`), and redirects 302 to
  `https://accounts.google.com/o/oauth2/v2/auth` with `client_id`,
  `redirect_uri`, `response_type=code`, `scope=openid email profile`, `state`,
  `nonce`, `code_challenge` (S256), `code_challenge_method=S256`,
  `prompt=select_account`. Optional query `return_to` (a local `/...` path;
  anything else falls back to `/admin/`).
- `GET /admin/api/auth/callback` (O10): validates state, exchanges the code at
  the Google token endpoint (`GOOGLE_TOKEN_URL`), verifies the RS256 ID token
  against Google's JWKS (`GOOGLE_JWKS_URL`: `iss` = `https://accounts.google.com`
  or `accounts.google.com`, `aud`/`azp` = client id, `exp`, `nbf`, `nonce`,
  `email_verified=true`, known `kid`), checks the email against the `admins`
  allowlist, binds `google_sub` on first login, sets the `goga_session` cookie
  (`HttpOnly`, `SameSite=Strict`, `Path=/`, `Max-Age=43200`, no `Secure`) and
  redirects 302 to `return_to` (default `/admin/`). The state cookie is cleared
  (`Max-Age=0`) on every callback.
- Allowlist refusal: an email not in `admins` (or an admin already bound to a
  different `google_sub`) gets 403 `forbidden_admin` and no session cookie.
- `POST /admin/api/auth/logout`: 204, clears the cookie (`Max-Age=0`).
- Session = `goga_session` cookie, HMAC-signed with `GOGA_SECRET_KEY` over
  `<adminID>.<unixExpiry>`, 12 h TTL, HttpOnly, SameSite=Strict. An API key is
  never a console credential.
- `POST /admin/api/auth/login` and `POST /admin/api/auth/password` are gone
  (401 `unauthorized_admin` without a session).
- Refusal envelopes: 401 `unauthorized_admin` (no/bad session), 401
  `oauth_state_invalid` (missing/mismatched/expired state), 401 `oauth_denied`
  (`error=access_denied` from Google), 400 `invalid_request` (missing `code`),
  401 `unauthorized_admin` (token exchange or ID token failure), 403
  `forbidden_admin`, 503 `internal_error` (Google client not configured).

## How to get to it (user POV)

Start the binary on an empty database with `GOGA_BOOTSTRAP_ADMIN` set and the
Google OAuth client env vars, open `/admin/`, click **Continue with Google**,
pick the allowlisted Google account, and land in the console.

## Driving it with the harness

`.verify/stub-google.py` stands in for Google's token endpoint and JWKS
(requires `openssl` on PATH). `.verify/drives/f1-admin-auth.sh` (run id
`smoke`) uses the shared cookie jar `$V_JAR` (`.verify/run/cookies.txt`) and
leaves a valid admin session in it for F2-F6:

```sh
U=http://127.0.0.1:<port>; J=.verify/run/cookies.txt
curl -s -o out.json -w '%{http_code}' $U/admin/api/users                          # 401 unauthorized_admin
curl -s -o out.json -w '%{http_code}' -X POST $U/admin/api/bootstrap             # 401: route is gone
curl -s -o out.json -w '%{http_code}' -X POST $U/admin/api/auth/login \
  -H 'Content-Type: application/json' -d '{"email":"admin@example.com","password":"x"}'  # 401: route gone
curl -s -D hdr -c $J $U/admin/api/auth/google                                    # 302 to accounts.google.com with state/nonce/PKCE
curl -s -b $J -c $J -o out.json -w '%{http_code}' -G \
  --data-urlencode "code=ok.<nonce>" --data-urlencode "state=<state>" \
  $U/admin/api/auth/callback                                                     # 302 + goga_session
curl -s -b $J -o out.json -w '%{http_code}' -G \
  --data-urlencode "code=ok.<nonce>" --data-urlencode "state=wrong" \
  $U/admin/api/auth/callback                                                     # 401 oauth_state_invalid
curl -s -b $J -o out.json -w '%{http_code}' -G --data-urlencode "error=access_denied" \
  $U/admin/api/auth/callback                                                     # 401 oauth_denied
```

`<nonce>` is read from the signed `goga_oauth_state` cookie by
`v_google_state_nonce`, and `v_login` in `.verify/lib.sh` performs the whole
start + callback flow (also reused by `docker-smoke.sh`).

Checked by the drive: 401 `unauthorized_admin` without a session; removed
bootstrap/login/password routes 401 with `unauthorized_admin`; auth/google
302 to `accounts.google.com` with `client_id`, `redirect_uri`,
`response_type=code`, `scope=openid`, `prompt=select_account`,
`code_challenge_method=S256`, distinct state/nonce, and the state cookie;
bad state → 401 `oauth_state_invalid` with no session cookie; missing state
cookie → 401 `oauth_state_invalid`; denied → 401 `oauth_denied` with no session
cookie; non-allowlisted email → 403 `forbidden_admin` with no session cookie;
token-exchange failure (unknown code kind) → 401 `unauthorized_admin`;
allowlisted login → 302 + `goga_session` cookie with `HttpOnly`,
`SameSite=Strict`, `Path=/`, `Max-Age=43200`, state cookie cleared, console
API 200; a second login works (sub binding idempotent); logout → 204 with
`Set-Cookie` `Max-Age=0`, then 401; the shared session is restored for later
drives.

## Gotchas

- The seeded admin row is in `admins`, not `users`: `GET /admin/api/users` is
  empty on a fresh DB.
- The state cookie is single-use and signed; a callback with a missing,
  tampered or mismatched state is 401 `oauth_state_invalid` and clears the
  state cookie.
- The cookie is stateless: logout only clears the client cookie, and a copied
  token stays valid until its 12 h expiry.
- No `Secure` attribute is set on the cookie; run behind HTTPS for real use.
- Google's ID token is verified at the callback and never stored as the
  session; only `google_sub` is stored on the admin row.
- The env overrides `GOOGLE_AUTHORIZE_URL`/`GOOGLE_TOKEN_URL`/`GOOGLE_JWKS_URL`
  exist for tests and the harness; leave them unset in production.
- The console UI (`SignIn.tsx`) shows a `?reason=expired` banner after a
  mid-session 401 redirect (`/admin/login?reason=expired`); the callback
  returns JSON error envelopes (not a redirect to `?error=`) so the UI's
  `?error=` copy is only reachable by typing the URL.
