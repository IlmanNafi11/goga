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
^- [x] W7 — UI build pipeline (React/Vite/Tailwind/shadcn) + tokens + shell 5 destinasi (L, W6)
^- [x] W8 — halaman Sign in (Google) + Dashboard (L, W7)
^- [x] W9 — halaman Providers + Logs (L, W8)
^- [x] W10 — halaman Routing rules + Virtual keys + gap kontrak di ui-system.md (L, W9)
^- [x] **CP-W2** — `make verify` + smoke UI 320/390px
^- [x] W11 — propagasi contracts/domain/building-blocks/fitness + diagram SVG (L, W2, W6)
^- [x] W12 — e2e stub Google + harness + runbook + gate final (M, W11)
^- [x] **CP-W3** — final gate: `make verify` + ketiga arch script + smoke

## v4 — Providers page lengkap + UI System parity dengan Straye ([plan.md §Routing v4](plan.md))

Checklist dari [plan.md §Routing v4](plan.md) dan ADR-8. Unit maju hanya bila proof command exit 0; satu unit = satu commit.

^- [x] D-X ADR-8 + schema v4 + contracts O14–O18 + data-check + diagram flow-probe (design)
^- [x] X1 — tokens parity (`--opacity-muted/disabled`, `--font-weight-*`, `--ease-linear`) + komponen shell (S, none)
^- [x] X2 — registry `connections.weight` + weighted proxy selection (M, none)
^- [x] X3 — registry + console `provider_models` CRUD O14–O17 (M, none)
^- [x] X4 — registry + console Probe O18 (M, X2 X3)
^- [x] X5 — UI Providers sub-nav/header/provider+key dialogs (L, X2 X3)
^- [x] X6 — UI Providers models table + Probe toast + phone layout (L, X4 X5)
^- [x] X7 — UI System parity sisanya (sidebar, bottom nav labels, dll) (M, X1)
^- [x] X8 — e2e + harness + docs final (M, X4 X6 X7)
^- [x] **CP-X** — final gate: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`

## v5 — Routing rules: halaman lengkap + domain backend ([plan.md §Routing v5](plan.md))

Checklist dari [plan.md §Routing v5](plan.md) dan ADR-9. Unit maju hanya bila proof command exit 0; satu unit = satu commit.

^- [x] D-R ADR-9 + schema v5 + contracts O19–O25 + data-check + domain/building-blocks/fitness + flow-routing-rule.svg + ui-system Routing rules (design)
^- [x] Y1 — schema v5 + registry routing rules CRUD/snapshot (L, none)
^- [x] Y2 — proxy resolusi rule identifier + hop failover (L, Y1)
^- [x] Y3 — usage log kolom routing_rule_id/resolved_model + `GET /v1/models` O25 (M, Y1)
^- [x] Y4 — rule probe O24 registry + console (M, Y1, Y2)
^- [x] Y5 — console CRUD routing rules O19–O23 (M, Y1, Y4)
^- [x] Y6 — UI list/table/cards/pagination/delete/probe (L, Y5)
^- [x] Y7 — UI create/edit dialog + combobox + drag reorder + validation (L, Y6)
^- [x] Y8 — e2e + harness + docs final (M, Y5, Y7)
^- [x] **CP-Y** — final gate: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`

## v6 — Virtual keys: halaman lengkap + domain backend + UI System parity ([plan.md §Routing v6](plan.md))

Checklist dari [plan.md §Routing v6](plan.md) dan ADR-10. Unit maju hanya bila proof command exit 0; satu unit = satu commit.

