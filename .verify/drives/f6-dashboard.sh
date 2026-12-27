#!/usr/bin/env bash
# Drive: F6 dashboard and 24-hour metrics (GET /admin/api/dashboard, O12).
# User path: an admin opens the console Dashboard and sees the last 24 hours
# aggregated (total requests, success rate, avg latency, total tokens) plus
# the newest requests, matching the request log.
# Precondition: launched instance, admin cookie in $V_JAR (F1), requests
# already made through the proxy (F2/F3 made successful 200 and failed rows).
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f6-dashboard")"

# Without a session the dashboard is refused like every admin route.
code="$(curl -s -o "$EV/no-session.json" -w '%{http_code}' "${V_URL}/admin/api/dashboard")"
v_check "dashboard without session -> 401" 401 "$code"
v_check "dashboard no-session code" unauthorized_admin "$(jq -r .error.code "$EV/no-session.json")"

# With a session: 200 and the documented fields. The log may lag a flush
# (<= 250 ms); poll briefly until the aggregate includes the earlier requests.
code="$(v_api_code GET /dashboard "" "$EV/dashboard.json")"
v_check "dashboard with session -> 200" 200 "$code"
deadline=$((SECONDS + 5))
while [ "$(jq -r '.total_requests' "$EV/dashboard.json")" -lt 1 ] && [ "$SECONDS" -lt "$deadline" ]; do
  sleep 0.1
  v_api_code GET /dashboard "" "$EV/dashboard.json" >/dev/null
done

v_api GET '/logs?limit=200' >"$EV/logs.json"
v_check "dashboard total_requests matches the log rows" "$(jq '.rows | length' "$EV/logs.json")" "$(jq -r '.total_requests' "$EV/dashboard.json")"
v_check "dashboard success_requests counts only clean 200 rows" \
  "$(jq '[.rows[] | select(.status == 200 and .error_code == "")] | length' "$EV/logs.json")" \
  "$(jq -r '.success_requests' "$EV/dashboard.json")"
v_check "dashboard has a non-zero success count" yes "$([ "$(jq -r '.success_requests' "$EV/dashboard.json")" -ge 1 ] && echo yes || echo no)"
v_check "dashboard has total_tokens from usage" true "$(jq '.total_tokens >= 10' "$EV/dashboard.json")"
v_check "dashboard avg_latency_ms is a number" number "$(jq -r '.avg_latency_ms | type' "$EV/dashboard.json")"
v_check "dashboard recent has at most 10 rows" true "$(jq '(.recent | length) <= 10' "$EV/dashboard.json")"
v_check "dashboard recent has rows" yes "$([ "$(jq '.recent | length' "$EV/dashboard.json")" -ge 1 ] && echo yes || echo no)"
v_check "dashboard recent newest row matches the log's newest row" \
  "$(jq -r '.rows[0].request_id' "$EV/logs.json")" "$(jq -r '.recent[0].request_id' "$EV/dashboard.json")"
# ADR-11 additive fields: errors, p95, token split, previous 24h comparison.
for field in errors p95_latency_ms prompt_tokens completion_tokens \
             previous_total_requests previous_success_requests \
             previous_avg_latency_ms previous_total_tokens; do
  v_check "dashboard has $field" number "$(jq -r --arg f "$field" '.[$f] | type' "$EV/dashboard.json")"
done
v_check "dashboard errors = total - success" \
  "$(jq '.total_requests - .success_requests' "$EV/dashboard.json")" \
  "$(jq -r '.errors' "$EV/dashboard.json")"
v_check "dashboard recent carries provider_name" true "$(jq '.recent[0].provider_name | length > 0' "$EV/dashboard.json")"
v_check "dashboard recent carries client_ip" true "$(jq '.recent[0].client_ip | type == "string" and length > 0' "$EV/dashboard.json")"
v_check "dashboard recent carries ttft_ms" true "$(jq '.recent[0].ttft_ms | type == "number" and . >= 0' "$EV/dashboard.json")"

# The aggregate window is the last 24 hours: counts match a log query over
# the same window (from = now-24h).
from24="$(date -u -d '24 hours ago' +%Y-%m-%dT%H:%M:%SZ)"
v_api GET "/logs?limit=200&from=${from24}" >"$EV/logs-24h.json"
v_check "dashboard total_requests matches the 24h log window" \
  "$(jq '.rows | length' "$EV/logs-24h.json")" "$(jq -r '.total_requests' "$EV/dashboard.json")"

# The dashboard screen's stable handles are in the served bundle.
code="$(curl -s -o "$EV/page.html" -w '%{http_code}' "${V_URL}/admin/")"
v_check "console page -> 200" 200 "$code"
js_asset="$(grep -o '/admin/static/[^"]*\.js' "$EV/page.html" | head -1)"
code="$(curl -s -o "$EV/app.js" -w '%{http_code}' "${V_URL}${js_asset}")"
v_check "JS bundle served -> 200" 200 "$code"
for h in 'Total requests' 'Success rate' 'Avg latency' 'Total tokens' 'Recent requests' 'Refresh dashboard' 'Last 24 hours' \
         'Last 24 hours · updated' 'Newest first · 10 per page' 'View all logs' 'No data for yesterday' 'vs yesterday' \
         'All statuses' 'Choose a start date on or before the end date.' 'TTFT'; do
  grep -q "$h" "$EV/app.js" && printf 'PASS: bundle has %s\n' "$h" || v_fail "bundle missing $h"
done

v_finish
