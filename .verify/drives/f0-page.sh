#!/usr/bin/env bash
# Drive: F0 console page served by the real binary (U10 shipped surface).
# User path: an admin opens the console in a browser; the binary itself serves
# the embedded page and its assets. The page holds no data: its fetch calls to
# /admin/api enforce the session, so it may render without one.
# Precondition: a launched instance on an empty data dir; source .verify/lib.sh.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f0-page")"

code="$(curl -s -D "$EV/page.hdr" -o "$EV/page.html" -w '%{http_code}' "${V_URL}/admin/")"
v_check "console page -> 200" 200 "$code"
v_check "page is html" text/html "$(grep -i '^content-type' "$EV/page.hdr" | cut -d' ' -f2- | cut -d';' -f1)"
code="$(curl -s -o /dev/null -w '%{http_code}' "${V_URL}/admin")"
v_check "console page without slash -> 200" 200 "$code"

code="$(curl -s -o "$EV/style.css" -w '%{http_code}' "${V_URL}/admin/static/style.css")"
v_check "style.css -> 200" 200 "$code"
code="$(curl -s -o "$EV/app.js" -w '%{http_code}' "${V_URL}/admin/static/app.js")"
v_check "app.js -> 200" 200 "$code"
grep -q '/admin/api' "$EV/app.js" && printf 'PASS: client script targets console API\n' || v_fail "app.js does not target /admin/api"

# The page is the v2 shell: login form, sidebar menus, tables, dialogs.
for h in 'id="login-form"' 'name="password"' 'data-page="users"' 'data-page="providers"' \
         'data-page="logs"' 'id="user-table"' 'id="provider-table"' 'id="log-table"' \
         'id="dlg-password"' 'id="issue-form"' 'name="expires_at"' '/admin/static/app.js'; do
  grep -q "$h" "$EV/page.html" && printf 'PASS: page has %s\n' "$h" || v_fail "page missing $h"
done
# No token/key prompt and no removed user field (ADR-6).
if grep -Eqi 'Bearer token|goga_admin_token|auth0_sub' "$EV/page.html" "$EV/app.js"; then
  v_fail "page/script still prompts for a token or mentions auth0_sub"
else
  printf 'PASS: no token prompt, no auth0_sub\n'
fi

code="$(curl -s --path-as-is -o /dev/null -w '%{http_code}' "${V_URL}/admin/static/../console.go")"
v_check "static path traversal -> 404" 404 "$code"
code="$(curl -s -o /dev/null -w '%{http_code}' "${V_URL}/admin/static/nope.js")"
v_check "unknown asset -> 404" 404 "$code"

v_finish