- [x] D-V6-0 ADR-10 + schema v6 + contracts O26–O31 + data-check + domain/building-blocks/fitness + flow-virtual-key-request.svg + ui-system Virtual keys (design)
- [x] Z1 — schema v6 + migrasi v5→v6 + Access virtual key entity (L, none)
- [x] Z2 — proxy policy enforcement (allowed IP, rate limit, scope) + `/v1/models` ter-scope (L, Z1)
- [x] Z3 — console CRUD O26–O30 virtual keys (L, Z1, Z2)
- [x] Z4 — e2e + harness wiring (M, Z2, Z3)
- [x] Z5 — UI reusable ScopeChecklist + RateLimitRow + types/format (M, none)
- [x] Z6 — UI list/table/cards/pagination/delete (L, Z3, Z5)
- [x] Z7 — UI create/edit dialog + scope + rate limits + secret block (L, Z6)
- [x] Z8 — docs + harness + todos final (M, Z4, Z7)
- [x] **CP-Z** — final gate: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`

## v7 — Dashboard & Logs: halaman lengkap + enrichment log + UI System parity ([plan.md §Routing v7](plan.md))

Checklist dari [plan.md §Routing v7](plan.md) dan ADR-11. Unit maju hanya bila proof command exit 0; satu unit = satu commit.

- [x] D-V7-0 ADR-11 + schema v7 + contracts O4/O8/O12/O32 + data-check + domain/building-blocks/fitness + flow-log-read-path.svg + ui-system Dashboard & Logs (design)
- [x] DA1 — schema v7 + migrasi v6→v7 (`request_log.client_ip`, `request_log.ttft_ms`) (M, none)
- [x] DA2 — Usage Log enrichment columns + SummaryWindow (p95, split) + Count (M, DA1)
- [x] DA3 — Proxy client IP + TTFT + user agent di LogEvent (M, DA2)
- [x] DA4 — Console enrichment nama saat baca + O12 field baru + O32 `/admin/api/logs/summary` (M, DA2)
- [x] DA5 — UI shared components (StatCard, StatusBadge, EmptyState) + format helpers + types (M, DA4)
- [x] DA6 — UI Dashboard rebuild sesuai Straye (L, DA5)
- [x] DA7 — UI Logs rebuild sesuai Straye (L, DA5)
- [x] DA8 — e2e + harness + docs final (M, DA4, DA6, DA7)
- [x] **CP-DA** — final gate: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`

## v8 — Remediasi seluruh temuan audit codebase (2026-12-27) ([plan.md §Routing v8](plan.md))

Checklist dari `plan.md §Routing v8`. Unit maju hanya bila proof command exit 0; satu unit = satu commit. Nomor temuan merujuk laporan audit sesi.

