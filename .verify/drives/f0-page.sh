#!/usr/bin/env bash
# Drive: F0 console page served by the real binary (W7 React/Vite/shadcn build).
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

# SPA deep links all serve the same embedded page.
for p in providers routing-rules virtual-keys logs login; do
  code="$(curl -s -o /dev/null -w '%{http_code}' "${V_URL}/admin/${p}")"
  v_check "SPA deep link /admin/${p} -> 200" 200 "$code"
done

grep -q 'id="root"' "$EV/page.html" && printf 'PASS: page has #root mount\n' || v_fail "page missing #root"
js_asset="$(grep -o '/admin/static/[^"]*\.js' "$EV/page.html" | head -1)"
css_asset="$(grep -o '/admin/static/[^"]*\.css' "$EV/page.html" | head -1)"
[ -n "$js_asset" ] || v_fail "page references no JS asset"
[ -n "$css_asset" ] || v_fail "page references no CSS asset"
code="$(curl -s -o "$EV/app.js" -w '%{http_code}' "${V_URL}${js_asset}")"
v_check "JS bundle served -> 200" 200 "$code"
code="$(curl -s -o "$EV/style.css" -w '%{http_code}' "${V_URL}${css_asset}")"
v_check "CSS bundle served -> 200" 200 "$code"
grep -q '/admin/api' "$EV/app.js" && printf 'PASS: client script targets console API\n' || v_fail "bundle does not target /admin/api"

# The shell: five fixed destinations, Google-only sign-in, design tokens,
# plus the Providers, Logs, Virtual keys, Routing rules and Dashboard labels.
for h in 'Dashboard' 'Providers' 'Routing rules' 'Virtual keys' 'Logs' \
         'Sign in to Goga' 'Continue with Google' '/admin/api/auth/google' \
         'Your session has expired. Sign in again to continue.' \
         'Total requests' 'Success rate' 'Avg latency' 'Total tokens' \
         'Recent requests' 'Refresh dashboard' \
         'Last 24 hours · updated' 'Newest first · 10 per page' 'View all logs' 'No data for yesterday' \
         'All statuses' 'No requests in this time range.' 'No requests yet.' 'Could not load logs.' \
         'Choose a start date on or before the end date.' 'TTFT' 'Copy request id' 'Copied' \
         'Add new provider' 'Refresh models' 'Add model' 'Probe' \
         'Status' 'Time range' 'Reset filters' 'Request details' \
         'Create rule' 'Create virtual key' 'Store this key now. It will not be shown again.' \
         'No routing rules yet.' 'Rule identifier' 'Routing target' 'Add fallback' \
         'Tried top to bottom · drag to reorder'; do
  grep -q "$h" "$EV/app.js" && printf 'PASS: bundle has %s\n' "$h" || v_fail "bundle missing $h"
done
for tok in '--color-primary' '--color-background' '--color-foreground' '--color-muted-foreground' '--color-sidebar' '.dark'; do
  grep -q -- "$tok" "$EV/style.css" && printf 'PASS: css has token %s\n' "$tok" || v_fail "css missing token $tok"
done
if grep -Eq '\[hidden\]\{display:none' "$EV/style.css" || grep -Eq '\[hidden\][^{]*\{[^}]*display:none' "$EV/style.css"; then
  printf 'PASS: css neutralizes [hidden]\n'
else
  v_fail "css does not neutralize [hidden]"
fi

# No token/key prompt, no removed user field (ADR-6), no password form (ADR-7).
if grep -Eqi 'Bearer token|goga_admin_token|auth0_sub|auth/login|auth/password|password_required|name="password"|dlg-password' "$EV/page.html" "$EV/app.js"; then
  v_fail "bundle still prompts for a token/password or mentions auth0_sub"
else
  printf 'PASS: no token prompt, no auth0_sub, no password form\n'
fi

# Traversal and unknown asset: 404.
code="$(curl -s --path-as-is -o /dev/null -w '%{http_code}' "${V_URL}/admin/static/../console.go")"
v_check "static path traversal -> 404" 404 "$code"
code="$(curl -s -o /dev/null -w '%{http_code}' "${V_URL}/admin/static/nope.js")"
v_check "unknown asset -> 404" 404 "$code"
code="$(curl -s -o /dev/null -w '%{http_code}' "${V_URL}/admin/console.go")"
v_check "file-like console path -> 404 (not the page)" 404 "$code"

v_finish
