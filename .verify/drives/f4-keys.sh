#!/usr/bin/env bash
# Drive: F4 users and API keys from the console (ADR-6 API shape).
# User path: an admin adds a user, issues them an expiring key (shown once),
# lists key metadata, and revokes the key; the key works on the proxy before
# revocation and is refused afterwards. An API key is never a console session.
# Precondition: launched instance, admin cookie in $V_JAR (F1), a provider (F2).
# Runs last: it revokes the key it issued.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f4-keys")"
CHAT='{"model":"m","messages":[{"role":"user","content":"hi"}]}'

code="$(v_api_code POST /users '{"email":"dev@example.com","name":"Dev"}' "$EV/user.json")"
v_check "user created -> 201" 201 "$code"
v_check "user created" dev@example.com "$(jq -r .email "$EV/user.json")"
v_check "user has no IdP identity field" null "$(jq -r '.auth0_sub // null' "$EV/user.json")"
uid="$(jq -r .id "$EV/user.json")"

code="$(v_api_code GET /users "" "$EV/users.json")"
v_check "user list -> 200" 200 "$code"
v_check "user listed with is_active true" true "$(jq -r --argjson id "$uid" '.users[] | select(.id == $id) | .is_active' "$EV/users.json")"

# Duplicate user email -> 409 conflict; empty email -> 422.
code="$(v_api_code POST /users '{"email":"dev@example.com","name":"Again"}' "$EV/user-dup.json")"
v_check "duplicate user email -> 409" 409 "$code"
v_check "duplicate user email code" conflict "$(jq -r .error.code "$EV/user-dup.json")"
code="$(v_api_code POST /users '{"email":"","name":"Nobody"}' "$EV/user-empty.json")"
v_check "empty user email -> 422" 422 "$code"
v_check "empty user email code" validation_failed "$(jq -r .error.code "$EV/user-empty.json")"

# expires_at is required: no permanent keys.
code="$(v_api_code POST "/users/$uid/apikeys" '{}' "$EV/no-expiry.json")"
v_check "issue without expires_at -> 422" 422 "$code"
v_check "issue without expires_at code" validation_failed "$(jq -r .error.code "$EV/no-expiry.json")"
code="$(v_api_code POST "/users/$uid/apikeys" '{"expires_at":"2020-01-01T00:00:00Z"}' "$EV/past-expiry.json")"
v_check "issue with past expires_at -> 422" 422 "$code"
v_check "issue with past expires_at code" validation_failed "$(jq -r .error.code "$EV/past-expiry.json")"
code="$(v_api_code POST "/users/$uid/apikeys" '{"expires_at":"tomorrow"}' "$EV/bad-expiry.json")"
v_check "issue with non-RFC3339 expires_at -> 422" 422 "$code"
v_check "issue with non-RFC3339 expires_at code" validation_failed "$(jq -r .error.code "$EV/bad-expiry.json")"
code="$(v_api_code POST "/users/9999/apikeys" '{"expires_at":"2030-01-01T00:00:00Z"}' "$EV/no-user.json")"
v_check "issue for unknown user -> 404" 404 "$code"
v_check "issue for unknown user code" user_not_found "$(jq -r .error.code "$EV/no-user.json")"

exp="$(date -u -d '+1 day' +%Y-%m-%dT%H:%M:%SZ)"
code="$(v_api_code POST "/users/$uid/apikeys" "{\"expires_at\":\"$exp\"}" "$EV/issued.json")"
v_check "issue key -> 201" 201 "$code"
kid="$(jq -r .id "$EV/issued.json")"
devkey="$(jq -r .api_key "$EV/issued.json")"
v_check "issued key has prefix" sk-goga "${devkey:0:7}"

code="$(v_api_code GET "/users/$uid/apikeys" "$EV/keys.json")"
v_check "key list -> 200" 200 "$code"
v_check "key listed by prefix only" 1 "$(jq '.api_keys | length' "$EV/keys.json")"
v_check "list has no plaintext api_key field" null "$(jq -r '.api_keys[0].api_key // null' "$EV/keys.json")"
v_check "listed key status active" active "$(jq -r '.api_keys[0].status' "$EV/keys.json")"
if grep -q "$devkey" "$EV/keys.json"; then v_fail "key list leaked plaintext"; else printf 'PASS: key list has no plaintext\n'; fi

# The key works on the proxy (F2 provider registered, so 200).
code="$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $devkey" -H 'Content-Type: application/json' -d "$CHAT" "${V_URL}/v1/chat/completions")"
v_check "issued key works on the proxy -> 200" 200 "$code"

# ...but it must not open the console: keys are not admin credentials.
code="$(curl -s -o "$EV/key-as-session.json" -w '%{http_code}' -H "Authorization: Bearer $devkey" "${V_URL}/admin/api/users")"
v_check "API key is not a console session -> 401" 401 "$code"
v_check "key-as-session error code" unauthorized_admin "$(jq -r .error.code "$EV/key-as-session.json")"

# Revoke: 204, idempotent, then the key is refused as expired/revoked.
code="$(v_api_code DELETE "/apikeys/$kid" "" "$EV/revoke.body")"
v_check "revoke -> 204" 204 "$code"
code="$(v_api_code DELETE "/apikeys/$kid" "" "$EV/revoke-again.body")"
v_check "revoke again is idempotent -> 204" 204 "$code"
code="$(v_api_code DELETE /apikeys/9999 "" "$EV/revoke-unknown.json")"
v_check "revoke unknown key -> 404" 404 "$code"
code="$(curl -s -o "$EV/revoked.json" -w '%{http_code}' -H "Authorization: Bearer $devkey" -H 'Content-Type: application/json' -d "$CHAT" "${V_URL}/v1/chat/completions")"
v_check "revoked key -> 401" 401 "$code"
v_check "revoked key error code" api_key_expired "$(jq -r .error.code "$EV/revoked.json")"

code="$(v_api_code GET "/users/$uid/apikeys" "$EV/keys-after.json")"
v_check "revoked key stays listed" revoked "$(jq -r '.api_keys[0].status' "$EV/keys-after.json")"
if grep -q "$devkey" "$EV/keys-after.json"; then v_fail "key list after revoke leaked plaintext"; else printf 'PASS: key list after revoke has no plaintext\n'; fi

v_finish
