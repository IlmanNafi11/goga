# UI system — Goga console

Source design system: `/data/home/projects/design/goga/docs/design/` (brief, tokens, components, specs, wireframes, Straye file `m974yrdhjpw4wh9maryfngv6cx8mr7na`). This file maps that design onto the real console implementation: tokens, shadcn/ui components, routes, Go API endpoints, and every gap where the design asks for something the backend does not provide yet.

Decision record: [ADR-7](decisions/ADR-7-google-signin-only.md) (Google-only admin sign-in), [ADR-4](decisions/ADR-4-additive-contract-evolution.md) (additive API).

## Stack and build pipeline

- Source: `internal/console/ui/` — React 19 + TypeScript + Vite 8 + Tailwind CSS v4 (`@tailwindcss/vite`) + shadcn/ui-style components on Radix primitives.
- `components.json` (shadcn/ui config): style `new-york`, Tailwind CSS variables, aliases `@/components`, `@/components/ui`, `@/lib`, `@/hooks`.
- Build: `cd internal/console/ui && bun run build` → `tsc -b && vite build`. Output goes to `internal/console/static/` (Vite `base: "/admin/static/"`), which Go embeds with `//go:embed static` (`internal/console/pages.go`).
- Single-binary constraint (ADR-1) preserved: only the built assets are embedded; `node_modules/` is gitignored and not needed at Go build time.
- Routes (SPA, `BrowserRouter basename="/admin"`): `/admin/` Dashboard, `/admin/providers`, `/admin/routing-rules`, `/admin/virtual-keys`, `/admin/logs`, `/admin/login`. Unknown paths show the Not found block. Go serves `index.html` for every non-file path under `/admin/` (`app.Get("/admin/*", admin.UIPage())`) and assets under `/admin/static/*`.

## Design tokens (light + dark)

Defined once in `internal/console/ui/src/styles/globals.css` under `@theme` and `.dark`, copied verbatim from `docs/design/tokens.json`:

| Token group | CSS variables | Values |
|---|---|---|
| Colour | `--color-background`, `--color-foreground`, `--color-card`, `--color-card-foreground`, `--color-popover`, `--color-popover-foreground`, `--color-muted`, `--color-muted-foreground`, `--color-border`, `--color-input`, `--color-ring`, `--color-primary`, `--color-primary-foreground`, `--color-primary-hover`, `--color-secondary`, `--color-secondary-foreground`, `--color-accent`, `--color-accent-foreground`, `--color-destructive`, `--color-destructive-foreground`, `--color-destructive-hover`, `--color-destructive-muted`, `--color-destructive-muted-foreground`, `--color-success`, `--color-success-muted`, `--color-success-muted-foreground`, `--color-warning`, `--color-warning-muted`, `--color-warning-muted-foreground`, `--color-disabled-foreground`, `--color-sidebar` | `tokens.json` `color.*.light` in `@theme`, `color.*.dark` in `.dark` |
| Space | `--spacing-1` … `--spacing-16` | 4/8/12/16/20/24/32/40/48/64px |
| Radius | `--radius-xs/sm/md/lg/full` | 4/6/8/12/999px |
| Elevation | `--shadow-card/header/popover/modal` | `tokens.json` `elevation` |
| Density | `--row-compact/comfortable/touch`, `--control-compact/comfortable/touch` | 36/44/56 and 28/36/44 |
| Breakpoints | `--breakpoint-sm/md/lg/xl` | 480/768/1024/1280 |
| Containers | `--container-content/prose/login/dialog/dialog-wide` | 1280/660/400/560/640 |
| Typography | `--font-sans` (Geist Variable), `--font-mono` (Geist Mono Variable), `--text-display/h1/h2/h3/body/caption` (+ line-height/weight/tracking) | `tokens.json` `type` |
| Motion | `--duration-instant/fast/base/slow/exit`, `--ease-enter/exit/move` | `tokens.json` `motion` |

`prefers-reduced-motion: reduce` collapses animations/transitions to 100 ms and one iteration.

