#!/usr/bin/env bash
# Drive: F0 console page served by the real binary (U10 shipped surface).
# User path: an admin opens the console in a browser; the binary itself serves
# the embedded page and its assets. The page holds no data: its fetch calls to
# /admin/api enforce the session, so it may render without one.
# Precondition: a launched instance on an empty data dir; source .verify/lib.sh.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f0-page")"

code="$(curl -s -o "$EV/page.html" -w '%{http_code}' "${V_URL}/admin/")"
v_check "console page -> 200" 200 "$code"
v_check "page is html" text/html "$(grep -o '^[^;]*' <(head -1 "$EV/page.html" >/dev/null; curl -s -I "${V_URL}/admin/" 2>/dev/null | grep -i '^content-type' | cut -d' ' -f2-) | head -1)"
grep -q '/admin/static/app.js' "$EV/page.html" && printf 'PASS: page references its script\n' || v_fail "page does not reference app.js"

code="$(curl -s -o "$EV/app.js" -w '%{http_code}' "${V_URL}/admin/static/app.js")"
v_check "app.js -> 200" 200 "$code"
grep -q '/admin/api' "$EV/app.js" && printf 'PASS: client script targets console API\n' || v_fail "app.js does not target /admin/api"

v_finish
