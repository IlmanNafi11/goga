# Fitness functions — Goga

Runner: `scripts/arch-check.sh` (R*), `scripts/contract-check.sh` (C*), `scripts/data-check.sh` (D*). Semua scan statis/deterministik, tanpa jaringan; R5 aktif otomatis saat `go.mod` ada. CI: `.github/workflows/ci.yml` — push ke `dev` dan PR ke `staging`/`main`, satu job `Verify` menjalankan `scripts/verify.sh` (`timeout-minutes: 20`); job gagal = merge terblokir via required status check `Verify`. Publish: `.github/workflows/publish.yml` (push `staging`/`main`, setelah `Verify` + docker smoke) — [ci-cd.md](ci-cd.md), [ADR-14](decisions/ADR-14-branch-gated-ci-ghcr.md).

## Rule table

| Rule id | Rule | Source artifact | Mechanism | Runs | Failure means |
|---|---|---|---|---|---|
| R0 | Tidak ada package junk-drawer (`utils/common/helpers/misc/lib/shared`) | [building-blocks.md](building-blocks.md) | Import scan (directori) | arch-check, tiap push | Seseorang membuat tempat sampah dependensi; hapus/pindahkan ke module pemilik domain |
| R1 | Fiber hanya boleh di `cmd/`, `internal/proxy`, `internal/console` | [building-blocks.md](building-blocks.md) | Import scan | arch-check, tiap push | Framework bocor ke core boundary; pemilik module yang meng-import memindahkannya ke adapter |
| R2 | `internal/platform` + `database/sql` + driver SQLite hanya di data owner (`access`, `registry`, `usagelog`, `cmd`) | [building-blocks.md](building-blocks.md), ADR-1 | Import scan | arch-check, tiap push | Module non-pemilik menyentuh DB; melanggar satu-tabel-satu-penulis; pemilik module harus lewat boundary pemilik tabel |
| R3 | Ban peer-import antar core module; `proxy`/`console` hanya di-import `cmd` | [building-blocks.md](building-blocks.md) | Import scan | arch-check, tiap push | Dependensi lintas boundary terbalik/silang; arah dependensi dibetulkan oleh pembuat edge baru |
| R4 | `pkg/openaiapi` tidak meng-import package internal atau fiber | [building-blocks.md](building-blocks.md), ADR-4 | Import scan | arch-check, tiap push | Published language ternoda framework/detail internal; kontrak wire jadi tidak stabil |
| R5 | Tidak ada import cycle / compile error | [building-blocks.md](building-blocks.md) | `go list ./...` | arch-check, tiap push (saat go.mod ada) | Satu boundary salah letak; pemilik module memindah kode/kontrak |
| C1 | Tiap operasi di contracts.md punya 7 field (Intent…Volume) | [contracts.md](contracts.md) | Static scan (markdown + jq) | contract-check, tiap push | Operasi baru tidak lengkap; pengedit contracts.md melengkapi sebelum merge |
| C2 | Amplop error tunggal: `code/type/message/request_id`, tanpa `stack` | [contracts.md](contracts.md), ADR-4 | Static scan (jq) | contract-check, tiap push | Bentuk error kedua bermunculan; satukan ke amplop + kode mesin |
| C3 | Secret (`api_key` penuh, `secret`, `authorization`) tidak pernah di response provider atau baris log | [contracts.md](contracts.md), [data.md](data.md) | Static scan (jq) | contract-check, tiap push | Kebocoran key; pengedit example memakai `api_key_prefix` dan menghapus field secret |
| C4 | Contoh response valid terhadap bentuk kontrak — rename field di producer membuat check gagal | [contracts.md](contracts.md), ADR-4 | Contract test (jq terhadap contoh) | contract-check, tiap push | Field di-rename/di-tipis-kan; pembuat perubahan menaikkan versi path atau membatalkan |
| D1 | Invariant data ditolak DB: unique `key_hash`, unique `admins.email`, unique `admins.google_sub`, kolom password tidak ada di `admins`, `error_code=''` ⇔ status 200, `connection_id` ⇒ `provider_id`, `connections.weight` 1..100 default 10, unique `(provider_id, model)` NOCASE, biaya model non-negatif, cascade provider → `provider_models`, unique `routing_rules.identifier` NOCASE + lowercase 1..48, PK `(rule_id, position)` ≥ 0, cascade rule → `routing_rule_hops`, `provider_id` hop tanpa FK, kolom `request_log.routing_rule_id`/`resolved_model` ada, `api_keys.expires_at` nullable, `request_log.client_ip`/`ttft_ms` nullable dan `ttft_ms >= 0` (ADR-11), tiga rate limit pasangan lengkap (`max_x > 0`, period ∈ 9 nilai, `(max_x IS NULL) = (max_x_period IS NULL)`), cascade `api_keys` → grant tables, `provider_model_id`/`rule_id` grant tanpa FK | [data.md](data.md), [schema.sql](schema.sql), [ADR-10](decisions/ADR-10-virtual-keys.md) | Schema check (negatif insert + assert kolom) | data-check, tiap push | CHECK/UNIQUE hilang atau longgar di migrasi; penulis migrasi memulihkan constraint |
| D4 | `docs/architecture/schema.sql` dan `internal/platform/schema.sql` byte-identik; DB v3 ter-migrasi ke v4 (kolom `weight` default 10 + tabel `provider_models`), DB v4 ke v5 (`routing_rules`, `routing_rule_hops`, `request_log.routing_rule_id`/`resolved_model`) dan DB v5 ke v6 (`api_keys` diperluas: `name`, `expires_at` nullable, 3 rate limit + period, `allowed_ips_json`; tabel grant `api_key_provider_models`/`api_key_routing_rules`) dengan backup `.bak-6`, lalu DB v6 ke v7 (`request_log.client_ip`, `request_log.ttft_ms`) dengan backup `.bak-7` (ADR-11) | [data.md](data.md), [ADR-8](decisions/ADR-8-provider-models-weight-probe.md), [ADR-9](decisions/ADR-9-routing-rules.md), [ADR-10](decisions/ADR-10-virtual-keys.md), [ADR-11](decisions/ADR-11-log-enrichment-dashboard-logs.md) | Schema check (diff byte + rehearsal v3→v4 & v4→v5 & v5→v6 + restore) | data-check + `go test ./internal/platform/`, tiap push | Skema runtime/turunan menyimpang; penulis migrasi menyelaraskan keduanya |
| D2 | Purge hanya menghapus log lebih tua dari retensi 1 hari, batch ≤ 500 | [data.md](data.md), ADR-5 | Schema check (rehearsal purge) | data-check, tiap push | Kalkulasi cutoff salah — data < 24 jam terhapus; pekerja purge dibetulkan |
| D3 | Rollback restore `.bak` mengembalikan data; re-apply migrasi idempoten | [data.md](data.md), ADR-1 | Schema check (rehearsal restore) | data-check, tiap push | Jalur pulih rusak (migrasi tidak idempoten / backup salah); penulis migrasi merehearse ulang |

