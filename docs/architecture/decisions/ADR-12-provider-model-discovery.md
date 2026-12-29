# 12. Add operator-triggered model discovery to the Provider Registry as a full, additive refresh of `provider_models`

- Status: accepted
- Date: 2026-12-28
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [domain.md](../../domain.md), [building-blocks.md](../../building-blocks.md), [contracts.md](../../contracts.md), [data.md](../../data.md), [fitness.md](../../fitness.md), [ui-system.md](../../ui-system.md), [ADR-1](ADR-1-sqlite-single-binary.md), [ADR-3](ADR-3-error-only-connection-failover.md), [ADR-4](ADR-4-additive-contract-evolution.md), [ADR-8](ADR-8-provider-models-weight-probe.md)

## Context

The Providers screen shipped with ADR-8 stores `provider_models` manually and leaves `Refresh models` disabled: ADR-8 explicitly put provider `/models` discovery out of scope, with a falsifier that an active button requires a new ADR. The owner now requires that button to work against a real OpenAI-compatible provider, without touching the Straye design files and without changing the schema.

The gateway already has two relevant boundaries: Provider Registry owns `providers`, `connections` and `provider_models` and has a private weighted connection picker/spinning state used by the O18 probe; the Admin Console owns `/admin/api` and the session. The proxy must not gain DB access ([ADR-1](ADR-1-sqlite-single-binary.md), [building-blocks.md](../../building-blocks.md)). Manual rows carry operator-entered `context_tokens` and four costs; those values are not returned by `/models` and must not be overwritten ([ADR-8](ADR-8-provider-models-weight-probe.md), `specs/providers.md`). The design's earlier edge case "Must not clear existing manually added models" conflicts with the owner's 2026-12-28 decision that the provider is the source of truth; the revision is recorded in [ui-system.md](../../ui-system.md), not in the design source.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. New admin op `POST /admin/api/providers/{id}/models/refresh`, registry fetches provider `/models` and fully synchronises `provider_models` (this ADR) | One additive endpoint; one bounded GET through one enabled connection; one transaction inserts new ids, deletes ids no longer returned, and leaves rows present on both sides untouched | New method in Provider Registry, new console route, UI wiring, e2e/drive proof; no schema change | Provider returns a bad list: an operator can lose rows for that provider; bounded by operator action, explicit copy, and the decision that provider is authoritative | High — remove the route/method; data rows are normal CRUD data and can be re-added |
| B. Upsert only; never delete models missing from the provider | Same op but keep stale rows | Slightly simpler transaction | Model list shows ids the provider no longer serves; routing rules and virtual keys may point at dead models — rejects the owner's decision | Medium |
| C. Auto-detect `context_tokens` and prices from provider metadata or a pricing catalogue | Fill every field on refresh | Needs an external catalogue Goga does not own; changes manual fields | Contradicts the brief ("context and cost are entered manually"), overwrites operator data | Low |
| D. Background periodic discovery with a scheduler/goroutine | Refresh without operator action | Goroutine lifecycle, quota use, scheduling state | Contradicts ADR-3 (no background prober) and wastes provider quota; failures have no UI owner | Medium |
| E. Let the UI call provider `/models` directly | No Go endpoint | Browser CORS and credential exposure | The connection secret is server-side only; violates one-table-one-owner and leaks credentials | Low |

## Decision

Provider Registry gains one operator-triggered method and the console exposes it through one additive admin operation, **O34** `POST /admin/api/providers/{id}/models/refresh`.