- [x] A1 — Platform: pragma SQLite per koneksi pool (temuan 1.1, kritis) (S, none)
- [x] A2 — Proxy: relay status/body upstream non-retryable non-200 pada stream (temuan 1.2) (S, none)
- [x] A3 — Proxy/Access: hapus jalur scope `ModelPairs` mati (temuan 1.3) (S, none)
- [x] A4 — Console: pesan error validasi tanpa prefix sentinel internal (temuan 1.4) (S, none)
- [x] A5 — UI/Console: email admin di menu akun via `/admin/api/me` (temuan 1.5) (S, none)
- [x] A6 — Proxy: eviction state rate limiter per key (temuan 2.1) (S, none)
- [x] A7 — Proxy/Registry: prune `failover.weights` dan `probeWeights` (temuan 2.2) (S, none)
- [x] A8 — Proxy/UI/Access: idle timer stream, trim cursors, batas cache policy (temuan 2.3, 2.4, 2.5) (M, none)
- [x] A9 — Registry: `ListProviders` dua query JOIN (temuan 3.1) (S, none)
- [x] A10 — Console: lookup referensi `listVirtualKeys` sekali per request (temuan 3.1) (S, A9)
- [x] A11 — Access/Registry: `ListUsers` dan `ListRules` satu query (temuan 3.2, 3.3) (S, A9)
- [x] A12 — Console/Access/Registry: lookup model langsung + batch nama virtual key (temuan 3.4, 3.7) (M, A11)
- [x] A13 — Proxy/Registry: `ProviderModelRefs` sekali per request atau cache generation (temuan 3.5) (M, A12)
- [x] A14 — Proxy: `RoutingSnapshot` sekali per request (temuan 3.6) (S, A13)
- [x] A15 — Proxy: helper request upstream bersama + simplifikasi auth (temuan 4.5, 5.5) (S, A7)
- [x] A16 — Backend: hapus dead code dan simplify (temuan 5.4–5.7, 6) (M, A15)
- [x] A17 — Frontend: hapus dead code (temuan 6) (M, A8)
- [x] A18 — Console: helper routing bersama (temuan 4.1, 5.2) (M, A16)
- [x] A19 — Platform/Access/Registry: `IsUniqueViolation`, `TSLayout`, `SaveProvider` terpecah (temuan 4.6, 4.7, 5.1) (M, A18)
- [x] A20 — UI: shared helpers dan DRY (temuan 4.2–4.5, 4.8–4.10, 4.12) (M, A17)
- [x] A21 — UI: pecah halaman besar (temuan 5.3) (M, A20)
- [x] A22 — Docs, bundle sinkron, dan gate final (M, A19, A21)
- [x] **CP-A1** — `make verify` + `go test -race ./...` (setelah A4)
- [x] **CP-A2** — `make verify && ./scripts/verify.sh` (setelah A14)
- [x] **CP-A3** — `(cd internal/console/ui && bun run build) && make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` (setelah A21)
- [x] **CP-A4** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...`

## v9 — Penutupan sisa temuan audit v8 (2026-12-28) ([plan.md §Routing v9](plan.md))

Checklist dari `plan.md §Routing v9` (audit-verify atas laporan audit codebase 2026-12-27). Unit maju hanya bila proof command exit 0; satu unit = satu commit.

- [x] A23 — UI: markup `<table>` native memakai komponen bersama `table.tsx` (temuan 4.11 bagian 1) (M, none)
- [x] A24 — UI: header grid `role="table"` + wrapper `TableCard` bersama (temuan 4.11 bagian 2) (M, A23)
- [x] A25 — UI: banner error RuleDialog memakai `InlineError` (sisa temuan 4.2) (XS, A24)
- [x] A26 — Registry: snapshot immutable tanpa salin per panggilan (sisa temuan 3.6) (M, none)
- [x] A27 — Platform/UsageLog: literal layout timestamp tersisa pakai `platform.FormatTS` (sisa temuan 4.7) (XS, none)
- [x] A28 — Console: helper `notFound` menggantikan 16 respons 404 berulang (temuan 5.2 bagian 1) (S, none)
- [x] A29 — Console: helper decode body menggantikan 10 penanganan body invalid (temuan 5.2 bagian 2) (S, A28)
- [x] A30 — Console: helper parse ID untuk sisa 9 `strconv.ParseInt` + pesan `model_id` (temuan 5.2 bagian 3) (S, A29)
- [x] A31 — Registry: `updateConnection` satu jalur UPDATE dinamis (sisa temuan 5.1) (S, none)
- [x] A32 — UI: pecah `Providers.tsx` jadi section ≤700 baris (sisa temuan 5.3) (M, A24)
- [x] A33 — Sisa dead code: field `dropped`/`mu`, dependency npm tak terpakai, drift tipe `ProviderView` (sisa temuan 6/A16/A17) (S, A32)
- [x] A34 — Docs sinkron dengan kode + tick todo v9 (M, A33)
- [x] **CP-V9-1** — `make verify` + `go test -race ./...` (setelah A25)
- [x] **CP-V9-2** — `make verify && ./scripts/verify.sh` (setelah A27)
- [x] **CP-V9-3** — `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` (setelah A30)
- [x] **CP-V9-4** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...` (setelah A34)

## v10 — Penutupan regresi dan sisa audit v8/v9 secara nyata (2026-12-28) ([plan.md §Routing v10](plan.md))

