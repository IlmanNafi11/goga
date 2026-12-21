# Feature map

The user-facing features of Goga, one file each, as the maintained source of
truth for verification. Each file says what a user sees, how to reach it, how
the harness drives it, and what bites.

The map is not the proof. `.verify/README.md` is the harness; `scripts/verify.sh`
is the gate. A feature marked here as mapped must be driven by a file in
`.verify/drives/`, and every drive must be mapped here.

Known gap, recorded 2026-12-21: the embedded console page (`/admin/` and
`/admin/static/*`, `internal/console/pages.go`) is not mounted by
`cmd/goga/main.go`, so in the running binary it answers 404. The page is
covered by unit tests only (`internal/console/ui_test.go`). That is a product
question for the owner (is the UI meant to be served?), so the map does not
drive it: see F1's Gotchas.

| Feature | File | Driven by |
|---|---|---|
| F1 Bootstrap and admin session | [f1-bootstrap.md](f1-bootstrap.md) | `.verify/drives/f1-bootstrap.sh` |
| F2 Provider registry | [f2-providers.md](f2-providers.md) | `.verify/drives/f2-providers.sh` |
| F3 Client chat completions | [f3-chat.md](f3-chat.md) | `.verify/drives/f3-chat.sh` |
| F4 Users and API keys | [f4-keys.md](f4-keys.md) | `.verify/drives/f4-keys.sh` |
| F5 Request log | [f5-logs.md](f5-logs.md) | `.verify/drives/f5-logs.sh` |

Adding a feature: copy the shape of an existing file, add a drive under
`.verify/drives/`, call it from `.verify/smoke.sh` in dependency order, and add
its row here. Removing a feature: delete both.
