#!/usr/bin/env bash
# verify: the one proof that Goga works, from static rules to a live drive.
# Stages run in order and stop at the first failure; the failing stage is named
# on exit: "verify FAILED at stage: <name>".
# Usage: scripts/verify.sh        (no arguments; same on a laptop and in CI)
# Design of the live harness: .verify/README.md
set -u

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

stage() { printf '\n==> [%s] %s\n' "$1" "$2"; }
failed() {
  printf '\nverify FAILED at stage: %s\n' "$1" >&2
  exit 1
}

# 1. Bar guard: the repo's declared constraints, when it declares any.
if [ -f CONSTRAINTS.md ]; then
  stage bar-guard "CONSTRAINTS.md rules"
  bash scripts/bar-guard.sh || failed bar-guard
fi

# 2. Type check / static analysis.
stage vet "go vet ./..."
go vet ./... || failed vet

# 3. Lint / architecture fitness rules (docs/architecture/fitness.md).
stage lint "arch-check.sh"
./scripts/arch-check.sh || failed lint
stage lint "contract-check.sh"
./scripts/contract-check.sh || failed lint
stage lint "data-check.sh"
./scripts/data-check.sh || failed lint
stage lint "source-truth-check.sh"
./scripts/source-truth-check.sh || failed lint
stage lint "ui-parity-check.sh"
# Needs the design tokens.json outside this repo; skip visibly when absent
# (same precondition pattern as ui-layout below), never silently pass.
if [ -f /data/home/projects/design/goga/docs/design/tokens.json ]; then
  ./scripts/ui-parity-check.sh || failed lint
else
  printf 'SKIP ui-parity: design tokens.json unavailable\n'
fi

# 4. UI unit + browser layout gates. Preconditions are visible: when bun or
# Chromium is absent the stage reports SKIP instead of silently passing.
stage ui-test "bun test (console UI)"
if command -v bun >/dev/null 2>&1; then
  (cd internal/console/ui && bun test tests) || failed ui-test
else
  printf 'SKIP ui-test: bun not installed\n'
fi
stage ui-layout "scripts/ui-layout-check.sh"
if command -v bun >/dev/null 2>&1 && [ -f internal/console/ui/node_modules/playwright-core/package.json ] && [ -x "${CHROME_PATH:-/usr/bin/chromium}" ]; then
  ./scripts/ui-layout-check.sh || failed ui-layout
else
  printf 'SKIP ui-layout: bun, playwright-core or Chromium unavailable\n'
fi

# 5. Full test suite (includes test/e2e against a real binary).
stage test "go test ./..."
go test ./... || failed test

# 6. Harness smoke: launch the real binary, doctor it, drive mapped features,
#    capture evidence, tear down. Evidence stays in .verify/evidence/smoke/ (untracked).
stage smoke ".verify/smoke.sh"
bash .verify/smoke.sh || failed smoke

printf '\nverify: OK (all stages)\n'
