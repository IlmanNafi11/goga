# F2 Provider registry

Telling the gateway which upstream providers to use.

Source: `internal/console/handlers.go` (`handleProviders`, `putProvider`,
`handleProviderModels`), `internal/registry/registry.go`,
`internal/registry/models.go`, `internal/registry/probe.go`, `internal/registry/discover.go`,
`internal/proxy/handler.go`, `internal/proxy/failover.go`,
`docs/architecture/contracts.md` O7, O13, O14–O18 (ADR-8), O34 (ADR-12).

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
- `connections[].weight` (ADR-8, O7/O3): optional integer 1..100, default 10
  on create, unchanged when omitted on update; echoed in every connection view
  and used by the proxy's weighted selection.
- Provider models (ADR-8, O14–O17): `GET/POST
  /admin/api/providers/{id}/models`,
  `PUT/DELETE /admin/api/providers/{id}/models/{model_id}`; manual model id,
  context tokens and four USD-per-1M costs (0 is a real value, null is `-`);
  duplicate model per provider is 409 `conflict`, unknown model is 404
  `not_found`, deleting a provider cascades to its models.
- Probe (ADR-8, O18): `POST /admin/api/providers/{id}/probe` with
  `{"model": "..."}` sends one minimal non-stream chat completion to an
  enabled connection and returns 200 `{ok, model, ttft_ms, latency_ms,
  http_status, error_code, message}` — it never writes `request_log` and
  never leaks the connection secret. Unknown model is 404 `not_found`.

- Model refresh (ADR-12, O34): `POST /admin/api/providers/{id}/models/refresh`
  calls the provider's `GET /models` through one enabled weighted connection
  (10 s, 2 MiB, 1000 ids). One transaction adds new ids, deletes ids no longer
  returned, and leaves rows present on both sides untouched — manual
  context/costs survive. Operational failures return 200 `ok:false` with the
  closed O18 code list and leave the DB unchanged.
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
omitted) restores 200; connection weight defaults to 10, accepts 25, rejects
0 with 422; model add/list/update/delete (duplicate model → 409, null vs 0
cost); full refresh (added/removed/idempotent second run, manual values kept, bad id/unknown provider/GET → 422/404/404); probe via the stub provider returns 200 ok:true, 404 for an unknown
model, and leaks no secret; delete → 204 then 404, provider removed from the
list. Leaves provider `stub` enabled with one connection for F3/F4/F5/F6.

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
  (`internal/console/ui/src/pages/Providers.tsx`): create/edit provider
  dialogs have no key fields, `Add key` / `Edit key` dialogs send weight and
  enabled, row menus handle Update/Delete for keys and models, the Models table
  reads O14 with pagination, and Probe calls O18 with a 30 s client timeout
  and Sonner toasts.
