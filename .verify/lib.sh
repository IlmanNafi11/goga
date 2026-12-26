#!/usr/bin/env bash
# Shared helpers for the Goga verification harness (.verify/).
# Sourced by smoke.sh and the per-feature drive scripts; never run directly.
#
# One launch model: build the binary once per run, then start one long-lived
# instance on a free loopback port over a throwaway data dir. Every drive talks
# HTTP to it (CLI/API surfaces), so drives are serial and share one instance.
# Evidence is written outside the instance dir, so teardown never touches it.

V_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
V_RUN="${V_ROOT}/.verify/run"
V_EVIDENCE="${V_ROOT}/.verify/evidence"
V_BIN="${V_RUN}/goga"
# Admin session (ADR-7): Google sign-in via a local stub Google server; cookie
# jar shared by drives.
V_ADMIN_EMAIL="${V_ADMIN_EMAIL:-admin@example.com}"
V_GOOGLE_CLIENT_ID="${V_GOOGLE_CLIENT_ID:-stub-google-client-id}"
V_GOOGLE_CLIENT_SECRET="${V_GOOGLE_CLIENT_SECRET:-stub-google-client-secret}"
V_GOOGLE_AUTHORIZE_URL="${V_GOOGLE_AUTHORIZE_URL:-https://accounts.google.com/o/oauth2/v2/auth}"
V_GOOGLE_PORT="${V_GOOGLE_PORT:-}"
V_GOOGLE_TOKEN_URL="${V_GOOGLE_TOKEN_URL:-}"
V_GOOGLE_JWKS_URL="${V_GOOGLE_JWKS_URL:-}"
V_JAR="${V_RUN}/cookies.txt"
V_SECRET="000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f" # fixed test key

# V_FAILS counts failed checks across a drive; v_finish exits on it.
V_FAILS=0

v_log() { printf '%s\n' "$*"; }

v_fail() { printf 'FAIL: %s\n' "$*"; V_FAILS=$((V_FAILS + 1)); }

# v_check <name> <expected> <actual>: exact match, printed either way.
v_check() {
  if [ "$2" = "$3" ]; then
    printf 'PASS: %s (%s)\n' "$1" "$2"
  else
    printf 'FAIL: %s: want %s, got %s\n' "$1" "$2" "$3"
    V_FAILS=$((V_FAILS + 1))
  fi
}

# v_check_contains <name> <haystack> <needle>
v_check_contains() {
  case "$2" in
    *"$3"*) printf 'PASS: %s\n' "$1" ;;
    *) printf 'FAIL: %s: %s does not contain %s\n' "$1" "$2" "$3"; V_FAILS=$((V_FAILS + 1)) ;;
  esac
}

v_finish() {
  [ "$V_FAILS" -eq 0 ] || { printf 'drive failed: %d check(s)\n' "$V_FAILS"; return 1; }
  return 0
}

# v_build: compile the binary into the run dir (launch step for a CLI too).
v_build() {
  mkdir -p "$V_RUN"
  ( cd "$V_ROOT" && go build -o "$V_BIN" ./cmd/goga ) || return 1
}

# v_free_port: an unused loopback port.
v_free_port() {
  python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'
}

