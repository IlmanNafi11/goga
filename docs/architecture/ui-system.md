# UI system — Goga console

Source design system: `/data/home/projects/design/goga/docs/design/` (brief, tokens, components, specs, wireframes, Straye file `m974yrdhjpw4wh9maryfngv6cx8mr7na`). This file maps that design onto the real console implementation: tokens, shadcn/ui components, routes, Go API endpoints, and every gap where the design asks for something the backend does not provide yet.

Decision record: [ADR-7](decisions/ADR-7-google-signin-only.md) (Google-only admin sign-in), [ADR-4](decisions/ADR-4-additive-contract-evolution.md) (additive API), [ADR-8](decisions/ADR-8-provider-models-weight-probe.md) (provider models, connection weight, probe).

## Stack and build pipeline

- Source: `internal/console/ui/` — React 19 + TypeScript + Vite 8 + Tailwind CSS v4 (`@tailwindcss/vite`) + shadcn/ui-style components on Radix primitives.
- `components.json` (shadcn/ui config): style `new-york`, Tailwind CSS variables, aliases `@/components`, `@/components/ui`, `@/lib`, `@/hooks`.
- Build: `cd internal/console/ui && bun run build` → `tsc -b && vite build`. Output goes to `internal/console/static/` (Vite `base: "/admin/static/"`), which Go embeds with `//go:embed static` (`internal/console/pages.go`).
- Single-binary constraint (ADR-1) preserved: only the built assets are embedded; `node_modules/` is gitignored and not needed at Go build time.
- Routes (SPA, `BrowserRouter basename="/admin"`): `/admin/` Dashboard, `/admin/providers`, `/admin/routing-rules`, `/admin/virtual-keys`, `/admin/logs`, `/admin/login`. Unknown paths show the Not found block. Go serves `index.html` for every non-file path under `/admin/` (`app.Get("/admin/*", admin.UIPage())`) and assets under `/admin/static/*`.
- Providers detail route: `specs/providers.md` defines `/providers/<provider-id>`; the current SPA keeps the selected provider in state on `/admin/providers` without a path segment (`App.tsx` has no `/providers/:id` route, `Providers.tsx` uses `selectedId` state) — recorded as a parity gap in the UI System parity table below.

## Design tokens (light + dark)

Defined once in `internal/console/ui/src/styles/globals.css` under `@theme` and `.dark`, sourced from `docs/design/tokens.json`. The colour, space, radius, elevation, density, breakpoint, container, typography and motion values already match `tokens.json` exactly (checked by `scripts/ui-parity-check.sh`); the rows marked **gap** are values present in `tokens.json` and Straye that `globals.css` does not define yet:

| Token group | CSS variables | Values |
|---|---|---|
| Colour | `--color-background`, `--color-foreground`, `--color-card`, `--color-card-foreground`, `--color-popover`, `--color-popover-foreground`, `--color-muted`, `--color-muted-foreground`, `--color-border`, `--color-input`, `--color-ring`, `--color-primary`, `--color-primary-foreground`, `--color-primary-hover`, `--color-secondary`, `--color-secondary-foreground`, `--color-accent`, `--color-accent-foreground`, `--color-destructive`, `--color-destructive-foreground`, `--color-destructive-hover`, `--color-destructive-muted`, `--color-destructive-muted-foreground`, `--color-success`, `--color-success-muted`, `--color-success-muted-foreground`, `--color-warning`, `--color-warning-muted`, `--color-warning-muted-foreground`, `--color-disabled-foreground`, `--color-sidebar` (31 warna, light + `dark` block; nilainya identik dengan Straye + `tokens.json` — dicek di bagian "UI System parity") |
| Space | `--spacing-1` … `--spacing-16` | 4/8/12/16/20/24/32/40/48/64px |
| Radius | `--radius-xs/sm/md/lg/full` | 4/6/8/12/999px |
| Elevation | `--shadow-card/header/popover/modal` | `tokens.json` `elevation` |
| Density | `--row-compact/comfortable/touch`, `--control-compact/comfortable/touch` | 36/44/56 and 28/36/44 |
| Opacity | **gap** — `--opacity-muted` (70%) dan `--opacity-disabled` (55%) ada di `tokens.json` dan Straye, belum didefinisikan di `globals.css` | 70% / 55% |
| Font weights / numeric feature | **gap** — `--font-weight-regular/medium/semibold/bold` dan `fontFeature.numeric` (`tabular-nums`) ada di `tokens.json`/Straye, belum didefinisikan di `globals.css` (kelas `.tabular` hardcode) | 400/500/600/700 · tabular-nums |
| Breakpoints | `--breakpoint-sm/md/lg/xl` | 480/768/1024/1280 |
| Containers | `--container-content/prose/login/dialog/dialog-wide` | 1280/660/400/560/640 |
| Typography | `--font-sans` (Geist Variable), `--font-mono` (Geist Mono Variable), `--text-display/h1/h2/h3/body/caption` (+ line-height/weight/tracking) — **gap**: `--text-body--letter-spacing` (`0`) belum ada di `globals.css` | `tokens.json` `type` |
| Motion | `--duration-instant/fast/base/slow/exit`, `--ease-enter/exit/move` — **gap**: `--ease-linear` dari `tokens.json` belum ada | `tokens.json` `motion` |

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
| Providers (`specs/providers.md`) | `/admin/providers` (design: `/providers/<provider-id>`) | `GET /admin/api/providers`, `GET /admin/api/providers/{id}`, `PUT /admin/api/providers/{id}` (id 0 = create; `enabled`, `connections[].weight`; empty `connections` allowed), `DELETE /admin/api/providers/{id}` (204), `GET/POST /admin/api/providers/{id}/models`, `PUT/DELETE /admin/api/providers/{id}/models/{model_id}`, `POST /admin/api/providers/{id}/probe` | Implemented for provider + keys (W9); models, weight, probe are ADR-8 (schema v4 landed in docs/platform; UI + registry/proxy implementation planned as X1–X8) |
| Routing rules (`specs/routing-rules.md`) | `/admin/routing-rules` | `GET/POST /admin/api/routing-rules` (O19/O20), `GET/PUT/DELETE /admin/api/routing-rules/{id}` (O21–O23), `POST /admin/api/routing-rules/{id}/probe` (O24), `POST /admin/api/providers/{id}/probe` (O18, per-row probe in dialog), `GET /v1/models` (O25) | Implemented (Y1–Y8, ADR-9): live list/table/cards/pagination/probe/delete + create/edit dialog with provider/model comboboxes, drag + keyboard reorder and per-hop probe — see "Routing rules page — Straye parity & backend design" below |
| Virtual keys (`specs/virtual-keys.md`) | `/admin/virtual-keys` | `GET/POST /admin/api/users`, `POST/GET /admin/api/users/{id}/apikeys`, `DELETE /admin/api/apikeys/{id}` | Partially implemented (W10): real user list + key issue/revoke + one-time secret block; scope/rate-limit/allowed-IPs fields are disabled coming-from-backend — backend gap |
| Logs (`specs/logs.md`) | `/admin/logs` | `GET /admin/api/logs` (`user_id`, `model`, `status`, `status_group=success\|error`, `error_code`, `from`, `to`, `cursor`, `limit`) | Implemented for existing fields (W9); missing columns render `-` — see gap table |

## Backend gaps (real Go API exists vs design asks more)

The design documents describe a vendor console that has more surface than Goga's current Go API. This list is the honest mapping: where the Go API has no endpoint, the screen shows an explicit coming-from-backend state, never fake data.

