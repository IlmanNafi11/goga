# Implementation plan — Goga

Turunan desain lengkap di `docs/architecture/` (constraints, domain, building-blocks, contracts, data, fitness, 5 ADR — semua check exit 0 per 2026-12-21). Routed dari `arch-route-work` → `se-plan-verifiable-units`.

Pendekatan: bottom-up mengikuti layer order di building-blocks.md (`pkg/openaiapi` → `internal/platform` → tiga boundary core → proxy slice → cmd → console), lalu slice vertikal untuk proxy (auth → pilih connection → forward → failover → log) dan console (CRUD API → Auth0 → UI). Unit berisiko paling tinggi lebih awal: U0 membuktikan toolchain + R5 aktif, U6 (SSE passthrough tanpa buffer) adalah unit paling berisiko teknis dan berdiri sendiri.

Aturan urutan: satu unit maju hanya bila check-nya hijau; check merah menghentikan urutan, tidak dicatat lalu dilewati. Satu unit = satu commit (`se-commit-and-branch`).

## Dependency graph

```mermaid
flowchart TD
  U0[U0 toolchain + openaiapi] --> U1[U1 platform]
  U1 --> U2[U2 access]
  U1 --> U3[U3 registry]
  U1 --> U4[U4 usagelog]
  U2 --> U5[U5 proxy non-stream]
  U3 --> U5
  U4 --> U5
  U5 --> U6[U6 proxy SSE]
  U6 --> U7[U7 cmd/goga binary]
  U2 --> U8[U8 console CRUD API]
  U3 --> U8
  U4 --> U8
  U8 --> U9[U9 Auth0 session]
  U9 --> U10[U10 console UI]
  U7 --> U11[U11 docker + runbook]
  U10 --> CP4
  U2 --> CP1[CP1 checkpoint]
  U3 --> CP1
  U4 --> CP1
  U6 --> CP2[CP2 checkpoint]
  U7 --> CP3[CP3 checkpoint e2e]
  CP4[CP4 final gate]
```

Paralel aman: U2 / U3 / U4 (owner tabel berbeda, tak saling import — R3), dan U8 paralel dengan U5–U7 (console hanya butuh service boundary).

## Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP1 | U4 | `make verify` + `./scripts/data-check.sh` |
| CP2 | U6 | `make verify` + smoke overhead: selisih latency stub-langsung vs via-proxy pada 20 rps (informasional, bukan benchmark QA resmi) |
| CP3 | U7 | `make verify` + e2e full + `kill -9` saat log kecil: baris log selesai tidak hilang |
| CP4 | U11 | `make verify` + ketiga arch script + smoke docker |

## Units

### Unit 0: Toolchain, published language, gate pertama

- Does: `go.mod` + `pkg/openaiapi` (tipe wire chat.completion/chunk, amplop error dengan `request_id`/`code`) + `Makefile` target `verify`.
- Done when: `./scripts/arch-check.sh` exit 0 dengan R5 aktif (go.mod ada); verify merah saat file `.go` sementara menyisipkan import terlarang (uji negatif), hijau lagi setelah dihapus; amplop error cocok kontrak contracts.md (tanpa `stack`).
- Proof: `make verify`
- Touches: `go.mod`, `Makefile`, `pkg/openaiapi/types.go`, `pkg/openaiapi/errors.go`, `pkg/openaiapi/errors_test.go`
- Depends on: none. Size: S.

### Unit 1: Platform — koneksi dan migrasi

- Does: `internal/platform.Open` (modernc.org/sqlite, WAL, busy_timeout), eksekusi `schema.sql` idempoten, pencatatan `schema_migrations`, copy backup file DB.
- Done when: `Open` di /tmp menghasilkan 7 tabel skema v1; re-apply idempoten; backup file dibuat dan bisa di-restore (paralel rehearsal data-check).
- Proof: `go test ./internal/platform/`
- Touches: `internal/platform/platform.go`, `internal/platform/platform_test.go`
- Depends on: U0. Size: S.

### Unit 2: Access — user, apikey, validasi

- Does: tabel `users`/`api_keys` via platform; hash sha-256 saat tulis; `ValidateAPIKey(ctx, key) (Principal, error)` dengan sentinel error (`ErrInvalidKey`, `ErrKeyExpired`, `ErrKeyRevoked`, `ErrStoreUnavailable`); CRUD untuk console; transisi `active → revoked` satu arah.
- Done when: plaintext apikey tidak pernah tersimpan (hash 64-hex); key expired/revoked ditolak; `status='active'` ⇔ `revoked_at` NULL; revoke idempoten (kontrak O6); filter soft-delete ada di semua query runtime.
- Proof: `go test ./internal/access/`
- Touches: `internal/access/access.go`, `internal/access/store.go`, `internal/access/access_test.go`
- Depends on: U1. Size: M.

### Unit 3: Registry — provider, connection, snapshot

