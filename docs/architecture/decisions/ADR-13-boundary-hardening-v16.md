# 13. Harden the proxy, registry, access and console boundaries: bounded reads, honest error codes, pinned migrations and batched queries

- Status: accepted
- Date: 2027-01-01
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [contracts.md](../../contracts.md), [data.md](../../data.md), [fitness.md](../../fitness.md), [ADR-1](ADR-1-sqlite-single-binary.md), [ADR-4](ADR-4-additive-contract-evolution.md), [ADR-10](ADR-10-virtual-keys.md), [ADR-11](ADR-11-log-enrichment-dashboard-logs.md)

## Context

The 2027-01-01 deep review of HEAD `d9e44e5` found defects the plan v15 work did not cover. They were behavioural, not cosmetic:

- **Non-stream read had no deadline.** An upstream that flushed headers and then stalled the body held the request open forever. Only the streaming path had the 120 s idle timer (`internal/proxy/stream.go`), so a stalled non-stream response never failed over and never ended.
- **A failed refs reload turned a storage failure into a permission error.** `Snapshot` returned a nil map on a failed reload, so a scoped key whose `provider_models` map could not be read answered `403 model_not_allowed` instead of `503 apikey_store_unavailable`. The caller could not tell a real denial from a broken database.
- **Route errors were mapped to the wrong code.** Fiber's router errors (404/405/413) surfaced as `internal_error` 500 with no `request_id`, so a client hitting a wrong method or an unknown path saw a server error.
- **Queries were N+1 in four places**: virtual-key grant validation (one `GetProvider`/`FindModelID`/`GetRule` per grant), virtual-key grant inserts (one `INSERT` per row), the console's virtual-key views (a second `GetVirtualKey` after the create), and the dashboard (two `SummaryWindow` calls plus a p95 scan).
- **Migrations ran on the pool.** A step's `PRAGMA foreign_keys`, `BEGIN IMMEDIATE` and `COMMIT` were separate `d.Exec` calls on `*sql.DB`, so a second pooled connection could carry one of them. With a rotated pool the sequence fails (`cannot commit - no transaction is active`).
- **Every console request read the admin row.** `CookieSession.Authenticate` called `GetAdmin` per request although an admin row changes only through `BindGoogleSub`.
- **The UI had dead surface and per-provider fan-out**: unused hook setters, and one `GET /admin/api/providers/{id}/models` per provider in the key/rule dialogs.

Constraints that shape the fixes ([constraints.md](../../constraints.md)): one SQLite file in one binary ([ADR-1](ADR-1-sqlite-single-binary.md)); additive-only `/v1` and `/admin/api` evolution ([ADR-4](ADR-4-additive-contract-evolution.md)); the proxy never touches the DB and reads snapshots from owning boundaries; the hot path must stay at nanoseconds, with no per-request scan or loop of queries.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. Fix each defect at its boundary (this ADR) | Proxy bounds the non-stream read with the existing idle timeout; the refs snapshot keeps its last valid value and returns the load error, which the chat and models paths map to 503; `ErrorHandler` maps router errors to the right code and carries `request_id`; grants are validated and inserted in batches; the created view is built from the input; migrations run on one pinned `*sql.Conn`; the console session caches the admin row for 30 s with invalidation on write; the UI drops dead setters and reads models in one O36 request | Touches every boundary; three contract notes (O1 timeout, refs 503, O36) | Each fix changes observable behaviour, so each needs its own failing test and a documented contract line | High — every change is additive or a corrected error mapping |
| B. Wrap the whole request in a total deadline instead of an idle timeout | One `context.WithTimeout` per request | Simpler code | A legitimate slow-but-progressing response is cut off; contradicts the existing 120 s stream idle design | Medium |
| C. Leave the pool to the migration and rely on SQLite's per-connection pragmas | No code change | None | The DSN already applies pragmas per connection, but `BEGIN`/`COMMIT` and the version inserts can still split across connections | — |
| D. Cache the admin row in the access store rather than the console session | Move the cache next to `GetAdmin` | Touches access instead of console | The console session is the only reader that authenticates every request; access has other callers that must see fresh rows | Medium |
| E. Add a new dashboard endpoint for the comparison | New op | New contract surface | [ADR-4](ADR-4-additive-contract-evolution.md) prefers reusing O12; the comparison fields already exist there | Low |

## Decision

Each defect is fixed at the boundary that owns it, with a test that fails before the change:

