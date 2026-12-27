#!/usr/bin/env bash
# Drive: F8 virtual keys (ADR-10, O26-O30 + O1/O25 enforcement).
# User path: an admin creates a scoped, limited virtual key (scope = provider
# model, no expiry, allowed IPs); a client lists /v1/models and sees only the
# granted model; chat to an ungranted model is 403 model_not_allowed with a
# log row; a request-rate-limited key gets 429 rate_limited on the next call;
# the admin updates the key (swap scope, remove IP allowlist), chats through
# the granted rule, then revokes the key and the client is refused with 401.
# Precondition: launched instance, admin cookie in $V_JAR (F1), stub provider
# in $V_STUB_PORT with provider "stub" enabled (F2).
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f8-virtual-keys")"

# --- use the existing stub provider and two of its models ---
v_api GET /providers >"$EV/providers.json"
pid="$(jq -r '.providers[0].id' "$EV/providers.json")"
code="$(v_api_code POST "/providers/$pid/models" '{"model":"vk-model-a"}' "$EV/model-a.json")"
v_check "vk model a added -> 201" 201 "$code"
mid_a="$(jq -r .id "$EV/model-a.json")"
code="$(v_api_code POST "/providers/$pid/models" '{"model":"vk-model-b"}' "$EV/model-b.json")"
v_check "vk model b added -> 201" 201 "$code"
mid_b="$(jq -r .id "$EV/model-b.json")"

# A routing rule on vk-model-a.
code="$(v_api_code POST /routing-rules "{\"identifier\":\"vk-rule\",\"target\":{\"provider_id\":$pid,\"model\":\"vk-model-a\"},\"fallbacks\":[]}" "$EV/rule.json")"
v_check "vk rule created -> 201" 201 "$code"
rule_id="$(jq -r .id "$EV/rule.json")"

# --- O27 create key 1: rule grant only, allowed IPs excludes loopback ---
code="$(v_api_code POST /virtual-keys "{\"name\":\"vk-one\",\"expires_at\":null,\"scope\":{\"provider_models\":[],\"routing_rules\":[$rule_id]},\"limits\":{\"max_tokens\":null,\"max_tokens_period\":null,\"max_requests\":null,\"max_requests_period\":null,\"max_ips\":null,\"max_ips_period\":null},\"allowed_ips\":[\"203.0.113.0/24\"]}" "$EV/key1.json")"
v_check "create virtual key 1 -> 201" 201 "$code"
key1="$(jq -r .api_key "$EV/key1.json")"
kid1="$(jq -r .id "$EV/key1.json")"
v_check "key 1 plaintext prefix" sk-goga "${key1:0:7}"
v_check "key 1 name" vk-one "$(jq -r .name "$EV/key1.json")"
v_check "key 1 expires_at null (Never)" null "$(jq -r .expires_at "$EV/key1.json")"
v_check "key 1 scope rule identifier" vk-rule "$(jq -r '.scope.routing_rules[0].identifier' "$EV/key1.json")"
v_check "key 1 allowed IPs" 203.0.113.0/24 "$(jq -r '.allowed_ips[0]' "$EV/key1.json")"

# --- O27 create key 2: model grant, 2 requests/min, all IPs ---
code="$(v_api_code POST /virtual-keys "{\"name\":\"vk-two\",\"expires_at\":null,\"scope\":{\"provider_models\":[{\"provider_id\":$pid,\"model\":\"vk-model-b\"}],\"routing_rules\":[]},\"limits\":{\"max_tokens\":null,\"max_tokens_period\":null,\"max_requests\":2,\"max_requests_period\":\"1m\",\"max_ips\":null,\"max_ips_period\":null},\"allowed_ips\":[]}" "$EV/key2.json")"
v_check "create virtual key 2 -> 201" 201 "$code"
key2="$(jq -r .api_key "$EV/key2.json")"
kid2="$(jq -r .id "$EV/key2.json")"
v_check "key 2 scope model" vk-model-b "$(jq -r '.scope.models[0].model' "$EV/key2.json")"

