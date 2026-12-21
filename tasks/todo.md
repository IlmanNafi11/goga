# Implementation todo — Goga

Checklist dari [plan.md](plan.md). Satu unit = satu commit. Unit maju hanya bila check-nya hijau; check merah menghentikan sequence (jangan dilewati). Checkpoint: CP1 setelah U4, CP2 setelah U6, CP3 setelah U7, CP4 setelah U11.

## Units

- [ ] U0 — Toolchain + `pkg/openaiapi` + `make verify` (S, none)
- [ ] U1 — `internal/platform`: SQLite WAL + migrasi idempoten (S, U0)
- [ ] U2 — `internal/access`: user/apikey + `ValidateAPIKey` (M, U1)
- [ ] U3 — `internal/registry`: provider/connection + secret AES-GCM + `Snapshot` (M, U1)
- [ ] U4 — `internal/usagelog`: async batch + purge 1 hari + query (M, U1)
- [ ] **CP1** — `make verify` + `./scripts/data-check.sh`
- [ ] U5 — `internal/proxy`: non-stream + failover error-only (L, U2 U3 U4)
- [ ] U6 — `internal/proxy`: SSE passthrough + error mid-stream (M, U5)
- [ ] **CP2** — `make verify` + smoke overhead
- [ ] U7 — `cmd/goga`: composition root + e2e test (M, U5 U6)
- [ ] **CP3** — `make verify` + e2e + `kill -9` log tidak hilang
- [ ] U8 — `internal/console`: CRUD API O5–O8, session stub (L, U2 U3 U4)
- [ ] U9 — Auth0 admin session (M, U8)
- [ ] U10 — Console UI (M, U9)
- [ ] U11 — Dockerfile + runbook (S, U7 U10)
- [ ] **CP4** — final gate: `make verify` + 3 arch script + smoke docker
