#!/usr/bin/env bash
# CP4 docker smoke: run the published image against a live stub provider on the
# host (host network), drive admin login -> provider -> chat, kill the container,
# restart on the same volume, and check the data persisted (admin allowlist/google_sub too).
# Usage: .verify/docker-smoke.sh <run-id>
set -u
cd "$(dirname "$0")/.." || exit 1
. .verify/lib.sh

RUN="${1:?usage: docker-smoke.sh <run-id>}"
EV="$(v_ev "docker/$RUN")"
IMG="${IMG:-goga:cp4}"
VOL=goga-cp4-$RUN
SECRET=000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f
PORT=38020
URL="http://127.0.0.1:$PORT"
V_URL="$URL" # lib.sh helpers (v_login, v_api) talk through V_URL

cleanup() {
  [ -n "${STUB_PID:-}" ] && kill "$STUB_PID" 2>/dev/null
  v_stop_google
  docker rm -f "goga-cp4-$RUN" >/dev/null 2>&1
  docker volume rm "$VOL" >/dev/null 2>&1
}
trap cleanup EXIT

v_stub_provider 38019 || exit 1
STUB_PID=$V_STUB_PID
v_stub_google 38018 || exit 1

docker volume create "$VOL" >/dev/null || { v_log "volume create failed"; exit 1; }

# --- launch 1 ---
docker rm -f "goga-cp4-$RUN" >/dev/null 2>&1
docker run -d --rm --name "goga-cp4-$RUN" --network host \
  -e GOGA_ADDR=127.0.0.1:$PORT \
  -e GOGA_DB=/data/goga.db \
  -e GOGA_SECRET_KEY=$SECRET \
  -e GOGA_BOOTSTRAP_ADMIN=admin@example.com \
  -e GOOGLE_CLIENT_ID="$V_GOOGLE_CLIENT_ID" \
  -e GOOGLE_CLIENT_SECRET="$V_GOOGLE_CLIENT_SECRET" \
  -e GOOGLE_REDIRECT_URI="$URL/admin/api/auth/callback" \
  -e GOOGLE_AUTHORIZE_URL="$V_GOOGLE_AUTHORIZE_URL" \
  -e GOOGLE_TOKEN_URL="http://127.0.0.1:38018/token" \
  -e GOOGLE_JWKS_URL="http://127.0.0.1:38018/jwks" \
  -v "$VOL":/data "$IMG" >/dev/null || { v_log "docker run failed"; exit 1; }

up=0
for _ in $(seq 1 30); do
  [ "$(curl -s -o /dev/null -w '%{http_code}' "$URL/healthz" 2>/dev/null)" = 200 ] && { up=1; break; }
  sleep 0.5
done
[ "$up" = 1 ] || { v_log "container never became healthy"; docker logs "goga-cp4-$RUN" | tail -5; exit 1; }
v_check "container serves /healthz" 200 "$(curl -s -o /dev/null -w '%{http_code}' "$URL/healthz")"

# --- admin login, provider, chat ---
v_login || exit 1
base="http://localhost:38019/v1" # schema rule (registry.go:204): https or http://localhost
v_api PUT /providers/0 "{\"name\":\"stub\",\"base_url\":\"$base\",\"connections\":[{\"api_key\":\"sk-provider-secret-123456\",\"enabled\":true}]}" >"$EV/provider.json"
v_check "provider saved via container" stub "$(jq -r .name "$EV/provider.json")"
# A user key for the proxy (an admin session is a cookie, not a key).
uid="$(v_api POST /users '{"email":"docker@example.com","name":"Docker"}' | jq -r .id)"
V_USER_KEY="$(v_api POST "/users/$uid/apikeys" "{\"expires_at\":\"$(date -u -d '+1 day' +%Y-%m-%dT%H:%M:%SZ)\"}" | jq -r .api_key)"
[ -n "$V_USER_KEY" ] && [ "$V_USER_KEY" != null ] || { v_log "no user key"; exit 1; }
curl -s -H "Authorization: Bearer $V_USER_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}]}' "$URL/v1/chat/completions" >"$EV/chat.json"
v_check "chat through container" "Halo!" "$(jq -r '.choices[0].message.content' "$EV/chat.json")"

# --- kill -9 the container: no graceful shutdown ---
docker kill -s KILL "goga-cp4-$RUN" >/dev/null
sleep 1

# --- restart on the same volume, WITHOUT the seed env ---
docker run -d --rm --name "goga-cp4-$RUN" --network host \
  -e GOGA_ADDR=127.0.0.1:$PORT \
  -e GOGA_DB=/data/goga.db \
  -e GOGA_SECRET_KEY=$SECRET \
  -e GOOGLE_CLIENT_ID="$V_GOOGLE_CLIENT_ID" \
  -e GOOGLE_CLIENT_SECRET="$V_GOOGLE_CLIENT_SECRET" \
  -e GOOGLE_REDIRECT_URI="$URL/admin/api/auth/callback" \
  -e GOOGLE_AUTHORIZE_URL="$V_GOOGLE_AUTHORIZE_URL" \
  -e GOOGLE_TOKEN_URL="http://127.0.0.1:38018/token" \
  -e GOOGLE_JWKS_URL="http://127.0.0.1:38018/jwks" \
  -v "$VOL":/data "$IMG" >/dev/null || { v_log "restart run failed"; exit 1; }

up=0
for _ in $(seq 1 30); do
  [ "$(curl -s -o /dev/null -w '%{http_code}' "$URL/healthz" 2>/dev/null)" = 200 ] && { up=1; break; }
  sleep 0.5
done
[ "$up" = 1 ] || { v_log "restarted container never became healthy"; exit 1; }

# The admin allowlist and google_sub persisted with the volume: sign in again.
v_login || { v_log "admin Google allowlist did not survive kill+restart"; exit 1; }
v_api GET /users >"$EV/users-after.json"
v_check "admin session after restart" 200 "$(curl -s -b "$V_JAR" -o /dev/null -w '%{http_code}' "$URL/admin/api/users")"
v_api GET /providers >"$EV/providers-after.json"
v_check "provider survives kill+restart" stub "$(jq -r '.providers[0].name' "$EV/providers-after.json")"
curl -s -H "Authorization: Bearer $V_USER_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}]}' "$URL/v1/chat/completions" >"$EV/chat2.json"
v_check "chat works after restart (secret decryptable)" "Halo!" "$(jq -r '.choices[0].message.content' "$EV/chat2.json")"

v_finish
