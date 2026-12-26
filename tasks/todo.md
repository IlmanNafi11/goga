# Implementation todo — Goga

Checklist dari [plan.md](plan.md). Satu unit = satu commit. Unit maju hanya bila check-nya hijau; check merah menghentikan sequence (jangan dilewati). Checkpoint: CP1 setelah U4, CP2 setelah U6, CP3 setelah U7, CP4 setelah U11.

## Units

^- [x] U0 — Toolchain + `pkg/openaiapi` + `make verify` (S, none)
^- [x] U1 — `internal/platform`: SQLite WAL + migrasi idempoten (S, U0)
^- [x] U2 — `internal/access`: user/apikey + `ValidateAPIKey` (M, U1)
^- [x] U3 — `internal/registry`: provider/connection + secret AES-GCM + `Snapshot` (M, U1)
^- [x] U4 — `internal/usagelog`: async batch + purge 1 hari + query (M, U1)
^- [x] **CP1** — `make verify` + `./scripts/data-check.sh`
^- [x] U5 — `internal/proxy`: non-stream + failover error-only (L, U2 U3 U4)
^- [x] U6 — `internal/proxy`: SSE passthrough + error mid-stream (M, U5)
^- [x] **CP2** — `make verify` + smoke overhead
^- [x] U7 — `cmd/goga`: composition root + e2e test (M, U5 U6)
^- [x] **CP3** — `make verify` + e2e + `kill -9` log tidak hilang
^- [x] U8 — `internal/console`: CRUD API O5–O8, session stub (L, U2 U3 U4)
^- [x] U9 — Auth0 admin session (M, U8)
^- [x] U10 — Console UI (M, U9)
^- [x] U11 — Dockerfile + runbook (S, U7 U10)
^- [x] **CP4** — final gate: `make verify` + 3 arch script + smoke docker

## v2 — konsep user/auth admin ([plan.md §Routing v2](plan.md))

^- [x] V1 — migrasi skema v1→v2 + seeding admin idempoten (M, U11)
^- [x] V2 — access: admins baru + password bcrypt + set-password (M, V1)
^- [x] V3 — console API: auth/login + auth/password + gate first-login, hapus bootstrap (L, V2)
^- [x] V4 — console UI multi-page + sidebar + dialog + detail user (L, V3)
^- [x] V5 — e2e alur admin baru + runbook README (M, V4)
^- [x] **CP-V** — `make verify` + 3 arch scripts + smoke docker

## v3 — Direct Google sign-in + UI System dari Straye ([plan.md §Routing v3](plan.md))

Checklist dari [plan.md §Routing v3](plan.md). Unit maju hanya bila proof command exit 0; satu unit = satu commit.

^- [x] W1 — ADR-7: direct Google OAuth/OIDC only, allowlist admins, cookie sesi Goga (S, none)
^- [x] W2 — technology.md: direct Google OIDC vs Auth0 broker vs Firebase (S, W1)
^- [x] W3 — schema v3: `admins` tanpa password, `google_sub`; data.md + data-check (M, W1)
^- [x] W4 — access: allowlist Google (`BindGoogleSub`), hapus password/bcrypt (M, W3)
^- [x] W5 — direct Google OAuth PKCE: `/admin/api/auth/google` + `/admin/api/auth/callback` (L, W4)
^- [x] W6 — console API + env dipangkas ke Google-only; hapus login/password routes (L, W5)
^- [x] **CP-W1** — `make verify` + 3 arch scripts
^- [ ] W7 — UI build pipeline (React/Vite/Tailwind/shadcn) + tokens + shell 5 destinasi (L, W6)
^- [ ] W8 — halaman Sign in (Google) + Dashboard (L, W7)
^- [ ] W9 — halaman Providers + Logs (L, W8)
^- [ ] W10 — halaman Routing rules + Virtual keys + gap kontrak di ui-system.md (L, W9)
^- [ ] **CP-W2** — `make verify` + smoke UI 320/390px
^- [ ] W11 — propagasi contracts/domain/building-blocks/fitness + diagram SVG (L, W2, W6)
^- [ ] W12 — e2e stub Google + harness + runbook + gate final (M, W11)
^- [ ] **CP-W3** — final gate: `make verify` + ketiga arch script + smoke
