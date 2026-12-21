#!/usr/bin/env bash
# Drive: F5 request log and its query.
# User path: after a client request, an admin opens the request log in the
# console, filters it, and sees one row per request with status and usage.
# Precondition: launched instance, admin cookie in $V_JAR (F1), at least one chat request made (F3).
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f5-logs")"

# The log is written asynchronously (batch <= 250ms); wait until it is readable.
v_api GET '/logs?limit=50' >"$EV/all.json"
deadline=$((SECONDS + 5))
while [ "$(jq '.rows | length' "$EV/all.json")" -lt 1 ] && [ "$SECONDS" -lt "$deadline" ]; do
  sleep 0.1
  v_api GET '/logs?limit=50' >"$EV/all.json"
done
v_check "log rows present" true "$(jq '(.rows | length) >= 1' "$EV/all.json")"

okrow="$(jq -c '[.rows[] | select(.status == 200 and .error_code == "")] | first' "$EV/all.json")"
v_check "success row has status 200" 200 "$(printf '%s' "$okrow" | jq -r .status)"
v_check "success row recorded model" m "$(printf '%s' "$okrow" | jq -r .model)"
v_check "success row has request id" req "$(printf '%s' "$okrow" | jq -r '.request_id[0:3]')"

v_api GET '/logs?status=200&model=m' >"$EV/filtered.json"
v_check "filter keeps only status 200" 0 "$(jq '[.rows[] | select(.status != 200)] | length' "$EV/filtered.json")"
v_api GET '/logs?model=no-such-model' >"$EV/empty.json"
v_check "filter with no match -> no rows" 0 "$(jq '.rows | length' "$EV/empty.json")"

# Pagination: a one-row page carries a cursor that returns the next rows.
v_api GET '/logs?limit=1' >"$EV/page1.json"
cursor="$(jq -r '.next_cursor // empty' "$EV/page1.json")"
v_check "one-row page has a next cursor" yes "$([ -n "$cursor" ] && echo yes || echo no)"
v_api GET "/logs?limit=1&cursor=$cursor" >"$EV/page2.json"
v_check "cursor page returns a different row" true "$(jq -n --arg a "$(jq -r '.rows[0].request_id' "$EV/page1.json")" --arg b "$(jq -r '.rows[0].request_id' "$EV/page2.json")" '$a != $b')"

v_api GET '/logs?limit=500' >"$EV/bad-limit.json"
v_check "limit out of range -> 422" validation_failed "$(jq -r .error.code "$EV/bad-limit.json")"

v_finish
