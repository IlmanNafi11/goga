#!/usr/bin/env bash
# Drive: F5 request log and its query.
# User path: after client requests, an admin opens the request log in the
# console, filters by status class/status/model/time, pages with the cursor,
# and sees one row per request with status and usage.
# Precondition: launched instance, admin cookie in $V_JAR (F1), at least one
# chat request made (F3 made 200 rows and a logged 400 row).
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f5-logs")"

# The log is written asynchronously (batch <= 250ms); wait until all rows from
# F2/F3 are readable. harness-failover-2 is the last request F3 made.
v_api GET '/logs?limit=50' >"$EV/all.json"
deadline=$((SECONDS + 5))
while [ "$(jq '[.rows[] | select(.request_id == "harness-failover-2")] | length' "$EV/all.json")" -lt 1 ] && [ "$SECONDS" -lt "$deadline" ]; do
  sleep 0.1
  v_api GET '/logs?limit=50' >"$EV/all.json"
done
v_check "log rows present" true "$(jq '(.rows | length) >= 1' "$EV/all.json")"
v_check "last F3 request flushed to the log" 1 "$(jq '[.rows[] | select(.request_id == "harness-failover-2")] | length' "$EV/all.json")"

okrow="$(jq -c '[.rows[] | select(.status == 200 and .error_code == "")] | first' "$EV/all.json")"
v_check "success row has status 200" 200 "$(printf '%s' "$okrow" | jq -r .status)"
v_check "success row recorded model" m "$(printf '%s' "$okrow" | jq -r .model)"
v_check "success row has a generated request id" true "$(jq '[.rows[] | select(.request_id | startswith("req_"))] | length >= 1' "$EV/all.json")"
# The caller-supplied X-Request-Id from F3 is stored verbatim, with the
# stub's token usage (8 prompt tokens).
v_check "caller request id persisted" 200 "$(jq -r '[.rows[] | select(.request_id == "harness-trace-123")][0].status' "$EV/all.json")"
v_check "caller request id recorded usage" 8 "$(jq -r '[.rows[] | select(.request_id == "harness-trace-123")][0].prompt_tokens' "$EV/all.json")"
# At least one of the two failover requests tried the dead connection first.
v_check "failover attempt count logged" true "$(jq '[.rows[] | select(.request_id == "harness-failover-1" or .request_id == "harness-failover-2") | select(.attempts >= 2)] | length >= 1' "$EV/all.json")"
v_check "all failover requests logged 200" 0 "$(jq '[.rows[] | select(.request_id == "harness-failover-1" or .request_id == "harness-failover-2") | select(.status != 200)] | length' "$EV/all.json")"

# The 400 from F3 (body without messages) is logged as one row and has no
# model (the body was rejected before a model was read).
code="$(v_api_code GET '/logs?status=400' "$EV/status-400.json")"
v_check "status=400 filter -> 200" 200 "$code"
v_check "400 row logged with error_code" invalid_request "$(jq -r '.rows[0].error_code' "$EV/status-400.json")"
v_check "400 row has no model" "" "$(jq -r '.rows[0].model' "$EV/status-400.json")"

# Exact status + model filter.
v_api GET '/logs?status=200&model=m' >"$EV/filtered.json"
v_check "filter keeps only status 200" 0 "$(jq '[.rows[] | select(.status != 200)] | length' "$EV/filtered.json")"
v_api GET '/logs?model=no-such-model' >"$EV/empty.json"
v_check "filter with no match -> no rows" 0 "$(jq '.rows | length' "$EV/empty.json")"

# status_group: success = status 200 and empty error_code; error = the rest.
code="$(v_api_code GET '/logs?status_group=success' "$EV/group-success.json")"
v_check "status_group=success -> 200" 200 "$code"
v_check "success group has only clean 200 rows" 0 "$(jq '[.rows[] | select(.status != 200 or .error_code != "")] | length' "$EV/group-success.json")"
code="$(v_api_code GET '/logs?status_group=error' "$EV/group-error.json")"
v_check "status_group=error -> 200" 200 "$code"
v_check "error group has only failed rows" 0 "$(jq '[.rows[] | select(.status == 200 and .error_code == "")] | length' "$EV/group-error.json")"
v_check "error group includes the 400 row" true "$(jq '[.rows[] | select(.status == 400)] | length >= 1' "$EV/group-error.json")"
code="$(v_api_code GET '/logs?status_group=bogus' "$EV/group-bad.json")"
v_check "invalid status_group -> 422" 422 "$code"
v_check "invalid status_group code" validation_failed "$(jq -r .error.code "$EV/group-bad.json")"
# Exact status wins over status_group when both are given.
v_api GET '/logs?status=400&status_group=success' >"$EV/status-wins.json"
v_check "exact status wins over status_group" 0 "$(jq '[.rows[] | select(.status != 400)] | length' "$EV/status-wins.json")"
v_check "exact status wins returns the 400 row" true "$(jq '(.rows | length) >= 1' "$EV/status-wins.json")"

# error_code and user_id filters.
v_api GET '/logs?error_code=invalid_request' >"$EV/error-code.json"
v_check "error_code filter returns only that code" true "$(jq '(.rows | length) >= 1 and ([.rows[] | select(.error_code != "invalid_request")] | length == 0)' "$EV/error-code.json")"
row_user="$(jq -r '.rows[0].user_id' "$EV/error-code.json")"
v_api GET "/logs?user_id=${row_user}" >"$EV/user-filter.json"
v_check "user_id filter returns only that user" 0 "$(jq --argjson uid "$row_user" '[.rows[] | select(.user_id != $uid)] | length' "$EV/user-filter.json")"

