#!/usr/bin/env bash
# Drive: F1 admin auth and console session (ADR-7: direct Google sign-in only).
# User path: an operator opens a fresh deployment, clicks "Continue with
# Google", returns from Google with an allowlisted email, and uses the console
# with the session cookie; a non-allowlisted Google email is refused; logout
# drops the session.
# Precondition: a launched instance on an empty data dir with the stub Google
# server running; source .verify/lib.sh.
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

# 2. Password login and set-password routes are gone (ADR-7).
for path in auth/login auth/password; do
  code="$(curl -s -o "$EV/${path//\//-}.json" -w '%{http_code}' -X POST "${V_URL}/admin/api/$path" \
    -H 'Content-Type: application/json' -d '{"email":"admin@example.com","password":"whatever"}')"
  v_check "removed route $path -> 401" 401 "$code"
done

# 3. Start Google sign-in: 302 to Google with state, nonce, PKCE, redirect_uri.
hdr="${V_RUN}/google-start.hdr"
rm -f "$J" "$hdr"
code="$(curl -s -o /dev/null -D "$hdr" -c "$J" -w '%{http_code}' "${V_URL}/admin/api/auth/google")"
v_check "auth/google -> 302" 302 "$code"
loc="$(grep -i '^location:' "$hdr" | head -1 | tr -d '\r' | sed 's/^[Ll]ocation: *//')"
printf '%s\n' "$loc" >"$EV/authorize-redirect.txt"
v_check_contains "redirect goes to accounts.google.com" "$loc" "https://accounts.google.com/o/oauth2/v2/auth?"
v_check_contains "redirect has PKCE S256" "$loc" "code_challenge_method=S256"
v_check_contains "redirect has redirect_uri" "$loc" "redirect_uri=http%3A%2F%2F127.0.0.1"
grep -q 'goga_oauth_state' "$J" && printf 'PASS: oauth state cookie issued\n' || v_fail "no oauth state cookie"

state="$(python3 -c 'import sys,urllib.parse; print(urllib.parse.parse_qs(urllib.parse.urlparse(sys.argv[1]).query).get("state",[""])[0])' "$loc")"
nonce="$(python3 -c 'import sys,urllib.parse; print(urllib.parse.parse_qs(urllib.parse.urlparse(sys.argv[1]).query).get("nonce",[""])[0])' "$loc")"
[ -n "$state" ] && [ -n "$nonce" ] || v_fail "state/nonce missing from authorize URL"

# 4. Bad state is refused: 401 oauth_state_invalid, no session cookie.
code="$(curl -s -o "$EV/bad-state.json" -b "$J" -w '%{http_code}' -G \
  --data-urlencode "code=ok.${nonce}" --data-urlencode "state=wrong" "${V_URL}/admin/api/auth/callback")"
v_check "callback with bad state -> 401" 401 "$code"
v_check "bad state code" oauth_state_invalid "$(jq -r .error.code "$EV/bad-state.json")"

# 5. Google denied (error=access_denied) -> 401 oauth_denied.
code="$(curl -s -o "$EV/denied.json" -b "$J" -w '%{http_code}' -G \
  --data-urlencode "error=access_denied" "${V_URL}/admin/api/auth/callback")"
v_check "callback denied -> 401" 401 "$code"
v_check "denied code" oauth_denied "$(jq -r .error.code "$EV/denied.json")"

# 6. A Google email that is not allowlisted -> 403 forbidden_admin, no session.
rm -f "$J"
out="$(v_google_start "$J")" || v_fail "google start failed"
state="$(printf '%s\n' "$out" | awk -F= '$1=="state"{print $2}')"
code="$(v_google_callback "$J" "$state" "denied")"
cp "${V_RUN}/oauth-callback.body" "$EV/forbidden.json"
v_check "non-allowlisted Google email -> 403" 403 "$code"
v_check "forbidden code" forbidden_admin "$(jq -r .error.code "$EV/forbidden.json")"

# 7. Valid allowlisted Google login -> 302 + session cookie; console API 200.
rm -f "$J"
out="$(v_google_start "$J")" || v_fail "google start failed"
state="$(printf '%s\n' "$out" | awk -F= '$1=="state"{print $2}')"
code="$(v_google_callback "$J" "$state" "ok")"
v_check "allowlisted Google login -> 302" 302 "$code"
grep -q 'goga_session' "$J" && printf 'PASS: session cookie issued\n' || v_fail "no goga_session cookie"
code="$(curl -s -b "$J" -o "$EV/users.json" -w '%{http_code}' "${V_URL}/admin/api/users")"
v_check "session opens the console -> 200" 200 "$code"

# 8. Google sub is bound once: a second login with the same account works.
rm -f "$J"
out="$(v_google_start "$J")" || v_fail "google start failed"
state="$(printf '%s\n' "$out" | awk -F= '$1=="state"{print $2}')"
code="$(v_google_callback "$J" "$state" "ok")"
v_check "second Google login -> 302" 302 "$code"

# 9. Logout clears the cookie; the console refuses again.
code="$(curl -s -b "$J" -c "$J" -o /dev/null -w '%{http_code}' -X POST "${V_URL}/admin/api/auth/logout")"
v_check "logout -> 204" 204 "$code"
code="$(curl -s -b "$J" -o /dev/null -w '%{http_code}' "${V_URL}/admin/api/users")"
v_check "after logout -> 401" 401 "$code"

# 10. Restore the shared session for later drives.
v_login || v_fail "restore session failed"

cp "$J" "$EV/jar.txt" # evidence copy; the live jar stays in .verify/run
v_finish