# v_launch <name>: start an instance; sets V_ADDR, V_URL, V_INSTANCE, V_PID, V_DB.
# The data dir starts empty, so this also proves migrations on a fresh DB.
v_launch() {
  V_INSTANCE="${V_RUN}/$1"
  rm -rf "$V_INSTANCE"
  mkdir -p "$V_INSTANCE"
  V_DB="${V_INSTANCE}/goga.db"
  V_ADDR="127.0.0.1:$(v_free_port)"
  V_URL="http://${V_ADDR}"
  V_GOOGLE_TOKEN_URL="${V_GOOGLE_TOKEN_URL:-http://127.0.0.1:${V_GOOGLE_PORT}/token}"
  V_GOOGLE_JWKS_URL="${V_GOOGLE_JWKS_URL:-http://127.0.0.1:${V_GOOGLE_PORT}/jwks}"
  GOGA_ADDR="$V_ADDR" GOGA_DB="$V_DB" GOGA_SECRET_KEY="$V_SECRET" \
    GOGA_BOOTSTRAP_ADMIN=admin@example.com \
    GOOGLE_CLIENT_ID="$V_GOOGLE_CLIENT_ID" GOOGLE_CLIENT_SECRET="$V_GOOGLE_CLIENT_SECRET" \
    GOOGLE_REDIRECT_URI="${V_URL}/admin/api/auth/callback" \
    GOOGLE_AUTHORIZE_URL="$V_GOOGLE_AUTHORIZE_URL" \
    GOOGLE_TOKEN_URL="$V_GOOGLE_TOKEN_URL" \
    GOOGLE_JWKS_URL="$V_GOOGLE_JWKS_URL" \
    "$V_BIN" >"${V_INSTANCE}/goga.log" 2>&1 &
  V_PID=$!
  # Drives are separate processes: hand them the instance state.
  export V_ADDR V_URL V_INSTANCE V_DB V_PID V_SECRET V_ADMIN_EMAIL V_JAR \
    V_GOOGLE_CLIENT_ID V_GOOGLE_CLIENT_SECRET V_GOOGLE_AUTHORIZE_URL V_GOOGLE_PORT \
    V_GOOGLE_TOKEN_URL V_GOOGLE_JWKS_URL
  # Ready = /healthz answers. Not a log line: a process can log "listening"
  # before it accepts, and healthz is what clients actually depend on.
  local deadline=$((SECONDS + 15))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if ! kill -0 "$V_PID" 2>/dev/null; then
      v_log "goga exited during launch:"
      cat "${V_INSTANCE}/goga.log"
      return 1
    fi
    if [ "$(curl -s -o /dev/null -w '%{http_code}' "${V_URL}/healthz" 2>/dev/null)" = 200 ]; then
      v_log "launched goga pid=$V_PID addr=$V_ADDR db=$V_DB"
      return 0
    fi
    sleep 0.05
  done
  v_log "goga did not become ready in 15s:"
  cat "${V_INSTANCE}/goga.log"
  return 1
}

