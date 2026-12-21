#!/usr/bin/env bash
# Drive: F2 provider registry from the console.
# User path: an admin saves a provider with one connection secret, lists it
# back (prefix only, never the secret), and the gateway can then use it.
# Precondition: launched instance, admin cookie in $V_JAR (F1); a stub
# provider port in $V_STUB_PORT.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f2-providers")"

base="http://localhost:${V_STUB_PORT}/v1"
v_api PUT /providers/0 "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"api_key\":\"sk-provider-secret-123456\",\"enabled\":true}]}" >"$EV/create.json"
v_check "provider created" stub "$(jq -r .name "$EV/create.json")"
v_check "connection secret not echoed" null "$(jq -r '.connections[0].api_key // null' "$EV/create.json")"
pid="$(jq -r .id "$EV/create.json")"
cid="$(jq -r '.connections[0].id' "$EV/create.json")"

v_api GET /providers >"$EV/list.json"
v_check "provider listed" 1 "$(jq '.providers | length' "$EV/list.json")"
v_check "connection prefix shown" sk-provider- "$(jq -r '.providers[0].connections[0].api_key_prefix' "$EV/list.json")"
if grep -q 'sk-provider-secret' "$EV/list.json"; then v_fail "full secret leaked in provider list"; else printf 'PASS: provider list has no full secret\n'; fi

v_api GET "/providers/$pid" >"$EV/one.json"
v_check "one provider read back" stub "$(jq -r .name "$EV/one.json")"

# Update with an empty api_key: the secret is kept (same prefix), only enabled changes.
v_api PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true}]}" >"$EV/update.json"
v_check "empty api_key keeps the secret" sk-provider- "$(jq -r '.connections[0].api_key_prefix' "$EV/update.json")"

# A non-local cleartext base_url violates the schema rule (https or localhost).
v_api PUT /providers/0 '{"name":"bad","base_url":"http://example.com/v1","connections":[{"api_key":"sk-another-secret-123456","enabled":true}]}' >"$EV/bad-url.json"
v_check "cleartext non-local base_url -> 422" validation_failed "$(jq -r .error.code "$EV/bad-url.json")"

# Unknown provider on read: 404.
v_api GET /providers/9999 >"$EV/unknown.json"
v_check "unknown provider -> 404" provider_not_found "$(jq -r .error.code "$EV/unknown.json")"

v_finish
