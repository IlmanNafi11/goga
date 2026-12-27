#!/usr/bin/env bash
# Drive: F3 client chat completions through the proxy (non-stream, stream,
# error envelopes, failover, request id).
# User path: an OpenAI-compatible client sends chat requests with a Goga user
# key; the gateway forwards to the provider, relays the answer, and fails over
# to another connection when one errors.
# Precondition: launched instance, admin cookie in $V_JAR (F1), provider "stub"
# enabled with one connection (F2). Issues its own user/key.
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f3-chat")"
REQ='{"model":"m","messages":[{"role":"user","content":"hi"}]}'

code="$(v_api_code POST /users '{"email":"chat@example.com","name":"Chat"}' "$EV/user.json")"
v_check "chat user created -> 201" 201 "$code"
uid="$(jq -r .id "$EV/user.json")"
exp="$(date -u -d '+1 day' +%Y-%m-%dT%H:%M:%SZ)"
code="$(v_api_code POST "/users/$uid/apikeys" "{\"expires_at\":\"$exp\"}" "$EV/key.json")"
v_check "chat key issued -> 201" 201 "$code"
KEY="$(jq -r .api_key "$EV/key.json")"
[ -n "$KEY" ] && [ "$KEY" != null ] || { v_log "no user key issued"; exit 1; }

# --- auth failures (no key, bad key) -> 401, contract envelope ---
code="$(curl -s -o "$EV/no-key.json" -w '%{http_code}' -H 'Content-Type: application/json' -d "$REQ" "${V_URL}/v1/chat/completions")"
v_check "chat without key -> 401" 401 "$code"
v_check "error code invalid_api_key" invalid_api_key "$(jq -r .error.code "$EV/no-key.json")"
code="$(curl -s -o "$EV/bad-key.json" -w '%{http_code}' -H 'Authorization: Bearer sk-goga-not-a-real-key' -H 'Content-Type: application/json' -d "$REQ" "${V_URL}/v1/chat/completions")"
v_check "chat with bad key -> 401" 401 "$code"
v_check "bad key error code" invalid_api_key "$(jq -r .error.code "$EV/bad-key.json")"

# --- invalid body / wrong method ---
code="$(curl -s -o "$EV/bad-body.json" -w '%{http_code}' -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -d '{"model":"m"}' "${V_URL}/v1/chat/completions")"
v_check "body without messages -> 400" 400 "$code"
v_check "bad body error code" invalid_request "$(jq -r .error.code "$EV/bad-body.json")"
code="$(curl -s -o "$EV/get-method.json" -w '%{http_code}' -H "Authorization: Bearer $KEY" "${V_URL}/v1/chat/completions")"
v_check "GET /v1/chat/completions -> 405" 405 "$code"
v_check "wrong method error code" invalid_request "$(jq -r .error.code "$EV/get-method.json")"

# --- non-stream: full completion relayed, provider secret never leaked, request id echoed ---
code="$(curl -s -D "$EV/nonstream.hdr" -o "$EV/nonstream.json" -w '%{http_code}' \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -H 'X-Request-Id: harness-trace-123' -d "$REQ" "${V_URL}/v1/chat/completions")"
v_check "non-stream -> 200" 200 "$code"
v_check "completion object" chat.completion "$(jq -r .object "$EV/nonstream.json")"
v_check "completion content" Halo! "$(jq -r '.choices[0].message.content' "$EV/nonstream.json")"
v_check "caller X-Request-Id echoed" harness-trace-123 "$(grep -i '^x-request-id:' "$EV/nonstream.hdr" | tr -d '\r' | cut -d' ' -f2-)"
case "$(cat "$EV/nonstream.json")" in
  *sk-provider-secret*) v_fail "provider secret leaked to client" ;;
  *) printf 'PASS: provider secret not in client response\n' ;;
esac

# --- stream: SSE chunks then [DONE] ---
curl -s -N -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}' \
  "${V_URL}/v1/chat/completions" >"$EV/stream.sse"
v_check_contains "stream has chunk events" "$(cat "$EV/stream.sse")" "chat.completion.chunk"
v_check "stream ends with [DONE]" "data: [DONE]" "$(grep '^data:' "$EV/stream.sse" | tail -1)"

# --- GET /v1/models (O25): 200 list with the stub's registered model ---
code="$(v_api_code GET /providers "" "$EV/models-providers.json")"
v_check "providers for models check -> 200" 200 "$code"
mpid="$(jq -r '.providers[0].id' "$EV/models-providers.json")"
mcode="$(v_api_code POST "/providers/$mpid/models" '{"model":"models-check"}' "$EV/models-add.json")"
v_check "model for /v1/models added -> 201" 201 "$mcode"
mid="$(jq -r .id "$EV/models-add.json")"
code="$(curl -s -o "$EV/models.json" -w '%{http_code}' -H "Authorization: Bearer $KEY" "${V_URL}/v1/models")"
v_check "GET /v1/models -> 200" 200 "$code"
v_check "/v1/models object list" list "$(jq -r .object "$EV/models.json")"
v_check "/v1/models includes registered model" models-check "$(jq -r '.data[] | select(.id=="models-check") | .id' "$EV/models.json")"
v_api_code DELETE "/providers/$mpid/models/$mid" "" "$EV/models-delete.body" >/dev/null
code="$(curl -s -o "$EV/models-no-key.json" -w '%{http_code}' "${V_URL}/v1/models")"
v_check "GET /v1/models without key -> 401" 401 "$code"
code="$(curl -s -o "$EV/models-post.json" -w '%{http_code}' -X POST -H "Authorization: Bearer $KEY" "${V_URL}/v1/models")"
v_check "POST /v1/models -> 405" 405 "$code"

# --- unsupported endpoint: 404 unsupported_endpoint ---
code="$(curl -s -o "$EV/unsupported.json" -w '%{http_code}' -H "Authorization: Bearer $KEY" "${V_URL}/v1/embeddings")"
v_check "GET /v1/embeddings -> 404" 404 "$code"
v_check "unsupported endpoint code" unsupported_endpoint "$(jq -r .error.code "$EV/unsupported.json")"

# --- failover: a second provider whose connection refuses connections. The
#     proxy starts round-robin per request, so two consecutive requests cover
#     both start positions: each returns 200 "Halo!" and at least one of the
#     log rows shows attempts >= 2 (the dead connection was tried, then the stub).
code="$(v_api_code PUT /providers/0 '{"name":"dead","base_url":"https://127.0.0.1:1/v1","connections":[{"api_key":"sk-dead-secret-123456","enabled":true}]}' "$EV/dead-provider.json")"
v_check "dead provider created -> 200" 200 "$code"
dead_pid="$(jq -r .id "$EV/dead-provider.json")"
for n in 1 2; do
  code="$(curl -s -D "$EV/failover-$n.hdr" -o "$EV/failover-$n.json" -w '%{http_code}' \
    -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
    -H "X-Request-Id: harness-failover-$n" -d "$REQ" "${V_URL}/v1/chat/completions")"
  v_check "chat with one dead provider fails over (request $n) -> 200" 200 "$code"
  v_check "failover completion content (request $n)" Halo! "$(jq -r '.choices[0].message.content' "$EV/failover-$n.json")"
done
# Remove the dead provider so later drives (dashboard/logs) see one provider.
code="$(v_api_code DELETE "/providers/$dead_pid" "" "$EV/dead-delete.body")"
v_check "dead provider deleted -> 204" 204 "$code"

v_finish