# v_doctor: read-only "is this instance worth driving" check. Prints PASS/FAIL
# per item and returns non-zero if any fails. Run before the first drive and
# after any failed drive.
v_doctor() {
  local bad=0 code owner
  if kill -0 "$V_PID" 2>/dev/null; then v_log "doctor: process up (pid $V_PID)"; else v_log "doctor: FAIL process $V_PID is gone"; bad=1; fi
  code="$(curl -s -o /dev/null -w '%{http_code}' "${V_URL}/healthz" 2>/dev/null)"
  if [ "$code" = 200 ]; then v_log "doctor: /healthz 200"; else v_log "doctor: FAIL /healthz = ${code:-no answer}"; bad=1; fi
  owner="$(ss -ltnp 2>/dev/null | grep ":${V_ADDR##*:} " | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | head -1)"
  if [ "$owner" = "$V_PID" ]; then v_log "doctor: port owned by us"; else v_log "doctor: FAIL port ${V_ADDR##*:} owner=${owner:-none}, want $V_PID"; bad=1; fi
  if [ -f "$V_DB" ]; then v_log "doctor: database present ($(stat -c %s "$V_DB") bytes)"; else v_log "doctor: FAIL database missing at $V_DB"; bad=1; fi
  return "$bad"
}

# v_stop: SIGTERM the instance we started, wait for it, never kill by name.
v_stop() {
  [ -n "${V_PID:-}" ] || return 0
  if kill -0 "$V_PID" 2>/dev/null; then
    kill -TERM "$V_PID" 2>/dev/null
    local deadline=$((SECONDS + 10))
    while kill -0 "$V_PID" 2>/dev/null && [ "$SECONDS" -lt "$deadline" ]; do sleep 0.05; done
    kill -0 "$V_PID" 2>/dev/null && { v_log "doctor: FAIL instance ignored SIGTERM; killing pid $V_PID"; kill -KILL "$V_PID"; }
  fi
  wait "$V_PID" 2>/dev/null
  v_log "stopped goga pid=$V_PID"
  V_PID=""
}

# v_ev <run>/<feature>: create and print the evidence directory for one drive.
# Evidence lives outside the instance dir, so teardown never removes it.
v_ev() {
  local p="${V_EVIDENCE}/$1"
  mkdir -p "$p"
  printf '%s' "$p"
}

# v_stub_google <port>: a local Google OAuth/OIDC stub (JWKS + token
# exchange), from stub-google.py. Stands in for Google's OAuth boundary.
v_stub_google() {
  local port="$1"
  mkdir -p "$V_RUN"
  python3 "$V_ROOT/.verify/stub-google.py" "$port" "$V_GOOGLE_CLIENT_ID" "$V_GOOGLE_CLIENT_SECRET" \
    >"${V_RUN}/stub-google-${port}.log" 2>&1 &
  V_GOOGLE_PID=$!
  local deadline=$((SECONDS + 10))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if ss -ltn 2>/dev/null | grep -q "127.0.0.1:${port} "; then
      V_GOOGLE_PORT="$port"
      export V_GOOGLE_PORT
      return 0
    fi
    sleep 0.05
  done
  v_log "stub google did not start on $port"
  return 1
}

# v_stop_google: stop only the stub we started.
v_stop_google() {
  [ -n "${V_GOOGLE_PID:-}" ] || return 0
  kill "$V_GOOGLE_PID" 2>/dev/null
  wait "$V_GOOGLE_PID" 2>/dev/null
  V_GOOGLE_PID=""
}

# v_google_start: call GET /admin/api/auth/google, save the state cookie jar in
# $jar and print "state=<state> nonce=<nonce>" on stdout. Returns non-zero if
# the route does not answer 302 with state/nonce.
v_google_start() {
  local jar="$1" hdr="${V_RUN}/oauth-start.hdr"
  mkdir -p "$V_RUN"
  rm -f "$jar" "$hdr"
  local code
  code="$(curl -s -o /dev/null -D "$hdr" -c "$jar" -w '%{http_code}' "${V_URL}/admin/api/auth/google")"
  [ "$code" = 302 ] || { v_log "auth/google = $code, want 302"; return 1; }
  local loc
  loc="$(grep -i '^location:' "$hdr" | head -1 | tr -d '\r' | sed 's/^[Ll]ocation: *//')"
  python3 - "$loc" <<'PY'
import sys, urllib.parse
q = urllib.parse.parse_qs(urllib.parse.urlparse(sys.argv[1]).query)
print("state=" + q.get("state", [""])[0])
print("nonce=" + q.get("nonce", [""])[0])
PY
}

# v_google_callback <jar> <state> <kind>: call the callback with code=<kind>.<nonce>
# where kind "ok" signs in as the seeded admin and "denied" as a non-allowlisted
# user. The nonce is recovered from the state cookie jar written by v_google_start.
v_google_callback() {
  local jar="$1" state="$2" kind="$3"
  local nonce
  nonce="$(v_google_state_nonce "$jar")"
  [ -n "$nonce" ] || { v_log "no nonce in state cookie"; return 1; }
  curl -s -o "${V_RUN}/oauth-callback.body" -b "$jar" -c "$jar" -w '%{http_code}' -G \
    --data-urlencode "code=${kind}.${nonce}" \
    --data-urlencode "state=${state}" \
    "${V_URL}/admin/api/auth/callback"
}

# v_google_state_nonce <jar>: print the nonce embedded in the signed state
# cookie saved in the curl cookie jar. The cookie value is
# <exp>.<state>.<nonce>.<verifier>.<ret>.<sig>.
v_google_state_nonce() {
  awk '$6 == "goga_oauth_state" { print $7 }' "$1" | tail -1 | cut -d. -f3
}

# v_login: sign in as the seeded admin through the stub Google OAuth flow and
# keep the session cookie in $V_JAR. No API key is involved: keys are not
# console credentials (ADR-6/ADR-7).
v_login() {
  mkdir -p "$V_RUN"
  rm -f "$V_JAR"
  local out state nonce code
  out="$(v_google_start "$V_JAR")" || return 1
  state="$(printf '%s\n' "$out" | awk -F= '$1=="state"{print $2}')"
  nonce="$(printf '%s\n' "$out" | awk -F= '$1=="nonce"{print $2}')"
  [ -n "$state" ] && [ -n "$nonce" ] || { v_log "google start produced no state/nonce"; return 1; }
  code="$(v_google_callback "$V_JAR" "$state" "ok")"
  [ "$code" = 302 ] || { v_log "google callback failed: $code $(cat "${V_RUN}/oauth-callback.body" 2>/dev/null)"; return 1; }
  # Prove the session opens the console before any drive relies on it.
  code="$(curl -s -b "$V_JAR" -o /dev/null -w '%{http_code}' "${V_URL}/admin/api/users")"
  [ "$code" = 200 ] || { v_log "admin session does not open the console: $code"; return 1; }
  v_log "admin session ready (${V_ADMIN_EMAIL})"
}

# v_api <method> <path> [json]: console call with the admin cookie; body on stdout.
v_api() {
  local method="$1" path="$2" data="${3:-}"
  if [ -n "$data" ]; then
    curl -s -b "$V_JAR" -c "$V_JAR" -X "$method" "${V_URL}/admin/api${path}" \
      -H 'Content-Type: application/json' -d "$data"
  else
    curl -s -b "$V_JAR" -c "$V_JAR" -X "$method" "${V_URL}/admin/api${path}"
  fi
}

# v_api_code <method> <path> [json] <outfile>: console call with the admin
# cookie; body written to outfile, prints the HTTP status. With 3 arguments
# the third is the outfile (no request body).
v_api_code() {
  local method="$1" path="$2" data="" out
  if [ "$#" -ge 4 ]; then
    data="$3"; out="$4"
  else
    out="$3"
  fi
  if [ -n "$data" ]; then
    curl -s -b "$V_JAR" -c "$V_JAR" -o "$out" -w '%{http_code}' -X "$method" "${V_URL}/admin/api${path}" \
      -H 'Content-Type: application/json' -d "$data"
  else
    curl -s -b "$V_JAR" -c "$V_JAR" -o "$out" -w '%{http_code}' -X "$method" "${V_URL}/admin/api${path}"
  fi
}

# v_code <method> <path> [json] [auth]: HTTP status of a proxy/console call.
v_code() {
  local method="$1" path="$2" data="${3:-}" auth="${4:-yes}" host
  host="${V_URL}${path}"
  if [ -n "$data" ]; then
    if [ "$auth" = yes ]; then
      curl -s -b "$V_JAR" -c "$V_JAR" -o /dev/null -w '%{http_code}' -X "$method" "$host" -H 'Content-Type: application/json' -d "$data"
    else
      curl -s -o /dev/null -w '%{http_code}' -X "$method" "$host" -H 'Content-Type: application/json' -d "$data"
    fi
  elif [ "$auth" = yes ]; then
    curl -s -b "$V_JAR" -c "$V_JAR" -o /dev/null -w '%{http_code}' -X "$method" "$host"
  else
    curl -s -o /dev/null -w '%{http_code}' -X "$method" "$host"
  fi
}

# v_stub_provider <port>: an OpenAI-compatible stub provider (non-stream and
# stream), from stub-provider.py. This stands in for the external provider,
# the production boundary the gateway talks to.
v_stub_provider() {
  local port="$1"
  mkdir -p "$V_RUN"
  python3 "$V_ROOT/.verify/stub-provider.py" "$port" >"${V_RUN}/stub-$port.log" 2>&1 &
  V_STUB_PID=$!
  local deadline=$((SECONDS + 10))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if ss -ltn 2>/dev/null | grep -q "127.0.0.1:${port} "; then
      V_STUB_PORT="$port"
      export V_STUB_PORT
      return 0
    fi
    sleep 0.05
  done
  v_log "stub provider did not start on $port"
  return 1
}

# v_stop_stub: stop only the stub we started.
v_stop_stub() {
  [ -n "${V_STUB_PID:-}" ] || return 0
  kill "$V_STUB_PID" 2>/dev/null
  wait "$V_STUB_PID" 2>/dev/null
  V_STUB_PID=""
}
