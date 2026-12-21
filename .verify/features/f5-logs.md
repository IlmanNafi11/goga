# F5 Request log

Seeing what the gateway did with each request.

## Sub-features

- Every authenticated proxy request (success or failure) writes one row:
  `request_id`, user, key, provider/connection, model, status, `error_code`,
  attempts, tokens, latency, `started_at`.
- Written asynchronously (batched, flush within ~250 ms) so it never delays the
  client; rows already written survive a crash (`kill -9`).
- Purged automatically after 1 day.
- `GET /admin/api/logs` (O8): filters `user_id`, `model`, `status`,
  `error_code`, `from`, `to`, `limit` (1-200), and cursor pagination
  (`next_cursor`). Newest first.

## How to get to it (user POV)

After making requests through the proxy, an admin opens the log (the console
page or the API) and sees one row per request, and can filter by model or
status.

## Driving it with the harness

`.verify/drives/f5-logs.sh` (after F3 made requests):

```sh
curl -H "Authorization: Bearer $KEY" 'http://127.0.0.1:<port>/admin/api/logs?limit=50'
curl -H "Authorization: Bearer $KEY" 'http://127.0.0.1:<port>/admin/api/logs?status=200&model=m'
curl -H "Authorization: Bearer $KEY" 'http://127.0.0.1:<port>/admin/api/logs?limit=500'   # 422
```

Checks: rows exist; a success row has status 200, the model, a `req_` id; the
filter returns only status 200; a non-matching model gives no rows; `limit`
out of range is 422 `validation_failed`.

## Gotchas

- The write is async: read the log only after polling, never immediately
  after the request.
- Unauthenticated requests are not logged (no user row exists for them).
- A mid-stream SSE error is logged as status 200 with an `error_code`: filter
  on `error_code`, not status, to find it.
