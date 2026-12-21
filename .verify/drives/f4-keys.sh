#!/usr/bin/env bash
# Drive: F4 keys and users from the console.
# User path: an admin adds a user, issues them an expiring key (shown once),
# lists key metadata, and revokes the key; the revoked key stops working.
# Precondition: launched instance, V_KEY set.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f4-keys")"

v_api POST /users '{"email":"dev@example.com","name":"Dev","auth0_sub":"test|dev"}' >"$EV/user.json"
uid="$(jq -r .id "$EV/user.json")"
v_check "user created" dev@example.com "$(jq -r .email "$EV/user.json")"

# expires_at is required: no permanent keys.
v_api POST "/users/$uid/apikeys" '{}' >"$EV/no-expiry.json"
v_check "issue without expires_at -> 422" validation_failed "$(jq -r .error.code "$EV/no-expiry.json")"

exp="$(date -u -d '+1 day' +%Y-%m-%dT%H:%M:%SZ)"
v_api POST "/users/$uid/apikeys" "{\"expires_at\":\"$exp\"}" >"$EV/issued.json"
kid="$(jq -r .id "$EV/issued.json")"
devkey="$(jq -r .api_key "$EV/issued.json")"
v_check "issued key has prefix" sk-goga "${devkey:0:7}"

v_api GET "/users/$uid/apikeys" >"$EV/keys.json"
v_check "key listed by prefix only" 1 "$(jq '.api_keys | length' "$EV/keys.json")"
v_check "list omits plaintext" null "$(jq -r '.api_keys[0].api_key // null' "$EV/keys.json")"

# The new key works on the proxy (authentication path, no provider needed: 503).
code="$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $devkey" -H 'Content-Type: application/json' -d '{"model":"m","messages":[{"role":"user","content":"hi"}]}' "${V_URL}/v1/chat/completions")"
[ "$code" = 401 ] && v_fail "issued key rejected by proxy" || printf 'PASS: issued key accepted (status %s)\n' "$code"

# Revoke: idempotent 204, then the key is refused as expired/revoked.
v_check "revoke -> 204" 204 "$(curl -s -o /dev/null -w '%{http_code}' -X DELETE -H "Authorization: Bearer $V_KEY" "${V_URL}/admin/api/apikeys/$kid")"
v_check "revoke again is idempotent -> 204" 204 "$(curl -s -o /dev/null -w '%{http_code}' -X DELETE -H "Authorization: Bearer $V_KEY" "${V_URL}/admin/api/apikeys/$kid")"
code="$(curl -s -o "$EV/revoked.json" -w '%{http_code}' -H "Authorization: Bearer $devkey" -H 'Content-Type: application/json' -d '{"model":"m","messages":[{"role":"user","content":"hi"}]}' "${V_URL}/v1/chat/completions")"
v_check "revoked key -> 401" 401 "$code"
v_check "revoked key error code" api_key_expired "$(jq -r .error.code "$EV/revoked.json")"

v_finish
