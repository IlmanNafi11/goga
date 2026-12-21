# F2 Provider registry

Telling the gateway which upstream providers to use.

## Sub-features

- `PUT /admin/api/providers/{id}` (O7): `id=0` creates, otherwise updates.
  Body: `name`, `base_url`, `connections[]` (`id`, `api_key`, `enabled`).
  An empty `api_key` on an existing connection id means "unchanged".
- `GET /admin/api/providers`: list with connection prefixes only.
- `GET /admin/api/providers/{id}`: one provider; unknown id → 404
  `provider_not_found`.
- PUT is a full replace: a connection not mentioned is deleted; an empty
  `api_key` on an existing connection id keeps the stored secret.
- Rules enforced (schema/registry): `base_url` must be `https://...` or
  `http://localhost:...`; provider names are unique (case-insensitive);
  secrets are stored encrypted and never echoed back.

## How to get to it (user POV)

With an admin console session (cookie from F1): save a provider with one connection secret, then see it in
the list with only a prefix (`sk-provider-`) and no full secret.

## Driving it with the harness

`.verify/drives/f2-providers.sh`, against the stub provider started by
`smoke.sh` (`jar` is F1's admin cookie jar):

```sh
curl -X PUT http://127.0.0.1:<port>/admin/api/providers/0 \
  -b jar -H 'Content-Type: application/json' \
  -d '{"name":"stub","base_url":"http://localhost:<stub>/v1",
       "connections":[{"api_key":"sk-provider-secret-123456","enabled":true}]}'
curl -b jar http://127.0.0.1:<port>/admin/api/providers
```

Checks: create returns the provider with `api_key_prefix` and no `api_key`;
list has exactly one provider and no full secret; a cleartext non-local
`base_url` is refused with 422 `validation_failed`.

## Gotchas

- `127.0.0.1` in a base_url is refused (cleartext is only legal for
  `localhost`); use `http://localhost:<port>` for a stub.
- Connection secrets are write-only: a lost `GOGA_SECRET_KEY` means re-entering
  them.
- The provider list route has no unit test for its contents (the suite only
  checks the route answers), so a regression there is caught by the smoke
  drive first (this is the recorded mutation proof in `.verify/README.md`).
- A provider can never be disabled through this API (`ProviderView.Enabled`
  is always true; the PUT body has no `enabled`). Duplicate provider name or
  duplicate secret within one provider → 409 `conflict`.