| Design feature | Needed endpoint / data | Go API today | Resolution |
|---|---|---|---|
| Dashboard metrics (4 stat cards: Total requests, Success rate, Avg latency, Total tokens) | `GET /admin/api/dashboard` (24h aggregate over `request_log`) | **Implemented in W8**: `usagelog.Summary(ctx, from)` returns `total_requests`, `success_requests`, `avg_latency_ms`, `total_tokens`; `console.handleDashboard` adds `recent` (10 newest rows). Success = `status=200 AND error_code=''` | Done — additive endpoint (ADR-4); response documented below |
| Provider list with per-provider keys table (Name masked, Weight, Enabled switch, actions), model list (context/cost/cache columns), Probe, Refresh models, Add/Edit model | provider/connection CRUD, `enabled` on provider and connection, `weight`, `provider_models`, probe | **Implemented in W9**: provider list/get/put/delete, `enabled` persisted on create and update, empty `connections` allowed so the Create provider dialog has no key fields, per-key enabled toggle (key switches disabled when the provider is off). **ADR-8**: schema v4 adds `connections.weight` + `provider_models`; contracts O14–O18 define models CRUD + probe | Models table, weight, probe, Refresh models and Add model have no backend implementation yet: buttons render disabled with an explicit coming-from-backend state, never fake data. Implementation units X1–X8 in `tasks/plan.md` |
| Virtual keys (scope providers+models, routing rules, token/request/IP rate limits with reset periods, allowed IPs, expiry choices, one-time secret) | new tables/endpoints | **Implemented in W10**: existing user API key surface (`users` + `api_keys`: id, prefix, expires_at, status, revoke) with one-time secret block and expiry presets (7/30/90 days or custom). Scope, three rate limits with reset periods and allowed IPs have no backend | Coming-from-backend fields are shown disabled with an explicit notice; no fake data; backend gap not covered by ADR-8 |
| Logs: Type, IP, Virtual key name, Routing rule, TTFT, tokens split | fields on log rows | **Implemented in W9**: `request_log` has model, status, error_code, attempts, prompt/completion tokens, latency_ms, user_agent, started_at, user_id, api_key_id, provider_id, connection_id; `GET /admin/api/logs` adds `status_group=success\|error` (resolved in `usagelog.QueryFilter.StatusGroup`). The Logs screen maps Time, Type (from endpoint), Model, Latency, Tokens, Status and the detail sheet; IP, virtual key name, routing rule, TTFT and token split have no columns and render `-` | Missing fields listed as remaining gaps below |
| Routing rules | `GET/POST/PUT/DELETE /admin/api/routing-rules` + schema | **Implemented (Y1–Y8, ADR-9)**: `routing_rules` + `routing_rule_hops` (schema v5), O19–O24 admin CRUD/probe, proxy rule resolution + hop failover, `GET /v1/models` (O25), Logs rows carry `routing_rule_id`/`resolved_model`; UI list/table/cards/pagination/delete/probe + create/edit dialog (combobox, drag/keyboard reorder, validation, per-hop probe) | Done — no routing-rules backend gap remains |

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

## Backend gaps: resolved by ADR-8, remaining gaps

The Provider Registry gaps are decided by [ADR-8](decisions/ADR-8-provider-models-weight-probe.md):

| Gap | Decision (ADR-8) | Endpoint / schema | Status |
|---|---|---|---|
| Provider model table | Provider Registry owns `provider_models` (manual model + context + 4 costs in micro-USD) | `GET/POST /admin/api/providers/{id}/models` (O14/O15), `PUT/DELETE /admin/api/providers/{id}/models/{model_id}` (O16/O17), schema v4 | Implemented (X3, X5, X6) |
| Provider key weight | `connections.weight` 1..100 default 10, traffic split by weight across enabled connections | O7 additive field, O3 snapshot `Weight`, `schema.sql` v4 | Implemented (X2, X5) |
| Probe | Operator-triggered synchronous probe with 30 s timeout, TTFT + latency + OK/error, no request_log row, no background prober | `POST /admin/api/providers/{id}/probe` (O18), diagram `diagrams/flow-probe.svg` | Implemented (X4, X6) |

Remaining backend gaps not covered by ADR-8 (each needs its own ADR before the UI can become live):

| Gap | Proposed endpoints / schema | Screens affected |
|---|---|---|
| Routing rules | **Implemented by ADR-9 (Y1–Y8, 2026-12-27)**: `routing_rules(id, identifier UNIQUE NOCASE, created_at, updated_at)` + `routing_rule_hops(rule_id, position, provider_id, model, created_at, updated_at)`; `GET/POST /admin/api/routing-rules` (O19/O20), `GET/PUT/DELETE /admin/api/routing-rules/{id}` (O21–O23), `POST /admin/api/routing-rules/{id}/probe` (O24), `GET /v1/models` (O25); `request_log.routing_rule_id` + `request_log.resolved_model` | Routing rules (resolved; no gap remains) |
| Virtual key scope and limits | scope providers/models, routing rules, max tokens/max requests/max IPs with reset periods, allowed IPs on `api_keys` (or a new `virtual_keys` table); CRUD endpoints | Virtual keys |
| Log enrichment | `request_log` columns for client IP, virtual key name, routing rule identifier, TTFT, cache tokens | Dashboard, Logs |

Until the remaining ADR lands, these screens show real data where the API exists, an explicit coming-from-backend notice where it does not, and never mock rows.

## Providers page — routing requirements & Straye parity (2026-12-26 audit)

This section is the implementation blueprint for the Providers screen and the UI System changes requested ("halaman Provider dan perubahan UI System agar sama dengan yang ada di straye"). Every value below was read from the Straye file with `get_jsx` / `get_computed_styles` / `get_tokens` on 2026-12-26; artboard **Providers — Detail** `gxqivc97uo8h` (Desktop), **Providers — Phone 390** `vz9ttausxspc` (Mobile), **Add provider** `9lm4ouqlxsuu`, **Add provider key** `4n1wi1hapl2m`, **Probe toasts** `vcwdfyrv2p70` (Dialogs). Spec source: `/data/home/projects/design/goga/docs/design/specs/providers.md`, `components.md`, `language.md`, `typography.md`, `motion.md`, `accessibility.md`.

### What the current console does vs what Straye shows

