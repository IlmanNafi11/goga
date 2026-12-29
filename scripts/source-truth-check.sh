#!/usr/bin/env bash
# source-truth-check.sh (R12-11): pkg/periods is the single source of truth
# for reset periods. Fails if the generated TypeScript or the documentation
# schema copy drift from it.
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# Regenerate into a scratch copy: capture the generated TS, then restore.
cp internal/console/ui/src/lib/resetPeriods.ts "$tmp/resetPeriods.ts"
cp docs/architecture/schema.sql "$tmp/schema.sql"
go run ./cmd/gen-reset-periods || { echo "source-truth: generator failed" >&2; exit 1; }
if ! cmp -s "$tmp/resetPeriods.ts" internal/console/ui/src/lib/resetPeriods.ts; then
  echo "source-truth: resetPeriods.ts drifted from pkg/periods; run: go run ./cmd/gen-reset-periods" >&2
  exit 1
fi
if ! cmp -s "$tmp/schema.sql" docs/architecture/schema.sql; then
  echo "source-truth: docs/architecture/schema.sql drifted from internal/platform/schema.sql" >&2
  exit 1
fi
# The CHECK body in the schema must match pkg/periods exactly.
check="$(grep -o "max_tokens_period IS NULL OR max_tokens_period IN ([^)]*)" internal/platform/schema.sql | head -1)"
want="max_tokens_period IS NULL OR max_tokens_period IN ('1m','5m','15m','30m','1h','6h','1d','7d','30d')"
if [ "$check" != "$want" ]; then
  echo "source-truth: schema CHECK does not match pkg/periods: $check" >&2
  exit 1
fi
echo "source-truth: OK"
