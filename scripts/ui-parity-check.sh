#!/usr/bin/env bash
# ui-parity-check: verifies the UI System matches the Straye design system.
# Source of truth: docs/architecture/ui-system.md (section "UI System parity check")
# and /data/home/projects/design/goga/docs/design/tokens.json.
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TOKENS="${1:-/data/home/projects/design/goga/docs/design/tokens.json}"
CSS="$ROOT/internal/console/ui/src/styles/globals.css"
ROOT_JSX="$ROOT/internal/console/ui/src/pages/Providers.tsx"
ROOT_SECTION_KEYS_JSX="$ROOT/internal/console/ui/src/pages/sections/ProviderKeysSection.tsx"
ROOT_SECTION_MODELS_JSX="$ROOT/internal/console/ui/src/pages/sections/ProviderModelsSection.tsx"
ROOT_SECTION_SUBNAV_JSX="$ROOT/internal/console/ui/src/pages/sections/ProviderSubNav.tsx"
fail=0
bad() { printf 'FAIL: %s\n' "$*"; fail=1; }
ok() { printf 'PASS: %s\n' "$*"; }

[ -f "$CSS" ] || { printf 'FAIL: missing %s\n' "$CSS"; exit 1; }
[ -f "$ROOT_JSX" ] || { printf 'FAIL: missing %s\n' "$ROOT_JSX"; exit 1; }
[ -f "$ROOT_SECTION_KEYS_JSX" ] || { printf 'FAIL: missing %s\n' "$ROOT_SECTION_KEYS_JSX"; exit 1; }
[ -f "$ROOT_SECTION_MODELS_JSX" ] || { printf 'FAIL: missing %s\n' "$ROOT_SECTION_MODELS_JSX"; exit 1; }
[ -f "$ROOT_SECTION_SUBNAV_JSX" ] || { printf 'FAIL: missing %s\n' "$ROOT_SECTION_SUBNAV_JSX"; exit 1; }
[ -f "$TOKENS" ] || { printf 'FAIL: missing %s\n' "$TOKENS"; exit 1; }

python3 - "$TOKENS" "$CSS" <<'PY' || fail=1
import json, re, sys
tokens = json.load(open(sys.argv[1]))
css = open(sys.argv[2]).read()
theme, dark = css.split('.dark {')[0], css.split('.dark {')[1].split('}')[0]
tv = dict(re.findall(r'(--[a-z0-9-]+)\s*:\s*([^;]+);', theme))
dv = dict(re.findall(r'(--[a-z0-9-]+)\s*:\s*([^;]+);', dark))
norm = lambda v: re.sub(r'\s+', ' ', (v or '').replace(', ', ',')).strip()
bad = []
for k, v in tokens['color'].items():
    if tv.get(f'--color-{k}', '').strip() != v['light']:
        bad.append(f'--color-{k} light {tv.get(f"--color-{k}")!r} != {v["light"]!r}')
    if dv.get(f'--color-{k}', '').strip() != v['dark']:
        bad.append(f'--color-{k} dark {dv.get(f"--color-{k}")!r} != {v["dark"]!r}')
for k, v in tokens['space'].items():
    if tv.get(f'--spacing-{k}', '').strip() != v:
        bad.append(f'--spacing-{k} {tv.get(f"--spacing-{k}")!r} != {v!r}')
for k, v in tokens['radius'].items():
    if tv.get(f'--radius-{k}', '').strip() != v:
        bad.append(f'--radius-{k} {tv.get(f"--radius-{k}")!r} != {v!r}')
for k, v in tokens['elevation'].items():
    if norm(tv.get(f'--shadow-{k}')) != norm(v):
        bad.append(f'--shadow-{k} {tv.get(f"--shadow-{k}")!r} != {v!r}')
for k, v in tokens['density'].items():
    for part, val in v.items():
        if tv.get(f'--{part}-{k}', '').strip() != val:
            bad.append(f'--{part}-{k} {tv.get(f"--{part}-{k}")!r} != {val!r}')
for k, v in tokens['breakpoint'].items():
    if tv.get(f'--breakpoint-{k}', '').strip() != v:
        bad.append(f'--breakpoint-{k} {tv.get(f"--breakpoint-{k}")!r} != {v!r}')
for k, v in tokens['container'].items():
    if tv.get(f'--container-{k}', '').strip() != v:
        bad.append(f'--container-{k} {tv.get(f"--container-{k}")!r} != {v!r}')
for k, v in tokens['type'].items():
    for suffix, key in (('', 'size'), ('--line-height', 'lineHeight'), ('--font-weight', 'weight'), ('--letter-spacing', 'tracking')):
        want = str(v[key])
        got = tv.get(f'--text-{k}{suffix}', '').strip()
        if got != want:
            bad.append(f'--text-{k}{suffix} {got!r} != {want!r}')