| Area | Current console (`internal/console/ui/src/pages/Providers.tsx`, `styles/globals.css`) | Straye design | Gap / decision |
|---|---|---|---|
| Sub-sidebar count + filter | Sub-nav has heading `Providers` + caption `OpenAI-compatible`, no provider count, no filter input | Heading `Providers` + count `4` (`11px` medium `muted-foreground`), caption `OpenAI-compatible endpoints`, search box `Filter providers` (`h-32px`, radius `md`, 1px `border`, icon `Search` 14px) shown above the list (spec: only when count > 12) | Add count; add filter input visible when providers > 12 (spec edge case) |
| Sub-nav item | Name + green dot + host line (`pl-4 text-xs`), height auto (`px-3 py-2`, ~54px), selected `accent` fill + `accent-foreground` text + `before` 3px bar; no 28×28 icon frame; name 14px/500 | `56px` height, `gap 10px`, `padding-left 9px`, `padding-right 12px`, 28×28 `card` icon frame (`border --color-border`, radius `md`) with 8px enabled dot (`success`/muted), name 13px/500 `foreground` (muted when disabled) + host in mono 11px `muted-foreground`, selected bg `accent` (`#eef2ff`), text `accent-foreground` (`#4f46e5`), 3px×28px `primary` bar; exactly one selected | Align item to 56px with 28×28 frame + 8px dot + host line (`hostOf`, already exists); keep exactly one selected item (`accent` fill, `accent-foreground` text, 3px `primary` bar) |
| Sub-nav footer | `Add new provider` outline button in footer (`border-t`, `p-3`) | Same: 36px outline button, `bg-card`, `border --color-input`, Plus 16px, full width, footer `p-3` `bg-background` `border-t` | Match button border to `--color-input`, keep footer pinned |
| Provider header | Name h1 + Switch + `Enabled` label + Edit + Ellipsis menu; base URL; hint. No key/model count meta, no Enabled status badge | Name `h1 text-h1 font-semibold` + status badge (`h-22px`, `px-2.5`, 11px semibold, `success-muted`/`success-muted-foreground`, Check icon 12px, text `Enabled`) when enabled; actions: `Edit` (36px, `bg-card`, `border --color-input`, Pencil 16) + ghost `Ellipsis` 36×36 (`border --color-border`); meta row: link icon 14 + base URL mono 13 `muted-foreground`, divider 1×14 `border`, `N configuration keys`, divider, `N models`; hint 12px `muted-foreground` `Enabled off disables every key on this provider. Each key can be switched off on its own.` (phone: `Off disables every key on this provider.`) | Add the status badge and the meta row (key count from the selected provider, model count from `total` in O14). **Discrepancy to resolve explicitly:** the desktop Straye artboard shows the `Enabled` badge and **no switch** (`get_jsx 44yrbjbgv4fy`), while the phone artboard draws `role="switch" aria-label="Enabled — OpenAI Production"` 36×20 (`get_jsx vz9ttausxspc`) and the spec/accesibility table say the provider header has an Enabled switch (`aria-label="Enabled — <provider name>"`). Conservative choice: keep the Enabled switch (required to act without opening the dialog, matches spec + phone + a11y name) and render the status badge next to the title as the second signal, styled exactly like the Straye badge; the switch toggle stays the only provider enable control outside the Edit dialog |
| Configuration keys table | Table with Name/Weight/Enabled/Action; Weight hardcoded `-`; Update button shows "not supported" toast; no delete; no Edit key dialog | Header: `Name` (masked key in mono 13 500) · `Weight` (100px, tabular) · `Enabled` (100px switch) · `Action` (48px right, 32×32 ghost Ellipsis, border `--color-border`); rows 44px, header 36px, grid `minmax(160px,1fr) 100px 100px 48px`; title row: `Configuration keys` h3 + caption `N keys · traffic split by weight · disabled keys are skipped` + `Add key` button (36px outline `border --color-input`); disabled key row name muted; action dropdown `Update` + `Delete`; phone: stacked cards with masked key title (mono 13), `Weight N` caption (mono 12), 40×24 switch + 36×36 action button | Wire Weight from backend (`connections[].weight`, ADR-8); add Edit key (`API key` secret with reveal, `Weight`, `Enabled`, footer `Save key`) and Delete key confirmation; update action dropdown to `Update` / `Delete`; switch `aria-label="Enabled — key <masked>"`; when provider off, key switches disabled + hint `Provider disabled — all keys are skipped.` |
| Add key dialog | Only `API key` input | Title `Add key`; description `<provider> · keys receive traffic by weight. Disabled keys are skipped.`; fields: `API key` (secret with reveal toggle, helper `Stored server-side. Shown masked after saving.`), `Weight` (number, default `10`, helper `Higher weight receives more traffic across this provider's keys.`), `Enabled` (switch row, default on, helper `Off skips this key only. Other keys on this provider keep serving.`); footer Cancel / `Add key` | Add `Weight` (1..100) and `Enabled` fields; validation `Weight must be a whole number from 1 to 100.`; send `weight` in O7 connections |
| Create/Edit provider dialog | Name, Base URL (accepts `http://localhost:` too), Enabled switch. Footer Cancel / Add provider or Save | Title `Add provider` (create) / `Edit provider` (edit); description `Only OpenAI-compatible endpoints are supported. There is no provider catalogue.`; fields `Name`, `Base URL` (helper `OpenAI-compatible base URL, e.g. https://api.openai.com/v1`), Enabled switch row with helper `Off disables every key on this provider. Requests routed here fall back to the rule's next target.`; footer Cancel / `Add provider` (with Plus icon) or `Save` | Keep existing fields; align title `Add provider` for create (currently "Create provider"), description and helper copy; backend still validates `https://` or `http://localhost:` (registry `SaveProvider`) while design copy says must start with `https://` — record as intentional backend allowance (`http://localhost` for test/stub, e2e) |
| Models section | Table header exists but body is a single coming-from-backend row; Refresh models / Add model disabled; no pagination | Title `Models` h3 + caption `N models · context in tokens, costs in $ per 1M`; actions `Refresh models` (outline 36px, RefreshCw) + `Add model` (outline 36px, Plus); table columns `Model` (minmax 180, mono 13), `Context` (64, right, `128K`/`1M`/`-`), `Input $/M`, `Output $/M` (84 each), `Cache read`, `Cache write` (92 each), Probe (92), Update (36); row 44px; Probe = `sm` outline button `h-28px` with Play 12px + "Probe", `aria-label="Probe <model> on <provider>"`; Update = 32×32 ghost Pencil, `aria-label="Update <model>"`; pagination footer 48px `1–10 of N` + `Page X of Y` + prev/next 32×32; phone: stacked cards with model id + `Context X`, 3-column cost grid (`INPUT $/M`, `OUTPUT $/M`, `CACHE READ`), Probe + Update buttons | Implement real model table from O14 (`provider_models`), add/update/delete model dialogs (`Add model`/`Update model`, fields `Model id`, `Context` (suffix `tokens`), `Input cost` (prefix `$`, suffix `/M`), `Output cost`, `Cache read`, `Cache write`, all optional → NULL = `-`), pagination via O14, Probe via O18. Refresh models button stays disabled/coming-from-backend until a `/models` provider discovery op exists (not in ADR-8 — manual add only) |
| Probe | Not implemented | Toast success: `Probe passed — <model>` / `TTFT 420 ms · Latency 1.24 s · OK` (4s); error: `Probe failed — <model>` / `<mapped reason>. Check the base URL and retry.` (8s); loading after 600ms `Probing <model>…` / `Waiting for the first token (max 30 s)`; 30s client timeout; 401→`API key rejected`, 404→`Model not found at this provider`, 429→`Rate limited by provider`, 5xx→`Upstream error <code>`, timeout→`No response within 30s` | Add Probe button per model row (disabled while in flight, `aria-busy`), call O18, map results to Sonner toasts, format TTFT/latency with `ms`/`s` |
| Phone layout (<768px) | Sub-nav hides; no phone provider chooser; models are desktop table only (plus old coming-from-backend text) | Header h1 20px + 36×36 Add provider button; provider chooser Select (44px) with icon + name + chevron; Enabled switch inline with name (36×20); hint 11px; keys as stacked cards; models as stacked cards; pagination text `1–10 of 42 · Page 1 of 5`; bottom nav labels `Dashboard`, `Providers`, `Rules`, `Keys`, `Logs` | Add provider chooser Select below `lg`; change bottom-nav labels to `Rules` and `Keys` (short labels, `aria-label` keeps full name); render models as stacked cards below `md`; keep tables scrollable on tablet |
| Header meta line + counts | Not shown | `2 configuration keys` · `42 models` | Fetch models list (or count) with O14 to display counts and "42 models" caption |
| Tokens in CSS | `globals.css` has 98 vars from `@theme` + 31 dark colours; missing `--opacity-muted` (70%), `--opacity-disabled` (55%), `--font-weight-regular/medium/semibold/bold` (400/500/600/700), `--fontFeature-numeric` (`tabular-nums`) and `--ease-linear` (`linear`) from `tokens.json` (Straye also defines 81 tokens: colours + type + spacing + radius + breakpoint + container + opacity; it does not define elevation/density/motion tokens) | `tokens.json` full groups + Straye tokens | Add the 4 missing CSS custom properties and `--ease-linear` to `globals.css` `@theme` so every `tokens.json` value exists under a CSS variable; keep existing Tailwind `--text-*` naming (already matches `tokens.json` `type`). Also align `--color-sidebar` dark `#0c0c0e` (already matches Straye) |
| Design tokens in evidence | 68/68 contrast pairs pass in `/data/home/projects/design/goga/docs/design/evidence/contrast-final.txt`; Straye tokens dump `evidence/straye-tokens.json` (81 tokens) matches `tokens.json` one-to-one for colour/space/radius/type/breakpoint/container/opacity/font family/weight | `get_tokens` output: 31 colour + spacing 10 + radius 5 + breakpoints 4 + containers 5 + fontFamily 2 + fontSize 6 + fontWeight 4 + letterSpacing 6 + lineHeight 6 + opacity 2 | No new colour pairs are introduced; parity check is the command in "Commands" below |