1. **Full synchronisation, provider is authoritative (P1).** Normalise ids (trim, dedupe case-insensitively), ignore empty ids and ids longer than 200 characters (counted as `skipped`, max 1000 unique ids), then in **one transaction** insert ids not yet present for that provider (`context_tokens` and all four costs NULL) and delete rows for that provider whose id is no longer returned. Rows present on both sides are never updated: manual context/costs survive. This supersedes the "must not clear manually added models" edge case from `specs/providers.md`; the design file is not edited. Deleting a model does not cascade to routing-rule hops ([ADR-9](ADR-9-routing-rules.md)) or virtual-key grants ([ADR-10](ADR-10-virtual-keys.md)); those references become unresolved/dangling by design.
2. **Operator-only, bounded, no hot-path coupling (P3).** Verify the provider exists (`ErrNotFound`), choose one enabled connection with the registry's existing weighted picker and its own state, `GET <base_url>/models` with `Authorization: Bearer <secret>` and `Accept: application/json`, timeout 10 s, response body ≤ 2 MiB, parse `{"data":[{"id":…}]}`. No retry, no background goroutine, no proxy cooldown state, no `request_log` write.
3. **Failure envelope (P2).** Invalid requests keep the common console envelope (401/403/400/422/404/500). Operational upstream failures return HTTP 200 with `ok:false` and one of the existing closed error codes: `invalid_api_key`, `not_found`, `rate_limited`, `provider_unavailable`, `no_provider_configured`. `message` is short, never includes the secret or raw upstream body.
4. **Output fields (O34).** `{ok, provider_id, fetched, added, removed, existing, skipped, total, error_code, message}`. `total` is the row count for the provider after a successful synchronisation; on failure nothing is written and `total` is the unchanged count. `fetched` counts unique, accepted ids returned by the provider.
5. **UI.** `Refresh models` becomes live: spinner/`Fetching…` while in flight, with an `AbortController` deadline of 30 s from `lib/timeout.ts` (the server only bounds its own upstream call to 10 s), success/info/error copy from `specs/providers.md` adapted to full sync, reload of O14 page 1 after a successful refresh, and a retryable error banner above the table. No auto-detect affordance is introduced.

## Consequences

- Easier: an operator can keep the model list aligned with a provider in one click; stale ids disappear from `/v1/models` and routing pickers; manual costs on surviving rows are preserved.
- Harder: a new registry method owns a second upstream HTTP client shape (GET `/models`) with its own bounds; the console route must return `ok:false` as 200 without confusing it with the error envelope; the UI must explain deletion as well as addition.
- Forbidden: calling provider discovery automatically or on a timer; writing into `request_log`; exposing connection secrets; auto-filling context/costs; letting the proxy own `provider_models`.
- Must be checked at: `contracts.md` O34 (7 fields, closed error codes, non-breaking classification); `architecture.md`/`fitness.md` coverage for ADR-12; `internal/registry/discover_test.go` (full sync, idempotent second refresh, manual values kept, 401/404/429/5xx/timeout, no connection, malformed JSON, skipped ids, deleted rule/grant references, no log rows, no secret leakage); `internal/console/console_test.go` (O34 routing/auth/method cases); `test/e2e/e2e_test.go` and `.verify/drives/f2-providers.sh` (real binary plus stub provider); `internal/console/ui_test.go`, `scripts/ui-parity-check.sh` and `scripts/ui-layout-check.sh` (bundle copy and layout); `internal/console/ui/tests/timeout.test.ts` (production `refreshRequest` wrapper asserts `REFRESH_TIMEOUT_MS = 30_000` and forwards the signal to `fetch`) and `TestDiscoverModelsCallerCancelAfterCommit` (caller context cancelled externally on post-commit publication, no production test hook); `docs/architecture/data.md` states explicitly that schema v7 is unchanged.

## Rejected options

- B. Upsert without deleting — rejected by the owner decision P1: the model list must show what the provider actually serves, not an accumulating graveyard.
- C. Auto-detect context/prices — rejected by ADR-8 and the brief: those values are manual, and Goga has no pricing source it owns.
- D. Background discovery — rejected by ADR-3: no prober goroutine, no quota burn without an operator.
- E. Browser-side discovery — rejected: it would expose the upstream secret and bypass the Registry's ownership of `provider_models`.

## Assumptions (owner decisions P1–P3, 2026-12-28)

- P1: provider is the source of truth for ids; rows present on both sides are untouched. Reversing this requires a new ADR.
- P2: operational failures use HTTP 200 `ok:false` with the existing closed code list; invalid requests use the common envelope.
- P3: one weighted enabled connection, 10 s timeout, ≤ 2 MiB body, ≤ 1000 unique ids, ids > 200 characters/blank ignored as `skipped`.
