#!/usr/bin/env bash
# Drive: F7 routing rules (ADR-9, O19-O24 + O25).
# User path: an admin creates a routing rule (target + fallback) over their
# providers' models; a client lists it in GET /v1/models and calls it as
# `model`; when the target fails the gateway falls back to the next hop, and
# the request log row records the rule id and the resolved model. The admin
# probes the rule (O24), edits it (O22) and deletes it (O23).
# Precondition: launched instance, admin cookie in $V_JAR (F1), stub provider
# in $V_STUB_PORT with provider "stub" enabled (F2).
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f7-routing-rules")"
REQ='{"model":"fast-chat","messages":[{"role":"user","content":"hi"}]}'

# --- admin setup: a user/key for the client side ---
code="$(v_api_code POST /users '{"email":"routing@example.com","name":"Routing"}' "$EV/user.json")"
v_check "routing user created -> 201" 201 "$code"
uid="$(jq -r .id "$EV/user.json")"
exp="$(date -u -d '+1 day' +%Y-%m-%dT%H:%M:%SZ)"
code="$(v_api_code POST "/users/$uid/apikeys" "{\"expires_at\":\"$exp\"}" "$EV/key.json")"
v_check "routing key issued -> 201" 201 "$code"
KEY="$(jq -r .api_key "$EV/key.json")"
[ -n "$KEY" ] && [ "$KEY" != null ] || { v_log "no routing user key issued"; exit 1; }

# --- use the existing stub provider (provider id 1) and its model gpt-4o-mini ---
v_api GET /providers >"$EV/providers.json"
pid="$(jq -r '.providers[0].id' "$EV/providers.json")"
code="$(v_api_code POST "/providers/$pid/models" '{"model":"routing-model-a"}' "$EV/model-a.json")"
v_check "target model added -> 201" 201 "$code"
code="$(v_api_code POST "/providers/$pid/models" '{"model":"routing-model-b"}' "$EV/model-b.json")"
v_check "fallback model added -> 201" 201 "$code"
mid_a="$(jq -r .id "$EV/model-a.json")"
mid_b="$(jq -r .id "$EV/model-b.json")"

# --- O20 create rule: target + one fallback on the same provider ---
code="$(v_api_code POST /routing-rules "{\"identifier\":\"fast-chat\",\"target\":{\"provider_id\":$pid,\"model\":\"routing-model-a\"},\"fallbacks\":[{\"provider_id\":$pid,\"model\":\"routing-model-b\"}]}" "$EV/rule-created.json")"
v_check "create routing rule -> 201" 201 "$code"
v_check "rule identifier" fast-chat "$(jq -r .identifier "$EV/rule-created.json")"
v_check "rule target model" routing-model-a "$(jq -r .target.model "$EV/rule-created.json")"
v_check "rule fallback model" routing-model-b "$(jq -r '.fallbacks[0].model' "$EV/rule-created.json")"
v_check "rule fallbacks is array" array "$(jq -r '.fallbacks | type' "$EV/rule-created.json")"
rule_id="$(jq -r .id "$EV/rule-created.json")"

# Duplicate identifier -> 409 conflict.
code="$(v_api_code POST /routing-rules "{\"identifier\":\"fast-chat\",\"target\":{\"provider_id\":$pid,\"model\":\"routing-model-a\"},\"fallbacks\":[]}" "$EV/rule-dup.json")"
v_check "duplicate rule identifier -> 409" 409 "$code"
v_check "duplicate rule code" conflict "$(jq -r .error.code "$EV/rule-dup.json")"

# Invalid identifier / unknown model -> 422; unknown provider -> 404.
code="$(v_api_code POST /routing-rules "{\"identifier\":\"Bad Identifier\",\"target\":{\"provider_id\":$pid,\"model\":\"routing-model-a\"},\"fallbacks\":[]}" "$EV/rule-bad-id.json")"
v_check "invalid identifier -> 422" 422 "$code"
code="$(v_api_code POST /routing-rules "{\"identifier\":\"bad-model\",\"target\":{\"provider_id\":$pid,\"model\":\"nope\"},\"fallbacks\":[]}" "$EV/rule-bad-model.json")"
v_check "unknown model -> 422" 422 "$code"
code="$(v_api_code POST /routing-rules "{\"identifier\":\"missing-provider\",\"target\":{\"provider_id\":99999,\"model\":\"routing-model-a\"},\"fallbacks\":[]}" "$EV/rule-bad-provider.json")"
v_check "unknown provider -> 404" 404 "$code"
v_check "unknown provider code" provider_not_found "$(jq -r .error.code "$EV/rule-bad-provider.json")"

# --- O19 list with pagination and O21 get ---
v_api GET '/routing-rules?page=1&page_size=10' >"$EV/rules.json"
v_check "list rules total" 1 "$(jq -r .total "$EV/rules.json")"
v_check "list rules page" 1 "$(jq -r .page "$EV/rules.json")"
v_check "list rules has rule" fast-chat "$(jq -r '.rules[0].identifier' "$EV/rules.json")"
code="$(v_api_code GET "/routing-rules/$rule_id" "" "$EV/rule-get.json")"
v_check "get rule -> 200" 200 "$code"
v_check "get rule target" routing-model-a "$(jq -r .target.model "$EV/rule-get.json")"