### Providers — required interactions (each backed by O7/O14–O18, ADR-8)

1. Sub-sidebar list: `GET /admin/api/providers` → sorted as returned (design wants created/updated descending — open item: `registry.ListProviders` currently `ORDER BY id`; reverse client-side or add `ORDER BY updated_at DESC` as additive behaviour change? Changing order is breaking per contracts.md; keep `ORDER BY id` server-side and sort descending client-side if the design requires; default first item selected on `/providers`). Selected item = `accent` fill + `accent-foreground` text + 3px `primary` bar; all others transparent + `foreground`; `aria-current="page"` only on selected.
2. Create provider (`Add new provider`): dialog Name, Base URL, Enabled → `PUT /admin/api/providers/0` body `{name, base_url, enabled, connections: []}` → new provider selected and listed.
3. Edit provider: dialog prefilled Name, Base URL, Enabled → `PUT /admin/api/providers/{id}` with existing connections' `id`, `enabled`, `weight` and no `api_key` (secret unchanged).
4. Provider Enabled switch: optimistic toggle → `PUT /admin/api/providers/{id}` with all connections untouched; toast `Provider enabled` / `Provider disabled — all keys on this provider are skipped.`; on failure revert + error toast. When provider is off, key switches are disabled (`aria-disabled="true"`, hint `Provider disabled — all keys are skipped.`) and keep stored state.
5. Add key: dialog `API key` (secret with reveal), `Weight` (default 10, 1..100), `Enabled` (default on) → `PUT /admin/api/providers/{id}` appending `{api_key, weight, enabled}`; toast `Key added`. Validate empty: `Enter the provider API key.`; weight: `Weight must be a whole number from 1 to 100.`
6. Edit key: row action menu `Update` → dialog prefilled masked API key (empty input keeps secret), `Weight`, `Enabled` → `PUT /admin/api/providers/{id}` with `{id, api_key?: "" , weight, enabled}`; toast `Key saved`.
7. Delete key: row action menu `Delete` → Alert Dialog `Delete key <masked key>?` / `Requests using this key stop being served immediately; the provider's other enabled keys continue.` / `Delete key` → `PUT /admin/api/providers/{id}` with the remaining connections (O7 full replace deletes the omitted connection); toast `Key deleted`.
8. Key Enabled switch: optimistic → same PUT with that key's `enabled`; toast `Key enabled` / `Key disabled — requests use the provider's other enabled keys.`; warning `No enabled keys left on <provider name>. Requests fall back.` when last enabled key is turned off. When provider is off, switches disabled + hint `Provider disabled — all keys are skipped.`
9. Delete provider: row actions menu `Delete provider` → Alert Dialog `Delete provider <name>?` / `Clients routed to its models through a routing rule will fail until those rules change. This cannot be undone.` / destructive `Delete provider` → `DELETE /admin/api/providers/{id}` (204) → toast `Provider deleted`, select first remaining or empty state.
10. Models table: `GET /admin/api/providers/{id}/models?page=N&page_size=10` → columns `Model`, `Context` (format `128K`/`1M`/`200K`), `Input $/M`, `Output $/M`, `Cache read`, `Cache write`, `Probe`, `Update`; `-` for NULL `muted-foreground`; `0` shows `$0.00/M`; pagination 48px footer with range `1–10 of N`, `Page X of Y`, prev/next; reset to page 1 after add/update/delete.
11. Add model: dialog `Model id` (mono, required, helper `Exactly as the provider names it, e.g. gpt-4o`), 2-column grid `Context` (suffix `tokens`), `Input cost` (prefix `$`, suffix `/M`), `Output cost`, `Cache read`, `Cache write` (all optional, empty = NULL = `-`) → `POST /admin/api/providers/{id}/models` (O15); toast `Model added`.
12. Update model: row `Update` button → same dialog prefilled → `PUT /admin/api/providers/{id}/models/{model_id}` (O16); footer `Save`; toast `Model updated`.
13. Delete model: in the model row's actions menu (`Ellipsis` next to Update on desktop, or menu action) → Alert Dialog `Delete model <model id>?` / `Routing rules that target it will fail over to their fallbacks.` / `Delete model` → `DELETE /admin/api/providers/{id}/models/{model_id}` (O17, 204); toast `Model deleted`. (The spec's dialogs list includes Delete model, while the models table column list has only Probe + Update; the implementation plan adds the delete action in the row menu so every spec dialog has a trigger.)
14. Probe: row `Probe` button → `POST /admin/api/providers/{id}/probe` `{model}` (O18) → client timeout 30 s; button loading state (`Probing…`, `aria-busy`) while in flight; after 600 ms show loading toast `Probing <model>…` / `Waiting for the first token (max 30 s)`; on `ok:true` toast success `Probe passed — <model>` / `TTFT <n> ms · Latency <n> s · OK` (4s); on `ok:false` or timeout toast error `Probe failed — <model>` / `<mapped reason>. Check the base URL and retry.` (8s). Only one probe per row at a time; probes in different rows may run concurrently.
15. `Refresh models`: still coming-from-backend (no provider model discovery op is defined in ADR-8); button may stay disabled with explicit notice, or if a backend op is added later call it. `Add model` is live via O15.
16. Providers order/filter: when providers > 12 show a filter input (`aria-label="Filter providers"`, placeholder `Filter providers`) above the list; list scrolls internally while footer stays pinned.
17. Phone (<1024 for sub-nav): provider chooser Select (full width, 44px) above the detail; Add provider button top right; bottom nav short labels `Dashboard`, `Providers`, `Rules`, `Keys`, `Logs`; models rendered as stacked cards with 2×3 cost grid + Probe/Update.

### Exact Straye values (measured 2026-12-26)

| Element | Property | Straye value (source node/tool) |
|---|---|---|
| Sidebar (desktop) | width / background / border | `240px`, `var(--color-sidebar)` (`#f4f4f5` light / `#0c0c0e` dark), `border-right 1px var(--color-border)` (`get_jsx 4la08s63m373`) — current AppShell `w-60` = 240px, `bg-[var(--color-sidebar)]` ✔ |
| Sidebar brand | padding / height | `pt-5 pb-4 px-4` (20/16/16), mark 32×32 `bg-primary rounded-md`, `Goga` 16px/700, `AI GATEWAY` 11px/500 tracking 0.02em `muted-foreground` (`get_jsx 4la08s63m373`) — current AppShell differs (no "AI GATEWAY", mark 32px) |
| Sidebar nav item | height / padding / gap / selected | `36px` height, `pr-3 pl-[9px]`, gap `10px`, radius `md` 8px, selected `bg-accent` + `accent-foreground`; inactive `muted-foreground` (current `NavItems`: inactive `foreground`; selected `accent` ✔) (`get_jsx 4la08s63m373`) |
| Sidebar section label | text / type | `WORKSPACE` 11px/600 tracking 0.06em `muted-foreground` (`get_jsx 4la08s63m373`) — current AppShell has none |
| Sidebar account | size / avatar | 48px row, 32×32 avatar `bg-accent text-accent-foreground rounded-full` 12px/600, name 13px/500, email 11px/400 `muted-foreground` (`get_jsx 4la08s63m373`) — current: 6 size (24px) initials avatar, no name |
| Theme item | height | 36px, icon 18, label `Theme` + current value `System` caption |
| Providers sub-nav | width / height / border | `260px × 900px`, `bg-background` (`#fafafa`), `border-right 1px var(--color-border)` (`get_computed_styles x69e2uw4funo`) |
| Providers sub-nav header | padding / title / count | `pt-5 pb-3 px-4` (20/12/16), title `Providers` 17px/600 (`text-h3`), count `4` 11px/500 `muted-foreground`, caption `OpenAI-compatible endpoints` 12px/400 |
| Providers filter | height / border / icon | `32px`, border `1px var(--color-border)`, `bg-card`, radius 8, icon 14px `Search`, text 13px `muted-foreground` |
| Provider sub-nav item (selected) | size / padding / gap / bg / text | computed: `height 56px`, `padding-left 9px`, `padding-right 12px`, `gap 10px`, `border-radius 8px`, `background-color rgb(238, 242, 255)` (`#eef2ff`), `color rgb(79, 70, 229)` (`#4f46e5`) (`get_computed_styles 3jiqejtjpmbf`) |
| Provider sub-nav item (unselected) | computed | same size; `background-color transparent`, `color rgb(9, 9, 11)` (`#09090b`) (`get_computed_styles t133tm3a09fp`, `20iy5kitq0t5`, `nzunqtvuhjzd`) |
| Provider sub-nav footer | computed | `padding 12px`, `border-top 1px #e4e4e7`, `background-color #fafafa`; button 36px `bg-card` border `--color-input` (`get_computed_styles 42ls0pa58afh`) |
| Keys table header | grid / height / type | `grid-template-columns: minmax(160px,1fr) 100px 100px 48px`, height `36px`, 11px/600 uppercase tracking 0.04em `muted-foreground`, `bg-muted` (`get_jsx r4he5vaw481k`) |
| Keys table row | height / grid / type | `44px`, same grid, border-top 1px `--color-border`; name mono 13/500; weight 13 tabular; switch 36×20; action button 32×32 |
| Keys table switch | aria / size | `role="switch" aria-label="Enabled — key sk-proj-9f2c…a12c"`, 36×20px (thumb 16px) in the desktop table. Current Switch component is `h-[22px] w-10` (40×22). `components.md` says track 40×22; Straye artboard uses 36×20 desktop / 40×24 in phone key cards. Owner instruction is to match Straye: use 36×20 on desktop tables and 40×24 on `md:hidden` phone cards, add the size to the Switch component as a variant (`size="sm" | "md" | "touch"`), and keep `aria-label` per object |
| Provider header name | type | `h1 text-h1 (24/32 600)`, colour `foreground` |
| Provider header status | badge | `h-22px px-2.5 text-[11px] font-semibold rounded-full`, success: `success-muted` bg (`#dcfce7`) / `success-muted-foreground` (`#14532d`), CheckCircle icon 12px; text `Enabled` — **no switch drawn in the desktop artboard** (`get_jsx 44yrbjbgv4fy`); the spec says Enabled switch, the phone artboard draws `role="switch" aria-label="Enabled — OpenAI Production"` 36×20 (`get_jsx vz9ttausxspc`). Implementation: show the badge; keep the switch as the control |
| Provider header meta | row gap / separators | row gap 16px, base URL mono 13 `muted-foreground` with link icon 14px, separator `1px × 14px` `bg-border`, key count 13px `muted-foreground`, separator, model count 13px `muted-foreground` |
| Provider header hint | type | 12px `muted-foreground` desktop; 11px phone — text: `Enabled off disables every key on this provider. Each key can be switched off on its own.` / phone `Off disables every key on this provider.` |
| Models toolbar | buttons | `Refresh models`: 36px outline, `bg-card`, border `--color-input`, RefreshCw 16 + 14px/500; `Add model`: same + Plus 16 |
| Models table header | grid / height | `grid-template-columns: minmax(180px,1fr) 64px 84px 84px 92px 92px 92px 36px`, height `40px`, 11px/600 uppercase tracking 0.04em `muted-foreground`, `bg-muted` |
| Models table row | height / grid / type | `44px`, same grid; model mono 13/500 ellipsis; numeric 13px right tabular; `-` is `muted-foreground`; Probe button 28px outline `rounded-sm` Play 12px + 12px/500; Update 32×32 ghost Pencil 16 |
| Models pagination | height / padding / border | `48px`, `padding 0 16px`, `border-top 1px #e4e4e7`, left `1–10 of 42` 12px/500 tracking 0.01em `muted-foreground`, right `Page 1 of 5` 13px tabular + two 32×32 prev/next buttons |
| Create provider dialog | panel / title / fields | `560px`, `bg-popover`, border `1px --color-border`, radius 12 (`rounded-lg`), shadow `0 24px 48px rgba(9,9,11,0.22)`; header padding `pt-5 pb-4 px-6`, title `Add provider` 20px/600 (`text-h2`), description 13px `muted-foreground` `Only OpenAI-compatible endpoints are supported. There is no provider catalogue.`, close button 32×32; body `py-5 px-6 gap-4`; fields: `Name` (36px input `bg-card` border `--color-input`, value 13px), `Base URL` (helper 12px `muted-foreground`), `Enabled` row (padding `py-2.5 px-3`, `bg-background`, border `--color-border`, radius 8, label 13px/500 + helper 11px/16) with switch 36×20; footer `py-4 px-6 bg-card border-t`, Cancel 36px outline `border --color-border`, `Add provider` primary 36px with Plus 16 |
| Add key dialog | panel / title / fields | same panel 560px; title `Add key`, description `OpenAI Production · keys receive traffic by weight. Disabled keys are skipped.`; `API key` input mono 13 + Eye icon 14 `muted-foreground`; helper `Stored server-side. Shown masked after saving.`; `Weight` input 13 + helper `Higher weight receives more traffic across this provider's keys.`; Enabled row same as provider dialog with helper `Off skips this key only. Other keys on this provider keep serving.`; footer Cancel + `Add key` primary |
| Probe toasts | size / colors / type | width `340px` (spec says 360px desktop; artboard `w-[340px]`), padding `py-3.5 pr-3.5 pl-4`, `bg-popover`, border `1px --color-border`, radius 8, shadow `0 8px 24px rgba(9,9,11,0.14)`; icon 16px `success`/`destructive`; title 14px/500; description 12px/400 `muted-foreground`; close 20×20; error variant has `Retry` 28px outline `border --color-border`; success copy `Probe passed — gpt-4o` / `TTFT 420 ms · Latency 1.24 s · OK`; error copy `Probe failed — gpt-4o` / `Upstream returned 502. Check the base URL and retry.`; in-flight `Probing gpt-4o…` / `Waiting for the first token (max 30 s)` (`get_jsx vcwdfyrv2p70`) |
| Phone artboard (390) | structure | status bar 390; top bar 56px (`Providers` h1 20px/600 + 40×40 `+` button); main `gap-3 pt-1 pb-5 px-4`; provider chooser button 44px border `--color-input` with server icon 16 + name + chevron 16; h2 20px/600 + Enabled switch 36×20; meta row 12px mono URL + divider 1px×12 + `2 keys · 42 models`; hint 11px; Configuration keys h3 17px + Add key 36px; key cards `py-3 px-3.5`, masked key mono 13/500 + `Weight 10` mono 12, switch 40×24 + ellipsis 36×36; Models h3 17px + Refresh 36px + Add 36px (12px/500); model cards `py-3 px-3.5` with model mono 13 + `Context 128K` 12px muted, 3-col grid `INPUT $/M`/`OUTPUT $/M`/`CACHE READ` 10px/600 uppercase + 12px values, Probe 36px + Update 36×36; pagination text 12px `1–10 of 42 · Page 1 of 5`; bottom nav 64px 5 items with labels `Dashboard`, `Providers`, `Rules`, `Keys`, `Logs` (`get_jsx vz9ttausxspc`) |
| Tokens | count | Straye: 81 (31 colour + 10 spacing + 5 radius + 4 breakpoint + 5 container + 2 fontFamily + 6 fontSize + 4 fontWeight + 6 letterSpacing + 6 lineHeight + 2 opacity); `tokens.json`: 113 flattened entries (includes elevation 4, density 6, fontFeature 1, motion 8, type meta `use` strings); `globals.css`: 98 `@theme` vars — 31 colour light + 31 dark, 10 spacing, 5 radius, 4 elevation (`--shadow-*`), 6 density, 4 breakpoint, 5 container, 2 font, 6 type × 4, 5 duration, 3 ease. Missing vs `tokens.json`: `--opacity-muted`, `--opacity-disabled`, `--font-weight-regular/medium/semibold/bold`, `--fontFeature-numeric`, `--ease-linear` |
| Focus ring | rule | 2px `color.ring`, 2px offset (`components.md` shared rules; not drawn in static artboards) |
| Motion | duration | `fast` 120ms hover/focus/switch; `base` 200ms popover; `slow` 320ms dialog; `exit` 140ms toast/dialog; dialogs/Sheet on phone: spec says exits 160ms (`motion.md`), token `exit` is 140ms (`tokens.json`) — record as minor discrepancy, use token `exit` 140ms |

