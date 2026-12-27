#!/usr/bin/env bash
# contract-check: validates docs/architecture/contracts.md examples and shape rules.
# Usage: scripts/contract-check.sh [path-to-contracts.md]
set -u
FILE="${1:-docs/architecture/contracts.md}"
fail=0
bad() { printf 'FAIL: %s\n' "$*"; fail=1; }

[ -f "$FILE" ] || { printf 'FAIL: missing %s\n' "$FILE"; exit 1; }
command -v jq >/dev/null 2>&1 || { printf 'FAIL: jq not found\n'; exit 1; }

# 1. every operation section has all seven fields
ops=$(grep -c '^### O[0-9]' "$FILE" || true)
[ "$ops" -ge 1 ] || bad "no operation sections found"
for field in Intent Input Output Failures Idempotency 'Timeout & retry' Volume; do
  n=$(grep -cF "| **${field}** |" "$FILE" || true)
  [ "$n" -eq "$ops" ] || bad "field '${field}' present in $n/$ops operations"
done

# 2. extract fenced json blocks to a temp dir, validate JSON, apply shape assertions
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
awk -v dir="$TMP" '
  /^```json/ { inb=1; n++; next }
  /^```/ && inb { inb=0; next }
  inb { print > (dir "/b" n ".json") }
' "$FILE"

count=0
for b in "$TMP"/b*.json; do
  [ -e "$b" ] || continue
  count=$((count+1))
  jq empty "$b" 2>/dev/null || bad "invalid JSON block: $(basename "$b")"
done
[ "$count" -ge 1 ] || bad "no JSON example blocks found"

has() { jq -e "$1" "$2" >/dev/null 2>&1; }

# 3. shape assertions per block
found_chat=0; found_chunk=0; found_err=0; found_log=0; found_issue=0; found_provider=0
for b in "$TMP"/b*.json; do
  [ -e "$b" ] || continue

  if has 'has("object") and .object == "chat.completion"' "$b"; then
    found_chat=1
    has '.id and .created and .model and .choices[0].message and .usage.prompt_tokens and .usage.completion_tokens and .usage.total_tokens' "$b" \
      || bad "chat.completion block missing required fields (id/created/model/choices/usage.prompt_tokens/usage.completion_tokens/usage.total_tokens)"
  fi
  if has 'has("object") and .object == "chat.completion.chunk"' "$b"; then
    found_chunk=1
    has '.id and .created and .model and .choices[0].delta' "$b" \
      || bad "chat.completion.chunk block missing required fields"
  fi
  if has 'has("error")' "$b"; then
    found_err=1
    has '.error.code and .error.type and .error.message and (.error | has("request_id")) and (.error | has("stack") | not)' "$b" \
      || bad "error block missing code/type/message/request_id or contains stack"
  fi
  if has '.rows and (.rows|type=="array") and (.rows|length)>0' "$b"; then
    found_log=1
    has '.rows[0] | has("request_id") and has("user_id") and has("api_key_id") and has("provider_id") and has("connection_id") and has("model") and (.status|type=="number") and (.error_code|type=="string") and has("attempts") and has("prompt_tokens") and has("completion_tokens") and has("latency_ms") and has("user_agent") and has("started_at")' "$b" \
      || bad "log row block missing required fields"
    has '[.rows[] | has("api_key") or has("secret") or has("authorization")] | any' "$b" \
      && bad "log row block contains secret field"
  fi
 	if has 'has("api_key") and has("api_key_prefix")' "$b"; then
    found_issue=1
    has 'has("id") and has("user_id") and has("expires_at")' "$b" || bad "issued api key response missing id/user_id/expires_at"
  fi
  if has 'has("base_url") and has("connections") and has("id")' "$b"; then
    found_provider=1
    has '[.connections[] | has("api_key")] | any' "$b" \
      && bad "provider response leaks full api_key (must be api_key_prefix only)"
    has 'has("id") and ([.connections[] | has("id") and has("api_key_prefix")] | all)' "$b" \
      || bad "provider response connection missing id/api_key_prefix"
  fi
done
[ "$found_chat" = 1 ] || bad "no chat.completion example block"
[ "$found_chunk" = 1 ] || bad "no chat.completion.chunk example block"
[ "$found_err" = 1 ] || bad "no error envelope example block"
[ "$found_log" = 1 ] || bad "no log row example block"
[ "$found_issue" = 1 ] || bad "no issued api key example block"
[ "$found_provider" = 1 ] || bad "no provider response example block"

[ "$fail" -eq 0 ] && printf 'contract-check: OK (%d JSON blocks, %d operations)\n' "$count" "$ops"
exit "$fail"
