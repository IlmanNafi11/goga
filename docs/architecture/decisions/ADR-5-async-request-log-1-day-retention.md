# 5. Write one request-log row per completed request asynchronously with a 1-day retention

- Status: accepted
- Date: 2026-12-21
- Deciders: pemilik repo (solo)
- Related: [constraints.md](../../constraints.md), [quality-attributes.md](../../quality-attributes.md), [domain.md](../../domain.md), [contracts.md](../../contracts.md), [data.md](../../data.md), ADR-1

## Context

The request log must record model, status, tokens and latency per client request for the admin console. Log writes compete with the proxy's p99 ≤ 50 ms budget and the single SQLite writer (ADR-1). The owner stated the unacceptable outcome "request hilang diam-diam" (request lost silently) and accepted that the proxy must not fail because logging failed; the domain owner set "one log row per completed request, retries are fields not rows". The owner fixed log retention at 1 day. Peak volume is ~70 requests/s; log is read only by the admin console.

## Options

| Option | What it means | Cost | Risk | Reversible |
|---|---|---|---|---|
| A. Async batched writer, one row per completed request, 1-day retention | Proxy enqueues a `LogEvent`; Usage Log flushes a batch every 250 ms / 256 rows into WAL; a timer purges rows older than 1 day in batches; PK `request_id` makes enqueue retries idempotent | Up to 250 ms console lag; crash can lose the last few hundred ms of log rows | Lost log rows on crash, but never a lost or failed client response | Medium — buffer/flush and retention are internal to Usage Log |
| B. Synchronous insert per request on the hot path | Insert into `request_log` before returning the response | Adds a DB write to every request; serializes on SQLite writer; failure would either fail the request or be dropped | Directly threatens p99 ≤ 50 ms and couples client success to log storage | Medium — moving to async changes failure semantics |
| C. Append log to a file and batch-import to SQLite | Write JSONL to disk, import periodically | Second storage format, rotation, replay, duplicate handling, disk growth control | Two owners of the same data, replay bugs, more code a solo maintainer must own | Medium |

## Decision

Usage Log is the sole writer of `request_log`: Gateway Proxy calls `UsageLog.Submit(LogEvent)` off the response path, Usage Log enqueues events (buffer timeout 10 ms), flushes batches every 250 ms or 256 rows inside WAL, deduplicates by `request_id` primary key, and purges rows older than 1 day in `LIMIT 500` batches; a failing log write is reported with `request_id` to structured stderr and never fails a client request.

## Consequences

- Easier: latency budget stays isolated from logging; one row per request with `attempts` field captures retries; retention is an internal job, no manual cleanup; `scripts/data-check.sh` rehearses purge and PK idempotency.
- Harder: the console may show a log row up to 250 ms late (stated lag); a crash can drop the last batch of logs (accepted risk, not client-visible); Usage Log needs a flush worker and a purge worker with tests; `request_log` cannot be treated as a synchronous audit ledger.
- Forbidden: proxy writing `request_log` directly or synchronously; storing chat messages, API keys or secrets in log rows; deleting logs younger than the cutoff; an unbounded retention or one bulk DELETE of the whole table.
- Must be checked at: `contracts.md` O4 (`Submit` idempotency, `ErrStoreUnavailable`, timeout/flush fields; antrean penuh → fallback insert sinkron); `data.md` consistency "eventual, lag ≤ 250 ms" + purge rule; `schema.sql` PK `request_id` and indexes `idx_rl_started`/`idx_rl_user_started`; `scripts/data-check.sh` (PK idempotency, purge removes only rows older than 1 day); integration test counting one row per request.

## Rejected options

- B. Synchronous insert — adds a single-writer DB write to the hot path and couples response success to log storage, conflicting with the p99 latency scenario.
- C. File-based JSONL log plus import — duplicates ownership and adds rotation/replay logic for no benefit over the already-embedded SQLite file.