### UI System parity check

Script: `scripts/ui-parity-check.sh` (deterministic; reads `docs/design/tokens.json` and `internal/console/ui/src/styles/globals.css`; exits non-zero and prints `FAIL: token ...` for every mismatch). It runs the same assertions as this inline command:

```sh
# 1. Colour tokens in globals.css and Straye tokens must equal tokens.json (all 31, light+dark)
python3 - <<'PY'
import json, re, subprocess
t = json.load(open('/data/home/projects/design/goga/docs/design/tokens.json'))
css = open('internal/console/ui/src/styles/globals.css').read()
theme, dark = css.split('.dark {')[0], css.split('.dark {')[1].split('}')[0]
tv = dict(re.findall(r'(--[a-z0-9-]+)\s*:\s*([^;]+);', theme))
dv = dict(re.findall(r'(--[a-z0-9-]+)\s*:\s*([^;]+);', dark))
for k, v in t['color'].items():
    assert tv[f'--color-{k}'] == v['light'], (k, tv.get(f'--color-{k}'), v['light'])
    assert dv[f'--color-{k}'] == v['dark'], (k, dv.get(f'--color-{k}'), v['dark'])
for needed in ['--opacity-muted', '--opacity-disabled', '--font-weight-regular', '--font-weight-medium', '--font-weight-semibold', '--font-weight-bold', '--ease-linear', '--text-body--letter-spacing']:
    assert needed in tv, 'missing ' + needed
print('tokens parity OK')
PY
# 2. Straye tokens equal tokens.json (31 colours light+dark, 10 spacings, 5 radius, 4 breakpoints, 5 containers, 2 fonts, 6 type, 4 weights, 6 tracking, 6 leading, 2 opacity)
# (run with mcp-straye get_tokens; recorded in docs/architecture/ui-system.md)
```