Checklist dari `plan.md §Routing v10`. Unit maju hanya bila proof command exit 0; satu unit = satu commit. Semua kotak di bawah belum dikerjakan dan menunggu persetujuan owner atas asumsi P1–P5 di plan.

- [x] A35 — Platform: perbaiki `sqliteDSN` untuk path relatif + test regresi (regresi A1 / temuan 1.1) (S, none)
- [x] A36 — Proxy/Registry: pruning bobot berdasarkan seluruh connection aktif, bukan subset hop (regresi A7 / temuan 2.2) (M, none)
- [x] A37 — UI: sisa banner `InlineError` + wrapper empty-state/error card memakai komponen bersama (sisa temuan 4.2, 4.11) (M, none)
- [x] A38 — Console: helper `parseIDOrFail` menggantikan 12 blok parseID + 422 berulang (sisa temuan 5.2) (S, none)
- [x] A39 — UI: pecah `DetailSheet` dari `Logs.tsx` agar ≤700 baris (sisa P5 / R9) (S, A37)
- [x] A40 — Published language: hapus `openaiapi.Choice/Completion/Chunk` yang tidak dipakai produksi (temuan 6 / P1) (XS, none)
- [x] A41 — UI: hapus `TooltipProvider` dan dependency `@radix-ui/react-tooltip` (temuan 6 / P2) (S, A37)
- [x] A42 — Docs: perbaiki drift `ui-system.md` dan koreksi plan A33 (R5, R9) (S, A37, A39, A40, A41)
- Keputusan owner (A42): penomoran 4.12 mengikuti laporan audit final (`queryWindow`, sudah ditutup A20); butir "pesan error ID/EN campur" dari versi awal laporan tidak dijadikan unit v10.
- [x] **CP-V10-1** — `make verify && go test -race ./...` (setelah A36)
- [x] **CP-V10-2** — `make verify && ./scripts/verify.sh && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI` (setelah A38)
- [x] **CP-V10-3** — `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` (setelah A40)
- [x] **CP-V10-4** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...` (setelah A42)

## v11 — Perbaikan temuan issue: layout console + Refresh models provider (2026-12-28) ([plan.md §Routing v11](plan.md))

Checklist dari `plan.md §Routing v11`. Unit maju hanya bila proof command exit 0; satu unit = satu commit. Menutup 3 temuan issue (I1 konten center, I2 sub sidebar terdorong, I3 Refresh models disabled) + menutup harness gap I4. Keputusan owner 2026-12-28 (P1): refresh = sinkronisasi penuh — provider sumber kebenaran (tambah model baru, hapus yang tidak tersedia lagi, context/biaya manual baris yang tetap ada tidak disentuh). Sisanya menunggu persetujuan atas asumsi P2–P6 di plan.

- [x] R11-0 — Harness layout browser (playwright-core + Chromium sistem; mode ketat exit 1 saat layout salah) (S, none)
- [x] R11-1 — ADR-12 (model discovery) + contracts O34 + architecture/fitness index (M, none)
- [x] R11-2 — Registry `DiscoverModels`: fetch `/models` provider + sinkronisasi penuh (tambah/hapus, manual utuh) (M, R11-1)
- [x] R11-3 — Console `POST /admin/api/providers/{id}/models/refresh` (O34) (S, R11-2)
- [x] **CP-R11-1** — `./scripts/contract-check.sh && ./scripts/arch-check.sh && ./scripts/data-check.sh` (setelah R11-1)
- [x] **CP-R11-2** — `make verify && go test -race ./...` (setelah R11-3)
- [x] R11-4 — AppShell isi ruang tersisa + `PageContainer` (Dashboard, Logs) (M, R11-0)
- [x] R11-5 — RoutingRules/VirtualKeys/NotFound ikut `PageContainer` (S, R11-4)
- [x] R11-6 — Providers sub-nav flush + full-height (`ProviderSubNav.tsx`) (M, R11-5)
- [x] **CP-R11-3** — `./scripts/ui-layout-check.sh && ./scripts/ui-parity-check.sh && bun run build && go test ./internal/console/ -run UI && ./scripts/verify.sh` (setelah R11-6)
- [x] R11-7 — UI `Refresh models` live + copy/error states + assertion bundle (M, R11-3, R11-6)
- [x] R11-8 — e2e + drive F2 + docs sinkron + final gate (M, R11-7)
- [x] **CP-R11-4** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` (setelah R11-8)

