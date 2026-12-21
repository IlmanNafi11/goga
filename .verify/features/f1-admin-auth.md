# F1 Admin auth and console session

An operator gets into the console: the seeded admin sets a first password,
then logs in with it. Source: ADR-6, `internal/console/{console,handlers,auth}.go`,
`internal/access/access.go` (admin part).

## Sub-features

- Seeding: at startup `GOGA_BOOTSTRAP_ADMIN=<email>` inserts one `admins` row
  (email only, `must_change_password=1`, no hash), skipped if the email exists.
  It issues no credential.
- `POST /admin/api/auth/login` `{"email","password"}`: a seeded admin with no
  hash accepts any password and answers 200 `{"must_change_password":true}`
  plus a first-login cookie; with a hash set, a right password answers 204,
  a wrong one 401 `invalid_credentials`.
- First-login gate: a first-login session may only call `auth/password`;
  everything else is 403 `password_required`.
- `POST /admin/api/auth/password` `{"password"}`: sets (or changes) the
  password, minimum 12 characters (else 422 `weak_password`), 204, and the
  cookie is re-issued as a full session. The first-login cookie stops working.
- `POST /admin/api/auth/logout`: 204, clears the cookie.
- Session = `goga_session` cookie, HMAC-signed with `GOGA_SECRET_KEY`, 12 h
  TTL, HttpOnly, SameSite=Strict. An API key is never a console credential.
- Optional secondary session: Auth0 RS256 bearer JWT when `AUTH0_DOMAIN` is
  set; a valid token whose email is not an admin gets 403 `forbidden_admin`.
- Refusal envelopes: 401 `unauthorized_admin` (no/bad session),
  403 `password_required`, 403 `forbidden_admin`.

## How to get to it (user POV)

Start the binary on an empty database with `GOGA_BOOTSTRAP_ADMIN` set, open
`/admin/`, log in with that email and no password, set a password, and use the
console. Later sessions log in with the email and password.

## Driving it with the harness

`.verify/drives/f1-admin-auth.sh` (run id `smoke`) uses its own cookie jar and
leaves a full-session jar at `.verify/run/cookies.txt` for F2-F5:

```sh
curl -s -o out.json -w '%{http_code}' $U/admin/api/users                    # 401 unauthorized_admin
curl -s -o out.json -w '%{http_code}' -X POST $U/admin/api/bootstrap        # 401: route is gone
curl -s -c jar -X POST $U/admin/api/auth/login -d '{"email":"admin@example.com","password":""}'  # 200 must_change_password
curl -s -b jar $U/admin/api/users                                           # 403 password_required
curl -s -b jar -c jar -X POST $U/admin/api/auth/password -d '{"password":"short"}'              # 422 weak_password
curl -s -b jar -c jar -X POST $U/admin/api/auth/password -d '{"password":"correct horse battery"}' # 204
curl -s -b jar $U/admin/api/users                                           # 200
curl -s -X POST $U/admin/api/auth/login -d '{"email":"admin@example.com","password":"wrong horse"}' # 401 invalid_credentials
curl -s -c jar2 -X POST $U/admin/api/auth/login -d '{"email":"admin@example.com","password":"correct horse battery"}' # 204
curl -s -b jar2 -X POST $U/admin/api/auth/logout                            # 204; jar2 then gets 401
```

`.verify/lib.sh:v_login` does the same (login, set password if first login) and
is reused by `docker-smoke.sh`.

## Gotchas

- The seeded admin row is in `admins`, not `users`: `GET /admin/api/users` is
  empty on a fresh DB.
- Before a password exists, login accepts any password: the point of the
  first-login gate is to force setting one.
- The cookie is stateless: logout only clears the client cookie, and a copied
  token stays valid until its 12 h expiry.
- Any change to the admin row (password set) invalidates cookies issued
  before it; the set-password response carries the fresh cookie.
- No `Secure` attribute is set on the cookie; run behind HTTPS for real use.
- Losing the admin password means editing the SQLite `admins` row or starting
  a fresh DB (README runbook).
