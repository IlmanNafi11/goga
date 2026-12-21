# 1. Use a single SQLite database inside the single binary as the only persistent store

- Status: accepted
- Date: 2026-12-21
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [data.md](../../data.md), [schema.sql](../../schema.sql), [building-blocks.md](../../building-blocks.md), ADR-5

## Context

Goga must expose an OpenAI-compatible gateway with admin management (users, API keys, providers, logs) as a single binary or Docker image, with all dependencies open-source and free. Auth0 is the only external service allowed and is on the free tier. One maintainer has about 10 hours per week and there is no ops team; infra budget is unknown. Peak traffic was set to 50 concurrent SSE streams + 20 rps (≤ 100 concurrent clients), log retention to 1 day. The host may be a single small container (1 vCPU / 1 GB target in quality-attributes.md). Request latency overhead must stay p99 ≤ 50 ms and RSS ≤ 256 MB at peak. Constraints and quality scenarios are recorded in `constraints.md` and `quality-attributes.md`.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. SQLite file embedded in the single binary (WAL) | One file, owner modules open it through `internal/platform`; no separate service | Must handle single-writer serialization and purge batching in code | Lock contention under write bursts; backup is a file copy | Hard — schema and queries bound to SQLite dialects once code exists |
| B. PostgreSQL service | Separate database container; stronger concurrency and replicas | Extra container, connection pooling, migrations tooling, ops on-call for a second process | Contradicts the "single binary / no new infra" constraint and 10 h/week maintainer capacity | Hard — migration path from SQLite is a data project |
| C. Embedded KV / BoltDB / Badger | Key-value file store; no SQL | Hand-written indexes, joins and ad-hoc queries for admin console | Reinvents data constraints and filtering that the log view needs | Hard — data model rewrite |

## Decision

Goga stores all persistent state (users, admins, API keys, providers, connections, request log, schema versions) in one SQLite database file opened by `internal/platform`, using WAL, `busy_timeout=5000`, and `foreign_keys=ON`, embedded in the single binary; each table has exactly one owning module (Access, Provider Registry, Usage Log, platform for `schema_migrations`), and no other infrastructure service is added.

## Consequences

- Easier: single binary deployment and Docker image; backup and rollback are file copies rehearsed in `scripts/data-check.sh`; no ops surface beyond the process.
- Harder: writes serialize on one SQLite writer; request-log purge must be batched (`LIMIT 500` per statement) and cache invalidation is in-memory; concurrent multi-instance deployment is not possible.
- Forbidden: a second database service (Postgres, Redis, message queue) without a new decision; two modules writing the same table; active-active replicas.
- Must be checked at: `scripts/arch-check.sh` R2 (only data owners import platform/SQLite) and R0; `scripts/data-check.sh` (schema, constraints, purge, backup-restore rehearsal). Constraint line in `constraints.md` ("Stack terkunci: Go + Fiber, SQLite, single binary + docker") and consistency note in `data.md`.

## Rejected options

- B. PostgreSQL — cost and operational surface break the single-binary, no-new-service constraint for one maintainer at 10 h/week.
- C. Embedded KV store — admin log filtering, uniqueness constraints and cascade cleanup would be reimplemented by hand with no benefit under the traffic target.