# --- O26 list: both created keys present, ordered id asc, no plaintext ---
# (The list contains every api_keys row: legacy O5 keys from earlier drives
# are unrestricted legacy keys, and the two virtual keys created above.)
v_api GET '/virtual-keys?page=1&page_size=100' >"$EV/list.json"
v_check "list has key 1" 1 "$(jq --argjson id "$kid1" '[.virtual_keys[] | select(.id == $id)] | length' "$EV/list.json")"
v_check "list has key 2" 1 "$(jq --argjson id "$kid2" '[.virtual_keys[] | select(.id == $id)] | length' "$EV/list.json")"
v_check "list ordered id asc" sorted "$(jq -r '[.virtual_keys[].id] == ([.virtual_keys[].id] | sort) | if . then "sorted" else "unsorted" end' "$EV/list.json")"
v_check "list has key 1 name" vk-one "$(jq -r --argjson id "$kid1" '.virtual_keys[] | select(.id == $id) | .name' "$EV/list.json")"
if grep -q "$key1" "$EV/list.json" || grep -q "$key2" "$EV/list.json"; then
  v_fail "virtual key list leaked plaintext"
else
  printf 'PASS: virtual key list has no plaintext\n'
fi
code="$(v_api_code GET "/virtual-keys/$kid2" "" "$EV/key2-get.json")"
v_check "get virtual key -> 200" 200 "$code"
v_check "get key 2 name" vk-two "$(jq -r .name "$EV/key2-get.json")"
v_check "key 2 limits max_requests" 2 "$(jq -r '.limits.max_requests' "$EV/key2-get.json")"

# --- key 1 from loopback: allowed IPs rejects -> 403 ip_not_allowed ---
REQ_A='{"model":"vk-model-a","messages":[{"role":"user","content":"hi"}]}'
code="$(curl -s -o "$EV/ip-denied.json" -w '%{http_code}' -H "Authorization: Bearer $key1" -H 'Content-Type: application/json' -d "$REQ_A" "${V_URL}/v1/chat/completions")"
v_check "key 1 from disallowed IP -> 403" 403 "$code"
v_check "key 1 disallowed IP code" ip_not_allowed "$(jq -r .error.code "$EV/ip-denied.json")"

# --- key 2: /v1/models filtered to the granted model ---
code="$(curl -s -o "$EV/models.json" -w '%{http_code}' -H "Authorization: Bearer $key2" "${V_URL}/v1/models")"
v_check "key 2 GET /v1/models -> 200" 200 "$code"
v_check "key 2 /v1/models only granted model" 1 "$(jq '.data | length' "$EV/models.json")"
v_check "key 2 /v1/models model id" vk-model-b "$(jq -r '.data[0].id' "$EV/models.json")"

# --- key 2: granted model 200, ungranted model 403 model_not_allowed, third 429 ---
REQ_B='{"model":"vk-model-b","messages":[{"role":"user","content":"hi"}]}'
code="$(curl -s -o "$EV/chat-b.json" -w '%{http_code}' -H "Authorization: Bearer $key2" -H 'Content-Type: application/json' -d "$REQ_B" "${V_URL}/v1/chat/completions")"
v_check "key 2 granted model -> 200" 200 "$code"
v_check "key 2 granted model content" Halo! "$(jq -r '.choices[0].message.content' "$EV/chat-b.json")"
code="$(curl -s -o "$EV/scope-denied.json" -w '%{http_code}' -H "Authorization: Bearer $key2" -H 'Content-Type: application/json' -d "$REQ_A" "${V_URL}/v1/chat/completions")"
v_check "key 2 ungranted model -> 403" 403 "$code"
v_check "key 2 ungranted model code" model_not_allowed "$(jq -r .error.code "$EV/scope-denied.json")"
code="$(curl -s -o "$EV/rate-limited.json" -w '%{http_code}' -H "Authorization: Bearer $key2" -H 'Content-Type: application/json' -d "$REQ_B" "${V_URL}/v1/chat/completions")"
v_check "key 2 third request -> 429" 429 "$code"
v_check "key 2 rate limit code" rate_limited "$(jq -r .error.code "$EV/rate-limited.json")"