for k, v in tokens['motion']['duration'].items():
    if tv.get(f'--duration-{k}', '').strip() != v:
        bad.append(f'--duration-{k} {tv.get(f"--duration-{k}")!r} != {v!r}')
for k, v in tokens['motion']['easing'].items():
    if norm(tv.get(f'--ease-{k}')) != norm(v):
        bad.append(f'--ease-{k} {tv.get(f"--ease-{k}")!r} != {v!r}')
for needed in ['--opacity-muted', '--opacity-disabled', '--font-weight-regular',
                '--font-weight-medium', '--font-weight-semibold', '--font-weight-bold',
                '--ease-linear']:
    if needed not in tv:
        bad.append(f'missing {needed} in globals.css @theme')
if bad:
    for b in bad:
        print('FAIL: token ' + b)
    sys.exit(1)
print('PASS: globals.css matches tokens.json (colours light+dark, space, radius, elevation, density, breakpoints, containers, type, motion, opacity, weights)')
PY

# Straye parity: the Providers screen must carry the structure and copy from the
# Straye Providers artboard (recorded 2026-12-26 from get_jsx/get_computed_styles).
for want in 'OpenAI-compatible endpoints' 'traffic split by weight · disabled keys are skipped' \
            'Add new provider' 'Refresh models' 'Add model' 'Probe' 'Cache read' 'Cache write'; do
  grep -q "$want" "$ROOT_JSX" "$ROOT_SECTION_KEYS_JSX" "$ROOT_SECTION_MODELS_JSX" "$ROOT_SECTION_SUBNAV_JSX" && ok "Providers page has '$want'" || bad "Providers page missing '$want'"
done

# R11-7: Refresh models must be wired, not a disabled placeholder.
grep -q 'onClick={refreshModels}' "$ROOT_SECTION_MODELS_JSX" && ok 'Refresh models has a handler' || bad 'Refresh models has no handler'
grep -q '/models/refresh' "$ROOT_JSX" "$ROOT_SECTION_MODELS_JSX" && ok 'Refresh models calls O34' || bad 'Refresh models does not call O34'
# O34 contract: the UI aborts a hung refresh after 30 s.
grep -q 'refreshRequest<ModelRefreshResult>' "$ROOT_JSX" && ok 'Refresh models uses the 30s abort wrapper' || bad 'Refresh models has no 30s abort'
grep -q 'REFRESH_TIMEOUT_MS = 30_000' "$ROOT/internal/console/ui/src/lib/timeout.ts" && ok 'Refresh timeout is 30s' || bad 'Refresh timeout constant missing'
for want in 'Fetching…' 'Models already up to date.' 'Could not fetch models from the provider.' 'The provider returned no models. Add one manually.'; do
  grep -q "$want" "$ROOT_JSX" "$ROOT_SECTION_MODELS_JSX" && ok "Refresh copy has '$want'" || bad "Refresh copy missing '$want'"
done

# Straye parity: the Routing rules screen carries the list + dialog labels
# from the Straye Routing rules artboards and specs/routing-rules.md.
ROUTING_JSX="$ROOT/internal/console/ui/src/pages/RoutingRules.tsx"
ROUTING_DIALOG_JSX="$ROOT/internal/console/ui/src/pages/dialogs/RuleDialog.tsx"
[ -f "$ROUTING_JSX" ] || { printf 'FAIL: missing %s\n' "$ROUTING_JSX"; exit 1; }
[ -f "$ROUTING_DIALOG_JSX" ] || { printf 'FAIL: missing %s\n' "$ROUTING_DIALOG_JSX"; exit 1; }
for want in 'Create rule' 'Rule identifier' 'Routing target' 'Fallbacks' \
            'Add fallback' 'Probe' 'Delete rule' 'Tried top to bottom · drag to reorder'; do
  grep -q "$want" "$ROUTING_JSX" "$ROUTING_DIALOG_JSX" && ok "Routing rules page has '$want'" || bad "Routing rules page missing '$want'"
done

