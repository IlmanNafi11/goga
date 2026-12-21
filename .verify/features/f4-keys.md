# F4 Users and API keys

Managing who can call the gateway.

## Sub-features

- `POST /admin/api/users`: create a user (`email`, `name`); users are
  bookkeeping only and carry no IdP identity (ADR-6).
- `GET /admin/api/users`: list.
- `POST /admin/api/users/{id}/apikeys` (O5): issue a key; body must carry
  `expires_at` (RFC3339, in the future): there are no permanent keys. The
  plaintext key is returned only here.
- `GET /admin/api/users/{id}/apikeys`: list key metadata (prefix, status,
  expiry), never the plaintext.
- `DELETE /admin/api/apikeys/{id}` (O6): revoke; idempotent 204. A revoked key
  is refused by the proxy with 401 `api_key_expired`.

## How to get to it (user POV)

As an admin: add a user, issue them a key with an expiry, hand the key over
once, then revoke it when it is no longer needed.

## Driving it with the harness

`.verify/drives/f4-keys.sh` (runs last: it revokes keys):

```sh
curl -b jar -X POST .../admin/api/users -d '{"email":"dev@example.com","name":"Dev"}'
curl -b jar -X POST .../admin/api/users/$UID/apikeys -d '{"expires_at":"<RFC3339 +1d>"}'
curl -b jar .../admin/api/users/$UID/apikeys
curl -b jar -X DELETE .../admin/api/apikeys/$KID                              # 204, twice
curl -H "Authorization: Bearer $DEVKEY" .../v1/chat/completions               # 401 api_key_expired
```

`jar` is the admin cookie jar from F1. An API key is never a console
credential: the same `$DEVKEY` on `/admin/api/users` is 401 `unauthorized_admin`.

Checks: user created; issuing without `expires_at` is 422; the key works on the
proxy before revocation; the list has no plaintext; revoke is 204 and
idempotent; the revoked key is 401 `api_key_expired`.

## Gotchas

- The issued plaintext exists only in that one response; the harness saves it
  in `.verify/evidence/smoke/f4-keys/issued.json`.
- Revoking a user key never affects the console session (they are separate
  mechanisms); losing the admin password is the real lockout (see F1).
- `expires_at` must be in the future or the issue is refused.