## Coverage

| Rule | Checked | If not, why | Reviewed by |
|---|---|---|---|
| QA-1 overhead p99 ≤ 50 ms, median ≤ 10 ms ([quality-attributes.md](quality-attributes.md) skenario 1) | Tidak — butuh binary jalan + provider stub | Belum ada implementasi; load test k6/vegeta ditambahkan bersama slice proxy pertama, dijalankan di CI rilis | Pemilik repo |
| QA-4 RSS ≤ 256 MB beban penuh (skenario 4) | Tidak — butuh binary + profil beban | Idem; diukur dari benchmark skenario 1 | Pemilik repo |
| ADR-4: caller lama tetap bekerja pada perubahan additive | Sebagian — C4 menjaga contoh; test kontrak runtime menyusul | Belum ada kode producer/consumer; test kontrak Go dibuat saat `pkg/openaiapi` berisi tipe | Pemilik repo |
| ADR-2: kebijakan hash/expiry benar (integration) | Tidak — butuh modul Access | Test Access dengan clock palsu dibuat saat implementasi modul | Pemilik repo |
| ADR-7: `admins` hanya allowlist email + `google_sub` unik; tidak ada kolom password | Ya (D1: data-check assert `password_hash`/`must_change_password` tidak ada, negatif duplikat email & `google_sub`) | `scripts/data-check.sh` + test platform/access | Pemilik repo |
| ADR-7: login hanya direct Google OAuth (PKCE, state, ID token RS256, allowlist) | Ya (test `internal/console` dengan fake Google server; harness `.verify/stub-google.py`) | `go test ./internal/console/ -run 'Google|OAuth'` + `.verify/drives/f1-admin-auth.sh` | Pemilik repo |
| ADR-6/ADR-7: tanpa endpoint penerbitan kredensial tanpa sesi (bootstrap dihapus) | Ya (C4: contracts.md tanpa route `bootstrap`; test negatif `POST /admin/api/bootstrap` 401 tanpa sesi) | grep kontrak + test console + drive f1 | Pemilik repo |
| Purge worker berjalan tiap menit di runtime (bukan hanya benar) | Tidak — butuh runtime | Metric/log heartbeat worker; dicek saat Usage Log diimplementasi | Pemilik repo |
| ADR-8: `connections.weight` 1..100 default 10 + `provider_models` unik per provider | Ya (D1/D4: data-check negatif weight 0/101, default 10, duplikat `(provider_id, model)` NOCASE, cascade delete, rehearsal v3→v4) | `scripts/data-check.sh` + `go test ./internal/platform/` | Pemilik repo |
| ADR-8: weighted selection membagi traffic proporsional weight | Ya (X2: `internal/proxy` `TestWeightedSelection` weight 10:20 → 100/200 over 300 requests) | `go test ./internal/proxy/ ./internal/registry/` | Pemilik repo |
| ADR-8: probe tidak pernah otomatis dan tidak menulis `request_log` | Tidak saat ini — unit akan ditambah di `internal/console`/`internal/registry` bersama implementasi ADR-8 | Test negatif: tanpa ticker di proxy/console; jumlah baris `request_log` sama sebelum/sesudah probe | Pemilik repo |
| ADR-8: context/biaya model manual, tanpa auto-detect | Tidak saat ini — unit bersama implementasi ADR-8 | Test console: O15/O16 menyimpan nilai request apa adanya | Pemilik repo |
| ADR-9: routing rule identifier unik/lowercase, hop urut, cascade delete rule, provider delete tidak menghapus rule | Ya (D1/D4: data-check negatif duplikat/uppercase/kosong/posisi/cascade/no-FK + `TestMigrateV4toV5`) | `scripts/data-check.sh` + `go test ./internal/platform/` | Pemilik repo |
| ADR-9: proxy me-resolve rule identifier → target lalu fallback berurutan, rule menang atas model mentah, log menyimpan identifier + `resolved_model` + `routing_rule_id` | Belum — unit bersama implementasi Y2/Y3; check: test proxy dengan stub provider (target 500 → fallback 200) + assert log row | `go test ./internal/proxy/ -run 'Routing'` | Pemilik repo |
| ADR-9: `GET /v1/models` memuat rule identifier + model terdaftar, terautentikasi API key | Belum — unit bersama implementasi Y4; check: test proxy endpoint `/v1/models` (200 list, 401 tanpa key) | `go test ./internal/proxy/ -run 'Models'` | Pemilik repo |
| ADR-9: rule probe O24 tidak menulis `request_log` dan melaporkan hop yang gagal + hop yang menjawab | Belum — unit bersama implementasi Y5; check: test console `POST /admin/api/routing-rules/{id}/probe` | `go test ./internal/console/ -run 'RoutingRule'` | Pemilik repo |
| ADR-9: Routing rules page parity Straye + UI System (combobox, drag reorder, confirm delete, probe toast) | Belum — unit bersama implementasi Y6–Y8; check: `ui_test.go` + `ui-parity-check.sh` assertion label | `go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` | Pemilik repo |
| ADR-10: virtual key scope/limit/allowed-IP ditegakkan di proxy dan `/v1/models` ter-scope | Belum — unit bersama implementasi Z2–Z4; check: test proxy/access (`/v1/models` filtered, scope 403 `model_not_allowed`, IP 403 `ip_not_allowed`, rate limit 429 `rate_limited`) | `go test ./internal/access/ ./internal/proxy/ ./internal/console/ -run 'VirtualKey'` | Pemilik repo |
| ADR-10: Virtual keys page parity Straye + UI System (multi-select checkbox scope, rate-limit rows, secret block) | Belum — unit bersama implementasi Z6–Z8; check: `ui_test.go` + `ui-parity-check.sh` assertion label VirtualKeys.tsx | `go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` | Pemilik repo |
| ADR-11: `request_log` mencatat `client_ip` (peer socket) dan `ttft_ms`, nama tampilan di-resolve saat baca, O12 + O32 terisi | Ya (D1/D4: data-check v6→v7 + CHECK `ttft_ms`; test `internal/usagelog` `TestQueryEnrichmentColumns`/`TestSummaryWindowP95SplitAndCount`, `internal/proxy` `TestLogRecordsClientIPTTFTUserAgent`, `internal/console` `TestLogEnrichmentAndDashboardMetrics`) | `./scripts/data-check.sh` + `go test ./internal/usagelog/ ./internal/proxy/ ./internal/console/` | Pemilik repo |
| ADR-13: read idle 120 s non-stream, refs gagal 503, kode route benar + `request_id`, grant batch, migrasi satu koneksi, cache admin, agregat dashboard tunggal | Ya (`TestNonStreamBodyStallFailsOver`, `TestScopeDecisionDBErrorReturns503`, `TestProviderModelRefsKeepsLastValidOnError`, `TestErrorHandlerCodes`, `TestAdminSessionCache`, `TestInsertGrantsBatch`, `TestVirtualKeyCreateQueryCount`, `TestMigrateSingleConnection`, `TestDashboardQueryCount`) | `go test ./internal/proxy/ ./internal/registry/ ./internal/access/ ./internal/console/ ./internal/platform/` | Pemilik repo |
| ADR-12: refresh model sinkronisasi penuh, 200 `ok:false` untuk kegagalan upstream, tanpa `request_log` | Ya (O34 + `DiscoverModels`: test registry `TestDiscoverModels*` dan console `TestProviderModelRefresh`, e2e `TestRefreshModels`, drive F2; `ui-parity-check.sh` meng-assert tombol punya handler, `ui-layout-check.sh` mengukur shell) | `go test ./internal/registry/ ./internal/console/ ./test/e2e/ -run 'DiscoverModels|ProviderModelRefresh|RefreshModels' && ./scripts/verify.sh` (ui-test + ui-layout stages, `TestDiscoverModelsCallerCancelAfterCommit` (external cancellation, no hook), `bun test tests/timeout.test.ts` (production `refreshRequest` 30 s wrapper)) | Pemilik repo |
| ADR-11: Dashboard/Logs page parity Straye + UI System (header caption, View all logs, IP/TTFT/names, 52px pagination footer) | Belum — unit bersama implementasi DA4–DA8; check: `ui_test.go` + `ui-parity-check.sh` assertion label Dashboard.tsx/Logs.tsx | `go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` | Pemilik repo |
| Routing v12: reset-period satu sumber (`pkg/periods`) + TS/schema hasil generate | Ya (R12-11) | `scripts/source-truth-check.sh` (dipanggil dari `verify.sh`): TS hasil generate cocok, kedua schema identik, CHECK SQL di `schema.sql` sama dengan string literal yang di-hardcode script (helper `pkg/periods.SQLList` dihapus di v13 E14) | Pemilik repo |

