# F1 Admin auth and console session

An operator gets into the console with direct Google sign-in (no password).
Source: ADR-7, `internal/console/{console,handlers,auth}.go`,
`internal/access/access.go` (admin part), `internal/platform/platform.go`
(allowlist seed).

## Sub-features

- Seeding: at startup `GOGA_BOOTSTRAP_ADMIN=<email>` inserts one `admins`
  allowlist row (email only, `google_sub` NULL), skipped if the email exists.
  It issues no credential.
- `GET /admin/api/auth/google` (O9): creates state + nonce + PKCE code
  verifier, stores them in a signed 10-minute `goga_oauth_state` cookie, and
  redirects 302 to `https://accounts.google.com/o/oauth2/v2/auth` with
  `client_id`, `redirect_uri`, `response_type=code`, `scope=openid email
  profile`, `state`, `nonce`, `code_challenge` (S256), `prompt=select_account`.
- `GET /admin/api/auth/callback` (O10): validates state, exchanges the code at
  `https://oauth2.googleapis.com/token` (client id/secret + code_verifier),
  verifies the RS256 ID token against Google's JWKS (`iss` =
  `https://accounts.google.com` or `accounts.google.com`, `aud` = client id,
  `exp`, `nonce`, `email_verified=true`), checks the email against the
  `admins` allowlist, binds `google_sub` on first login, issues the
  `goga_session` cookie and redirects 302 to `/admin/`.
- Allowlist refusal: an email not in `admins` (or an admin already bound to a
  different `google_sub`) gets 403 `forbidden_admin` and no session cookie.
- `POST /admin/api/auth/logout`: 204, clears the cookie.
- Session = `goga_session` cookie, HMAC-signed with `GOGA_SECRET_KEY`, 12 h
  TTL, HttpOnly, SameSite=Strict. An API key is never a console credential.
- `POST /admin/api/auth/login` and `POST /admin/api/auth/password` are gone
  (401 `unauthorized_admin` without a session).
- Refusal envelopes: 401 `unauthorized_admin` (no/bad session), 401
  `oauth_state_invalid` (missing/mismatched/expired state), 401 `oauth_denied`
  (`error=access_denied` from Google), 403 `forbidden_admin`.

## How to get to it (user POV)

Start the binary on an empty database with `GOGA_BOOTSTRAP_ADMIN` set and the
Google OAuth client env vars, open `/admin/`, click **Continue with Google**,
pick the allowlisted Google account, and land in the console.

## Driving it with the harness

`.verify/stub-google.py` stands in for Google's token endpoint and JWKS;
`.verify/drives/f1-admin-auth.sh` (run id `smoke`) uses its own cookie jar and
leaves a session jar at `.verify/run/cookies.txt` for F2-F5:

```sh
curl -s -o out.json -w '%{http_code}' $U/admin/api/users            # 401 unauthorized_admin
curl -s -o out.json -w '%{http_code}' -X POST $U/admin/api/bootstrap # 401: route is gone
curl -s -o out.json -w '%{http_code}' -X POST $U/admin/api/auth/login -d '{"email":"admin@example.com","password":"x"}' # 401: route gone
curl -s -D hdr -c jar $U/admin/api/auth/google                       # 302 to accounts.google.com with state/nonce/PKCE
curl -s -b jar -o out.json -w '%{http_code}' "$U/admin/api/auth/callback?code=ok.<nonce>&state=<state>"  # 302 + goga_session
curl -s -b jar $U/admin/api/users                                    # 200
curl -s -b jar -o out.json -w '%{http_code}' "$U/admin/api/auth/callback?code=ok.<nonce>&state=wrong" # 401 oauth_state_invalid
curl -s -b jar -o out.json -w '%{http_code}' "$U/admin/api/auth/callback?error=access_denied"          # 401 oauth_denied
```

`v_login` in `.verify/lib.sh` performs the same start + callback flow and is
reused by `docker-smoke.sh`.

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
