# F6 Dashboard and 24-hour metrics

The console's landing screen: last-24-hours aggregate plus the newest
requests.

Source: `internal/console/console.go` (`path == "/dashboard"`),
`internal/console/handlers.go` (`handleDashboard`),
`internal/usagelog/usagelog.go` (`Summary`), `internal/console/ui/src/pages/Dashboard.tsx`,
`docs/architecture/contracts.md` O12.

## Sub-features

- `GET /admin/api/dashboard` (O12, session required; without a session 401
  `unauthorized_admin`): returns
  `{"total_requests": int64, "success_requests": int64, "avg_latency_ms": int64, "total_tokens": int64, "recent": [LogRow…]}`.
  - `total_requests` = rows in `request_log` with `started_at >= now-24h`.
  - `success_requests` = those with `status = 200 AND error_code = ''` (a 200
    mid-stream SSE error carries an `error_code` and is not a success).
  - `avg_latency_ms` = average `latency_ms` over the window, rounded to the
    nearest integer, 0 when there are no rows.
  - `total_tokens` = sum of `prompt_tokens + completion_tokens` (NULL = 0).
  - `recent` = the 10 newest `request_log` rows in the O8 row shape.
- Dashboard screen (`/admin/`): four stat cards (Total requests, Success
  rate, Avg latency, Total tokens, each labelled "Last 24 hours"), a "Refresh
  dashboard" button, and the Recent requests table with cursor pagination
  through `GET /admin/api/logs?limit=<pageSize>&cursor=...`. Empty state:
  "No requests yet". Columns with no backend field (IP, Rule) render `-`.

## How to get to it (user POV)

Sign in at `/admin/` and land on the Dashboard; after sending requests through
the proxy, refresh to see the four 24-hour numbers and the newest requests.

## Driving it with the harness

`.verify/drives/f6-dashboard.sh` (runs after F2/F3 so there are log rows;
`jar` is F1's cookie jar):

```sh
curl -s -b jar "$U/admin/api/dashboard"           # 200, 4 numbers + recent[]
curl -s "$U/admin/api/dashboard"                   # 401 unauthorized_admin
curl -s -b jar "$U/admin/api/logs?limit=200"      # source of truth to compare against
```

Checked by the drive: 401 `unauthorized_admin` without a session; 200 with a
session; `total_requests` equals the number of log rows; `success_requests`
equals the count of `status==200 && error_code==""` rows and is ≥ 1;
`total_tokens` ≥ 10 (from the stub's usage); `avg_latency_ms` is a number;
`recent` has 1..10 rows and its first row is the same `request_id` as the
newest row from `/admin/api/logs`; the served JS bundle contains the screen
labels (`Total requests`, `Success rate`, `Avg latency`, `Total tokens`,
`Recent requests`, `Refresh dashboard`, `Last 24 hours`).

## Gotchas

- Metrics are computed over the last 24 hours only; a past `started_at` row
  is excluded (matches `usagelog.Summary`'s `started_at >= from`).
- The aggregate depends on the asynchronous log writer: poll briefly (the
  drive does) instead of reading immediately after a chat request.
- The Dashboard screen is the default route (`/` under `/admin`); deep links
  and the screen's bundle text are checked by F0.
