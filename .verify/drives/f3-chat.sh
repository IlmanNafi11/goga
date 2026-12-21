#!/usr/bin/env bash
# Drive: F3 client chat completions through the proxy (non-stream and stream).
# User path: an OpenAI-compatible client sends a chat request with its Goga
# key; the gateway forwards it to the provider and relays the answer.
# Precondition: launched instance, V_KEY set, a provider registered (F2).
set -u
. "$(dirname "$0")/../lib.sh"
EV="$(v_ev "$1/f3-chat")"
REQ='{"model":"m","messages":[{"role":"user","content":"hi"}]}'

# No key: 401, contract envelope.
code="$(curl -s -o "$EV/no-key.json" -w '%{http_code}' -H 'Content-Type: application/json' -d "$REQ" "${V_URL}/v1/chat/completions")"
v_check "chat without key -> 401" 401 "$code"
v_check "error code invalid_api_key" invalid_api_key "$(jq -r .error.code "$EV/no-key.json")"

# Non-stream: full completion relayed, provider secret never leaked.
curl -s -o "$EV/nonstream.json" -w '%{http_code}' -H "Authorization: Bearer $V_KEY" -H 'Content-Type: application/json' -d "$REQ" "${V_URL}/v1/chat/completions" >"$EV/nonstream.code"
v_check "non-stream -> 200" 200 "$(cat "$EV/nonstream.code")"
v_check "completion object" chat.completion "$(jq -r .object "$EV/nonstream.json")"
v_check "completion content" Halo! "$(jq -r '.choices[0].message.content' "$EV/nonstream.json")"
case "$(cat "$EV/nonstream.json")" in
  *sk-provider-secret*) v_fail "provider secret leaked to client" ;;
  *) printf 'PASS: provider secret not in client response\n' ;;
esac

# Stream: SSE chunks then [DONE].
curl -s -N -H "Authorization: Bearer $V_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}' \
  "${V_URL}/v1/chat/completions" >"$EV/stream.sse"
v_check_contains "stream has chunk events" "$(cat "$EV/stream.sse")" "chat.completion.chunk"
v_check "stream ends with [DONE]" "data: [DONE]" "$(grep '^data:' "$EV/stream.sse" | tail -1)"

# Unsupported endpoint: 404 unsupported_endpoint.
code="$(v_code GET /v1/models)"
v_check "GET /v1/models -> 404" 404 "$code"

v_finish
