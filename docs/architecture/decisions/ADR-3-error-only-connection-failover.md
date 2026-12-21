# 3. Fail over provider connections only on request errors, with no background health prober

- Status: accepted
- Date: 2026-12-21
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [quality-attributes.md](../../quality-attributes.md), [domain.md](../../domain.md), [contracts.md](../../contracts.md)

## Context

A Provider can have several Connections (e.g. OpenRouter × 3 API keys), all OpenAI-compatible. The proxy must retry transparently before the first byte when a connection fails (401/429/5xx/timeout), and must not retry after first byte on a streaming response. One maintainer, 10 h/week, no ops; target p99 proxy overhead ≤ 50 ms; provider failures must not surface as silent failures. The owner was asked whether rotation should also be triggered by schedule/quota; the answer (2026-12-20/21) was error-only. Domain invariant #7 already constrains failover to pre-first-byte on error responses.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. Error-only rotation per request, in-memory cooldown | On 401/429/5xx/timeout mark the connection unhealthy in an in-memory cooldown map; the next request picks another connection; no background worker | Recovery relies on cooldown expiry or a probe request; no advance knowledge of dead keys | A dead connection serves one failed attempt per cooldown window; state resets on restart | Easy — cooldown map and selection strategy live in `internal/proxy` |
| B. Background health prober with periodic checks | A goroutine periodically calls provider endpoints or a cheap model list, marks connections healthy/unhealthy in DB | Extra traffic and provider API calls; scheduler, persistence, and a new state machine | Probe costs quota and can be wrong for per-model availability; adds lifecycle management | Medium — new state, schema columns, and goroutine lifecycle |
| C. Rotation also on schedule/quota thresholds | Rotate keys on time intervals or local quota accounting | Needs per-key usage counters and quota config for each provider | Provider quota semantics differ and are not exposed consistently; stale counters misroute traffic | Medium — accounting state and config |

## Decision

Gateway Proxy rotates Connections only reactively when a request gets 401/429/5xx or times out, marks the connection in an in-memory cooldown map with a short TTL, and tries the next enabled connection (at most 3 attempts total) before the first byte; there is no background prober, no scheduled rotation, and no quota accounting in v1.

## Consequences

- Easier: no goroutine lifecycle, no extra upstream traffic, no quota schema; failure path stays inside one request and is unit/integration testable with provider stubs; matches the retry semantics already fixed in `quality-attributes.md`.
- Harder: the first request after a key dies fails once before the cooldown catches it; per-connection health is lost on restart (acceptable: state is derived, not truth); 429 from one model cannot be distinguished from provider-wide 429.
- Forbidden: a background health-check goroutine or scheduler in `internal/proxy`; persisting cooldown state to SQLite; automatic rotation by calendar or quota counters until a new ADR changes this.
- Must be checked at: `quality-attributes.md` scenario 2 (stimulus lists error-only trigger); `domain.md` invariant 7 (failover only before first byte); `contracts.md` O1 failover/idempotency/timeout fields; integration tests with provider stub per error code; `scripts/arch-check.sh` R3 keeps proxy's dependencies fixed.

## Rejected options

- B. Background prober — adds traffic, quota cost and a goroutine lifecycle the single-maintainer budget cannot carry, and probe availability does not guarantee per-model success.
- C. Scheduled/quota rotation — provider quota and reset semantics are not uniform across OpenAI-compatible providers; accounting would be approximate and misroute requests.
