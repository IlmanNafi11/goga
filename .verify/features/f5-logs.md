# F5 Request log

Seeing what the gateway did with each request.

## Sub-features

- Every authenticated proxy request (success or failure) writes one row:
  `request_id`, `user_id`, `api_key_id`, `provider_id`, `connection_id`,
  `endpoint`, `model`, `status`, `error_code`, `attempts`, prompt/completion
  tokens, `latency_ms`, `user_agent`, `started_at`. Auth failures write none.
- Written asynchronously (batched, flush within ~250 ms); a full queue falls
  back to a synchronous insert in the request path. The last unwritten batch
  can be lost on a crash (`kill -9`); flushed rows survive.
- Retained 1 day, purged every minute in batches (a row can outlive the mark
  by up to the purge interval).
- `GET /admin/api/logs` (O8): filters `user_id`, `model`, `status`,
  `error_code`, `from`, `to`, `limit` (1-200, default 50), and cursor
  pagination (`next_cursor`). Newest first. `user_id=0`/`status=0` mean "no
  filter" (zero value); a bad value is 422 `validation_failed`.

## How to get to it (user POV)

After making requests through the proxy, an admin opens the log (the console
page or the API) and sees one row per request, and can filter by model or
status.

## Driving it with the harness

`.verify/drives/f5-logs.sh` (after F3 made requests; `jar` is F1's cookie jar):

```sh
curl -b jar 'http://127.0.0.1:<port>/admin/api/logs?limit=50'
curl -b jar 'http://127.0.0.1:<port>/admin/api/logs?status=200&model=m'
curl -b jar 'http://127.0.0.1:<port>/admin/api/logs?limit=500'   # 422
```

Checks: rows exist; a success row has status 200, the model, a `req_` id; the
filter returns only status 200; a non-matching model gives no rows; a
`limit=1` page's `next_cursor` returns a different row; `limit` out of range is
422 `validation_failed`.

## Gotchas

- The write is async: read the log only after polling, never immediately
  after the request.
- Unauthenticated requests are not logged (no user row exists for them).
- A mid-stream SSE error is logged as status 200 with an `error_code`: filter
  on `error_code`, not status, to find it.