Self-review 2026-12-26 against the exit criteria: the audit table has a current-console row and a Straye row for every Providers area; the exact-values table records measured values with node ids/tools; the missing-token list is machine-checked by `scripts/ui-parity-check.sh` (exit 0 after X1); the Enabled badge-vs-switch discrepancy is resolved in favour of keeping the switch + adding the badge, and model deletion lives in the row actions menu. Implemented by X1–X8.

### Commands

```sh
cd internal/console/ui && bun install     # first time
cd internal/console/ui && bun run build   # writes internal/console/static/
go test ./internal/console/ -run UI       # Go-side assertions on the built bundle
```

## Routing rules page — Straye parity & backend design (2026-12-27)

Status: implemented in Y1–Y8 (backend O19–O25 in Go; `RoutingRules.tsx` list/table/cards/pagination/delete/probe and `Combobox`-based create/edit dialog with drag + keyboard reorder and per-hop probe); `ui_test.go` and `scripts/ui-parity-check.sh` assert the routing labels.

This section is the implementation blueprint for the Routing rules screen and the UI System changes required so the console matches Straye. Values were read from the Straye file **Goga** `m974yrdhjpw4wh9maryfngv6cx8mr7na` with `get_jsx` / `get_tree_summary` / `get_computed_styles` on 2026-12-27: artboards **Routing rules — List** `nr6n6s2fn9rm` (Desktop 1440×900), **Routing rules — Phone 390** `vy8bsp2zwee7` (Mobile), **Create routing rule — Dialog** `l13nlidfo0w6` (Dialogs 960×760, panel 640px), **Probe result — Sonner toasts** `vcwdfyrv2p70`, Sidebar main component `8iewcgwtdzng`. Spec source: `/data/home/projects/design/goga/docs/design/specs/routing-rules.md`, `components.md`, `accessibility.md`, `flows.md`, `ia.md`, `typography.md`, `motion.md`, `tokens.json`.

### What the current console does vs what Straye shows