Aturan yang tidak bisa diamati dari kode/skema dibiarkan sebagai review step, bukan check palsu yang selalu hijau.

## Bukti bisa gagal (deliberate violation, 2026-12-21)

`arch-check` — sisip `internal/access/bad.go` (import fiber) + `internal/proxy/bad.go` (import platform):

```
FAIL: fiber import outside cmd/proxy/console: ./internal/access/bad.go
FAIL: platform import outside data owners: ./internal/proxy/bad.go
rc=1
```

`contract-check` — salinan contracts.md dengan `prompt_tokens` di-rename `input_tokens`:

```
FAIL: log row block missing required fields
FAIL: chat.completion block missing required fields (id/created/model/choices/usage.prompt_tokens/usage.completion_tokens/usage.total_tokens)
rc=1
```

`data-check` — insert `status=200` + `error_code='internal_error'` ke DB hasil apply schema.sql:

```
### NEG data-check: schema CHECK rejected bad row -> CHECK constraint failed: (error_code = '') = (status = 200)
```

Semua pelanggaran sengaja di-revert setelah capture; tree kini hijau (`arch-check: OK`, `contract-check: OK (17 JSON blocks, 8 operations)`, `data-check: OK`).

## Arti kegagalan dan pemilik perbaikan

- `arch-check` FAIL → siapa pun yang menyentuh import: perbaiki di commit itu sendiri (aturan berlaku tiap push, tidak ada bypass tanpa ADR baru).
- `contract-check` FAIL → pengedit `contracts.md` atau producer JSON: lengkapi 7 field / kembalikan bentuk / buka path baru per ADR-4.
- `data-check` FAIL → penulis perubahan `schema.sql`/`data.md`: constraint tidak boleh dilonggarkan; buat ADR + migrasi expand/contract bila aturan memang berubah.