# --- O25 GET /v1/models lists the rule identifier and registered models ---
code="$(curl -s -o "$EV/models.json" -w '%{http_code}' -H "Authorization: Bearer $KEY" "${V_URL}/v1/models")"
v_check "GET /v1/models -> 200" 200 "$code"
v_check "GET /v1/models object list" list "$(jq -r .object "$EV/models.json")"
v_check "GET /v1/models includes rule identifier" fast-chat "$(jq -r '.data[] | select(.id=="fast-chat") | .id' "$EV/models.json")"
v_check "GET /v1/models includes provider model" routing-model-a "$(jq -r '.data[] | select(.id=="routing-model-a") | .id' "$EV/models.json")"
code="$(curl -s -o "$EV/models-no-key.json" -w '%{http_code}' "${V_URL}/v1/models")"
v_check "GET /v1/models without key -> 401" 401 "$code"
v_check "GET /v1/models without key code" invalid_api_key "$(jq -r .error.code "$EV/models-no-key.json")"
code="$(curl -s -o "$EV/models-post.json" -w '%{http_code}' -X POST -H "Authorization: Bearer $KEY" "${V_URL}/v1/models")"
v_check "POST /v1/models -> 405" 405 "$code"

# --- chat via the rule identifier: target answers 200 ---
code="$(curl -s -o "$EV/chat.json" -w '%{http_code}' -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -d "$REQ" "${V_URL}/v1/chat/completions")"
v_check "chat via rule identifier -> 200" 200 "$code"
v_check "chat via rule identifier content" Halo! "$(jq -r '.choices[0].message.content' "$EV/chat.json")"

# The log row: model = identifier, routing_rule_id set, resolved_model = target model.
deadline=$((SECONDS + 5))
while [ "$SECONDS" -lt "$deadline" ]; do
  v_api GET '/logs?model=fast-chat&limit=50' >"$EV/rule-logs.json"
  [ "$(jq -r '.rows | length' "$EV/rule-logs.json")" -ge 1 ] && break
  sleep 0.1
done
v_check "rule chat logged exactly once" 1 "$(jq -r '.rows | length' "$EV/rule-logs.json")"
v_check "log model is rule identifier" fast-chat "$(jq -r '.rows[0].model' "$EV/rule-logs.json")"
v_check "log routing_rule_id" "$rule_id" "$(jq -r '.rows[0].routing_rule_id' "$EV/rule-logs.json")"
v_check "log resolved_model" routing-model-a "$(jq -r '.rows[0].resolved_model' "$EV/rule-logs.json")"

# --- O24 probe the rule: first hop answers -> ok true, answered hop 0 ---
code="$(v_api_code POST "/routing-rules/$rule_id/probe" "" "$EV/probe.json")"
v_check "rule probe -> 200" 200 "$code"
v_check "rule probe ok" true "$(jq -r .ok "$EV/probe.json")"
v_check "rule probe answered hop" 0 "$(jq -r '.answered.hop' "$EV/probe.json")"
v_check "rule probe hops length" 1 "$(jq -r '.hops | length' "$EV/probe.json")"
if grep -q 'sk-provider-secret' "$EV/probe.json"; then v_fail "rule probe leaked provider secret"; else printf 'PASS: rule probe has no secret\n'; fi

# --- O22 update: point target at routing-model-b, no fallbacks ---
code="$(v_api_code PUT "/routing-rules/$rule_id" "{\"identifier\":\"fast-chat\",\"target\":{\"provider_id\":$pid,\"model\":\"routing-model-b\"},\"fallbacks\":[]}" "$EV/rule-updated.json")"
v_check "update rule -> 200" 200 "$code"
v_check "updated target model" routing-model-b "$(jq -r .target.model "$EV/rule-updated.json")"
v_check "updated fallbacks empty" 0 "$(jq -r '.fallbacks | length' "$EV/rule-updated.json")"

# --- O23 delete -> 204, then 404; rule gone from /v1/models ---
code="$(v_api_code DELETE "/routing-rules/$rule_id" "" "$EV/rule-delete.body")"
v_check "delete rule -> 204" 204 "$code"
code="$(v_api_code DELETE "/routing-rules/$rule_id" "" "$EV/rule-delete-again.json")"
v_check "delete rule again -> 404" 404 "$code"
v_check "delete rule again code" not_found "$(jq -r .error.code "$EV/rule-delete-again.json")"
curl -s -H "Authorization: Bearer $KEY" "${V_URL}/v1/models" >"$EV/models-after.json"
v_check "deleted rule gone from /v1/models" 0 "$(jq '[.data[] | select(.id=="fast-chat")] | length' "$EV/models-after.json")"

# --- cleanup the models added for this drive so later drives see the stub's state ---
v_api_code DELETE "/providers/$pid/models/$mid_a" "" "$EV/model-a-delete.body" >/dev/null
v_api_code DELETE "/providers/$pid/models/$mid_b" "" "$EV/model-b-delete.body" >/dev/null

v_finish
