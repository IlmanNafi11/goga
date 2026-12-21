#!/usr/bin/env bash
# Drive: F1 admin auth and console session (ADR-6).
# User path: an operator opens a fresh deployment, logs in with the seeded
# admin's email, is forced to set a password, then uses the console with the
# session cookie; a second login uses the password; logout drops the session.
# Precondition: a launched instance on an empty data dir; source .verify/lib.sh.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f1-admin-auth")"
J="${V_JAR}" # shared with later drives (lib.sh)
rm -f "$J"

# 1. No session: the console API refuses; a deleted route mints nothing.
code="$(curl -s -o "$EV/no-session.json" -w '%{http_code}' "${V_URL}/admin/api/users")"
v_check "console without session -> 401" 401 "$code"
v_check "error code unauthorized_admin" unauthorized_admin "$(jq -r .error.code "$EV/no-session.json")"
code="$(curl -s -o "$EV/bootstrap.json" -w '%{http_code}' -X POST "${V_URL}/admin/api/bootstrap")"
v_check "removed bootstrap route -> 401 (mints nothing)" 401 "$code"

# 2. First login: email only (the seeded admin has no password yet).
code="$(curl -s -c "$J" -o "$EV/login-first.json" -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/login" \
  -H 'Content-Type: application/json' -d "{\"email\":\"${V_ADMIN_EMAIL}\",\"password\":\"\"}")"
v_check "first login -> 200" 200 "$code"
v_check "first login asks for a password" true "$(jq -r .must_change_password "$EV/login-first.json")"
grep -q 'goga_session' "$J" && printf 'PASS: session cookie issued\n' || v_fail "no goga_session cookie"

# 3. First-login gate: everything but auth/password is 403 password_required.
code="$(curl -s -b "$J" -o "$EV/gated.json" -w '%{http_code}' "${V_URL}/admin/api/users")"
v_check "first-login session gated -> 403" 403 "$code"
v_check "gate error code password_required" password_required "$(jq -r .error.code "$EV/gated.json")"

# 4. Weak password refused, then the real one: 204 and a full session.
code="$(curl -s -b "$J" -c "$J" -o "$EV/weak.json" -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/password" \
  -H 'Content-Type: application/json' -d '{"password":"short"}')"
v_check "weak password -> 422" 422 "$code"
v_check "weak password code" weak_password "$(jq -r .error.code "$EV/weak.json")"
code="$(curl -s -b "$J" -c "$J" -o /dev/null -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/password" \
  -H 'Content-Type: application/json' -d "{\"password\":\"${V_ADMIN_PASS}\"}")"
v_check "set password -> 204" 204 "$code"
code="$(curl -s -b "$J" -o "$EV/users.json" -w '%{http_code}' "${V_URL}/admin/api/users")"
v_check "full session opens the console -> 200" 200 "$code"

# 5. A wrong password is refused; the real one logs in again (204).
code="$(curl -s -o "$EV/bad-login.json" -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/login" \
  -H 'Content-Type: application/json' -d "{\"email\":\"${V_ADMIN_EMAIL}\",\"password\":\"wrong horse\"}")"
v_check "wrong password -> 401" 401 "$code"
v_check "wrong password code" invalid_credentials "$(jq -r .error.code "$EV/bad-login.json")"
code="$(curl -s -c "$J" -o /dev/null -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/login" \
  -H 'Content-Type: application/json' -d "{\"email\":\"${V_ADMIN_EMAIL}\",\"password\":\"${V_ADMIN_PASS}\"}")"
v_check "second login with password -> 204" 204 "$code"

# 6. Logout clears the cookie; the console refuses again.
code="$(curl -s -b "$J" -c "$J" -o /dev/null -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/logout")"
v_check "logout -> 204" 204 "$code"
code="$(curl -s -b "$J" -o /dev/null -w '%{http_code}' "${V_URL}/admin/api/users")"
v_check "after logout -> 401" 401 "$code"

# 7. Restore the shared session for later drives (re-login with the password).
# Here the password exists, so the login must be 204, not another first login.
rm -f "$J"
code="$(curl -s -c "$J" -o /dev/null -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/login" \
  -H 'Content-Type: application/json' -d "{\"email\":\"${V_ADMIN_EMAIL}\",\"password\":\"${V_ADMIN_PASS}\"}")"
v_check "restored session -> 204" 204 "$code"

cp "$J" "$EV/jar.txt" # evidence copy; the live jar stays in .verify/run
v_finish