## v12 — Penutupan seluruh issue terbuka code review 2026-12-29 (#10, #11, #12, #13, #14, #15) (2026-12-29) ([plan.md §Routing v12](plan.md))

^- [x] R12-0 — Baseline + test karakterisasi guardrail (envelope fallback, urutan error hop, p95) (S, none)
^- [x] R12-1 — Lewati p95 untuk window sebelumnya (#11) (S, R12-0)
^- [x] R12-2 — `openaiapi.MarshalEnvelope` + satukan fallback envelope (#10) (S, R12-0)
^- [x] R12-3 — Helper weighted round-robin bersama `pkg/weighted` (#10) (M, R12-0)
^- [x] R12-4 — Helper validasi model bersama `normalizeModelName`/`modelRegistered` (#10) (M, R12-0)
^- [x] **CP-R12-1** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah R12-1–R12-4)
^- [x] R12-5 — Batch validasi hop routing dengan `IN` (#11) (M, R12-4)
^- [x] R12-6 — Preload `probeHop` sebelum loop, probe tetap berurutan (#11) (M, R12-5)
^- [x] R12-7 — Batch `saveConnections` (`SELECT id` + `DELETE ... IN`) (#11) (M, R12-6)
^- [x] R12-8 — Batch discovery multi-row + map case-folded (#11) (M, R12-7)
^- [x] R12-9 — Name-map `id→name` enrichment log (#11) (M, R12-8)
^- [x] **CP-R12-2** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah R12-9)
^- [x] R12-10 — `pkg/paging` + `windowWhere` + `hasColumn`/`addColumnsIfMissing` + `platform.OpenTestDB` + builder HTTP tes (#10) (L, CP-R12-2)
^- [x] R12-11 — Sumber tunggal reset period `pkg/periods` + generator TS/schema + `source-truth-check.sh` (#10) (M, R12-10)
^- [x] R12-12 — Clear timer copy `SecretBlock`/`DetailSheet` + `useAdminList` (#12, #10) (M, R12-11)
^- [x] R12-13 — Audit ulang dead code (#13) + docs sinkron + tutup issue #10–#15 (#15) (S, R12-12)
^- [x] **CP-R12-4** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` (setelah R12-13)

## v13 — Penutupan seluruh temuan code review 2026-12-31 ([plan.md §Routing v13](plan.md))

Checklist dari `plan.md §Routing v13`. Unit maju hanya bila proof command exit 0; satu unit = satu commit. Semua kotak belum dikerjakan; asumsi P1–P6 menunggu persetujuan owner.

- [x] E1 — `SummaryWindow` zero-window fallback `1=1` (XS, none)
- [x] E2 — LRU policy cache: miss duplicate guard + eviction aman (S, none)
- [x] **CP-V13-1** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah E2)
- [x] E3 — `parseChatRequest` scanner top-level (M, none)
- [x] E4 — `parseUsage` scanner streaming (S, E3)
- [x] E5 — Body upstream > 32 MB: drain + error jujur (S, none)
- [x] E6 — Stream pre-first-byte error + `[DONE]` exact match (S, none)
- [x] E7 — Stream `ReadSlice` dengan fallback (S, E6)
- [x] E8 — `failover.order` scratch buffer (S, none)
- [x] **CP-V13-2** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah E8)
- [x] E9 — Cookie `Secure` dari konfigurasi HTTPS (S, none)
- [x] E10 — `safeReturnPath` menolak backslash (XS, E9)
- [x] E11 — Helper `IN (...)` bersama (M, none)
- [x] E12 — `clonePtr[T any]` menggantikan `cloneI64`/`cloneStr` (XS, E11)
- [x] E13 — `OpenTestDB` keluar dari binary production (S, none)
- [x] E14 — Hapus dead code `mustJSON` + `periods.Valid/Codes/SQLList/join` (S, none)
- [x] E15 — Putuskan `openaiapi.ChatRequest` (XS, E14)
- [x] **CP-V13-3** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah E15)
- [x] E16 — UI DRY: `useAdminList`, toast probe, timer copy (L, E11)
- [x] E17 — Observability: `slog` di titik kegagalan tak terlihat (S, E16)
- [x] E18 — Docs sinkron + final gate (S, E17)
- [x] **CP-V13-4** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` (setelah E18)

## v14 — Penutupan seluruh temuan review 2027-01-01: dead code, DRY, performa, stabilitas ([plan.md §Routing v14](plan.md))

Checklist dari `plan.md §Routing v14`. Unit maju hanya bila proof command exit 0; satu unit = satu commit. Semua unit dan checkpoint v14 sudah selesai; asumsi P1–P6 disetujui owner.

- [x] G1 — Hapus dead code `failover.order`, migrasi test/benchmark ke `orderEach` (XS, none)
- [x] G2 — Satu helper `scanTopLevelKeys` menggantikan 3 scanner JSON top-level (M, none)
- [x] G3 — Satu generic snapshot cache di Registry (M, none)
- [x] G4 — Hook `useCursorList` menggantikan pagination duplikat Dashboard/Logs (M, none)
- [x] **CP-V14-1** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah G1–G4, G13)
- [x] G5 — Cache `ValidateAPIKey` (hash → Principal, TTL 30 s) (S, none)
- [x] G6 — Cache `ListAvailableModels` per generasi registry (S, G3)
- [x] G7 — Partial index `request_log` untuk `status_group` (migrasi v9) (M, none)
- [x] G8 — `ProviderModelRefs` by-id map + `scopeDecision` lookup langsung (M, G2, G3, G6)
- [x] G13 — `candidates` rule path: hapus alokasi per hop + filter tanpa subset (S, G1)
- [x] G9 — Hapus `clonePolicy` (policy immutable + copy-on-write) (S, G5)
- [x] **CP-V14-2** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah G5–G9)
- [x] G10 — Gate cepat `usageFromEvent` + `isDoneEvent` di stream SSE (S, G1)
- [x] G11 — Validasi `allowed_ips` saat load (bukan hanya saat write) (S, none)
- [x] G12 — Keputusan O25 rate limit + dokumentasi kontrak (XS, G7, G8)
- [x] **CP-V14-3** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` (setelah G10–G12)

## v15 — Penutupan tuntas temuan review 2027-01-01 (dead code, leak, DRY, performa, stabilitas) ([plan.md §Routing v15](plan.md))

Checklist dari `plan.md §Routing v15`. Unit maju hanya bila proof command exit 0; satu unit = satu commit. Asumsi P1–P7 disetujui owner sebelum unit 1.

- [x] H1 — Retry snapshot load yang gagal (jangan cache error per generation) (XS, none)
- [x] H2 — Loader snapshot memakai `QueryContext(ctx, ...)` (XS, H1)
- [x] H3 — Hapus dead code `Store.ProviderModelRefs` (XS, none)
- [x] H4 — Hapus `modelRefIndex.list` dan tipe yang jadi dead (XS, H3)
- [x] H5 — Satu helper `appendUniqueInt64` menggantikan `appendUniqueID` (XS, none)
- [x] H6 — Satu helper `classifyUpstreamStatus` untuk probe dan discover (S, none)
- [x] H7 — Satu helper parsing `from`/`to` RFC3339 (S, H5)
- [x] **CP-V15-1** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah H1–H7)
- [x] H8 — `keyCache` LRU (evict entri tertua, bukan clear total) (S, none)
- [x] H9 — Covering index `idx_rl_cover` (migrasi v9→v10) (S, none)
- [x] H10 — Composite index filter `model` dan `error_code` (satu migrasi dengan H9) (S, H9)
- [x] H11 — Hapus dead code `DB.Path()` (XS, none)
- [x] H12 — Hit `VirtualKeyPolicy` tidak mengambil write lock bila urutan sudah paling baru (XS, H8)
- [x] **CP-V15-2** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah H8–H12)
- [x] H13 — Dokumentasi keputusan dan sinkronisasi docs (XS, H1–H12)
- [x] **CP-V15-3** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` (setelah H13)

## v16 — Penutupan tuntas temuan deep review 2027-01-01: dead code, memory, DRY, N+1, performa, stabilitas ([plan.md §Routing v16](plan.md))

Checklist dari `plan.md §Routing v16`. Unit maju hanya bila proof command exit 0; satu unit = satu commit. Asumsi Q1–Q10 disetujui owner sebelum unit 1.

- [x] K1 — Batas waktu baca non-stream (read idle deadline per attempt) (S, none)
- [x] K2 — Registry refs snapshot tidak mengosongkan map saat DB error (M, none)
- [x] K3 — Batch grant map untuk list virtual key (S, none)
- [x] K4 — Batch validasi grant di resolveVirtualKeyInput (M, K3)
- [x] **CP-V16-1** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah K1–K4)
- [x] K5 — Hapus dead surface hook & state UI (S, none)
- [x] K6 — Batch models endpoint + cache lintas dialog UI (M, K5)
- [x] K7 — Helper bersama DRY (hop, attempt, window query, pairing) (M, none)
- [x] K8 — `providerExists` digabung ke query utama (S, none)
- [x] **CP-V16-2** — `make verify && ./scripts/verify.sh && (cd internal/console/ui && bun test tests) && go test -race ./...` (setelah K5–K8)
- [x] K9 — ErrorHandler memetakan kode yang benar + request_id (XS, none)
- [x] K10 — Cache admin row di sesi console (S, none)
- [x] K11 — Migrasi memakai satu koneksi ter-pin (S, none)
- [x] K12 — Batch insert grant + hindari re-read key (S, none)
- [x] K13 — Dashboard refresh memakai agregat tunggal (S, none)
- [x] **CP-V16-3** — `make verify && ./scripts/verify.sh && go test -race ./...` (setelah K9–K13)
- [x] K14 — Dokumentasi keputusan dan sinkronisasi docs (XS, K1–K13)
- [x] **CP-V16-4** — final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` (setelah K14)

## v17 — CI pada alur dev → staging → main + image GHCR per channel ([plan.md §Routing v17](plan.md))

Checklist dari `plan.md §Routing v17` dan ADR-14. Branch protection dipasang pemilik lewat langkah di `docs/architecture/ci-cd.md` (tidak bisa dari repo).

- [x] I1 — Dockerfile multi-arch (`$BUILDPLATFORM`, `GOOS/GOARCH`) (S, none)
- [x] I2 — `publish.yml`: GHCR beta (staging) / stable+latest (main), smoke container sebelum push, tag `sha-<7>` (M, I1)
- [x] I3 — `ci.yml`: push `dev` + PR `staging`/`main`, satu job `Verify` = `scripts/verify.sh` (S, none)
- [x] I4 — ADR-14 + `ci-cd.md` + README + fitness + indeks + handoff branch protection (S, I2, I3)
- [x] **CP-V17-1** — final gate: `./scripts/verify.sh && actionlint && docker buildx 2 platform && docker smoke` (setelah I4)
