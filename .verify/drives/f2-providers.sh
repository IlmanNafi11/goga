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

# --- ADR-8: connection weight, provider_models CRUD, probe ---
v_check "connection weight defaults to 10" 10 "$(jq -r '.connections[0].weight' "$EV/one.json")"
code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true,\"weight\":25}]}" "$EV/weight.json")"
v_check "update connection weight -> 200" 200 "$code"
v_check "connection weight updated" 25 "$(jq -r '.connections[0].weight' "$EV/weight.json")"
code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true,\"weight\":0}]}" "$EV/weight-bad.json")"
v_check "weight 0 -> 422" 422 "$code"
v_check "weight 0 code" validation_failed "$(jq -r .error.code "$EV/weight-bad.json")"
code="$(v_api_code PUT "/providers/$pid" "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"id\":$cid,\"enabled\":true,\"weight\":10}]}" "$EV/weight-reset.json")"
v_check "weight reset to 10 -> 200" 200 "$code"

code="$(v_api_code POST "/providers/$pid/models" '{"model":"gpt-4o","context_tokens":128000,"input_cost":2.5,"output_cost":10,"cache_read_cost":1.25}' "$EV/model-add.json")"
v_check "add model -> 201" 201 "$code"
v_check "model stored" gpt-4o "$(jq -r .model "$EV/model-add.json")"
v_check "model cost echoed" 2.5 "$(jq -r .input_cost "$EV/model-add.json")"
v_check "model null cost stays null" null "$(jq -r .cache_write_cost "$EV/model-add.json")"
model_id="$(jq -r .id "$EV/model-add.json")"
code="$(v_api_code POST "/providers/$pid/models" '{"model":"GPT-4O"}' "$EV/model-dup.json")"
v_check "duplicate model case-insensitive -> 409" 409 "$code"
v_check "duplicate model code" conflict "$(jq -r .error.code "$EV/model-dup.json")"
code="$(v_api_code GET "/providers/$pid/models?page=1&page_size=10" "" "$EV/models.json")"
v_check "list models -> 200" 200 "$code"
v_check "models total" 1 "$(jq -r .total "$EV/models.json")"
code="$(v_api_code PUT "/providers/$pid/models/$model_id" '{"model":"gpt-4o-mini","cache_write_cost":0}' "$EV/model-update.json")"
v_check "update model -> 200" 200 "$code"
v_check "model renamed" gpt-4o-mini "$(jq -r .model "$EV/model-update.json")"
v_check "model zero cost is real" 0 "$(jq -r .cache_write_cost "$EV/model-update.json")"

code="$(v_api_code POST "/providers/$pid/probe" '{"model":"gpt-4o-mini"}' "$EV/probe.json")"
v_check "probe -> 200" 200 "$code"
v_check "probe ok" true "$(jq -r .ok "$EV/probe.json")"
v_check "probe http_status" 200 "$(jq -r .http_status "$EV/probe.json")"
v_check "probe error_code empty" "" "$(jq -r .error_code "$EV/probe.json")"
if grep -q 'sk-provider-secret' "$EV/probe.json"; then v_fail "probe leaked secret"; else printf 'PASS: probe has no secret\n'; fi
code="$(v_api_code POST "/providers/$pid/probe" '{"model":"no-such-model"}' "$EV/probe-missing.json")"
v_check "probe unknown model -> 404" 404 "$code"
v_check "probe unknown model code" not_found "$(jq -r .error.code "$EV/probe-missing.json")"

code="$(v_api_code DELETE "/providers/$pid/models/$model_id" "" "$EV/model-delete.body")"
v_check "delete model -> 204" 204 "$code"
code="$(v_api_code GET "/providers/$pid/models" "" "$EV/models-after.json")"
v_check "models empty after delete" 0 "$(jq -r .total "$EV/models-after.json")"

# --- delete: 204, second delete 404, provider gone from list ---
# Seed a stale model that the provider will no longer return.
code="$(v_api_code POST "/providers/$pid/models" '{"model":"glm-5.3-flash","context_tokens":128000,"input_cost":2.5}' "$EV/refresh-stale.json")"
v_check "seed stale model -> 201" 201 "$code"

