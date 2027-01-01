# Goga — Architecture

Goga: single-binary OpenAI-compatible LLM gateway (Go/Fiber, SQLite, direct Google OAuth for the admin console). File ini adalah indeks; setiap entri satu kalimat tentang apa yang diputuskan filenya.

## Artifacts

- [constraints.md](constraints.md) — batas keras, asumsi, open questions dan deciders Goga; tidak ada desain yang digambar sebelum file ini bersumber lengkap.
- [domain.md](domain.md) — istilah (1 definisi/istilah: Admin = allowlist email Google + `google_sub`, Google sign-in, Allowlist, Routing rule, Rule identifier, Target/Fallback, Rule probe, Virtual key, Scope, Rate limit, Allowed IPs), 5 boundary dengan uji 4-test, context map dengan shape (Google OAuth → Admin Console; routing rule → Gateway Proxy), dan invariant masing-masing satu owner + satu check (v3: tanpa password admin, allowlist + `google_sub` unik, tanpa endpoint penerbitan kredensial tanpa sesi; v5: rule identifier unik, hop target+fallback, resolve rule di proxy, `/v1/models`; v6: scope/rate-limit/allowed-IP virtual key ditegakkan proxy, secret sekali tampil).
- [building-blocks.md](building-blocks.md) — 5 module (satu per boundary domain), allowed edges satu arah, coupling level tiap edge, escape hatch, dan `scripts/arch-check.sh` yang menolak forbidden import; adapter Google OAuth hanya di `internal/console/auth.go`; Provider Registry memiliki routing rules, Gateway Proxy memakai snapshot-nya dan melayani `GET /v1/models`; Access memiliki virtual keys + grant scope + cache `VirtualKeyPolicy` yang dibaca Gateway Proxy.
- [contracts.md](contracts.md) — 34 operasi (O1 `POST /v1/chat/completions` + O25 `GET /v1/models` di sisi publik `/v1`, 2 internal Go, 27 admin API: O5–O8 CRUD, O9 `GET /admin/api/auth/google`, O10 `GET /admin/api/auth/callback`, O11 create user, O12 dashboard, O13 delete provider, O14–O17 provider models, O18 probe provider, O19–O23 routing rules CRUD, O24 probe rule, O26–O30 virtual keys CRUD, O31 legacy issue user apikey, O34 refresh provider models) dengan 7 field, sesi cookie admin v3 (Google-only, cookie `goga_session`), error shape tunggal termasuk kode `model_not_allowed`/`ip_not_allowed`, aturan breaking change + deprecation, contoh JSON, check `scripts/contract-check.sh`.
- [data.md](data.md) + [schema.sql](schema.sql) — owner per tabel (satu penulis), 11 tabel v6 (`users` tanpa auth0_sub; `admins` = allowlist `email` + `google_sub` unik, tanpa password; `api_keys` diperluas untuk virtual key: `name`, nullable `expires_at`, 3 rate limit + period, `allowed_ips_json`; `api_key_provider_models` + `api_key_routing_rules`; `connections.weight` 1..100 default 10; `provider_models` unik per provider; `routing_rules` + `routing_rule_hops`; `request_log.routing_rule_id`/`resolved_model`) dengan NULL/CHECK/UNIQUE, consistency + lag log ≤ 250 ms, migrasi v1→v2→v3→v4→v5→v6 + expand/contract, rollback di-rehearse lewat `scripts/data-check.sh`.
- [fitness.md](fitness.md) — 13 aturan arsitektur (R0–R5, C1–C4, D1–D3) dengan source artifact, mekanisme, arti kegagalan, tabel coverage gap, dan bukti tiap check bisa gagal.
- [technology.md](technology.md) — pemilihan mekanisme Google sign-in: direct Google OIDC (dipilih) vs Auth0 broker (boring option) vs Firebase, kriteria berbobot, total skor, biaya 5 tahun, exit path; keputusan = direct Google OIDC (ADR-7).
- [ui-system.md](ui-system.md) — mapping design system Straye (`docs/design/`) ke implementasi console: token CSS, komponen shadcn/ui, route SPA, endpoint Go, gap backend, keputusan ADR-8, dan tabel parity UI System dengan nilai Straye yang diukur.
- [diagrams/system-context.svg](diagrams/system-context.svg) — context diagram: Client app, Admin, Goga (satu binary), SQLite, Google OAuth/OIDC, Providers, LLM models.
- [diagrams/flow-auth-google.svg](diagrams/flow-auth-google.svg) — flow login admin: `/admin/api/auth/google` → Google authorize → callback → token exchange → verifikasi ID token → allowlist/`google_sub` → cookie `goga_session` → `/admin/`, termasuk cabang error (denied, state invalid, token invalid, forbidden).
- [diagrams/flow-probe.svg](diagrams/flow-probe.svg) — flow probe model: tombol Probe → cek sesi → cek model di `provider_models` → pilih connection enabled berbobot → chat completion minimal (30 s) → `ok:true`/`ok:false` → Sonner toast, termasuk cabang error.
- [diagrams/flow-virtual-key-request.svg](diagrams/flow-virtual-key-request.svg) — flow penegakan virtual key: client → auth API key (O2) → allowed IPs → rate limits → scope → kandidat/provider → 200/502 atau 401/403/429, masing-masing dengan log row; lulus `check-flow.py --max-steps 15`.
- [diagrams/flow-log-read-path.svg](diagrams/flow-log-read-path.svg) — flow baca log diperkaya: console minta O12/O8/O32 → cek sesi → query `request_log` (jendela 24 jam + sebelumnya, 10 baris terbaru, cursor, count) → gagal DB 500 / tanpa sesi 401 → tanpa baris = state kosong → resolve nama tampilan saat baca (Registry provider/rule, Access key) → baris + `client_ip`/`ttft_ms` → UI render Dashboard/Logs → klik baris = detail sheet; NULL tampil `-`; lulus `check-flow.py --max-steps 15`.
- [diagrams/flow-model-refresh.svg](diagrams/flow-model-refresh.svg) — flow refresh model: operator klik `Refresh models` → sesi admin → cek provider → pilih satu connection berbobot → GET `/models` (10 s, 2 MiB) → sukses: insert id baru, hapus id hilang, pertahankan baris bersama → 200 hasil; gagal: 200 `ok:false` dengan kode tertutup, DB tidak berubah.
- [diagrams/flow-routing-rule.svg](diagrams/flow-routing-rule.svg) — flow resolusi routing rule: client mengirim `model: <rule identifier>` → auth → cari rule di snapshot → susun kandidat dari hop (target lalu fallback 1..N) → pilih connection enabled berbobot tiap hop → kirim chat completion dengan model hop → cabang non-retryable (relay + 1 log row) / retryable (candidate/hop berikutnya sampai `maxAttempts=3` atau 502) → juga cabang model tanpa rule (jalur lama), tanpa connection (503), dan auth gagal (401).