## shadcn/ui components installed

| Component | File | Radix primitive / vendor | Used by |
|---|---|---|---|
| Button | `src/components/ui/button.tsx` | `@radix-ui/react-slot`, `class-variance-authority` | Sign in, page headers, dialogs, pagination |
| Input | `src/components/ui/input.tsx` | native input | dialogs, filters |
| Textarea | `src/components/ui/textarea.tsx` | native textarea | Virtual keys dialog (W10) |
| Label | `src/components/ui/label.tsx` | `@radix-ui/react-label` | forms |
| Select | `src/components/ui/select.tsx` | `@radix-ui/react-select` | Logs filters, pagination rows-per-page, dialogs |
| Checkbox | `src/components/ui/checkbox.tsx` | `@radix-ui/react-checkbox` | Virtual keys scope (W10) |
| Switch | `src/components/ui/switch.tsx` | `@radix-ui/react-switch` | Providers enabled toggles (W9) |
| Badge | `src/components/ui/badge.tsx` | CVA | Logs status, chips |
| Card | `src/components/ui/card.tsx` | — | Dashboard stat cards |
| Table | `src/components/ui/table.tsx` | — | Dashboard, Logs, Providers, Routing rules, Virtual keys |
| Dialog | `src/components/ui/dialog.tsx` | `@radix-ui/react-dialog` | Create/Edit dialogs, Logs detail sheet |
| AlertDialog | `src/components/ui/alert-dialog.tsx` | `@radix-ui/react-alert-dialog` | destructive confirms |
| DropdownMenu | `src/components/ui/dropdown-menu.tsx` | `@radix-ui/react-dropdown-menu` | theme menu, account menu, row actions |
| Tooltip | `src/components/ui/tooltip.tsx` | `@radix-ui/react-tooltip` | icon buttons |
| Popover | `src/components/ui/popover.tsx` | `@radix-ui/react-popover` | filter popovers |
| Command | `src/components/ui/command.tsx` | `cmdk` | comboboxes (W10) |
| Sonner (toast) | `src/components/ui/sonner.tsx` | `sonner` | toasts |
| Skeleton | `src/components/ui/skeleton.tsx` | — | loading states |
| Separator | `src/components/ui/separator.tsx` | `@radix-ui/react-separator` | layout |
| Pagination | `src/components/ui/pagination.tsx` | Select + Button | all tables |

Shell-specific components: `src/layouts/AppShell.tsx` (sidebar 240px ≥1024px, 64px icon rail 768–1023px, 64px bottom nav <768px with 5 fixed destinations, theme menu Light/Dark/System, account menu with email + Sign out), `src/components/brand-mark.tsx`.

## Screen map

| Straye screen / spec | Go route (SPA) | Go API used | Backend status |
|---|---|---|---|
| Sign in (`specs/sign-in.md`) | `/admin/login` | `GET /admin/api/auth/google` (302 to Google), `GET /admin/api/auth/callback`, `POST /admin/api/auth/logout` | Implemented (W5/W6) |
| Dashboard (`specs/dashboard.md`) | `/admin/` | `GET /admin/api/dashboard` (24h aggregate from `usagelog.Summary` + 10 newest rows), `GET /admin/api/logs` (cursor pages) | Implemented (W8); missing log fields render `-` |
| Providers (`specs/providers.md`) | `/admin/providers` | `GET /admin/api/providers`, `GET /admin/api/providers/{id}`, `PUT /admin/api/providers/{id}` (id 0 = create; `enabled` persisted; empty `connections` allowed), `DELETE /admin/api/providers/{id}` (204) | Implemented for provider + keys (W9); models table/probe are gaps — see gap table |
| Routing rules (`specs/routing-rules.md`) | `/admin/routing-rules` | none | **Gap implemented as explicit state (W10)**: empty state + create dialog shell; backend domain proposed as ADR-8 |
| Virtual keys (`specs/virtual-keys.md`) | `/admin/virtual-keys` | `GET/POST /admin/api/users`, `POST/GET /admin/api/users/{id}/apikeys`, `DELETE /admin/api/apikeys/{id}` | Partially implemented (W10): real user list + key issue/revoke + one-time secret block; scope/rate-limit/allowed-IPs fields are disabled coming-from-backend — ADR-8 |
| Logs (`specs/logs.md`) | `/admin/logs` | `GET /admin/api/logs` (`user_id`, `model`, `status`, `status_group=success\|error`, `error_code`, `from`, `to`, `cursor`, `limit`) | Implemented for existing fields (W9); missing columns render `-` — see gap table |