- Does: tabel `providers`/`connections`; secret AES-256-GCM (`secret_enc`, kunci env `GOGA_SECRET_KEY`); cache in-mem + generation, `Invalidate()` saat tulis admin; `Snapshot() ([]Connection, uint64)`; reload single-flight timeout 2 s; CRUD console (response hanya `api_key_prefix`).
- Done when: secret tidak pernah plaintext di DB maupun response; `Snapshot` generation naik tiap `Invalidate`; nama provider unik NOCASE → `conflict` 409; reload gagal memakai snapshot terakhir.
- Proof: `go test ./internal/registry/`
- Touches: `internal/registry/registry.go`, `internal/registry/crypto.go`, `internal/registry/registry_test.go`
- Depends on: U1. Size: M.

### Unit 4: Usage Log — antrean async, purge, query

- Does: tabel `request_log`; `Submit(LogEvent)` async batch (flush 250 ms / 256 baris, WAL); fallback insert sinkron saat antrean penuh; purge retensi 1 hari batch LIMIT 500 per menit; query read untuk O8 (filter + cursor, urut `started_at` desc).
- Done when: tepat 1 baris per `request_id` (duplikat diabaikan); flush terlambat ≤ 250 ms; purge hanya menghapus > 24 jam; `error_code=''` ⇔ status 200; gagal tulis tidak pernah menggagalkan caller.
- Proof: `go test ./internal/usagelog/`
- Touches: `internal/usagelog/usagelog.go`, `internal/usagelog/store.go`, `internal/usagelog/usagelog_test.go`
- Depends on: U1. Size: M.

**Checkpoint CP1** — `make verify` + `./scripts/data-check.sh`; berhenti bila merah.

### Unit 5: Proxy — forward non-stream + failover

- Does: `Handler() fiber.Handler`: auth apikey → `Registry.Snapshot` → pilih connection → forward non-stream ke provider; failover error-only (401/429/5xx/timeout) maks 3 percobaan, hanya sebelum first byte; cooldown in-mem per connection; amplop error OpenAI + `X-Request-Id`; `UsageLog.Submit` per request selesai (`attempts` mencatat retry).
- Done when: stub provider per kode error: 401/429/5xx/timeout → failover ke connection berikut; semua gagal → `provider_unavailable` 502; snapshot kosong → `no_provider_configured` 503; tanpa/invalid key → 401 `invalid_api_key`; key expired → 401 `api_key_expired`; log tercatat tepat 1 baris per request; secret tidak muncul di response/error.
- Proof: `go test ./internal/proxy/`
- Touches: `internal/proxy/handler.go`, `internal/proxy/failover.go`, `internal/proxy/proxy_test.go`
- Depends on: U2, U3, U4. Size: L.

### Unit 6: Proxy — streaming SSE passthrough

- Does: `stream=true` → passthrough SSE sejak first byte (flush per chunk, tanpa buffer penuh response); error di tengah stream = event `data: {"error":{...}}` + `data: [DONE]` dengan amplop yang sama; `LatencyMS` sentinel 0 untuk error mid-stream; ekstraksi usage token bila provider melaporkan.
- Done when: byte streaming terkirim sejak first byte (test timing, bukan buffer-then-send); 50 stream paralel ke stub stabil; error mid-stream berbentuk kontrak; `attempts` dan status 200 + `error_code` terisi di log.
- Proof: `go test ./internal/proxy/ -run SSE`
- Touches: `internal/proxy/stream.go`, `internal/proxy/stream_test.go`
- Depends on: U5. Size: M.

**Checkpoint CP2** — `make verify` + smoke overhead 20 rps (informasional).

### Unit 7: cmd/goga — single binary end-to-end

- Does: composition root: config dari env/flag, `platform.Open`, wiring access/registry/usagelog/proxy, pasang handler Fiber (`/v1` + kosongkan path lain → `unsupported_endpoint`), graceful shutdown.
- Done when: binary build dan jalan; POST `/v1/chat/completions` end-to-end ke stub provider 200 (stream dan non-stream); 401 tanpa key; restart dengan DB sama mempertahankan user/key/provider (data persisten).
- Proof: `go test ./test/e2e/`
- Touches: `cmd/goga/main.go`, `test/e2e/e2e_test.go`
- Depends on: U5, U6. Size: M.

**Checkpoint CP3** — `make verify` + e2e + `kill -9` saat beban kecil: log selesai tidak hilang.

### Unit 8: Admin console — CRUD API (session stub)