## Decisions

- [ADR-1](decisions/ADR-1-sqlite-single-binary.md) — Use a single SQLite database inside the single binary as the only persistent store — accepted — 2026-12-21
- [ADR-2](decisions/ADR-2-local-apikey-auth-auth0-admin-only.md) — Validate API keys locally in the hot path; use Auth0 only for the admin console — accepted; Auth0-for-console superseded by ADR-7 — 2026-12-21
- [ADR-3](decisions/ADR-3-error-only-connection-failover.md) — Fail over provider connections only on request errors, with no background health prober — accepted — 2026-12-21
- [ADR-4](decisions/ADR-4-additive-contract-evolution.md) — Evolve the /v1 OpenAI surface and admin API additively, with no version header in v1 — accepted — 2026-12-21
- [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md) — Write one request-log row per completed request asynchronously with a 1-day retention — accepted — 2026-12-21
- [ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md) — Admin identity: local password auth with seeded admin; users carry no IdP identity; no bootstrap route — superseded by ADR-7 — 2026-12-21
- [ADR-7](decisions/ADR-7-google-signin-only.md) — Admin sign-in is direct Google OAuth/OIDC only; no password, no Auth0 — accepted — 2026-12-26
- [ADR-8](decisions/ADR-8-provider-models-weight-probe.md) — Add provider models, key weight and an explicit probe to the Provider Registry as additive, operator-triggered backend capabilities — accepted — 2026-12-26
- [ADR-9](decisions/ADR-9-routing-rules.md) — Add routing rules as a Provider Registry-owned entity resolved by the Gateway Proxy: ordered target + fallback hops, `/v1/models`, rule probe and admin CRUD — accepted — 2026-12-27
- [ADR-10](decisions/ADR-10-virtual-keys.md) — Virtual keys as scoped, rate-limited extensions of `api_keys`: per-model and per-rule grants, three rate limits, allowed IPs, and a `/v1/models` filtered per key — accepted — 2026-12-27
- [ADR-11](decisions/ADR-11-log-enrichment-dashboard-logs.md) — Record request-log enrichment and Dashboard/Logs metrics in Usage Log: `client_ip` + `ttft_ms` in `request_log` (v7), display names resolved at read, richer O12 aggregate, O32 log summary, Straye Dashboard/Logs UI — accepted — 2026-12-27
- [ADR-12](decisions/ADR-12-provider-model-discovery.md) — Add operator-triggered provider `/models` discovery as a full, additive refresh of `provider_models` (insert new ids, delete stale ids, keep manual values), exposed as O34 — accepted — 2026-12-28
- [ADR-13](decisions/ADR-13-boundary-hardening-v16.md) — Harden the proxy, registry, access and console boundaries: non-stream read idle timeout, refs load failure as 503, router error codes with `request_id`, batched grant validation and inserts, pinned migration connection, cached admin row, single dashboard aggregate — accepted — 2027-01-01

## Tasks (implementasi)

- [tasks/plan.md](../../tasks/plan.md) — unit implementasi berurutan (U0–U11, V1–V5, W1–W12, X1–X8, Y1–Y9, Z1–Z8, DA1–DA8) dengan done-when + proof + checkpoint, turunan langsung dari artifacts di atas; unit maju hanya bila proof-nya exit 0.
- [tasks/todo.md](../../tasks/todo.md) — checklist unit yang sama; satu unit = satu commit.

## Process files

- [quality-attributes.md](quality-attributes.md) — 5 quality scenario berperingkat (latency, reliability, security, resource efficiency, maintainability) dengan trade-off dan angka target yang belum terukur.
- [plan.md](plan.md) — work list saat ini dengan kondisi done-when dan command proof.
- [reviews/2026-12-21-fitness.md](reviews/2026-12-21-fitness.md) — bukti deliberate violation untuk arch-check/contract-check/data-check, wiring CI, dan coverage gap.
- [reviews/2026-12-21-release-v0.1.0.md](reviews/2026-12-21-release-v0.1.0.md) — review rilis v0.1.0: bukti smoke/e2e dan keputusan go/no-go sebelum rilis pertama.

Index note: `docs/architecture/` berisi 11 file `.md` + `schema.sql` (12 file dokumen di root, termasuk indeks ini) + 11 file di `decisions/` + 6 file SVG di `diagrams/` + 2 file di `reviews/` (total 31 file). File ini menaut semua artifact selain dirinya sendiri ditambah 2 tautan relatif `../tasks/` di luar folder. Tinjau ulang bila ada file baru yang belum ditautkan.
