# F8 Virtual keys

Scoped, limited client credentials: each key sees only the models and routing
rules in its scope, honours allowed IPs, and enforces request / IP / token
rate limits.

Source: `internal/access/virtual_keys.go`,
`internal/console/virtual_keys.go`, `internal/proxy/virtual_keys.go`,
`internal/proxy/handler.go`, `docs/architecture/contracts.md` O26–O30 + O1/O25,
`docs/architecture/decisions/ADR-10-virtual-keys.md`.

## Sub-features

- **Access entity** (`internal/access/virtual_keys.go`): virtual keys are
  extended `api_keys` rows — `name`, nullable `expires_at` (NULL = `Never`),
  three limit + period pairs, `allowed_ips_json`, and two grant tables
  `api_key_provider_models` (by `provider_models.id`) and
  `api_key_routing_rules` (by `routing_rules.id`), both cascade on key delete
  and without FK to Registry tables. Create stores only the sha-256 hash,
  issues the plaintext once, and creates an internal user
  `virtual-key+<uuid>@goga.local` when no `user_id` is supplied. Update is a
  full replace in one transaction; revoked keys cannot be changed (422
  `Revoked keys cannot be changed.`). Revoke is a soft, idempotent revoke and
  keeps grants. `VirtualKeyPolicy` is an in-memory cache invalidated on every
  write; a key with no grants is an unrestricted legacy key.
- **Admin CRUD** (O26–O30): `GET/POST /admin/api/virtual-keys`,
  `GET/PUT/DELETE /admin/api/virtual-keys/{id}`. The console validates grant
  targets across Access + Registry: unknown provider → 404
  `provider_not_found`; model not registered under the provider → 422
  `validation_failed`; unknown rule → 404 `not_found`; unknown explicit user →
  404 `user_not_found`. Views join grants with provider/model/rule names;
  grants whose provider/model vanished show `provider_missing: true` and are
  excluded from the grouped `scope.providers`; deleted rules are omitted from
  `scope.routing_rules`. Plaintext appears only in the 201 create response.
- **Proxy enforcement** (O1): after auth + body parse and before any upstream
  attempt — allowed IPs against the socket peer (`c.IP()`, `X-Forwarded-For`
  ignored) → 403 `ip_not_allowed`; in-memory fixed-window rate limits per
  key (requests, distinct IPs, tokens summed from provider usage after the
  response completes) → 429 `rate_limited`; scope (restricted keys) — the
  requested model must be a granted rule identifier or a granted
  `(provider_id, model)` pair, else 403 `model_not_allowed`. Rejections write
  one `request_log` row with no provider/connection and `attempts: 1`. For a
  granted raw model name, only granted providers' connections are candidates.
- **Scoped `GET /v1/models`** (O25): a restricted key gets granted rule
  identifiers (sorted) then granted provider models (sorted, deduplicated); a
  legacy key gets everything.
- **Console UI** (`/admin/virtual-keys`): rebuilt per the Straye Virtual keys
  artboards — list/table/cards with pagination, create/edit dialog with
  scope checklists, three rate-limit rows, allowed IPs, and the one-time
  secret block (see Z5–Z7).

## How to get to it (user POV)

An admin opens **Virtual keys** (`/admin/virtual-keys`), clicks **Create
virtual key**, names the key, picks the providers/models and routing rules in
its scope, optionally sets expiry, rate limits and allowed IPs, and copies the
secret shown once. Clients use that `sk-goga-…` key on `/v1`; `/v1/models`
returns only what the key may call and anything else is 403
`model_not_allowed` or 429 `rate_limited`.

## Driving it with the harness

`.verify/drives/f8-virtual-keys.sh` (between F7 and F4):

```sh
curl -s -b jar -X POST .../admin/api/virtual-keys -H 'Content-Type: application/json' \
  -d '{"name":"vk-one","expires_at":null,"scope":{"provider_models":[],"routing_rules":[1]},
       "limits":{"max_tokens":null,"max_tokens_period":null,"max_requests":null,
                 "max_requests_period":null,"max_ips":null,"max_ips_period":null},
       "allowed_ips":["203.0.113.0/24"]}'                                    # 201, plaintext once
curl -s -b jar '.../admin/api/virtual-keys?page=1&page_size=100'                 # list, no plaintext
curl -s -H "Authorization: Bearer $KEY2" .../v1/models                           # only granted model
curl -s -H "Authorization: Bearer $KEY1" -H 'Content-Type: application/json' \
  -d '{"model":"vk-model-a",...}' .../v1/chat/completions                         # 403 ip_not_allowed
curl -s -b jar -X PUT .../admin/api/virtual-keys/$ID -H 'Content-Type: application/json' \
  -d '{...allowed_ips:[]}'                                                       # 200
curl -s -b jar -X DELETE .../admin/api/virtual-keys/$ID                          # 204, twice
```

Checked by the drive: create 201 with plaintext prefix, `expires_at: null`,
scope joined (`routing_rules[0].identifier`, `models[0].model`), limits, and
allowed IPs; list/get/update never return plaintext; disallowed peer → 403
`ip_not_allowed`; scoped `/v1/models` has only the granted model; granted
model/rule chats 200; ungranted model 403 `model_not_allowed`; third request
over a 2/min limit 429 `rate_limited`; update to empty allowed IPs and rule
grant works; revoke 204 idempotent, then chat 401 `api_key_expired` and update
422 `validation_failed`; rejection rows in `/admin/api/logs` have no
provider/connection.

## Gotchas

- Legacy O5 user keys (`POST /admin/api/users/{id}/apikeys`) have no grants and
  behave as unrestricted legacy keys; they also appear in `GET
  /admin/api/virtual-keys` (it lists every `api_keys` row).
- Rate-limit counters live in the proxy process and reset on restart or when
  the period bucket rolls over (ADR-10).
- A scope rejection happens after the rate-limit check, so it still consumes a
  request slot in the window.
- Grant rows survive provider/model/rule deletes; a vanished target shows
  `provider_missing: true` (models) or disappears (`routing_rules`).
- The secret is never retrievable after the 201 create response.