1. **Non-stream read idle timeout (K1).** `proxy` cancels an attempt's context when no body byte arrives for `Timeouts.Idle` (default 120 s, the same value the stream path uses). The candidate fails over like any other timeout and the request ends as 502 when every candidate fails. This is an idle timeout, not a total deadline: a slow response that keeps sending bytes is never cut.
2. **Refs load failure is a 503, not a 403 (K2).** The refs snapshot keeps its last valid map and returns the load error. The chat and `/v1/models` paths map that error to `503 apikey_store_unavailable`; the console lookup tolerates a per-request failure. A scope check can no longer turn a broken database into a permission denial.
3. **Router errors carry the right code and a request id (K9).** `ErrorHandler` maps `*fiber.Error` to the closed `openaiapi` code set (404 `not_found`, 405 and 413 `invalid_request`, 400 `invalid_request`) and always sets `request_id` from the header or a fresh one.
4. **Batched reads and writes (K3/K4/K12).** Grant validation for a virtual key collects every `provider_id`, `(provider_id, model)` and `rule_id` and validates each category with one `IN (…)` query inside the create/update transaction. Grant inserts write one `INSERT` per grant table. A create and an update build their view from the validated input instead of calling `GetVirtualKey` after the writes; the console renders its 201 from the issued row.
5. **One pinned connection per migration (K11).** `platform.migrate` pins a `*sql.Conn` and runs every step and helper on it, so `PRAGMA foreign_keys`, `BEGIN IMMEDIATE`, `COMMIT` and the version inserts always land on the same connection. The WAL checkpoint before the backup moves onto that connection.
6. **Admin row cached per session (K10).** `CookieSession.Authenticate` keeps the admin row for 30 s keyed by admin id; an admin row write (`BindGoogleSub`) drops the entry through a callback wired in `Mount`. A second request with the same cookie costs no admin lookup.
7. **Dashboard reads both windows once (K13).** O12's handler calls one `usagelog.DashboardSummary` that returns the current and previous 24 h aggregates from a single conditional aggregate over `idx_rl_cover`, plus the current window's p95. The previous window's p95 is not computed because the comparison line only reads its aggregates. No new endpoint.
8. **UI dead surface and fan-out (K5/K6).** Unused hook setters are removed; the provider-models dialog reads models through the existing batch operation O36 (`GET /admin/api/models?provider_ids=…`) instead of one O14 call per provider.

## Consequences

- Easier: a stalled upstream now fails over instead of hanging; a broken database reports 503; router errors name their code; a virtual key with 20 grants costs two statements; a console request costs no admin read inside the TTL; the dashboard costs four statements before enrichment.
- Harder: the console session now owns an invalidation hook, so any future admin write must call it; the refs snapshot has a "last valid value" contract callers must honour; O36 is a new contract surface the UI depends on.
- Forbidden: a total request deadline that cuts off a progressing response; serving a nil refs map as a scope denial; running a migration step on the pool; caching an admin row without invalidation on write.
- Must be checked at: `internal/proxy/proxy_test.go` (stalled non-stream body fails over and ends 502); `internal/proxy/models_test.go` and `internal/registry/registry_test.go` (refs load failure → 503, last valid map kept); `internal/console/auth_test.go` (`TestAdminSessionCache`: one lookup, then none, then one after a write); `internal/console/console_test.go` (`TestDashboardQueryCount`, `TestBatchModelsEndpoint`); `internal/access/access_test.go` (`TestInsertGrantsBatch`, `TestVirtualKeyCreateQueryCount`); `internal/platform/platform_test.go` (`TestMigrateSingleConnection` fails on the old pool code); `internal/console/ui` (`tsc -b --force`, `bun test tests`).

## Rejected options

- B. A total per-request deadline — rejected: it cuts off a slow response that is still streaming, which the 120 s idle design exists to allow.
- C. Rely on the per-connection DSN pragmas for migrations — rejected: `BEGIN` and `COMMIT` still split across pooled connections; the new test reproduces the failure.
- D. Cache the admin row inside `access.Store` — rejected: the console session is the only per-request reader; other access callers must see fresh rows.
- E. A new dashboard endpoint — rejected: O12 already carries the comparison fields; the fix is one query behind the same response.

## Assumptions (owner decisions Q2–Q10, 2027-01-01)

- Q2: the non-stream bound is an idle timeout (120 s), not a total deadline.
- Q3: a failed refs load answers 503 `apikey_store_unavailable`, never 403.
- Q4: grant validation and insertion are batched in one transaction.
- Q5: the provider-models dialog uses the additive O36 batch operation; O14 stays.
- Q6: shared helpers (`assembleHops`, `sendAttempt`, `buildWindowQuery`, `useLogPagePairing`) replace the duplicated copies.
- Q7: `ErrorHandler` maps router errors to the closed code set and always carries `request_id`.
- Q8: the admin row is cached for 30 s in the console session, invalidated on write.
- Q9: migrations run on one pinned `*sql.Conn`.
- Q10: the dashboard keeps the single O12 endpoint.
