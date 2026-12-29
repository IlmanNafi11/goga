#!/usr/bin/env bash
# ui-layout-check: browser measurement of the admin console shell layout.
# Source of truth: tasks/plan.md Routing v11 (I1/I2/I4). verify.sh runs this
# gate when bun, playwright-core and Chromium are present, and reports an
# explicit SKIP otherwise.
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CHECK="$ROOT/internal/console/ui/scripts/layout-check.mjs"
cd "$ROOT/internal/console/ui" || exit 1

if [ ! -f node_modules/playwright-core/package.json ]; then
  printf 'FAIL: playwright-core not installed (run: cd internal/console/ui && bun install --frozen-lockfile)\n' >&2
  exit 1
fi
CHROME_PATH="${CHROME_PATH:-/usr/bin/chromium}"
if [ ! -x "$CHROME_PATH" ]; then
  printf 'FAIL: Chromium not executable at %s (set CHROME_PATH)\n' "$CHROME_PATH" >&2
  exit 1
fi
export CHROME_PATH
exec node "$CHECK" "$@"
