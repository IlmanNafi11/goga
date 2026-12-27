# F7 Routing rules

Giving clients one identifier that resolves to an ordered target + fallback chain.

Source: `internal/console/handlers.go` (`handleRoutingRules`),
`internal/registry/routing.go`, `internal/registry/routing_probe.go`,
`internal/proxy/handler.go` (`candidates`, `rewriteModel`,
`ModelsHandler`), `internal/console/ui/src/pages/RoutingRules.tsx`,
`docs/architecture/contracts.md` O19–O25,
`docs/architecture/decisions/ADR-9-routing-rules.md`.

## Sub-features

- **Registry entity** (`internal/registry/routing.go`): `routing_rules` (unique
  lowercase `identifier`, 1..48, regex `^[a-z0-9][a-z0-9.-]{0,47}$`) and
  `routing_rule_hops` (position 0 = target, 1..N = fallbacks, max 9
  fallbacks, PK `(rule_id, position)`, cascade on rule delete, no FK on
  `provider_id` so deleting a provider never deletes a rule).
- **Admin CRUD** (O19–O23): `GET/POST /admin/api/routing-rules`,
  `GET/PUT/DELETE /admin/api/routing-rules/{id}`. Create/update validate the
  identifier format, uniqueness (409 `conflict`), provider existence (404
  `provider_not_found`), and model registration per provider (422
  `validation_failed`). Views resolve `provider_name` with a LEFT JOIN; a
  deleted provider shows `provider_name: ""` + `provider_missing: true`.
- **Proxy resolution** (O1, ADR-9): when the request `model` matches a rule
  identifier (case-insensitive exact), the proxy builds candidates hop by hop
  (target then fallbacks), each hop using that provider's enabled connections
  ordered by the existing weighted round-robin/cooldown state, rewrites only
  the JSON `model` field per hop, keeps `maxAttempts = 3` across hops, and
  logs `model` = client identifier, `routing_rule_id`, `resolved_model`. A
  rule identifier wins over a raw model name; non-matching models keep the old
  behaviour. 400/403/404 from a hop are relayed as-is (no failover). Stream
  resolution happens before the first byte only.
- **Rule probe** (O24): `POST /admin/api/routing-rules/{id}/probe` tries the
  hops in order with the O18 probe (30 s per hop), reports per-hop
  `ok/ttft_ms/latency_ms/http_status/error_code/message` and stops at the
  first HTTP 200; never writes `request_log`, never touches proxy cooldown.
  Missing provider/model, disabled provider or no enabled connection fails the
  hop with `http_status: 0` and no upstream call.
- **`GET /v1/models`** (O25): same API-key auth as chat; returns rule
  identifiers sorted ascending, then registered provider model ids sorted
  ascending, deduplicated, as OpenAI-compatible `{"object":"list","data":[…]}`;
  non-GET → 405 `invalid_request`; never writes `request_log`.
- **Console UI** (`/admin/routing-rules`): list table (desktop) / stacked
  cards (phone) with server-side pagination, caption count, Probe (O24), Update,
  Delete (AlertDialog → O23), loading/error/empty states; create/edit dialog
  with provider/model comboboxes (O7/O14), per-hop Probe (O18), drag-and-drop
  and ArrowUp/ArrowDown reorder with live-region announcement, duplicate-pair
  hint, field validation and error banner.

## How to get to it (user POV)

An admin opens **Routing rules** (`/admin/routing-rules`), clicks **Create
rule**, enters a rule identifier, selects a target provider/model (and optional
fallbacks in order), and saves. Clients then see the identifier in
`GET /v1/models` and can send it as `model` to `/v1/chat/completions`; if the
target fails the gateway tries the fallbacks in order.

## Driving it with the harness

`.verify/drives/f7-routing-rules.sh` (needs F1's cookie jar and F2's stub
provider):

```sh
curl -s -b jar -H 'Content-Type: application/json' -X POST $U/admin/api/routing-rules \
  -d '{"identifier":"fast-chat","target":{"provider_id":1,"model":"routing-model-a"},
       "fallbacks":[{"provider_id":1,"model":"routing-model-b"}]}'     # 201
curl -s -H "Authorization: Bearer $KEY" $U/v1/models                    # 200, includes fast-chat
curl -s -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"fast-chat","messages":[{"role":"user","content":"hi"}]}' \
  $U/v1/chat/completions                                               # 200
curl -s -b jar "$U/admin/api/logs?model=fast-chat&limit=50"           # routing_rule_id + resolved_model
curl -s -b jar -X POST $U/admin/api/routing-rules/$RULE_ID/probe      # 200 ok
curl -s -b jar -X PUT  $U/admin/api/routing-rules/$RULE_ID -d '...'   # 200
curl -s -b jar -X DELETE $U/admin/api/routing-rules/$RULE_ID          # 204
```

Checked by the drive: create 201 with ordered target/fallbacks; duplicate
identifier 409; invalid identifier and unknown model 422; unknown provider
404 `provider_not_found`; list pagination total; get one; `/v1/models` lists
the rule identifier and registered model (401 without key, 405 on POST); chat
via the rule identifier returns 200 and the log row stores `model=fast-chat`,
`routing_rule_id`, `resolved_model`; rule probe returns 200 `ok:true` with
hop 0 answered and no provider secret; update replaces target/fallbacks; delete
→ 204 then 404, rule disappears from `/v1/models`.

## Gotchas

- Deleting a provider does **not** delete its rules: the hop stays with
  `provider_missing: true` and the proxy skips it to the next hop.
- `maxAttempts` is still 3 total upstream attempts across hops; a rule chain
  with more hops than that stops at the third attempt.
- A non-retryable upstream answer (400/403/404) is relayed directly and does
  not try fallbacks.
- `resolved_model` is NULL when no hop answered 200 (e.g. 400 relayed, or all
  hops failed); `routing_rule_id` is still recorded when a rule matched.
- The rule probe never creates a `request_log` row and never changes proxy
  cooldown state.
