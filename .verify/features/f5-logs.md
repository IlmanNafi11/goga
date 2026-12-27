# F5 Request log

Seeing what the gateway did with each request.

Source: `internal/console/handlers.go` (`handleLogs`),
`internal/usagelog/usagelog.go`, `internal/console/ui/src/pages/Logs.tsx`,
`docs/architecture/contracts.md` O8.

## Sub-features

- Every request that passes proxy auth (success or failure, including 400 and
  503) writes one row: `request_id`, `user_id`, `api_key_id`, `provider_id`,
  `connection_id`, `endpoint`, `model`, `status`, `error_code`, `attempts`,
  prompt/completion tokens, `latency_ms`, `user_agent`, `started_at`. Auth
  failures write none.
- Written asynchronously (batched, flush within ~250 ms); a full queue falls
  back to a synchronous insert in the request path. The last unwritten batch
  can be lost on a crash (`kill -9`); flushed rows survive.
- Retained 1 day, purged every minute in batches (a row can outlive the mark
  by up to the purge interval).
- `GET /admin/api/logs` (O8): filters `user_id`, `model`, `status`,
  `status_group` (`success` = status 200 and empty `error_code`; `error` =
  everything else, including a 200 mid-stream error; any other value → 422),
  `error_code`, `from`, `to` (RFC3339), `limit` (1-200, default 50), and
  cursor pagination (`next_cursor`). Newest first. Exact `status` takes
  precedence over `status_group` when both are given. `user_id=0`/`status=0`
  mean "no filter"; a bad value is 422 `validation_failed`.
- Rows are enriched at read time (ADR-11): `client_ip` (peer socket IP, never
  `X-Forwarded-For`), `ttft_ms` (ms to provider first byte), `provider_name`,
  `virtual_key_name`, `rule_identifier`. Deleted targets resolve to `""`.
- `GET /admin/api/logs/summary` (O32): `from`/`to` RFC3339 optional (default
  last 24 h) → `{"total_requests", "from", "to"}`; 422 `validation_failed` for
  a bad timestamp or `from > to`; 401 without a session.
- Console Logs screen (`/admin/logs`) stores its filters in the URL query
  (`?status=all|success|error&range=1h|24h|7d|30d|custom&from=YYYY-MM-DD&to=YYYY-MM-DD`),
  calls `/logs` and `/logs/summary` in parallel, shows the header caption
  `N requests · <range>`, the Straye filter bar (custom range From/To +
  Apply), a 44px table (provider name, client IP, StatusBadge) with phone
  stacked cards, and a detail sheet (TTFT inside Latency, tokens split,
  Provider, Routing rule, IP, Virtual key, Started at) on row click.

## How to get to it (user POV)

After making requests through the proxy, an admin opens the **Logs** screen
(`/admin/logs`) and sees one row per request, filters by Status (All / Success
/ Error) or Time range, and clicks a row to see the detail sheet; the same data
is at `GET /admin/api/logs`.

## Driving it with the harness

`.verify/drives/f5-logs.sh` (after F3 made requests; `jar` is F1's cookie jar):

```sh
curl -s -b jar "$U/admin/api/logs?limit=50"
curl -s -b jar "$U/admin/api/logs?status=400&model=m"
curl -s -b jar "$U/admin/api/logs?status_group=success"
curl -s -b jar "$U/admin/api/logs?status_group=error"
curl -s -b jar "$U/admin/api/logs?from=2000-01-01T00:00:00Z&to=2000-01-02T00:00:00Z"
curl -s -b jar "$U/admin/api/logs?limit=500"          # 422
curl -s "$U/admin/api/logs"                          # 401 without session
```

Checked by the drive: rows exist and the last F3 request was flushed; a success
row has status 200, model `m`, a `req_` id; the caller-supplied
`X-Request-Id` from F3 is persisted with its prompt tokens 8; at least one of
the two failover requests from F3 is logged with `attempts >= 2`; the 400 row
from F3 is logged with `error_code=invalid_request` and empty `model`;
`status=200&model=m` keeps only status 200; a non-matching model gives no rows;
`status_group=success` has only clean 200 rows; `status_group=error` has no
clean 200 rows and includes the 400 row; `status_group=bogus` → 422
`validation_failed`; exact `status=400&status_group=success` returns only the
400 row (status wins); `error_code=invalid_request` and `user_id=<id>` filters
return only matching rows; a past `from`/`to` window has no rows; bad `from` →
422; `from > to` → 422; a `limit=1` page's `next_cursor` returns a different
row; `limit=200` returns `next_cursor: null`; `limit=500` and `limit=0` → 422;
`cursor=junk` → 422; without a session → 401 `unauthorized_admin`; the F3
success row carries `client_ip=127.0.0.1`, `provider_name=stub`,
`virtual_key_name=key`, a `rule_identifier` field, `ttft_ms >= 0` and
`user_agent=curl/8.14.1`; O32 default counts the rows, a past window is 0,
bad `from` and `from > to` → 422 `validation_failed`, without a session →
401 `unauthorized_admin`.

## Gotchas

- The write is async: read the log only after polling, never immediately
  after the request.
- Unauthenticated requests are not logged (no user row exists for them).
- A mid-stream SSE error is logged as status 200 with an `error_code`: filter
  on `error_code` or `status_group=error`, not on status alone.
- The UI's `Chat · stream` type chip is not shown: `request_log` has no
  `stream` column, so `requestType(endpoint)` returns `Chat` for every chat
  completion (ADR-11 assumption A4; add a `stream` column in a later ADR).
- `user_agent` is recorded by the proxy from the client's `User-Agent`
  header (ADR-11), cloned before the async log write so a following request on
  the same connection cannot overwrite it. A client that sends no User-Agent
  produces `null` and the UI renders `-`.
- Custom range in the UI uses UTC day bounds (`from` 00:00:00Z, `to`
  23:59:59Z) for `from=YYYY-MM-DD&to=YYYY-MM-DD`.
- The proxy logs authenticated requests that fail validation (400, no model
  recorded) and no-provider (503), but never auth failures (401) and never
  wrong path/method. A mid-stream SSE error is logged as status 200 with
  `error_code=provider_unavailable` and `latency_ms: 0` (unit-tested in
  `internal/proxy/stream_test.go`; the stub provider cannot emit an upstream
  failure).