| Area | Current console (`internal/console/ui/src/pages/RoutingRules.tsx`) | Straye design | Gap / decision (ADR-9) |
|---|---|---|---|
| List table | Coming-from-backend notice + empty state only; no fetch | Desktop table: 7 grid columns `minmax(140px,0.9fr) minmax(200px,1.2fr) minmax(220px,1.3fr) 110px 84px 88px 36px`, header 40px `bg-muted` 11px/600 tracking 0.04em uppercase, rows 52px in Straye (`h-[52px]`), border-top per row; columns Rule identifier (mono 13/500), Target (`provider-name / model` mono 12, slash `muted-foreground`), Fallbacks (first `provider / model` + outline chip `+N more`), Created at (`Dec 22, 14.05`, 12px `muted-foreground` tabular), Probe (outline 28px Play 12px), Update (outline 28px Pencil 12px), Delete (Ellipsis 32×32) | Implement table reading O19 (`GET /admin/api/routing-rules?page=&page_size=`) with server-side pagination; row height = comfortable 44px per `components.md` (Straye draws 52px — record as minor discrepancy and follow density token 44px, or owner override: follow Straye 52px? **Decision for build**: use `--row-comfortable` 44px per `components.md` density table; the Straye 52px row is a visual deviation noted in the design review) |
| Page header | Title `Routing rules` + `Create rule` primary button; no rule count caption | Title `Routing rules` h1 `text-h1` 24/600 + caption `6 rules · clients call the rule identifier instead of a model id` (12px medium `muted-foreground`) ; right: `Create rule` primary 36px with Plus 16 | Add caption with count from O19 `total`; keep title + Create rule top-right |
| Empty state | `No routing rules yet.` + `Create rule` + `coming from backend` badge | Spec: `No routing rules yet.` / `Create rule to give clients one identifier with automatic fallbacks.` / `Create rule` (Empty component) | Replace with real empty state; remove `coming from backend` badge and notice once O19 works |
| Create/Edit dialog | Disabled shell with warning banner | 640px panel, `max-height 700px`, radius lg, shadow modal; header title `Create routing rule` (Straye; spec says `Create rule` / `Edit rule`) + description `Clients call this identifier instead of a model id. It appears in /models for allowed keys.` + close 32×32; body `gap-5 py-5 px-6`: Rule identifier label + helper `Lowercase letters, digits, hyphens and dots. Shown in /models.` + 36px mono input; `ROUTING TARGET` section (11px/600 tracking 0.06em muted): Provider combobox 190px, Model combobox 230px, Probe 36px outline, clear 36×36; `FALLBACKS` section with caption `Tried top to bottom · drag to reorder`; fallback rows `p-2 bg-background rounded-md border` with GripVertical 20×36, number badge 22×22 `bg-muted rounded-full`, provider 190px, model 230px, Probe 36px, Trash2 36×36; `Add fallback` dashed `border-input` 36px; footer `py-4 px-6 bg-card border-t`: Cancel 36px outline + Create rule 36px primary | Build full dialog per `specs/routing-rules.md` + Straye values. Title: use `Create rule` / `Edit rule` per spec copy (Straye artboard says `Create routing rule` — reconcile: spec is the handoff truth, so use `Create rule` and note Straye differs). Dialog actions: Cancel (secondary) / `Create rule` or `Save` (primary, spinner `Creating…`/`Saving…`) |
| Target / fallback pickers | not built | Provider combobox 190px (`Select provider`), model combobox 230px (`Select model`, disabled until provider chosen, options = models from O14 of that provider), Probe button per target/fallback row, clear/remove buttons | Add reusable `Combobox` component built from existing `Popover` + `Command` (`Internal/console/ui/src/components/ui/command.tsx` + `popover.tsx` sudah ada); comboboxes query `GET /admin/api/providers/{id}/models?page=1&page_size=100` (note: if a provider has >100 models, paginate or raise page_size; record as edge case) |
| Fallback reorder | not built | Drag handle GripVertical 20×36, rows gap 8px (`gap-2`), no drag implementation in Straye (static artboard); spec requires drag-and-drop + keyboard ↑↓ alternative, live region announcing `Fallback 1 of N moved to position 2` | Build HTML5 drag-and-drop on rows + keyboard ArrowUp/ArrowDown on handle button with `aria-label="Reorder fallback 1 of N — use ArrowUp and ArrowDown"`; announce via `aria-live="polite"`; focus stays on handle |
| Add fallback | not built | Dashed outline button (`border 1px dashed --color-input`) with Plus; full width on phone, auto on desktop | Append empty row, focus its Provider combobox; `Add fallback` remains visible when list scrolls (list `max-height: 40vh`, own scroll) |
| Probe (table row = chain, dialog row = single hop) | not built | List row: Probe button (Play 12px + "Probe") with `aria-label="Probe rule <identifier>"`; dialog target/fallback row: Probe button `aria-label="Probe"` (or distinct accessible names per spec: `Probe fallback 1`) | Table Probe calls O24 `POST /admin/api/routing-rules/{id}/probe`; dialog row Probe calls O18 `POST /admin/api/providers/{provider_id}/probe` `{model}`; both render Sonner toasts per spec copy (see table below); 30 s client timeout per hop |
| Delete | not built | Row actions menu (`Ellipsis`) with `Update` + destructive `Delete`; Alert Dialog `Delete rule <identifier>?` / `Clients calling <identifier> will get a "model not found" error until they are pointed elsewhere.` / destructive `Delete rule` | Build AlertDialog + O23; after delete refetch list, keep page if still valid else last page |
| Pagination | not built | Straye: footer 52px, left `1–6 of 6`, right `Rows per page` select 10 + `Page 1 of 1` + prev/next 32×32 outline. Spec: rows-per-page 10/25/50/100; pagination 52px footer, border-top, server-side | Use existing `Pagination` component (`src/components/ui/pagination.tsx`), wired to O19 query params `page`, `page_size`; reset to page 1 after create if needed; page controls disabled while loading |
| Phone layout (<768px) | not built | Straye phone artboard: top bar 56px with `Routing rules` h1 20px/600 + `Create` 36px primary (Plus 14px + "Create"); caption `6 rules · clients call the rule identifier`; stacked rule cards `py-3 px-3.5 bg-card rounded-lg border`, title row identifier mono 13/500 + created 11px muted, target/fallback lines with 10px/600 uppercase 56px label (`TARGET`, `FALLBACK`) + mono 12 value, actions row right-aligned: Probe 36px outline / Update 36px outline / Ellipsis 36×36; pagination `1–10 of 12,431 · Page 1 of 1,244` + 40×40 prev/next; dialog becomes full-height sheet with sticky footer | Build stacked cards below `md` per spec/Straye; bottom nav short label `Rules` already in `AppShell.tsx`; phone Create button label `Create` per Straye artboard (spec header says Create rule; use short label on phone) |
| Delete row menu label | — | Straye list has Ellipsis `aria-label="Open actions for <identifier>"`; spec says menu has Update + Delete | Wire `DropdownMenu` with `Update` and destructive `Delete` (Trash icon) |
| Toast / probe copy | — | Spec copy: probe loading `Probing rule <identifier>…`; success `Probe passed — <identifier>` / `TTFT <ttft> · Latency <latency> · Target <provider/model> answered.`; fallback success `Probe passed via fallback — <provider/model>` / `Target <provider/model> failed first (<reason>). Fallback 1 of N answered.`; all failed `Probe failed — <identifier>` / `Target: <reason>. Fallback 1 <provider/model>: <reason>. No fallback answered.` (truncate to first 3 then `and N more`); save toasts `Rule created`, `Rule saved`, `Rule deleted` | Implement with `sonner` (`toast.success`, `toast.warning`, `toast.error`, `toast.loading`), 4 s success / 8 s error, `formatProbeLatency` from `lib/format.ts` for `TTFT`/`Latency` |
| Loading / error states | only static shell | Spec states: list loading skeleton (5 rows), table error `Could not load routing rules.` + `Retry`, model options loading, model-options-empty per provider `This provider has no models. Add models to the provider first.`, submit error banner `role="alert"`, validation messages per field | Build all states per spec; never fake rows |

### Required interactions (each backed by O18–O25, ADR-9)

