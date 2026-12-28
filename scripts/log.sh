#!/usr/bin/env bash
# Append one decision row to decisions.tsv. Never edits or removes history.
# Usage: scripts/log.sh <phase> <decision> <why> <evidence> <result>
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
LOG="${ROOT}/decisions.tsv"

cell() {
  local s="$1"
  s="$(printf '%s' "$s" | tr '\t\r\n' '   ')"
  case "$s" in
    [=+-@]*) s="'${s}" ;;
  esac
  printf '%s' "$s"
}

[ "$#" -eq 5 ] || { echo "usage: $0 <phase> <decision> <why> <evidence> <result>" >&2; exit 2; }

if [ ! -f "$LOG" ]; then
  printf 'ts\tphase\tdecision\twhy\tevidence\tresult\n' > "$LOG"
fi

ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
printf '%s\t%s\t%s\t%s\t%s\t%s\n' \
  "$ts" "$(cell "$1")" "$(cell "$2")" "$(cell "$3")" "$(cell "$4")" "$(cell "$5")" >> "$LOG"
printf '%s\n' "$LOG"
