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
  `{"total_requests", "success_requests", "errors", "avg_latency_ms", "p95_latency_ms", "total_tokens", "prompt_tokens", "completion_tokens", "previous_total_requests", "previous_success_requests", "previous_avg_latency_ms", "previous_total_tokens", "recent": [LogRow…]}`.
  - `total_requests` = rows in `request_log` with `started_at >= now-24h`.
  - `success_requests` = those with `status = 200 AND error_code = ''` (a 200
    mid-stream SSE error carries an `error_code` and is not a success).
  - `errors` = `total_requests - success_requests`.
  - `avg_latency_ms` = average `latency_ms` over the window, rounded to the
    nearest integer, 0 when there are no rows.
  - `p95_latency_ms` = nearest-rank p95 of `latency_ms`, 0 when no rows.
  - `total_tokens` = sum of `prompt_tokens + completion_tokens` (NULL = 0);
    `prompt_tokens` / `completion_tokens` are the separate sums.
  - `previous_*` = the same aggregates over `[now-48h, now-24h)`.
  - `recent` = the 10 newest `request_log` rows in the enriched O8 row shape
    (`client_ip`, `ttft_ms`, `provider_name`, `virtual_key_name`,
    `rule_identifier`).
- `GET /admin/api/logs/summary` (O32): `{"total_requests", "from", "to"}` for
  the selected window (optional RFC3339 `from`/`to`, default last 24 h).
- Dashboard screen (`/admin/`): header `Dashboard` + caption
  `Last 24 hours · updated HH.MM.SS` + Refresh (desktop text button, phone
  40×40 icon), four `StatCard`s with icons and real context lines
  (`+N% vs yesterday` / `−N% vs yesterday` / `No data for yesterday`,
  `N errors`, `p95 <latency>`, `input X · output Y`), and the Recent requests
  card (`Newest first · 10 per page`, `View all logs` link to `/logs`,
  8-column 44px table with Model + provider name, client IP, virtual key name,
  rule identifier; phone stacked cards; pagination with O32 total
  `Page X of Y`). Empty state: "No requests yet" / "Send a request with a
  virtual key and it will appear here." Error: "Could not load recent requests."
  + Retry.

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
`errors`, `p95_latency_ms`, `prompt_tokens`, `completion_tokens` and all four
`previous_*` fields are numbers; `errors == total_requests - success_requests`;
`recent` has 1..10 rows, its first row is the same `request_id` as the newest
row from `/admin/api/logs`, and carries `provider_name`, `client_ip` and
`ttft_ms >= 0`; the served JS bundle contains the screen labels (`Total
requests`, `Success rate`, `Avg latency`, `Total tokens`, `Recent requests`,
`Refresh dashboard`, `Last 24 hours`, `Last 24 hours · updated`, `Newest
first · 10 per page`, `View all logs`, `No data for yesterday`, `vs
yesterday`, `All statuses`, `Choose a start date on or before the end date.`,
`TTFT`).

## Gotchas

- Metrics are computed over the last 24 hours only; a past `started_at` row
  is excluded (matches `usagelog.SummaryWindow`'s `started_at >= from`).
- The aggregate depends on the asynchronous log writer: poll briefly (the
  drive does) instead of reading immediately after a chat request.
- The Dashboard screen is the default route (`/` under `/admin`); deep links
  and the screen's bundle text are checked by F0.
