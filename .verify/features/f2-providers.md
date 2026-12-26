# F2 Provider registry

Telling the gateway which upstream providers to use.

Source: `internal/console/handlers.go` (`handleProviders`, `putProvider`),
`internal/registry/registry.go`, `internal/proxy/handler.go`,
`docs/architecture/contracts.md` O7 and O13.

## Sub-features

- `PUT /admin/api/providers/{id}` (O7): `id=0` creates, otherwise updates.
  Body: `name`, `base_url`, `connections[]` (`id`, `api_key`, `enabled`), and
  optional `enabled` (default `true` when omitted; persisted on create and
  update). Empty `connections: []` is accepted on create (add keys later);
  a connection with no `id` requires a non-empty `api_key`.
- `GET /admin/api/providers`: list with connection prefixes only.
- `GET /admin/api/providers/{id}`: one provider; unknown id → 404
  `provider_not_found`; non-numeric id → 422 `validation_failed`.
- `DELETE /admin/api/providers/{id}` (O13): deletes the provider and its
  connections (cascade), invalidates the proxy snapshot, 204; a second delete
  → 404 `provider_not_found`.
- PUT is a full replace: a connection not mentioned is deleted; an empty
  `api_key` on an existing connection id keeps the stored secret.
- Disabling a provider (`enabled: false`) or a connection removes it from the
  proxy snapshot (`registry.load` filters `p.enabled = 1 AND c.enabled = 1`);
  a chat request then gets 503 `no_provider_configured`.
- Rules enforced (schema/registry): `base_url` must be `https://...` or
  `http://localhost:...`; provider names are unique (case-insensitive) and
  secrets are unique per provider (both 409 `conflict`); secrets are stored
  encrypted and never echoed back (`api_key_prefix` only); a provider created
  without connections returns `connections: []` (never `null`).

## How to get to it (user POV)

With an admin console session (cookie from F1) on the **Providers** screen
(`/admin/providers`): add a provider, add keys on its detail, toggle the
provider/key switches, edit or delete it; traffic routed through the proxy
stops when the provider or all its keys are disabled and resumes when enabled.

## Driving it with the harness

`.verify/drives/f2-providers.sh`, against the stub provider started by
`smoke.sh` (`$V_JAR` is F1's admin cookie jar, `.verify/run/cookies.txt`;
`$V_STUB_PORT` is the stub provider port):

```sh
U=http://127.0.0.1:<port>
curl -s -o out.json -w '%{http_code}' -b jar -X PUT $U/admin/api/providers/0 \
  -H 'Content-Type: application/json' \
  -d '{"name":"stub","base_url":"http://localhost:<stub>/v1",
       "connections":[{"api_key":"sk-provider-secret-123456","enabled":true}]}'   # 200
curl -s -b jar $U/admin/api/providers                                            # list, prefix only
curl -s -o out.json -w '%{http_code}' -b jar -X PUT $U/admin/api/providers/$PID \
  -H 'Content-Type: application/json' \
  -d '{"name":"stub","base_url":"http://localhost:<stub>/v1","enabled":false,
       "connections":[{"id":$CID,"enabled":true}]}'                                # 200, enabled=false
curl -s -o out.json -w '%{http_code}' -b jar -X DELETE $U/admin/api/providers/$PID  # 204
curl -s -o out.json -w '%{http_code}' -b jar -X DELETE $U/admin/api/providers/$PID  # 404
```

Checked by the drive: create (default `enabled:true`, no secret echoed);
list has one provider with prefix `sk-provider-` and no full secret; get one;
empty-`api_key` update keeps the secret; create with `connections: []`;
new connection without `api_key` → 422; cleartext non-local `base_url` → 422;
duplicate name (case-insensitive) → 409; duplicate secret in one provider →
409; non-numeric id → 422; unknown id → 404; disabling the provider makes the
proxy answer 503 `no_provider_configured` and re-enabling (with `enabled`
omitted) restores 200; delete → 204 then 404, provider removed from the list.
Leaves provider `stub` enabled with one connection for F3/F4/F5/F6.

## Gotchas

- `127.0.0.1` in a base_url is refused (cleartext is only legal for
  `localhost`); use `http://localhost:<port>` for a stub.
- Connection secrets are write-only: `GOGA_SECRET_KEY` is required at startup,
  and changing it makes existing stored secrets undecryptable (re-enter them).
- The PUT body's `enabled` is optional and defaults to `true`; omitting it on
  an update re-enables a disabled provider.
- Duplicate provider name and duplicate secret within one provider both return
  409 `conflict`.
- The provider list route has no unit test for its contents (the unit and e2e
  suites still pass when `GET /admin/api/providers` returns an empty list), so
  a regression there is caught by the smoke drive first — that is the recorded
  mutation proof in `.verify/README.md`.
- These screens/API are in the React UI at `/admin/providers`
  (`internal/console/ui/src/pages/Providers.tsx`): create dialog has no key
  fields, `Add key` dialog adds a connection, the provider/key switches send
  the same PUT, and `Delete provider` sends the DELETE.
