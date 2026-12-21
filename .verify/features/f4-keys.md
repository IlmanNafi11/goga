# F4 Users and API keys

Managing who can call the gateway.

## Sub-features

- `POST /admin/api/users`: create a user (`email`, `name`, `auth0_sub`).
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
curl -X POST .../admin/api/users -H "Authorization: Bearer $KEY" -d '{"email":"dev@example.com","name":"Dev","auth0_sub":"test|dev"}'
curl -X POST .../admin/api/users/$UID/apikeys -H "Authorization: Bearer $KEY" -d '{"expires_at":"<RFC3339 +1d>"}'
curl .../admin/api/users/$UID/apikeys
curl -X DELETE .../admin/api/apikeys/$KID -H "Authorization: Bearer $KEY"     # 204, twice
curl -H "Authorization: Bearer $DEVKEY" .../v1/chat/completions               # 401 api_key_expired
```

Checks: user created; issuing without `expires_at` is 422; the key works on the
proxy before revocation; the list has no plaintext; revoke is 204 and
idempotent; the revoked key is 401 `api_key_expired`.

## Gotchas

- The issued plaintext exists only in that one response; the harness saves it
  in `.verify/evidence/smoke/f4-keys/issued.json`.
- Revoking the key you are using locks you out of the console (see F1).
- `expires_at` must be in the future or the issue is refused.
