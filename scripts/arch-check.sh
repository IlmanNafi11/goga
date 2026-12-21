#!/usr/bin/env bash
# arch-check: dependency rules for Goga. Source of truth: docs/architecture/building-blocks.md
set -u
fail=0
bad() { printf 'FAIL: %s\n' "$*"; fail=1; }

# R0: no junk-drawer packages
for d in utils common helpers misc lib shared; do
  [ -d "internal/$d" ] && bad "junk-drawer package internal/$d exists"
done

# importers <pattern> <search-root...>: list .go files whose text contains pattern.
# Paths are normalized ("./x" -> "x") so the case patterns below match what
# the rule names, whichever root was searched. _test.go files are exempt:
# the rules govern what ships, and integration tests assemble real
# dependencies (a temp SQLite, a Fiber app) instead of mocks.
importers() {
  grep -rl --include='*.go' --exclude='*_test.go' "$1" "${@:2}" 2>/dev/null | sed 's|^\./||' || true
}

# R1: fiber only in cmd, internal/proxy, internal/console
for f in $(importers 'github.com/gofiber/fiber' .); do
  case "$f" in
    cmd/*|internal/proxy/*|internal/console/*) ;;
    *) bad "fiber import outside cmd/proxy/console: $f" ;;
  esac
done

# R2: platform / database/sql / sqlite driver only in data owners (+ platform itself)
for f in $(importers 'goga/internal/platform' .); do
  case "$f" in
    internal/access/*|internal/registry/*|internal/usagelog/*|cmd/*|internal/platform/*) ;;
    *) bad "platform import outside data owners: $f" ;;
  esac
done
for f in $(importers '"database/sql"' internal); do
  case "$f" in internal/platform/*) ;; *) bad "database/sql outside platform: $f" ;; esac
done
for f in $(importers 'modernc.org/sqlite' .); do
  case "$f" in internal/platform/*) ;; *) bad "sqlite driver outside platform: $f" ;; esac
done

# R3: peer-import ban; proxy and console are importable only by cmd
for m in access registry usagelog; do
  for f in $(importers "goga/internal/$m" internal); do
    case "$f" in
      "internal/$m/"*|internal/proxy/*|internal/console/*) ;;
      *) bad "internal/$m imported by $f (allowed: proxy, console)" ;;
    esac
  done
done
for f in $(importers 'goga/internal/proxy' .); do
  case "$f" in internal/proxy/*|cmd/*) ;; *) bad "proxy imported by $f (allowed: cmd)" ;; esac
done
for f in $(importers 'goga/internal/console' .); do
  case "$f" in internal/console/*|cmd/*) ;; *) bad "console imported by $f (allowed: cmd)" ;; esac
done

# R4: pkg/openaiapi (published language) imports nothing internal, no fiber
for f in $(importers 'goga/internal' pkg); do
  bad "openaiapi imports internal package: $f"
done
for f in $(importers 'github.com/gofiber/fiber' pkg); do
  bad "openaiapi imports fiber: $f"
done

# R5: cycles / compile errors — active once go.mod exists
if [ -f go.mod ] && command -v go >/dev/null 2>&1; then
  go list ./... >/dev/null 2>&1 || bad "go list failed (compile error or import cycle)"
fi

if [ "$fail" -eq 0 ]; then
  printf 'arch-check: OK\n'
fi
exit "$fail"