# --- ADR-12: full model refresh (O34) against the stub provider /models ---
code="$(v_api_code POST "/providers/$pid/models/refresh" "" "$EV/refresh.json")"
v_check "refresh -> 200" 200 "$code"
v_check "refresh ok" true "$(jq -r .ok "$EV/refresh.json")"
v_check "refresh added two" 2 "$(jq -r .added "$EV/refresh.json")"
v_check "refresh removed stale" 1 "$(jq -r .removed "$EV/refresh.json")"
v_check "refresh total" 2 "$(jq -r .total "$EV/refresh.json")"
if grep -q 'sk-provider-secret' "$EV/refresh.json"; then v_fail "refresh leaked secret"; else printf 'PASS: refresh has no secret\n'; fi
code="$(v_api_code GET "/providers/$pid/models?page=1&page_size=10" "" "$EV/models-refreshed.json")"
v_check "models after refresh -> 200" 200 "$code"
v_check "models after refresh total" 2 "$(jq -r .total "$EV/models-refreshed.json")"
if jq -e '.models[] | select(.model == "gpt-4o") | .input_cost == null and .context_tokens == null' "$EV/models-refreshed.json" >/dev/null; then printf 'PASS: new model ids start with NULL manual values\n'; else v_fail "refresh did not create NULL manual values"; fi
if jq -e '.models[] | select(.model == "glm-5.3-flash")' "$EV/models-refreshed.json" >/dev/null; then v_fail "stale model still listed"; else printf 'PASS: stale model removed\n'; fi
code="$(v_api_code PUT "/providers/$pid/models/$(jq -r '.models[] | select(.model == "gpt-4o") | .id' "$EV/models-refreshed.json")" '{"model":"gpt-4o","context_tokens":200000,"input_cost":3.5}' "$EV/model-manual.json")"
v_check "set manual values -> 200" 200 "$code"
code="$(v_api_code POST "/providers/$pid/models/refresh" "" "$EV/refresh-again.json")"
v_check "second refresh -> 200" 200 "$code"
v_check "second refresh added" 0 "$(jq -r .added "$EV/refresh-again.json")"
v_check "second refresh removed" 0 "$(jq -r .removed "$EV/refresh-again.json")"
code="$(v_api_code GET "/providers/$pid/models?page=1&page_size=10" "" "$EV/models-manual.json")"
if jq -e '.models[] | select(.model == "gpt-4o") | .input_cost == 3.5 and .context_tokens == 200000' "$EV/models-manual.json" >/dev/null; then printf 'PASS: second refresh kept manual values\n'; else v_fail "second refresh overwrote manual values"; fi
code="$(v_api_code POST "/providers/$pid/models/refresh" "" "$EV/refresh-bad-method.json")"
v_check "refresh GET -> 404" 404 "$(v_api_code GET "/providers/$pid/models/refresh" "" "$EV/refresh-bad-method.json")"
code="$(v_api_code POST "/providers/abc/models/refresh" "" "$EV/refresh-bad-id.json")"
v_check "refresh bad id -> 422" 422 "$code"
code="$(v_api_code POST "/providers/9999/models/refresh" "" "$EV/refresh-unknown.json")"
v_check "refresh unknown provider -> 404" 404 "$code"

code="$(v_api_code DELETE "/providers/$empty_pid" "" "$EV/delete-empty.body")"
v_check "delete provider -> 204" 204 "$code"
code="$(v_api_code DELETE "/providers/$empty_pid" "" "$EV/delete-empty-again.json")"
v_check "delete again -> 404" 404 "$code"
v_check "delete again code" provider_not_found "$(jq -r .error.code "$EV/delete-empty-again.json")"
code="$(v_api_code GET /providers "" "$EV/list-after-delete.json")"
v_check "only the main provider remains" 1 "$(jq '.providers | length' "$EV/list-after-delete.json")"

v_finish
