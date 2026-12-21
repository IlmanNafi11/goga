# F1 Bootstrap and admin session

Getting the first admin key on a fresh deployment, and using it.

## Sub-features

- `POST /admin/api/bootstrap`: mints the first admin user and one API key.
  Enabled only when `GOGA_BOOTSTRAP_ADMIN` is set; allowed only once.
- Admin session: `Authorization: Bearer <key>` on every other `/admin/api`
  call. Local session = any valid Goga API key whose user exists (the Auth0
  session is tried first when `AUTH0_DOMAIN` is set). The key's owner is
  treated as admin.
- Refusal envelopes: 401 `unauthorized_admin` without a valid session,
  403 `forbidden_admin` when the session says so, 409 `conflict` on a second
  bootstrap.

## How to get to it (user POV)

Start the binary on an empty database with `GOGA_BOOTSTRAP_ADMIN` set, then
call the bootstrap route once. The response contains `api_key` (shown only
here), `api_key_prefix`, `user_id`, `id`, `expires_at` (one year).

## Driving it with the harness

`.verify/drives/f1-bootstrap.sh` (run id `smoke`):

```sh
curl -s http://127.0.0.1:<port>/admin/api/users                       # 401 unauthorized_admin
curl -s -X POST http://127.0.0.1:<port>/admin/api/bootstrap           # 201, api_key sk-goga-...
curl -s -X POST http://127.0.0.1:<port>/admin/api/bootstrap           # 409 conflict
curl -s -H "Authorization: Bearer $KEY" http://127.0.0.1:<port>/admin/api/users
```

The key is written to `.verify/run/key` for the later drives.

## Gotchas

- The bootstrap key is returned once. Drives keep it in `.verify/run/key`.
- The bootstrap route is the only unauthenticated one; anything else under
  `/admin/api` needs the header first.
- The local session accepts any valid key, so revoking your only admin key
  locks the console (no un-revoke route; a fresh DB or new key is needed).
- Console page: `/admin/` and `/admin/static/*` are implemented in
  `internal/console/pages.go` but are not mounted by `cmd/goga/main.go`, so the
  running binary answers 404 there. Not driven; owner decision needed.
