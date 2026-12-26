# Goga — Architecture

Goga: single-binary OpenAI-compatible LLM gateway (Go/Fiber, SQLite, Auth0). File ini adalah indeks; setiap entri satu kalimat tentang apa yang diputuskan filenya.

## Artifacts

- [constraints.md](constraints.md) — batas keras, asumsi, open questions dan deciders Goga; tidak ada desain yang digambar sebelum file ini bersumber lengkap.
- [domain.md](domain.md) — istilah (1 definisi/istilah), 5 boundary dengan uji 4-test, context map dengan shape, dan 11 invariant masing-masing satu owner + satu check (v2: + bcrypt-only password, + tanpa endpoint penerbitan kredensial tanpa sesi).
- [building-blocks.md](building-blocks.md) — 5 module (satu per boundary domain), allowed edges satu arah, coupling level tiap edge, escape hatch, dan `scripts/arch-check.sh` yang menolak forbidden import.
- [contracts.md](contracts.md) — 11 operasi (1 publik `/v1`, 4 internal Go, 6 admin API: O5–O8 CRUD + O9 login + O10 set-password + O11 create user) dengan 7 field, sesi cookie admin v2, error shape tunggal, aturan breaking change + deprecation, contoh JSON, check `scripts/contract-check.sh`.
- [data.md](data.md) + [schema.sql](schema.sql) — owner per tabel (satu penulis), 6 tabel v2 (`users` tanpa auth0_sub; `admins` = email + password bcrypt + first-login) dengan NULL/CHECK/UNIQUE, consistency + lag log ≤ 250 ms, migrasi v1→v2 + expand/contract, rollback di-rehearse lewat `scripts/data-check.sh`.
- [fitness.md](fitness.md) — 13 aturan arsitektur (R0–R5, C1–C4, D1–D3) dengan source artifact, mekanisme, arti kegagalan, tabel coverage gap, dan bukti tiap check bisa gagal.

## Decisions

- [ADR-1](decisions/ADR-1-sqlite-single-binary.md) — Use a single SQLite database inside the single binary as the only persistent store — accepted — 2026-12-21
- [ADR-2](decisions/ADR-2-local-apikey-auth-auth0-admin-only.md) — Validate API keys locally in the hot path; use Auth0 only for the admin console — accepted — 2026-12-21
- [ADR-3](decisions/ADR-3-error-only-connection-failover.md) — Fail over provider connections only on request errors, with no background health prober — accepted — 2026-12-21
- [ADR-4](decisions/ADR-4-additive-contract-evolution.md) — Evolve the /v1 OpenAI surface and admin API additively, with no version header in v1 — accepted — 2026-12-21
- [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md) — Write one request-log row per completed request asynchronously with a 1-day retention — accepted — 2026-12-21
- [ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md) — Admin identity: local password auth with seeded admin; users carry no IdP identity; no bootstrap route — superseded by ADR-7 — 2026-12-21
- [ADR-7](decisions/ADR-7-google-signin-only.md) — Admin sign-in is direct Google OAuth/OIDC only; no password, no Auth0 — accepted — 2026-12-26

## Tasks (implementasi)

- [tasks/plan.md](../../tasks/plan.md) — 12 unit implementasi berurutan (done-when + proof + 4 checkpoint), turunan langsung dari artifacts di atas; unit maju hanya bila proof-nya exit 0.
- [tasks/todo.md](../../tasks/todo.md) — checklist unit yang sama; satu unit = satu commit.

## Process files

- [quality-attributes.md](quality-attributes.md) — 5 quality scenario berperingkat (latency, reliability, security, resource efficiency, maintainability) dengan trade-off dan angka target yang belum terukur.
- [plan.md](plan.md) — work list saat ini dengan kondisi done-when dan command proof.
- [reviews/2026-12-21-fitness.md](reviews/2026-12-21-fitness.md) — bukti deliberate violation untuk arch-check/contract-check/data-check, wiring CI, dan coverage gap.
- [reviews/2026-12-21-release-v0.1.0.md](reviews/2026-12-21-release-v0.1.0.md) — review rilis v0.1.0: bukti smoke/e2e dan keputusan go/no-go sebelum rilis pertama.

Index note: `docs/architecture/` berisi 9 file `.md` + `schema.sql` (10 file dokumen) + 6 file di `decisions/` + 2 file di `reviews/` (total 18 file). File ini memuat 18 tautan markdown: semua artifact + schema.sql, 6 ADR, 2 review, dan 2 tautan relatif `../tasks/` di luar folder — architecture.md (indeks itu sendiri) sengaja tidak menautkan dirinya sendiri; selisih vs 18 file dijelaskan di baris ini.
