#!/usr/bin/env bash
# Harness smoke: the real binary, driven like a user, evidence kept.
# Called by scripts/verify.sh (stage "smoke") and runnable alone.
# Drives in order, on one instance (later drives need earlier state):
#   F0 page -> F1 admin auth -> F2 providers -> F3 chat -> F5 logs
#   -> F6 dashboard -> F7 routing rules -> F8 virtual keys -> F4 keys
# F1 leaves the admin cookie jar that F2-F8 use; F3 leaves chat request log
# rows for F5/F6; F7/F8 run after F5/F6 so their chat rows do not shift the
# "newest success row" assertions; F4 runs last because it revokes the user
# key it issued.
# Evidence: .verify/evidence/smoke/<feature>/ survives teardown (untracked, gitignored).
set -u
RUN_ID="${RUN_ID:-smoke}"
. "$(dirname "$0")/lib.sh"

cleanup() {
  v_stop_stub
  v_stop_google
  v_stop
  rm -rf "$V_RUN"
}
trap cleanup EXIT INT TERM

v_log "== smoke run $RUN_ID"
v_build || { v_log "build failed"; exit 1; }

v_stub_google "$(v_free_port)" || { v_log "stub google failed"; exit 1; }
v_launch smoke || { v_log "launch failed"; exit 1; }
v_doctor || { v_log "doctor failed after launch"; exit 1; }

v_stub_provider "$(v_free_port)" || { v_log "stub provider failed"; exit 1; }
# F1 (admin auth) establishes the cookie session; F2-F5 depend on its order.

fail=0
drive() {
  local name="$1"
  v_log "== drive $name"
  # Each drive is a child process that re-sources lib.sh and inherits the
  # exported instance state; what later drives need travels via the cookie
  # jar ($V_JAR) and $V_RUN/user-key.
  # The instance lifecycle stays here, never in a drive.
  bash "${V_ROOT}/.verify/drives/${name}.sh" "$RUN_ID" || {
    v_log "drive $name FAILED"
    v_doctor || v_log "doctor failed after drive $name"
    fail=1
  }
}

drive f0-page
drive f1-admin-auth
drive f2-providers
drive f3-chat
drive f5-logs
drive f6-dashboard
drive f7-routing-rules
drive f8-virtual-keys
drive f4-keys

if [ "$fail" -ne 0 ]; then
  v_log "smoke FAILED; instance log follows"
  cat "${V_INSTANCE}/goga.log"
  exit 1
fi

# Evidence must outlive teardown: check it now, before the trap removes the run.
v_log "== evidence"
found=0
for d in "$V_EVIDENCE"/"$RUN_ID"/*/; do
  found=$((found + 1))
  printf 'kept: %s (%s file(s))\n' "$d" "$(find "$d" -type f | wc -l)"
done
[ "$found" -gt 0 ] || { v_log "no evidence captured"; exit 1; }
v_log "smoke: OK"