## Backend gaps (real Go API exists vs design asks more)

The design documents describe a vendor console that has more surface than Goga's current Go API. This list is the honest mapping: where the Go API has no endpoint, the screen shows an explicit coming-from-backend state, never fake data.

| Design feature | Needed endpoint / data | Go API today | Resolution |
|---|---|---|---|
| Dashboard metrics (4 stat cards: Total requests, Success rate, Avg latency, Total tokens) | `GET /admin/api/dashboard` (24h aggregate over `request_log`) | **Implemented in W8**: `usagelog.Summary(ctx, from)` returns `total_requests`, `success_requests`, `avg_latency_ms`, `total_tokens`; `console.handleDashboard` adds `recent` (10 newest rows). Success = `status=200 AND error_code=''` | Done — additive endpoint (ADR-4); response documented below |
| Provider list with per-provider keys table (Name masked, Weight, Enabled switch, actions), model list (context/cost/cache columns), Probe, Refresh models, Add/Edit model | provider/connection CRUD, `enabled` on provider and connection, `api_key_prefix`; no weight, model table or probe | **Implemented in W9**: provider list/get/put/delete, `enabled` persisted on create and update, empty `connections` allowed so the Create provider dialog has no key fields, per-key enabled toggle (key switches disabled when the provider is off) | Models table, weight, probe, Refresh models and Add model have no backend: buttons render disabled with an explicit coming-from-backend state, never fake data (proposed ADR-8) |
| Virtual keys (scope providers+models, routing rules, token/request/IP rate limits with reset periods, allowed IPs, expiry choices, one-time secret) | new tables/endpoints | **Implemented in W10**: existing user API key surface (`users` + `api_keys`: id, prefix, expires_at, status, revoke) with one-time secret block and expiry presets (7/30/90 days or custom). Scope, three rate limits with reset periods and allowed IPs have no backend | Coming-from-backend fields are shown disabled with an explicit notice; no fake data; proposed ADR-8 |
| Logs: Type, IP, Virtual key name, Routing rule, TTFT, tokens split | fields on log rows | **Implemented in W9**: `request_log` has model, status, error_code, attempts, prompt/completion tokens, latency_ms, user_agent, started_at, user_id, api_key_id, provider_id, connection_id; `GET /admin/api/logs` adds `status_group=success\|error` (resolved in `usagelog.QueryFilter.StatusGroup`). The Logs screen maps Time, Type (from endpoint), Model, Latency, Tokens, Status and the detail sheet; IP, virtual key name, routing rule, TTFT and token split have no columns and render `-` | Missing fields listed for ADR-8 |
| Routing rules | `GET/POST/PUT/DELETE /admin/api/routing-rules` + schema | **Implemented in W10**: empty state (`No routing rules yet.` + `Create rule`), create dialog shell (identifier, target provider/model, fallbacks) disabled with an explicit coming-from-backend notice; no fake rule rows | Backend domain proposed as **ADR-8** (`routing_rules` table, CRUD endpoints, rule identifier resolved in `/models`, probe endpoint) |

## Additive endpoint added for the Dashboard (W8)

`GET /admin/api/dashboard` (session required, same 401/403 as other admin routes):

```json
{
  "total_requests": 3,
  "success_requests": 3,
  "avg_latency_ms": 1,
  "total_tokens": 30,
  "recent": []
}
```

