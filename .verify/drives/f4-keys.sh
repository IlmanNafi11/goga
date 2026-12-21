#!/usr/bin/env bash
# Drive: F4 users and API keys from the console (ADR-6 API shape).
# User path: an admin adds a user, issues them an expiring key (shown once),
# lists key metadata, and revokes the key; the key works on the proxy before
# revocation and is refused afterwards. An API key is never a console session.
# Precondition: launched instance, admin cookie in $V_JAR (F1), a provider (F2).
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f4-keys")"
CHAT='{"model":"m","messages":[{"role":"user","content":"hi"}]}'

v_api POST /users '{"email":"dev@example.com","name":"Dev"}' >"$EV/user.json"
uid="$(jq -r .id "$EV/user.json")"
v_check "user created" dev@example.com "$(jq -r .email "$EV/user.json")"
v_check "user has no IdP identity field" null "$(jq -r '.auth0_sub // null' "$EV/user.json")"

# expires_at is required: no permanent keys.
v_api POST "/users/$uid/apikeys" '{}' >"$EV/no-expiry.json"
v_check "issue without expires_at -> 422" validation_failed "$(jq -r .error.code "$EV/no-expiry.json")"
v_api POST "/users/$uid/apikeys" '{"expires_at":"2020-01-01T00:00:00Z"}' >"$EV/past-expiry.json"
v_check "issue with past expires_at -> 422" validation_failed "$(jq -r .error.code "$EV/past-expiry.json")"

exp="$(date -u -d '+1 day' +%Y-%m-%dT%H:%M:%SZ)"
v_api POST "/users/$uid/apikeys" "{\"expires_at\":\"$exp\"}" >"$EV/issued.json"
kid="$(jq -r .id "$EV/issued.json")"
devkey="$(jq -r .api_key "$EV/issued.json")"
printf '%s' "$devkey" >"${V_RUN}/user-key" # later drives reuse it for the proxy
v_check "issued key has prefix" sk-goga "${devkey:0:7}"

v_api GET "/users/$uid/apikeys" >"$EV/keys.json"
v_check "key listed by prefix only" 1 "$(jq '.api_keys | length' "$EV/keys.json")"
v_check "list omits plaintext" null "$(jq -r '.api_keys[0].api_key // null' "$EV/keys.json")"

# The key works on the proxy (F2 provider registered, so 200).
code="$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $devkey" -H 'Content-Type: application/json' -d "$CHAT" "${V_URL}/v1/chat/completions")"
v_check "issued key works on the proxy -> 200" 200 "$code"

# ...but it must not open the console: keys are not admin credentials.
code="$(curl -s -o "$EV/key-as-session.json" -w '%{http_code}' -H "Authorization: Bearer $devkey" "${V_URL}/admin/api/users")"
v_check "API key is not a console session -> 401" 401 "$code"
v_check "key-as-session error code" unauthorized_admin "$(jq -r .error.code "$EV/key-as-session.json")"

# Revoke: idempotent 204, then the key is refused as expired/revoked.
v_check "revoke -> 204" 204 "$(v_code DELETE "/admin/api/apikeys/$kid" '')"
v_check "revoke again is idempotent -> 204" 204 "$(v_code DELETE "/admin/api/apikeys/$kid" '')"
code="$(curl -s -o "$EV/revoked.json" -w '%{http_code}' -H "Authorization: Bearer $devkey" -H 'Content-Type: application/json' -d "$CHAT" "${V_URL}/v1/chat/completions")"
v_check "revoked key -> 401" 401 "$code"
v_check "revoked key error code" api_key_expired "$(jq -r .error.code "$EV/revoked.json")"

v_finish
