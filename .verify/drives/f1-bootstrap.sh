#!/usr/bin/env bash
# Drive: F1 bootstrap and admin session.
# User path: a fresh deployment mints the first admin key, that key opens the
# console API, and the bootstrap route refuses a second run.
# Precondition: a launched instance on an empty data dir; source .verify/lib.sh.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f1-bootstrap")"

# 1. No key yet: the console API refuses with the contract envelope.
code="$(curl -s -o "$EV/no-session.json" -w '%{http_code}' "${V_URL}/admin/api/users")"
v_check "console without session -> 401" 401 "$code"
v_check "error code unauthorized_admin" unauthorized_admin "$(jq -r .error.code "$EV/no-session.json")"

# 2. Bootstrap mints the first admin user and key (shown once).
v_bootstrap || exit 1
printf '%s' "$V_KEY" >"${V_RUN}/key" # later drives reuse the admin key
curl -s -X POST "${V_URL}/admin/api/bootstrap" >"$EV/bootstrap-second.json"
v_check "second bootstrap -> 409" conflict "$(jq -r .error.code "$EV/bootstrap-second.json")"
v_check "admin key has the Goga prefix" sk-goga "${V_KEY:0:7}"

# 3. The key opens the console: users list contains the bootstrapped admin.
v_api GET /users >"$EV/users.json"
v_check "bootstrap user listed" admin@example.com "$(jq -r '.users[0].email' "$EV/users.json")"

# 4. A bogus key is refused, same envelope.
code="$(curl -s -o "$EV/bogus.json" -w '%{http_code}' -H 'Authorization: Bearer sk-goga-bogus-bogus-bogus' "${V_URL}/admin/api/users")"
v_check "bogus key -> 401" 401 "$code"

v_finish