- Does: `internal/console.Mount()` sub-router `/admin/api`: O5 terbitkan apikey (plaintext sekali), O6 revoke idempoten 204, O7 PUT provider + `Invalidate()` (prefix-only), O8 baca log (cursor); auth disusun sebagai interface sesi yang di-stub untuk test ini.
- Done when: keempat endpoint berperilaku persis kontrak (kode error, idempotency, bentuk response) dengan session stub; platform tidak di-import (R2); semua error lewat amplop tunggal.
- Proof: `go test ./internal/console/`
- Touches: `internal/console/console.go`, `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: U2, U3, U4. Size: L.

### Unit 9: Auth0 admin session

- Does: implementasi interface sesi dengan Auth0 (callback PKCE + cookie sesi, atau verifikasi Bearer JWT — dipilih saat implementasi sesi yang tersedia free tier); mapping `auth0_sub` → tabel `admins`; proteksi seluruh sub-router.
- Done when: request tanpa sesi → 401 `unauthorized_admin`; sesi valid → handler jalan; sesi kedaluwarsa → 401; hanya `internal/console` yang menyentuh adapter Auth0.
- Proof: `go test ./internal/console/ -run Auth`
- Touches: `internal/console/auth.go`, `internal/console/auth_test.go`
- Depends on: U8. Size: M.

### Unit 10: Console UI

- Does: halaman konsol minimal (HTML + fetch): kelola user + apikey (publish-once dengan peringatan tampil-sekali), kelola provider/connection (secret tidak pernah di-pre-fill), lihat log dengan filter.
- Done when: dari UI bisa terbitkan key, revoke key, simpan provider baru, dan lihat baris log baru ≤ 250 ms setelah request selesai; tidak ada secret penuh yang dirender ulang.
- Proof: `go test ./internal/console/ -run UI` + smoke manual satu alur publish→pakai→lihat log
- Touches: `internal/console/pages.go`, `internal/console/static/` (≤ 5 file)
- Depends on: U9. Size: M.

### Unit 11: Docker + runbook

- Does: Dockerfile multi-stage (binary tunggal), compose/file volume untuk `goga.db`, README runbook singkat (env wajib: `GOGA_SECRET_KEY`, Auth0 domain/client; tanpa langkah rutin manual).
- Done when: `docker build` + `docker run` menyajikan `/v1` end-to-end ke stub; data persisten di volume antar restart; runbook berisi 0 langkah rutin manual (QA-5).
- Proof: `docker build -t goga . && docker run --rm -d -p 8080:8080 goga` + smoke satu request
- Touches: `Dockerfile`, `README.md`
- Depends on: U7, U10. Size: S.

**Checkpoint CP4 (final)** — `make verify` + `./scripts/arch-check.sh && ./scripts/contract-check.sh && ./scripts/data-check.sh` + smoke docker.

## Risks

- Driver `modernc.org/sqlite` (CGO-free): perilaku WAL + busy_timeout divalidasi di U1 sebelum unit lain dibangun; fallback yang diperbolehkan constraint: `mattn/go-sqlite3` (CGO, tetap single binary) — keputusan di U0/U1, bukan di tengah proxy.
- SSE passthrough tanpa buffer penuh: risiko buffering implisit Fiber; diuji eksplisit di U6 dengan timing test.
- Auth0 free tier: mekanisme sesi (PKCE vs JWT) disesuaikan yang tersedia di free tier; U9 terpisah supaya U8–U10 tidak menunggu kredensial.
- Overhead p99 ≤ 50 ms [target, belum terukur]: CP2 hanya smoke; benchmark QA resmi (k6/vegeta) dijadwalkan setelah slice pertama jalan, hasilnya masuk `docs/architecture/reviews/`.

## Open questions

- Budget infra US$/bulan (pemilik repo) — memblokir desain deployment/sizing (pemilihan host), TIDAK memblokir U0–U10; U11 hanya Dockerfile lokal yang sudah dikunci constraint stack.

## Rules

- Unit maju hanya bila check-nya hijau; check merah menghentikan sequence.
- Satu unit = satu commit; pesan commit menyebut unit id.
- Unit tidak mengubah desain: kalau implementasi menemukan desain salah, berhenti, route kembali ke `arch-route-work` — jangan diam-diam menyimpang dari `docs/architecture/`.

## Index of units

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| U0 toolchain + openaiapi | S | — | `make verify` |
| U1 platform | S | U0 | `go test ./internal/platform/` |
| U2 access | M | U1 | `go test ./internal/access/` |
| U3 registry | M | U1 | `go test ./internal/registry/` |
| U4 usagelog | M | U1 | `go test ./internal/usagelog/` |
| U5 proxy non-stream | L | U2, U3, U4 | `go test ./internal/proxy/` |
| U6 proxy SSE | M | U5 | `go test ./internal/proxy/ -run SSE` |
| U7 cmd/goga | M | U5, U6 | `go test ./test/e2e/` |
| U8 console CRUD | L | U2, U3, U4 | `go test ./internal/console/` |
| U9 Auth0 | M | U8 | `go test ./internal/console/ -run Auth` |
| U10 console UI | M | U9 | `go test ./internal/console/ -run UI` |
| U11 docker | S | U7, U10 | `docker build -t goga .` + smoke |
