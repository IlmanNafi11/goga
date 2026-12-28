# F4 Users and API keys

Managing who can call the gateway.

Source: `internal/console/handlers.go` (`handleUsers`, `handleIssueAPIKey`,
`handleListAPIKeys`, `handleAPIKeys`), `internal/access/access.go`,
`internal/console/ui/src/pages/VirtualKeys.tsx`.

## Sub-features

- `POST /admin/api/users`: create a user (`email`, `name`), 201; duplicate
  email → 409 `conflict`; users are bookkeeping only and carry no IdP identity
  (ADR-6).
- `GET /admin/api/users`: list (`{"users": [...]}`) of full user rows
  (`id`, `email`, `name`, `is_active`, `created_at`, `updated_at`); inactive
  rows stay listed (soft delete, not filtered).
- `POST /admin/api/users/{id}/apikeys` (O5): issue a key, 201; body must
  carry `expires_at` (RFC3339, in the future): there are no permanent keys.
  Missing/past `expires_at` → 422 `validation_failed`; unknown user → 404
  `user_not_found`. The plaintext key is returned only here.
- `GET /admin/api/users/{id}/apikeys`: list key metadata (`id`, `user_id`,
  `api_key_prefix`, `status`, `expires_at`, `revoked_at`, `created_at`),
  never the plaintext.
- `DELETE /admin/api/apikeys/{id}` (O6): revoke; idempotent 204; unknown id →
  404. A revoked key is refused by the proxy with 401 `api_key_expired` and
  stays listed with `status: "revoked"`.

## How to get to it (user POV)

As an admin on the **Virtual keys** screen (`/admin/virtual-keys`): add a
user, issue them a key with an expiry (the plaintext is shown once in the
"Store this key now. It will not be shown again." block), see keys by prefix
with Active/Expired/Revoked status, then revoke a key when it is no longer
needed. Clients use the key on `/v1`.

## Driving it with the harness

`.verify/drives/f4-keys.sh` (runs last: it revokes keys):

```sh
curl -s -b jar -X POST .../admin/api/users -H 'Content-Type: application/json' \
  -d '{"email":"dev@example.com","name":"Dev"}'                                # 201
curl -s -b jar .../admin/api/users                                              # list
curl -s -b jar -X POST .../admin/api/users/$UID/apikeys \
  -H 'Content-Type: application/json' -d '{"expires_at":"<RFC3339 +1d>"}'       # 201
curl -s -b jar .../admin/api/users/$UID/apikeys                                 # metadata only
curl -s -b jar -X DELETE .../admin/api/apikeys/$KID                             # 204, twice
curl -s -H "Authorization: Bearer $DEVKEY" .../v1/chat/completions              # 401 api_key_expired
```

`jar` is the admin cookie jar from F1 (`.verify/run/cookies.txt`). An API key
is never a console credential: the same `$DEVKEY` on `/admin/api/users` is 401
`unauthorized_admin`. `POST` bodies must be sent with
`Content-Type: application/json` (the console binds JSON by content type).

Checked by the drive: user created (201, `auth0_sub` absent) and listed with
`is_active: true`; duplicate email → 409 `conflict`; empty email → 422
`validation_failed`; issuing without `expires_at`, with a past one, or with a
non-RFC3339 value → 422; issuing for unknown user → 404 `user_not_found`;
issued key has the `sk-goga-` prefix; key list has one row, status `active`,
no plaintext field and no plaintext anywhere in the body; the key works on the
proxy (200); the key is 401 `unauthorized_admin` on the console; revoke is 204
and idempotent, unknown id → 404; the revoked key is 401 `api_key_expired`; the
revoked key stays listed with status `revoked` and no plaintext.

## Gotchas

- The issued plaintext exists only in that one response; the harness saves it
  in `.verify/evidence/<run>/f4-keys/issued.json` (`<run>` is `smoke` by
  default, or `RUN_ID=...`). `.verify/evidence/` is gitignored, not committed.
- `GET /admin/api/users/{id}/apikeys` does not check that the user exists: an
  unknown user id answers 200 with `api_keys: null` (no rows), while
  `POST` to the same path is 404 `user_not_found`.
- Revoking a user key never affects the console session (they are separate
  mechanisms); losing the Google account is the real lockout (see F1).
- `expires_at` must be in the future or the issue is refused.
- The backend's `status` column is only `active`/`revoked`; "Expired" is
  computed client-side from `expires_at` in the console.
- The legacy O5/O6 user-key path is kept (F4); scoped virtual keys with
  scope/rate limits/allowed IPs are driven separately by F8
  (`.verify/drives/f8-virtual-keys.sh`, ADR-10) through `/admin/api/virtual-keys`.
