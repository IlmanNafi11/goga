# Feature map

The user-facing features of Goga, one file each, as the maintained source of
truth for verification. Each file says what a user sees, how to reach it, how
the harness drives it, and what bites.

The map is not the proof. `.verify/README.md` is the harness; `scripts/verify.sh`
is the gate. A feature marked here as mapped must be driven by a file in
`.verify/drives/`, and every drive must be mapped here.

## Surfaces

- Admin console API: `/admin/api` (cookie session `goga_session`), including
  `GET /admin/api/dashboard` (O12).
- Admin console page: `/admin/` + `/admin/static/*` — React/Vite/shadcn SPA
  with five destinations: Dashboard, Providers, Routing rules, Virtual keys,
  Logs (plus `/admin/login`).
- OpenAI-compatible proxy: `/v1/chat/completions` (user API key).

## Features

| Feature | File | Driven by |
|---|---|---|
| F0 Console page | [f0-console-page.md](f0-console-page.md) | `.verify/drives/f0-page.sh` |
| F1 Admin auth and console session | [f1-admin-auth.md](f1-admin-auth.md) | `.verify/drives/f1-admin-auth.sh` |
| F2 Provider registry | [f2-providers.md](f2-providers.md) | `.verify/drives/f2-providers.sh` |
| F3 Client chat completions | [f3-chat.md](f3-chat.md) | `.verify/drives/f3-chat.sh` |
| F4 Users and API keys | [f4-keys.md](f4-keys.md) | `.verify/drives/f4-keys.sh` |
| F5 Request log | [f5-logs.md](f5-logs.md) | `.verify/drives/f5-logs.sh` |
| F6 Dashboard and 24-hour metrics | [f6-dashboard.md](f6-dashboard.md) | `.verify/drives/f6-dashboard.sh` |
| F7 Routing rules | [f7-routing-rules.md](f7-routing-rules.md) | `.verify/drives/f7-routing-rules.sh` |

Adding a feature: copy the shape of an existing file, add a drive under
`.verify/drives/`, call it from `.verify/smoke.sh` in dependency order, and add
its row here. Removing a feature: delete both.

The real Google OAuth consent screen is not mapped: it needs external Google
credentials, so the harness drives the same Go code against
`.verify/stub-google.py` and unit tests drive it against an `httptest` fake
(`internal/console/auth_test.go`).

UI screens with no backend endpoint yet (explicit "coming from the backend"
states): Routing rules (`/admin/routing-rules`, proposed ADR-8; no Go route),
and the scope/rate-limit/allowed-IP fields of Virtual keys. Their rendered
shell text is checked in F0's bundle assertions and their absence from the API
is a known product gap (see `docs/architecture/ui-system.md`).