# --- O29 update key 1: drop the IP allowlist, keep the rule grant ---
code="$(v_api_code PUT "/virtual-keys/$kid1" "{\"name\":\"vk-one-v2\",\"expires_at\":null,\"scope\":{\"provider_models\":[],\"routing_rules\":[$rule_id]},\"limits\":{\"max_tokens\":null,\"max_tokens_period\":null,\"max_requests\":null,\"max_requests_period\":null,\"max_ips\":null,\"max_ips_period\":null},\"allowed_ips\":[]}" "$EV/key1-updated.json")"
v_check "update virtual key 1 -> 200" 200 "$code"
v_check "updated key 1 name" vk-one-v2 "$(jq -r .name "$EV/key1-updated.json")"
v_check "updated key 1 allowed_ips empty" 0 "$(jq '.allowed_ips | length' "$EV/key1-updated.json")"
if grep -q "$key1" "$EV/key1-updated.json"; then v_fail "update leaked plaintext"; else printf 'PASS: update has no plaintext\n'; fi

REQ_RULE='{"model":"vk-rule","messages":[{"role":"user","content":"hi"}]}'
code="$(curl -s -o "$EV/chat-rule.json" -w '%{http_code}' -H "Authorization: Bearer $key1" -H 'Content-Type: application/json' -d "$REQ_RULE" "${V_URL}/v1/chat/completions")"
v_check "key 1 granted rule chat -> 200" 200 "$code"
v_check "key 1 rule chat content" Halo! "$(jq -r '.choices[0].message.content' "$EV/chat-rule.json")"

# --- O30 revoke key 2: 204 twice, then 401 api_key_expired; update revoked -> 422 ---
code="$(v_api_code DELETE "/virtual-keys/$kid2" "" "$EV/key2-delete.body")"
v_check "delete virtual key 2 -> 204" 204 "$code"
code="$(v_api_code DELETE "/virtual-keys/$kid2" "" "$EV/key2-delete-again.body")"
v_check "delete virtual key 2 again -> 204" 204 "$code"
code="$(curl -s -o "$EV/revoked-chat.json" -w '%{http_code}' -H "Authorization: Bearer $key2" -H 'Content-Type: application/json' -d "$REQ_B" "${V_URL}/v1/chat/completions")"
v_check "revoked virtual key chat -> 401" 401 "$code"
v_check "revoked virtual key code" api_key_expired "$(jq -r .error.code "$EV/revoked-chat.json")"
code="$(v_api_code PUT "/virtual-keys/$kid2" "{\"name\":\"nope\",\"expires_at\":null,\"scope\":{\"provider_models\":[{\"provider_id\":$pid,\"model\":\"vk-model-b\"}],\"routing_rules\":[]},\"limits\":{\"max_tokens\":null,\"max_tokens_period\":null,\"max_requests\":null,\"max_requests_period\":null,\"max_ips\":null,\"max_ips_period\":null},\"allowed_ips\":[]}" "$EV/key2-update-revoked.json")"
v_check "update revoked key -> 422" 422 "$code"
v_check "update revoked key code" validation_failed "$(jq -r .error.code "$EV/key2-update-revoked.json")"

# --- rejections wrote request_log rows without provider/connection ---
deadline=$((SECONDS + 5))
while [ "$SECONDS" -lt "$deadline" ]; do
  v_api GET '/logs?limit=100' >"$EV/logs.json"
  n="$(jq '[.rows[] | select(.error_code == "ip_not_allowed" or .error_code == "model_not_allowed" or .error_code == "rate_limited")] | length' "$EV/logs.json")"
  [ "$n" -ge 3 ] && break
  sleep 0.1
done
v_check "rejection codes logged" 3 "$(jq '[.rows[] | select(.error_code == "ip_not_allowed" or .error_code == "model_not_allowed" or .error_code == "rate_limited") | .error_code] | unique | length' "$EV/logs.json")"
v_check "rejection rows have no provider" 0 "$(jq '[.rows[] | select(.error_code == "ip_not_allowed" or .error_code == "model_not_allowed" or .error_code == "rate_limited") | select(.provider_id != null or .connection_id != null)] | length' "$EV/logs.json")"

# --- cleanup the models/rule added for this drive ---
v_api_code DELETE "/virtual-keys/$kid1" "" "$EV/key1-delete.body" >/dev/null
v_api_code DELETE "/routing-rules/$rule_id" "" "$EV/rule-delete.body" >/dev/null
v_api_code DELETE "/providers/$pid/models/$mid_a" "" "$EV/model-a-delete.body" >/dev/null
v_api_code DELETE "/providers/$pid/models/$mid_b" "" "$EV/model-b-delete.body" >/dev/null

v_finish