# Straye parity: the Virtual keys screen carries the list + dialog labels
# from the Straye Virtual keys artboards and specs/virtual-keys.md.
VIRTUAL_JSX="$ROOT/internal/console/ui/src/pages/VirtualKeys.tsx"
VIRTUAL_DIALOG_JSX="$ROOT/internal/console/ui/src/pages/dialogs/VirtualKeyDialog.tsx"
VIRTUAL_SECRET_JSX="$ROOT/internal/console/ui/src/pages/dialogs/SecretBlock.tsx"
VIRTUAL_RATE_JSX="$ROOT/internal/console/ui/src/components/ui/rate-limit-row.tsx"
VIRTUAL_FORMAT_TS="$ROOT/internal/console/ui/src/lib/format.ts"
VIRTUAL_RESET_TS="$ROOT/internal/console/ui/src/lib/resetPeriods.ts"
[ -f "$VIRTUAL_JSX" ] || { printf 'FAIL: missing %s\n' "$VIRTUAL_JSX"; exit 1; }
[ -f "$VIRTUAL_DIALOG_JSX" ] || { printf 'FAIL: missing %s\n' "$VIRTUAL_DIALOG_JSX"; exit 1; }
[ -f "$VIRTUAL_SECRET_JSX" ] || { printf 'FAIL: missing %s\n' "$VIRTUAL_SECRET_JSX"; exit 1; }
[ -f "$VIRTUAL_RATE_JSX" ] || { printf 'FAIL: missing %s\n' "$VIRTUAL_RATE_JSX"; exit 1; }
[ -f "$VIRTUAL_FORMAT_TS" ] || { printf 'FAIL: missing %s\n' "$VIRTUAL_FORMAT_TS"; exit 1; }
[ -f "$VIRTUAL_RESET_TS" ] || { printf 'FAIL: missing %s\n' "$VIRTUAL_RESET_TS"; exit 1; }
for want in 'Create virtual key' 'Virtual key created' \
            'Store this key now. It will not be shown again.' \
            'Maximum tokens' 'Maximum requests' 'Maximum IPs' 'Allowed IPs'; do
  grep -q "$want" "$VIRTUAL_JSX" "$VIRTUAL_DIALOG_JSX" "$VIRTUAL_SECRET_JSX" && ok "Virtual keys page has '$want'" || bad "Virtual keys page missing '$want'"
done
for want in 'Reset period'; do
  grep -q "$want" "$VIRTUAL_RATE_JSX" && ok "RateLimitRow has '$want'" || bad "RateLimitRow missing '$want'"
done
# RESET_PERIODS lives in resetPeriods.ts (generated from pkg/periods, R12-11);
# format.ts only re-exports it. Grep the generated file, not the re-export.
for want in 'Every 5 minutes' 'Every 6 hours'; do
  grep -q "$want" "$VIRTUAL_RESET_TS" && ok "RESET_PERIODS has '$want'" || bad "RESET_PERIODS missing '$want'"
done

# Straye parity: the Dashboard screen carries the Straye Dashboard artboard
# labels (recorded 2026-12-27 from get_jsx/get_computed_styles, ADR-11).
DASH_JSX="$ROOT/internal/console/ui/src/pages/Dashboard.tsx"
[ -f "$DASH_JSX" ] || { printf 'FAIL: missing %s\n' "$DASH_JSX"; exit 1; }
for want in 'Last 24 hours · updated' 'Newest first · 10 per page' 'View all logs' \
            'View logs' 'Refresh' \
            'Total requests' 'Success rate' 'Avg latency' 'Total tokens'; do
  grep -q "$want" "$DASH_JSX" && ok "Dashboard page has '$want'" || bad "Dashboard page missing '$want'"
done
for want in 'No data for yesterday' 'vs yesterday' 'last 24 hours'; do
  grep -q "$want" "$VIRTUAL_FORMAT_TS" && ok "Dashboard/Logs format helpers have '$want'" || bad "format helpers missing '$want'"
done

# Straye parity: the Logs screen carries the Straye Logs artboard labels
# (recorded 2026-12-27 from get_jsx/get_computed_styles, ADR-11).
LOGS_JSX="$ROOT/internal/console/ui/src/pages/Logs.tsx"
LOGS_DETAIL_JSX="$ROOT/internal/console/ui/src/pages/dialogs/DetailSheet.tsx"
[ -f "$LOGS_JSX" ] || { printf 'FAIL: missing %s\n' "$LOGS_JSX"; exit 1; }
[ -f "$LOGS_DETAIL_JSX" ] || { printf 'FAIL: missing %s\n' "$LOGS_DETAIL_JSX"; exit 1; }
for want in 'All statuses' 'Time range' 'Reset' 'No requests in this time range.' \
            'No requests yet.' 'Could not load logs.' 'Copy request id' 'Copied' \
            'Choose a start date on or before the end date.' 'Apply' 'Refresh' \
            'Request details' 'Close request detail' 'TTFT'; do
  grep -q "$want" "$LOGS_JSX" "$LOGS_DETAIL_JSX" && ok "Logs page has '$want'" || bad "Logs page missing '$want'"
done

exit "$fail"
