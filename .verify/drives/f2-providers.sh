#!/usr/bin/env bash
# Drive: F2 provider registry from the console (O7 create/update/read, O13 delete,
# enabled toggle, conflicts, validation).
# User path: an admin saves a provider, sees prefix-only keys, can disable it
# (traffic stops), re-enable it, and delete it; creating empty providers and
# duplicate names/secrets is refused or accepted exactly as documented.
# Precondition: launched instance, admin cookie in $V_JAR (F1); stub provider
# port in $V_STUB_PORT. Leaves provider "stub" enabled with one connection for
# F3/F4/F5/F6.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f2-providers")"
base="http://localhost:${V_STUB_PORT}/v1"
CHAT='{"model":"m","messages":[{"role":"user","content":"hi"}]}'

# --- create main provider with one connection secret ---
code="$(v_api_code PUT /providers/0 "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"api_key\":\"sk-provider-secret-123456\",\"enabled\":true}]}" "$EV/create.json")"
v_check "provider created -> 200" 200 "$code"
v_check "provider created" stub "$(jq -r .name "$EV/create.json")"
v_check "provider enabled by default" true "$(jq -r .enabled "$EV/create.json")"
v_check "connection secret not echoed" null "$(jq -r '.connections[0].api_key // null' "$EV/create.json")"
pid="$(jq -r .id "$EV/create.json")"
cid="$(jq -r '.connections[0].id' "$EV/create.json")"

code="$(v_api_code GET /providers "" "$EV/list.json")"
v_check "provider list -> 200" 200 "$code"
v_check "provider listed" 1 "$(jq '.providers | length' "$EV/list.json")"
v_check "connection prefix shown" sk-provider- "$(jq -r '.providers[0].connections[0].api_key_prefix' "$EV/list.json")"
if grep -q 'sk-provider-secret' "$EV/list.json"; then v_fail "full secret leaked in provider list"; else printf 'PASS: provider list has no full secret\n'; fi

code="$(v_api_code GET "/providers/$pid" "" "$EV/one.json")"
v_check "one provider read back -> 200" 200 "$code"
v_check "one provider read back" stub "$(jq -r .name "$EV/one.json")"

# Update with an empty api_key: the stored secret is kept (same prefix).
code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true}]}" "$EV/update.json")"
v_check "update without api_key -> 200" 200 "$code"
v_check "empty api_key keeps the secret" sk-provider- "$(jq -r '.connections[0].api_key_prefix' "$EV/update.json")"

# --- a provider can be created without keys, then get one later ---
code="$(v_api_code PUT /providers/0 "{\"name\":\"stub-empty\",\"base_url\":\"$base\",\"connections\":[]}" "$EV/create-empty.json")"
v_check "provider created without connections -> 200" 200 "$code"
v_check "empty connections is [] not null" 0 "$(jq '.connections | length' "$EV/create-empty.json")"
v_check "created empty provider is enabled" true "$(jq -r .enabled "$EV/create-empty.json")"
empty_pid="$(jq -r .id "$EV/create-empty.json")"

# A new connection without api_key is refused; the provider is unchanged.
code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true},{\"enabled\":true}]}" "$EV/new-conn-no-key.json")"
v_check "new connection without api_key -> 422" 422 "$code"
v_check "new connection without api_key code" validation_failed "$(jq -r .error.code "$EV/new-conn-no-key.json")"

# --- validation and conflicts ---
code="$(v_api_code PUT /providers/0 '{"name":"bad","base_url":"http://example.com/v1","connections":[{"api_key":"sk-another-secret-123456","enabled":true}]}' "$EV/bad-url.json")"
v_check "cleartext non-local base_url -> 422" 422 "$code"
v_check "cleartext non-local base_url code" validation_failed "$(jq -r .error.code "$EV/bad-url.json")"