1. **List**: on mount call `GET /admin/api/routing-rules?page=1&page_size=10` (O19). Render `total` caption `N rules · clients call the rule identifier instead of a model id`; loading skeleton 5 rows; error block with `Retry`; empty state copy + `Create rule`; else table (desktop ≥md) / stacked cards (<md). Row click does nothing (not a link); actions: Probe (O24), Update (opens dialog with rule), Ellipsis menu → Update, Delete (AlertDialog → O23).
2. **Create**: `Create rule` → dialog with empty identifier/target/fallbacks. On save validate client-side (identifier required `^[a-z0-9][a-z0-9.-]{0,47}$`; target provider/model required; each fallback with provider requires model; empty fallbacks dropped) then `POST /admin/api/routing-rules` (O20) with `{identifier, target:{provider_id, model}, fallbacks:[{provider_id, model}]}`. 201 → close dialog, toast `Rule created`, refetch list (page 1). 409 → field error `Rule identifier must be unique.` focused on identifier. Other error → banner `role="alert"` with server message. Loading state disables fields + button shows `Creating…`.
3. **Edit**: `Update` or menu `Update` → fetch rule (already in row or `GET /admin/api/routing-rules/{id}` O21), open same dialog prefilled, title `Edit rule`, save calls `PUT /admin/api/routing-rules/{id}` (O22), toast `Rule saved`, refetch current page.
4. **Delete**: menu `Delete` → AlertDialog title `Delete rule <identifier>?`, description `Clients calling <identifier> will get a "model not found" error until they are pointed elsewhere.`, confirm destructive `Delete rule` → `DELETE /admin/api/routing-rules/{id}` (O23) → close, toast `Rule deleted`, refetch; on error show banner in dialog and keep open.
5. **Target/fallback provider picker**: options from `GET /admin/api/providers` (existing `ProviderView[]`), searchable combobox (`Popover` + `Command`), item shows provider name + host. Selecting a provider clears the model and loads its models `GET /admin/api/providers/{id}/models?page=1&page_size=100` (O14); while loading show `Loading models…` disabled trigger; zero models → model combobox disabled + helper `This provider has no models. Add models to the provider first.`
6. **Target/fallback model picker**: options = provider models (`model` string); disabled until provider chosen; placeholder `Select model`. Duplicate provider+model pairs allowed; show helper `This fallback repeats an earlier target.` when a fallback repeats any earlier hop (target or fallback). Clear target button (`X`, `aria-label="Clear target"`) shown only when both target provider and model are selected; resets both (and clears model).
7. **Fallback list**: `Add fallback` appends `{provider_id:"", model:""}` and focuses its provider combobox; each row: drag handle (`GripVertical`, 44px touch target, `aria-label="Reorder fallback N of M — use ArrowUp and ArrowDown"`), index badge, provider combobox, model combobox, Probe button (disabled until both chosen, calls O18 with that row's provider/model), remove (`Trash2`, `aria-label="Remove fallback N"`). Drag reorder (HTML5 dragstart/dragover/drop) and keyboard ArrowUp/ArrowDown swap with neighbour; live region `Fallback N of M moved to position K`; focus stays on handle. List `max-h-[40vh] overflow-y-auto`; button outside list stays visible.

### Exact Straye values (measured 2026-12-27)

| Element | Property | Straye value (source node/tool) |
|---|---|---|
| List container | width / bg / border / radius | `main` padding `pt-6 pb-8 px-8`, gap 20; table wrapper `bg-card`, `border 1px #e4e4e7`, `radius 12px`, overflow hidden (`get_jsx nr6n6s2fn9rm`, `get_computed_styles pp3huqpxokjh`) |
| Table header | grid / height / type | columns `minmax(140px,0.9fr) minmax(200px,1.2fr) minmax(220px,1.3fr) 110px 84px 88px 36px`; gap-x 12px; height 40px; `bg-muted`; 11px/600 tracking 0.04em uppercase `muted-foreground` (`get_jsx nr6n6s2fn9rm`) |
| Table row | height / border / type | height 52px; `border-top 1px #e4e4e7`; identifier mono 13/500; Target/Fallback mono 12; Created at 12px normal tabular `muted-foreground`; Probe outline 28px (`px-2.5`, icon 12, text 12/500, border `--color-border`); Update outline 28px (`bg-card`, border `--color-border`); Ellipsis 32×32 (`get_jsx nr6n6s2fn9rm`) |
| Fallback count chip | size / style | height 20px, px 8px, radius 6px, border `1px --color-border`, text 11/500 `muted-foreground`, text `+2 more` (`get_jsx nr6n6s2fn9rm`) |
| Pagination footer | height / content | height 52px; `border-top 1px`; left `1–6 of 6` caption 12/500; right: `Rows per page` + 32px select `10`, `Page 1 of 1` 13px tabular, prev/next 32×32 outline (`get_jsx gzhupai67vb2`) |
| Page header | title / caption / action | h1 `text-h1` 24/600; caption `6 rules · clients call the rule identifier instead of a model id` 12/500 `muted-foreground`; Create rule primary 36px (`px-4`, Plus 16, 14/500) (`get_jsx nr6n6s2fn9rm`) |
| Rule dialog panel | width / max-height / bg / border / radius / shadow | 640px, max-height 700px, `bg-popover` `#ffffff`, border 1px `#e4e4e7`, radius 12px, shadow `0 24px 48px rgba(9,9,11,0.22)`, overflow hidden (`get_computed_styles qsin3b2rgl92`) |
| Rule dialog header | title / description | title h2 `text-h2` 20/600 (`Create routing rule` in artboard; spec says `Create rule`/`Edit rule`); description 13px/18 `Clients call this identifier instead of a model id. It appears in /models for allowed keys.`; close button 32×32; header padding `pt-5 pb-4 px-6`, border-bottom |
| Rule dialog body | padding / gap | `py-5 px-6`, gap 20px (`gap-5`); identifier label 12/500 caption, helper 12/400 muted; input 36px mono 13; section label 11/600 tracking 0.06em `muted-foreground` uppercase (`ROUTING TARGET`, `FALLBACKS`); fallbacks caption 11/500 `Tried top to bottom · drag to reorder` (`get_jsx l13nlidfo0w6`) |
| Target row | sizes | provider 190×36, model 230×36, Probe 36px outline (`px-3`, Play 12), clear 36×36 ghost (`X`), all radius md; border `1px --color-input` for selects (`get_jsx l13nlidfo0w6`) |
| Fallback row | padding / gap / sizes | row `p-2` (`8px`), gap 8px, `bg-background`, border `1px --color-border`, radius md; handle 20×36 (`GripVertical` 16); index badge 22×22 rounded-full `bg-muted` text 11/600 muted; provider 190×36; model 230×36; Probe 36px; remove 36×36 ghost (`Trash2` 16) (`get_jsx l13nlidfo0w6`) |
| Fallback list scroll | max height | spec: `max-height 40vh` on list; dialog max height 88vh (components.md) / 700px (artboard) (`specs/routing-rules.md`) |
| Add fallback | style | height 36px, `border: 1px dashed var(--color-input)`, transparent bg, Plus 14 + 13/500 text; full width on phone, auto width desktop (`get_jsx l13nlidfo0w6`) |
| Dialog footer | padding / buttons | `py-4 px-6`, `bg-card`, border-top; Cancel 36px outline `bg-card` border `--color-border`; Create rule 36px primary (`bg-primary`, plus 16 + 14/500) (`get_jsx l13nlidfo0w6`) |
| Toast probe (rule) | copy | success title 14/500 `Probe passed — <identifier>`, desc 12/400 `muted-foreground`; error `Probe failed — ...`; fallback success `Probe passed via fallback — <provider/model>`; in-flight `Probing rule <identifier>…` (`get_jsx vcwdfyrv2p70` + spec copy) |
| Phone (<768px) | structure | top bar 56px: h1 20/600 `Routing rules` + `Create` 36px primary (Plus 14); caption 12/500; cards `py-3 px-3.5` gap 8px bg-card rounded-lg border; title row identifier mono 13/500 + created 11px muted; label 10/600 tracking 0.04em 56px width (`TARGET`, `FALLBACK`), value mono 12; actions right: Probe 36px outline, Update 36px outline, Ellipsis 36×36; pagination 48px text `1–10 of 12,431 · Page 1 of 1,244` + prev/next 40×40 outline (`get_jsx vy8bsp2zwee7`) |
| Bottom nav (phone) | label | `Rules` short label already implemented in `AppShell.tsx` `DESTINATIONS` (`shortLabel: "Rules"`) |

### UI System changes required for Routing rules parity

| Change | File(s) | Why |
|---|---|---|
| Add `Combobox` reusable component (searchable select built on `Popover` + `Command`) | `internal/console/ui/src/components/ui/combobox.tsx` (new) | Straye dialog uses Provider and Model comboboxes; spec requires `role="combobox"`, keyboard ↑↓/Enter/Esc, type-ahead. `command.tsx` and `popover.tsx` already exist. |
| Add `RuleProbeToast` / probe result helpers for rule copy | `internal/console/ui/src/pages/RoutingRules.tsx` (or `src/lib/probe.ts` shared with Providers) | Providers has `probeReason` + probe toast code; extract shared mapping to `lib/probe.ts` and reuse in RoutingRules (DRY, reusable per requirement) |
| Extend `RoutingRules.tsx` with table + cards + dialog + AlertDialog + pagination + toasts wired to O19–O24/O18 | `internal/console/ui/src/pages/RoutingRules.tsx` | Replace coming-from-backend shell |
| Add routing types to `lib/types.ts`: `RoutingRuleView`, `RoutingRuleHopView`, `RoutingRulesPage` | `internal/console/ui/src/lib/types.ts` | Wire types per O19–O24 |
| Update `ui_test.go` expected Routing rules labels and remove old `coming from backend` assertions if any | `internal/console/ui_test.go` | Regression guard for built bundle |
| Optional: `scripts/ui-parity-check.sh` add RoutingRules.tsx label checks (`Create rule`, `Rule identifier`, `Routing target`, `Fallbacks`, `Add fallback`, `Probe`, `Delete rule`) | `scripts/ui-parity-check.sh` | Same pattern as Providers parity assertions |

### Commands

```sh
cd internal/console/ui && bun run build   # writes internal/console/static/
go test ./internal/console/ -run UI       # Go-side assertions on the built bundle
./scripts/ui-parity-check.sh              # tokens + Straye parity labels
```

Self-review 2026-12-27 against the exit criteria: the table covers every Routing rules area with a current-console row and a Straye row; measured Straye values carry node ids and tool names; the row-height discrepancy (Straye 52px vs `components.md` 44px comfortable) and title discrepancy (artboard `Create routing rule` vs spec `Create rule`) are recorded with the chosen resolution; the reusable component (`Combobox`) and shared probe helper are named.

## Verification

- Go test `internal/console/ui_test.go` asserts: `/admin/` 200 `text/html`; `#root` mount; JS and CSS assets served; design tokens present in CSS (light + dark); 5 destination labels, `Sign in to Goga`, `Continue with Google`, `/admin/api/auth/google` in the bundle; no `auth/login`, `auth/password`, `password_required`, `must_change_password`, no `sk-goga-`, no `auth0_sub`; asset traversal 404.
- Harness drive `.verify/drives/f0-page.sh` asserts the same against the running binary.
- Browser checks (headless Chromium via playwright-core) during build: no console errors, no horizontal overflow at 320/390/768/900/1280, sidebar 240px at 1280, 64px rail at 900/768, 64px bottom nav with 5 items below 768, dark mode class + `rgb(9, 9, 11)` background.