- `total_requests`, `success_requests`, `avg_latency_ms`, `total_tokens` are the 24-hour aggregate (`usagelog.Store.Summary`); `avg_latency_ms` is rounded to the nearest integer and `0` when there are no rows; `total_tokens` sums `prompt_tokens + completion_tokens` with NULL counted as 0.
- `success_requests` counts `status = 200 AND error_code = ''` (a 200 mid-stream SSE error carries an `error_code` and is a failure).
- `recent` is the 10 newest `request_log` rows (same shape as O8 `rows`); paging uses `GET /admin/api/logs?limit=N&cursor=...`.
- Errors use the one envelope: `unauthorized_admin` 401, `forbidden_admin` 403, `validation_failed` 422, `internal_error` 500.

## Additive changes from W9

- `PUT /admin/api/providers/{id}` now accepts optional `"enabled": bool` (default `true` when omitted, preserving O7's old behavior) and accepts an empty `connections` array (create provider without keys; add keys from the provider detail afterwards). `GET /admin/api/providers/{id}` returns `connections: []` (never `null`) when empty.
- `DELETE /admin/api/providers/{id}` deletes a provider and its connections (204; unknown id → 404 `provider_not_found`) and invalidates the proxy snapshot.
- `GET /admin/api/logs` accepts `status_group=success` (status 200 and empty `error_code`) or `status_group=error` (anything else, including a 200 mid-stream SSE error); invalid values are 422 `validation_failed`. Exact `status` still takes precedence when both are given.

## Backend gaps proposed as ADR-8

The following backend capabilities are requested by the Straye design and are not part of Goga's current data model; each needs its own ADR (**ADR-8**) and schema change before the UI can become live:

| Gap | Proposed endpoints / schema | Screens affected |
|---|---|---|
| Routing rules | `routing_rules(id, identifier UNIQUE, target_provider_id, target_model, created_at, updated_at)` + `routing_rule_fallbacks(rule_id, position, provider_id, model)`; `GET/POST /admin/api/routing-rules`, `GET/PUT/DELETE /admin/api/routing-rules/{id}`, `POST /admin/api/routing-rules/{id}/probe`; `/v1/models` lists rule identifiers | Routing rules |
| Virtual key scope and limits | scope providers/models, routing rules, max tokens/max requests/max IPs with reset periods, allowed IPs on `api_keys` (or a new `virtual_keys` table); CRUD endpoints | Virtual keys |
| Provider model table and probe | `provider_models(provider_id, model, context, input_cost, output_cost, cache_read_cost, cache_write_cost)`; `GET/PUT /admin/api/providers/{id}/models`, `POST /admin/api/providers/{id}/probe`; `DELETE /admin/api/providers/{id}` exists already | Providers |
| Provider key weight | `connections.weight` (default 10) and traffic split by weight; `api_key_prefix` is already returned | Providers |
| Log enrichment | `request_log` columns for client IP, virtual key name, routing rule identifier, TTFT, cache tokens | Dashboard, Logs |

Until ADR-8 lands, these screens show real data where the API exists, an explicit coming-from-backend notice where it does not, and never mock rows.

## Commands

```sh
cd internal/console/ui && bun install     # first time
cd internal/console/ui && bun run build   # writes internal/console/static/
go test ./internal/console/ -run UI       # Go-side assertions on the built bundle
```

## Verification

- Go test `internal/console/ui_test.go` asserts: `/admin/` 200 `text/html`; `#root` mount; JS and CSS assets served; design tokens present in CSS (light + dark); 5 destination labels, `Sign in to Goga`, `Continue with Google`, `/admin/api/auth/google` in the bundle; no `auth/login`, `auth/password`, `password_required`, `must_change_password`, no `sk-goga-`, no `auth0_sub`; asset traversal 404.
- Harness drive `.verify/drives/f0-page.sh` asserts the same against the running binary.
- Browser checks (headless Chromium via playwright-core) during build: no console errors, no horizontal overflow at 320/390/768/900/1280, sidebar 240px at 1280, 64px rail at 900/768, 64px bottom nav with 5 items below 768, dark mode class + `rgb(9, 9, 11)` background.