code="$(v_api_code PUT /providers/0 "{\"name\":\"STUB\",\"base_url\":\"$base\",\"connections\":[{\"api_key\":\"sk-other-unique-123456\",\"enabled\":true}]}" "$EV/dup-name.json")"
v_check "duplicate provider name (case-insensitive) -> 409" 409 "$code"
v_check "duplicate provider name code" conflict "$(jq -r .error.code "$EV/dup-name.json")"

code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true},{\"api_key\":\"sk-provider-secret-123456\",\"enabled\":true}]}" "$EV/dup-secret.json")"
v_check "duplicate secret within provider -> 409" 409 "$code"
v_check "duplicate secret code" conflict "$(jq -r .error.code "$EV/dup-secret.json")"

code="$(v_api_code GET /providers/abc "" "$EV/bad-id.json")"
v_check "non-numeric provider id -> 422" 422 "$code"
v_check "non-numeric provider id code" validation_failed "$(jq -r .error.code "$EV/bad-id.json")"

code="$(v_api_code GET /providers/9999 "" "$EV/unknown.json")"
v_check "unknown provider -> 404" 404 "$code"
v_check "unknown provider code" provider_not_found "$(jq -r .error.code "$EV/unknown.json")"

# --- user key for checking the proxy snapshot while toggling enabled ---
code="$(v_api_code POST /users '{"email":"provider-probe@example.com","name":"Probe"}' "$EV/probe-user.json")"
v_check "probe user created -> 201" 201 "$code"
puid="$(jq -r .id "$EV/probe-user.json")"
exp="$(date -u -d '+1 day' +%Y-%m-%dT%H:%M:%SZ)"
code="$(v_api_code POST "/users/$puid/apikeys" "{\"expires_at\":\"$exp\"}" "$EV/probe-key.json")"
v_check "probe key issued -> 201" 201 "$code"
probe_key="$(jq -r .api_key "$EV/probe-key.json")"

# --- disable provider -> snapshot excludes it -> proxy says 503 ---
code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"enabled\":false,\"connections\":[{\"id\":$cid,\"enabled\":true}]}" "$EV/disabled.json")"
v_check "disable provider -> 200" 200 "$code"
v_check "provider enabled=false" false "$(jq -r .enabled "$EV/disabled.json")"
code="$(curl -s -o "$EV/chat-disabled.json" -w '%{http_code}' -H "Authorization: Bearer $probe_key" -H 'Content-Type: application/json' -d "$CHAT" "${V_URL}/v1/chat/completions")"
v_check "disabled provider -> proxy 503" 503 "$code"
v_check "disabled provider code" no_provider_configured "$(jq -r .error.code "$EV/chat-disabled.json")"

# Re-enable with enabled omitted: O7 default is true; proxy works again.
code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true}]}" "$EV/reenabled.json")"
v_check "re-enable (enabled omitted) -> 200" 200 "$code"
v_check "omitted enabled defaults to true" true "$(jq -r .enabled "$EV/reenabled.json")"
code="$(curl -s -o "$EV/chat-enabled.json" -w '%{http_code}' -H "Authorization: Bearer $probe_key" -H 'Content-Type: application/json' -d "$CHAT" "${V_URL}/v1/chat/completions")"
v_check "re-enabled provider -> proxy 200" 200 "$code"

# --- delete: 204, second delete 404, provider gone from list ---
code="$(v_api_code DELETE "/providers/$empty_pid" "" "$EV/delete-empty.body")"
v_check "delete provider -> 204" 204 "$code"
code="$(v_api_code DELETE "/providers/$empty_pid" "" "$EV/delete-empty-again.json")"
v_check "delete again -> 404" 404 "$code"
v_check "delete again code" provider_not_found "$(jq -r .error.code "$EV/delete-empty-again.json")"
code="$(v_api_code GET /providers "" "$EV/list-after-delete.json")"
v_check "only the main provider remains" 1 "$(jq '.providers | length' "$EV/list-after-delete.json")"

v_finish