# Time range filters (from/to RFC3339); a past window has no rows.
v_api GET '/logs?from=2000-01-01T00:00:00Z&to=2000-01-02T00:00:00Z' >"$EV/past-window.json"
v_check "past from/to window -> no rows" 0 "$(jq '.rows | length' "$EV/past-window.json")"
code="$(v_api_code GET '/logs?from=yesterday' "$EV/bad-from.json")"
v_check "bad from timestamp -> 422" 422 "$code"
v_check "bad from code" validation_failed "$(jq -r .error.code "$EV/bad-from.json")"
code="$(v_api_code GET '/logs?from=2030-01-01T00:00:00Z&to=2020-01-01T00:00:00Z' "$EV/from-after-to.json")"
v_check "from after to -> 422" 422 "$code"
v_check "from after to code" validation_failed "$(jq -r .error.code "$EV/from-after-to.json")"

# Pagination: a one-row page carries a cursor that returns the next rows.
v_api GET '/logs?limit=1' >"$EV/page1.json"
cursor="$(jq -r '.next_cursor // empty' "$EV/page1.json")"
v_check "one-row page has a next cursor" yes "$([ -n "$cursor" ] && echo yes || echo no)"
v_api GET "/logs?limit=1&cursor=$cursor" >"$EV/page2.json"
v_check "cursor page returns a different row" true "$(jq -n --arg a "$(jq -r '.rows[0].request_id' "$EV/page1.json")" --arg b "$(jq -r '.rows[0].request_id' "$EV/page2.json")" '$a != $b')"

code="$(v_api_code GET '/logs?limit=500' "$EV/bad-limit.json")"
v_check "limit out of range -> 422" 422 "$code"
v_check "limit out of range code" validation_failed "$(jq -r .error.code "$EV/bad-limit.json")"
code="$(v_api_code GET '/logs?limit=0' "$EV/limit-zero.json")"
v_check "limit=0 -> 422 (only omitted means default)" 422 "$code"
v_check "limit=0 code" validation_failed "$(jq -r .error.code "$EV/limit-zero.json")"
code="$(v_api_code GET '/logs?cursor=junk' "$EV/bad-cursor.json")"
v_check "bad cursor -> 422" 422 "$code"
v_check "bad cursor code" validation_failed "$(jq -r .error.code "$EV/bad-cursor.json")"
v_api GET '/logs?limit=200' >"$EV/last-page.json"
v_check "last page has no next cursor" null "$(jq -r .next_cursor "$EV/last-page.json")"

# Without a session the log is refused.
code="$(curl -s -o "$EV/no-session.json" -w '%{http_code}' "${V_URL}/admin/api/logs")"
v_check "logs without session -> 401" 401 "$code"
v_check "logs no-session code" unauthorized_admin "$(jq -r .error.code "$EV/no-session.json")"

# Enrichment (ADR-11): the F3 success row carries the peer client IP, a
# non-negative TTFT, and display names resolved at read time.
v_api GET '/logs?limit=50' >"$EV/enriched.json"
v_check "success row has client_ip" 127.0.0.1 "$(printf '%s' "$okrow" | jq -r .client_ip)"
v_check "success row has provider_name" stub "$(jq -r '[.rows[] | select(.request_id == "harness-failover-2")][0].provider_name' "$EV/enriched.json")"
v_check "success row has virtual_key_name" key "$(jq -r '[.rows[] | select(.request_id == "harness-failover-2")][0].virtual_key_name' "$EV/enriched.json")"
v_check "success row has rule_identifier key" true "$(jq '[.rows[] | select(.request_id == "harness-failover-2")][0] | has("rule_identifier")' "$EV/enriched.json")"
v_check "success row ttft_ms is a non-negative number" true "$(jq '[.rows[] | select(.request_id == "harness-failover-2")][0].ttft_ms | (type == "number" and . >= 0)' "$EV/enriched.json")"
v_check "success row user_agent recorded" true "$(jq '[.rows[] | select(.request_id == "harness-failover-2")][0].user_agent | (type == "string" and length > 0)' "$EV/enriched.json")"

# O32 log summary: default window, a narrow window, bad timestamps and 401.
code="$(v_api_code GET '/logs/summary' "$EV/summary-default.json")"
v_check "O32 default -> 200" 200 "$code"
v_check "O32 default counts the F3 rows" true "$(jq '.total_requests >= 1' "$EV/summary-default.json")"
code="$(v_api_code GET '/logs/summary?from=2000-01-01T00:00:00Z&to=2000-01-02T00:00:00Z' "$EV/summary-past.json")"
v_check "O32 narrow past window -> 200" 200 "$code"
v_check "O32 narrow past window is empty" 0 "$(jq -r '.total_requests' "$EV/summary-past.json")"
code="$(v_api_code GET '/logs/summary?from=yesterday' "$EV/summary-bad.json")"
v_check "O32 bad from -> 422" 422 "$code"
v_check "O32 bad from code" validation_failed "$(jq -r .error.code "$EV/summary-bad.json")"
code="$(v_api_code GET '/logs/summary?from=2030-01-01T00:00:00Z&to=2020-01-01T00:00:00Z' "$EV/summary-inverted.json")"
v_check "O32 from after to -> 422" 422 "$code"
v_check "O32 from after to code" validation_failed "$(jq -r .error.code "$EV/summary-inverted.json")"
code="$(curl -s -o "$EV/summary-no-session.json" -w '%{http_code}' "${V_URL}/admin/api/logs/summary")"
v_check "O32 without session -> 401" 401 "$code"
v_check "O32 no-session code" unauthorized_admin "$(jq -r .error.code "$EV/summary-no-session.json")"

v_finish
