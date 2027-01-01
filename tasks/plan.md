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

## Routing v2 (2026-12-21) — konsep user/auth admin ([ADR-6](../docs/architecture/decisions/ADR-6-admin-local-auth-no-bootstrap.md))

Turunan: [contracts.md](../docs/architecture/contracts.md) O9–O11 + sesi cookie; [data.md](../docs/architecture/data.md) migrasi v1→v2; [domain.md](../docs/architecture/domain.md) invariants password/tanpa-bootstrap. Prinsip UI (owner 2026-12-21): multi-page + sidebar responsive; setiap menu data table + tombol "Tambah [Entitas]" membuka dialog; apikey diterbitkan dari halaman detail user (tanpa input user_id); provider tanpa input id. Same rules: unit maju hanya bila check hijau; satu unit = satu commit.

### V1: Migrasi skema v1→v2 + seeding admin

- Does: platform migrasi expand/contract (tabel `admins` bentuk baru: email unik, `password_hash` bcrypt-nullable, `must_change_password`, `auth0_sub` opsional; `users` tanpa `auth0_sub`); backup `.bak-2` sebelum migrasi; seeding idempoten dari `GOGA_BOOTSTRAP_ADMIN` (email saja; skip bila row ada; tanpa penerbitan apikey); hapus env-mints-key.
- Done when: DB lama (v1 dengan data uji) ter-migrasi tanpa kehilangan users/api_keys/providers/connections/request_log; restart ganda = row admin tunggal, flag `must_change_password` tak berubah; `users` tidak lagi punya kolom `auth0_sub`; data-check OK.
- Proof: `go test ./internal/platform/ && ./scripts/data-check.sh`
- Touches: `internal/platform/schema.sql`, `internal/platform/platform.go`, `internal/platform/platform_test.go`, `cmd/goga/main.go`
- Depends on: U11 (v1 selesai). Size: M.

### V2: Access — admins baru + service password

- Does: tipe `Admin` baru (email, hash, flag); `SeedAdmin(ctx, email)` idempoten; `AuthenticateAdmin(ctx, email, password)` bcrypt compare (hash NULL → gagal); `SetPassword(ctx, adminID, password)` validasi ≥12 karakter, tulis hash + flag 0; hapus `EnsureAdmin(auth0Sub,…)`; `users` CRUD tanpa parameter `auth0Sub`.
- Done when: password plaintext tidak pernah tersimpan (hash `$2%`, negatif insert ditolak DB); login admin tanpa password → gagal; set password → flag 0 dan login berikutnya sukses; seed ganda idempoten.
- Proof: `go test ./internal/access/`
- Touches: `internal/access/access.go`, `internal/access/access_test.go`
- Depends on: V1. Size: M.

### V3: Console API — auth routes + gate first-login, hapus bootstrap

- Does: `POST /admin/api/auth/login` (O9) dan `POST /admin/api/auth/password` (O10) publik terbatas; cookie `goga_session` HMAC (httpOnly, SameSite=Strict, TTL 12 jam); gate `password_required` 403 untuk semua endpoint lain saat flag masih 1; hapus route `bootstrap` dan `GOGA_BOOTSTRAP_ADMIN`-mints-key; `POST /users` tanpa `auth0_sub` (O11); error codes baru (`invalid_credentials`, `password_required`, `weak_password`); Auth0 adapter tetap sebagai sesi sekunder.
- Done when: tanpa sesi semua endpoint non-auth → 401; first-login sesi hanya bisa `auth/password` → lainnya 403 `password_required`; `POST /admin/api/bootstrap` → 404; amplop error tetap satu bentuk.
- Proof: `go test ./internal/console/`
- Touches: `internal/console/console.go`, `internal/console/auth.go`, `internal/console/session.go`, `internal/console/handlers.go` + test
- Depends on: V2. Size: L.

### V4: Console UI multi-page + sidebar

- Does: halaman `/admin` jadi shell dengan sidebar responsive (Management User, Provider, Request Log, termasuk halaman Login); setiap menu = halaman sendiri menampilkan data table; tombol `Tambah [Entitas]` membuka dialog create (user, provider); apikey diterbitkan dari halaman detail user (klik baris user → tombol "Terbitkan apikey", tanpa input user_id); provider create/edit via dialog tanpa input id; login form email+password, first-login redirect ke form set-password.
- Done when: dari UI: login → (first login) set password → tambah user via dialog → buka detail user → terbitkan key (plaintext tampil sekali) → tambah provider via dialog tanpa id → lihat log; sidebar collapse di layar sempit; tidak ada input manual id di UI mana pun.
- Proof: `go test ./internal/console/ -run UI` + smoke manual alur di atas
- Touches: `internal/console/static/` (index.html, app.js, style.css + halaman tambahan), `internal/console/pages.go`
- Depends on: V3. Size: L.

### V5: e2e alur admin baru + runbook

- Does: e2e: start dengan `GOGA_BOOTSTRAP_ADMIN` → login → set password → CRUD user/key/provider → restart → login ulang dengan password tersimpan; bootstrap route 404; runbook README (env, first login, reset password manual bila hilang, hapus env lama).
- Done when: e2e hijau penuh alur; runbook menyebut 0 langkah rutin manual dan satu langkah first-login; README tidak lagi mendokumentasikan route bootstrap.
- Proof: `go test ./test/e2e/`
- Touches: `test/e2e/e2e_test.go`, `README.md`
- Depends on: V4. Size: M.

**Checkpoint CP-V** — setelah V5: `make verify` + 3 arch scripts + smoke docker (V1–V5).

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| V1 migrasi + seed | M | U11 | `go test ./internal/platform/ && ./scripts/data-check.sh` |
| V2 access password | M | V1 | `go test ./internal/access/` |
| V3 console auth API | L | V2 | `go test ./internal/console/` |
| V4 UI multi-page | L | V3 | `go test ./internal/console/ -run UI` |
| V5 e2e + runbook | M | V4 | `go test ./test/e2e/` |

## Routing v3 (2026-12-26) — Direct Google sign-in + UI System dari Straye

Restated request: admin console Goga berhenti memakai email + password dan hanya menerima **Google sign-in langsung (direct Google OAuth/OIDC)** sesuai keputusan pemilik 2026-12-26 ("direct google auth"); UI console dibangun ulang mengikuti design system Goga yang sudah digambar di Straye (shadcn/ui, light/dark/system, desktop + mobile, tabel ber-pagination, komponen reusable), dan didahului dokumen arsitektur desain sebelum kode apa pun ditulis.

Routed skill: `arch-record-decision` (ADR-7 mengubah model identitas admin dari ADR-6) + propagasi `arch-choose-technology` (technology.md: direct Google OIDC vs Auth0 broker vs Firebase), `arch-design-interfaces` (contracts.md O9/O10 baru), `arch-design-data` (data.md + schema v3), `arch-design-module-boundaries` (building-blocks.md), `arch-model-domain` (domain.md), `arch-define-fitness-functions` (fitness.md), `arch-diagram-system` + `arch-diagram-flow` (docs/architecture/diagrams/). Sumber UI: `/data/home/projects/design/goga/docs/design/` (brief, tokens, components, specs, Straye file `m974yrdhjpw4wh9maryfngv6cx8mr7na`). Rincian routing + asumsi A1–A5: `docs/architecture/plan.md` §Routing v3.

Urutan dependensi:

```mermaid
flowchart TD
  W1[W1 ADR-7] --> W2[W2 technology.md]
  W1 --> W3[W3 schema v3]
  W1 --> W4[W4 access google_sub]
  W3 --> W4
  W4 --> W5[W5 Google OAuth start/callback]
  W5 --> W6[W6 console API + env]
  W6 --> W7[W7 UI build pipeline + shadcn shell]
  W7 --> W8[W8 Sign in + Dashboard UI]
  W8 --> W9[W9 Providers + Logs UI]
  W9 --> W10[W10 UI contracts gaps + tests + harness]
  W2 --> W11[W11 contracts/domain/building-blocks/fitness/diagrams]
  W6 --> W11
  W10 --> W12[W12 e2e + runbook + gate]
  W11 --> W12
```

### W1: ADR-7 — Google sign-in langsung (direct Google OAuth/OIDC)

- Does: tulis `docs/architecture/decisions/ADR-7-google-signin-only.md`: Context (ADR-6 password primary; ADR-2's Auth0-for-console; owner request Google-only 2026-12-26), Options (A direct Google OAuth/OIDC dengan client Goga sendiri (`GOOGLE_CLIENT_ID`/`GOOGLE_CLIENT_SECRET`/`GOOGLE_REDIRECT_URI`), B Auth0 generic OIDC broker Google, C Firebase Authentication, D tetap password + Google sekunder — ditolak), Decision (A + allowlist `admins` + cookie `goga_session` tetap milik Goga, Auth0 adapter dihapus total termasuk env `AUTH0_DOMAIN`/`AUTH0_AUDIENCE`), Consequences (harder: Goga memegang Google OAuth client secret, setup Google Cloud Console OAuth consent + redirect URI, verifikasi ID token ke JWKS Google; `GOGA_BOOTSTRAP_ADMIN` tetap jadi allowlist email; checks: contracts O9/O10, data-check, arch-check). ADR-6 diberi status `superseded by ADR-7` (jangan diedit isinya selain baris status), ADR-2 diberi catatan bahwa Auth0 tidak lagi di jalur admin dan adapter-nya dihapus.
- Done when: ADR-7 ada dengan semua seksi, ≥3 opsi, tiap rejected punya alasan; `architecture.md` menautkan ADR-7 dengan nomor/title/status/date dan ADR-6 ber-status superseded.
- Proof: `grep -c '^## Rejected options' docs/architecture/decisions/ADR-7-google-signin-only.md && grep -c 'ADR-7' docs/architecture/architecture.md`
- Touches: `docs/architecture/decisions/ADR-7-google-signin-only.md`, `docs/architecture/decisions/ADR-6-admin-local-auth-no-bootstrap.md` (status line only), `docs/architecture/architecture.md`
- Depends on: none. Size: S.

### W2: technology.md — pilihan mekanisme Google sign-in

- Does: tulis `docs/architecture/technology.md`: job statement (admin Goga login dengan akun Google, tanpa password, tetap single binary), kriteria berbobot dari `constraints.md`/`quality-attributes.md` (free tier, tanpa infra baru, maintainability solo, latency console, exit cost), kandidat **direct Google OIDC (boring option: pakai Google OAuth langsung, tanpa IdP tambahan)** / Auth0 broker / Firebase, skor dengan bukti, biaya 5 tahun, exit path. Decision = direct Google OIDC (owner 2026-12-26), taut ADR-7.
- Done when: `technology.md` punya tabel skor ≥3 kandidat + boring option, total 5 tahun, exit path bulan + data; decision menaut ADR-7.
- Proof: `test -f docs/architecture/technology.md && grep -c '^| ' docs/architecture/technology.md && grep -c 'ADR-7' docs/architecture/technology.md`
- Touches: `docs/architecture/technology.md`
- Depends on: W1. Size: S.

### W3: Schema v3 dan rehearsal data

- Does: ubah `docs/architecture/schema.sql` dan salin byte-identik ke `internal/platform/schema.sql`: tabel `admins` baru (`id`, `email` UNIQUE lower, `google_sub` TEXT UNIQUE NULL, `created_at`, `updated_at`) tanpa `password_hash` dan `must_change_password`; `data.md`: owner, shape, arti NULL (`google_sub` NULL = admin allowlisted tapi belum pernah login Google), invariants (`admins` = allowlist email + sub Google terikat; tidak ada password), migrasi v2→v3 (backup `.bak-3`, buat `admins_v3`, salin email + `auth0_sub` → `google_sub`, ganti nama; rollback restore `.bak-3`); update `scripts/data-check.sh` untuk skema v3 (negatif: duplikat email dan duplikat `google_sub` ditolak; assert kolom password tidak ada).
- Done when: `docs/architecture/schema.sql` dan `internal/platform/schema.sql` byte-identik; data-check exit 0 pada skema v3; data.md memuat tabel migrasi dengan verifikasi + rollback per baris.
- Proof: `cmp -s docs/architecture/schema.sql internal/platform/schema.sql && echo identical && ./scripts/data-check.sh`
- Touches: `docs/architecture/schema.sql`, `internal/platform/schema.sql`, `docs/architecture/data.md`, `scripts/data-check.sh`
- Depends on: W1. Size: M.

### W4: Access — allowlist admin Google

- Does: di `internal/access/access.go`: ganti admin API menjadi `GetAdminByEmail`, `GetAdminByGoogleSub`, `BindGoogleSub(ctx, adminID, sub)` (idempoten, menolak bila sub sudah terikat ke admin lain); hapus `AuthenticateAdmin`, `SetPassword`, `LinkAuth0`, `MinPasswordLen`, `ErrInvalidCredentials`, `ErrWeakPassword` yang tidak dibutuhkan; `Admin` tanpa `PasswordHash`/`MustChangePassword`. `platform.SeedAdmin` tetap men-seed email (idempoten). Update test `internal/access/access_test.go` (tanpa test password; test `BindGoogleSub` idempoten dan konflik sub).
- Done ketika: `go test ./internal/access/` hijau; grep tidak menemukan `bcrypt`/`password_hash`/`must_change_password` di `internal/access` dan `internal/platform` (selain komentar migrasi historis).
- Proof: `go test ./internal/access/ && ! grep -rnE 'bcrypt|password_hash|AuthenticateAdmin' internal/access/*.go`
- Touches: `internal/access/access.go`, `internal/access/access_test.go`, `internal/platform/platform.go`, `internal/platform/platform_test.go`
- Depends on: W3. Size: M.

### W5: Google OAuth — start dan callback

- Does: di `internal/console/auth.go`: ganti `CookieSession` + `Auth0Session` bearer menjadi alur **direct Google OAuth 2.0 / OIDC** (Authorization Code + PKCE): `GET /admin/api/auth/google` membuat state+nonce+code_verifier, simpan state bertanda tangan/expiry 10 menit (cookie atau HMAC-signed state), redirect 302 ke `https://accounts.google.com/o/oauth2/v2/auth?client_id=<GOOGLE_CLIENT_ID>&redirect_uri=<GOOGLE_REDIRECT_URI>&response_type=code&scope=openid+email+profile&state=…&nonce=…&code_challenge=…&code_challenge_method=S256&prompt=select_account`; `GET /admin/api/auth/callback` menukar `code` di `https://oauth2.googleapis.com/token` (client_id + client_secret + code_verifier), verifikasi ID token RS256 terhadap JWKS `https://www.googleapis.com/oauth2/v3/certs` + `iss` (`https://accounts.google.com`/`accounts.google.com`), `aud` = `GOOGLE_CLIENT_ID`, `exp`, `nonce`, ambil `email` (harus `email_verified=true`) + `sub`, cek allowlist (`admins` by email), ikat `google_sub`, terbitkan cookie `goga_session` HMAC (format sama, TTL 12 jam) lalu redirect ke `/admin/`. State invalid/expired → 401 `oauth_state_invalid`; `error=access_denied` → 401 `oauth_denied`; email tidak di allowlist → 403 `forbidden_admin`.
- Done when: test dengan server Google palsu lokal (`httptest` untuk authorize redirect, token exchange, JWKS) membuktikan alur penuh: start → callback valid → cookie sesi → `/admin/api/users` 200; sub/google_sub tersimpan; email tidak di allowlist 403; state salah 401; tanpa sesi 401 `unauthorized_admin`.
- Proof: `go test ./internal/console/ -run 'Google|OAuth'`
- Touches: `internal/console/auth.go`, `internal/console/auth_test.go`, `internal/console/console.go`, `internal/console/session.go`
- Depends on: W4. Size: L.

### W6: Console API dan env config dipangkas ke Google-only

- Does: `cmd/goga/main.go` env: hapus `AUTH0_DOMAIN`/`AUTH0_AUDIENCE` (Auth0 dihapus total), tambah `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URI` (opsional default `<GOGA_PUBLIC_URL>/admin/api/auth/callback`), hapus wiring password; `internal/console/auth.go`: hapus `Auth0Config`, `Auth0Session`, `NewAuth0Session`, `jwksCache` yang hanya milik Auth0 (JWKS Google dibuat baru), dan chain sesi dipangkas ke `CookieSession` saja; `internal/console/console.go`: hapus route `POST /admin/api/auth/login` dan `POST /admin/api/auth/password`, tambah `GET /admin/api/auth/google` dan `GET /admin/api/auth/callback`, pertahankan `POST /admin/api/auth/logout`, hapus gate `password_required`; `handlers.go`: hapus `handleLogin`/`handleSetPassword`; `pkg/openaiapi/errors.go`: tambah kode `oauth_state_invalid` dan `oauth_denied` (daftar tertutup + `Status`), hapus `invalid_credentials`/`password_required`/`weak_password` bila tidak dipakai; update `internal/console/console_test.go` (test login/password lama diganti test route yang dihapus 404/401 dan alur Google).
- Done when: `go test ./internal/console/` dan `go vet ./...` hijau; tidak ada string `auth/password` atau `password_required` di kode produksi; `arch-check.sh` hijau.
- Proof: `go test ./internal/console/ && ./scripts/arch-check.sh`
- Touches: `cmd/goga/main.go`, `internal/console/console.go`, `internal/console/handlers.go`, `internal/console/console_test.go`, `pkg/openaiapi/errors.go`
- Depends on: W5. Size: L.

**Checkpoint CP-W1** — setelah W6: `make verify` (semua unit `go test ./...` hijau, 3 arch script hijau).

### W7: Pipeline build UI + design tokens + shadcn shell

- Does: buat UI React + Vite + Tailwind v4 + shadcn/ui di `internal/console/ui/` (source) dengan `go:embed` output ke `internal/console/static/` (atau folder embed baru); salin `tokens.json` dari `/data/home/projects/design/goga/docs/design/tokens.json` ke token CSS variabel light/dark; tambahkan `components.json` shadcn; pasang komponen dasar via shadcn (button, input, select, switch, badge, card, table, dialog, alert-dialog, dropdown-menu, sonner, skeleton, sidebar, pagination, tooltip, popover, command); implement shell (sidebar desktop 240px, icon rail 768–1023px, bottom nav <768px) dengan 5 destinasi tetap: Dashboard, Providers, Routing rules, Virtual keys, Logs; theme menu Light/Dark/System; account menu (email + Sign out). Update `internal/console/pages.go` untuk serve output. `ui_test.go` baru: page 200, tidak ada `auth0_sub`, tidak ada `sk-goga-`, static asset served, 404 traversal.
- Done when: `go test ./internal/console/ -run UI` hijau; bundle build reproducible (`bun run build` atau `npm run build`); page memuat token `--color-primary`/`--color-background` dan nama 5 destinasi; `docs/architecture/ui-system.md` mendata mapping komponen shadcn yang dipakai.
- Proof: `go test ./internal/console/ -run UI && (cd internal/console/ui && bun run build)`
- Touches: `internal/console/ui/` (source + `components.json` + `package.json`), `internal/console/pages.go`, `internal/console/ui_test.go`, `docs/architecture/ui-system.md`
- Depends on: W6. Size: L.

### W8: Halaman Sign in (Google) + Dashboard (UI)

- Does: halaman Sign in sesuai `specs/sign-in.md` (card 400px, mark OpenAI-style knot, `h1` "Sign in to Goga", tombol "Continue with Google" → `GET /admin/api/auth/google`, loading "Redirecting to Google…", error banner dari `?error=` mapping, `?reason=expired` info); halaman Dashboard sesuai `specs/dashboard.md` (4 stat card Total requests/Success rate/Avg latency/Total tokens + Recent Requests table dengan pagination). Karena backend dashboard metrics belum ada, UI memakai endpoint baru `GET /admin/api/dashboard` (tambahkan di `internal/console/handlers.go` + `usagelog` aggregate) atau state kosong `0`/`—` dengan banner "metrics endpoint pending" — catat pilihan di `ui-system.md`.
- Done when: test UI memuat teks `Continue with Google`, tidak ada input email/password; route `/admin/api/auth/google` mengembalikan 302 ke `https://accounts.google.com/o/oauth2/v2/auth`; dashboard merender 4 kartu + tabel.
- Proof: `go test ./internal/console/ -run 'UI|Google' && ./scripts/arch-check.sh`
- Touches: `internal/console/ui/src/` (SignIn, Dashboard), `internal/console/handlers.go`
- Depends on: W7. Size: L.

### W9: Halaman Providers + Logs (UI)

- Does: Providers sesuai `specs/providers.md` (sub-sidebar daftar provider + footer sticky "Add new provider", detail provider header dengan Enabled switch, configuration keys table, models table, dialog Create provider / Add key / Add model, Probe toast). Logs sesuai `specs/logs.md` (filter Status + Time range + Reset filters, tabel Time/Type/Model/Latency/Tokens/IP/Status, detail sheet, pagination). Endpoint Go yang belum ada (model list/cost/context, probe, metrics per model) ditambahkan atau ditandai gap di `ui-system.md` dan di-route sebagai ADR berikutnya.
- Done ketika: `go test ./internal/console/ -run UI` hijau; UI memuat label `Providers`, `Add new provider`, `Refresh models`, `Add model`, `Probe`; Logs memuat `Status`, `Time range`, `Reset filters`; tidak ada hardcoded secret.
- Proof: `go test ./internal/console/ -run UI && ./scripts/arch-check.sh`
- Touches: `internal/console/ui/src/` (Providers, Logs), `internal/console/handlers.go`, `internal/registry/registry.go` (bila endpoint model/probe ditambah)
- Depends on: W8. Size: L.

### W10: Halaman Routing rules + Virtual keys (UI) dan gap kontrak

- Does: buat state UI untuk Routing rules (`specs/routing-rules.md`) dan Virtual keys (`specs/virtual-keys.md`) — tabel + dialog create/edit sesuai spec. Backend domain untuk routing rules dan virtual keys scope/rate limit belum ada di Go; unit ini mendaftarkan gap di `ui-system.md` (tabel `routing_rules`, `virtual_keys`, scope, rate limit, allowed IPs — butuh ADR-8 + data schema) dan menampilkan empty state/halaman "coming from backend" bila endpoint belum ada, bukan data palsu.
- Done when: `go test ./internal/console/ -run UI` hijau; `ui-system.md` memuat daftar gap backend dengan nama endpoint dan usulan ADR-8; tidak ada mock data hardcoded yang menyesatkan.
- Proof: `go test ./internal/console/ -run UI && grep -c 'ADR-8' docs/architecture/ui-system.md`
- Touches: `internal/console/ui/src/` (RoutingRules, VirtualKeys), `docs/architecture/ui-system.md`
- Depends on: W9. Size: L.

**Checkpoint CP-W2** — setelah W10: `make verify` + smoke UI nol horizontal scroll di 320/390px (build check).

### W11: Propagasi dokumen arsitektur (contracts, domain, building-blocks, fitness, diagrams)

- Does: perbarui `contracts.md` (seksi sesi admin Google-only; O9 `GET /admin/api/auth/google`; O10 `GET /admin/api/auth/callback`; hapus gate password; error codes baru; klasifikasi breaking di §Aturan perubahan), `domain.md` (term Admin/Google sign-in/Allowlist; hapus First login; boundary Admin Console; invariants `admins` tanpa password + allowlist + `google_sub`; context map Google OIDC), `building-blocks.md` (Admin Console allowed deps: Google OAuth + cookie; hapus Auth0), `fitness.md` (coverage + mekanisme check), `architecture.md` (index: ADR-7, technology.md, ui-system.md, diagrams, plan), dan dua diagram SVG baru di `docs/architecture/diagrams/` (flow-auth-google.svg, system-context.svg).
- Done when: ketiga script fitness exit 0; `contract-check.sh` memvalidasi O9/O10 baru; architecture.md menaut semua file baru; diagram checkers pass.
- Proof: `./scripts/arch-check.sh && ./scripts/contract-check.sh && ./scripts/data-check.sh && python3 /data/home/.agents/skills/arch-diagram-flow/references/check-flow.py docs/architecture/diagrams/flow-auth-google.svg && python3 /data/home/.agents/skills/arch-diagram-system/references/check-diagram.py docs/architecture/diagrams/system-context.svg`
- Touches: `docs/architecture/contracts.md`, `docs/architecture/domain.md`, `docs/architecture/building-blocks.md`, `docs/architecture/fitness.md`, `docs/architecture/architecture.md`, `docs/architecture/diagrams/flow-auth-google.svg`, `docs/architecture/diagrams/system-context.svg`
- Depends on: W2, W6. Size: L.

### W12: e2e Google auth, harness, runbook, dan gate final

- Does: update `test/e2e/e2e_test.go` (stub Google OAuth HTTP server lokal: authorize redirect, token exchange, JWKS `googleapis.com/oauth2/v3/certs`; test login → callback → console API → restart mempertahankan admin/google_sub), `.verify/lib.sh`/`drives/f1-admin-auth.sh`/`.verify/features/f1-admin-auth.md` (login via stub Google), `README.md` (env `GOOGLE_CLIENT_ID`/`GOOGLE_CLIENT_SECRET`/`GOOGLE_REDIRECT_URI`, alur login Google, seeding allowlist, hapus langkah password/first-login/Auth0), `Dockerfile` bila perlu; run semua check.
- Done when: `go test ./test/e2e/` hijau; `.verify/smoke.sh` hijau (dengan stub Google); README tidak menyebut password/first-login; ketiga arch script + `go vet ./...` hijau.
- Proof: `go test ./test/e2e/ && make verify`
- Touches: `test/e2e/e2e_test.go`, `.verify/lib.sh`, `.verify/drives/f1-admin-auth.sh`, `.verify/features/f1-admin-auth.md`, `README.md`
- Depends on: W11. Size: M.

**Checkpoint CP-W3 (final)** — setelah W12: `make verify` + ketiga arch script + smoke; update `tasks/todo.md`.

## Routing v4 (2026-12-26) — Providers page lengkap + UI System parity dengan Straye

Restated request: halaman Providers console punya semua kemampuan desain Straye (provider sub-sidebar, configuration keys dengan Weight/Enabled/Action, manual model list dengan context/cost/cache + Probe, semua dialog) dan UI System console sama dengan design system Straye. Dirancang dulu lewat [ADR-8](../docs/architecture/decisions/ADR-8-provider-models-weight-probe.md) sebelum implementasi.

Rincian lengkap + asumsi A1–A5: `docs/architecture/plan.md` §Routing v4.

### X1: Tokens parity + komponen shell

- Does: tambah `--opacity-muted` (70%), `--opacity-disabled` (55%), `--font-weight-regular/medium/semibold/bold` (400/500/600/700), `--ease-linear` (`linear`) di `internal/console/ui/src/styles/globals.css` `@theme`; perbaiki komponen shell agar sama dengan Straye (`ui-system.md` parity table): Switch size variant (36×20 desktop, 40×24 phone), Badge status, dsb.
- Done when: `./scripts/ui-parity-check.sh` exit 0 (sebelumnya gagal karena 7 token hilang).
- Proof: `./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/styles/globals.css`, `internal/console/ui/src/components/ui/*`
- Depends on: none. Size: S.

### X2: Registry `connections.weight` + weighted proxy selection

- Does: `ConnectionInput`/`ConnectionView`/`Connection` mendapat `Weight int` (1..100, default 10); `SaveProvider` memvalidasi weight; O7 menerima `weight` opsional per connection; `internal/proxy` `failover.order` memilih connection enabled proporsional weight.
- Done when: test registry menolak weight 0/101 dan menyimpan default 10; test proxy membuktikan distribusi ≈ weight (10:5 → 2:1); response provider memuat `weight`.
- Proof: `go test ./internal/registry/ ./internal/proxy/`
- Touches: `internal/registry/registry.go`, `internal/proxy/failover.go`, `internal/console/handlers.go`
- Depends on: none (schema v4 sudah di platform). Size: M.

### X3: Registry + console `provider_models` CRUD (O14–O17)

- Does: tipe `ModelView`, `ListModels(ctx, providerID, page, pageSize)`, `AddModel`, `UpdateModel`, `DeleteModel`; handler O14–O17 di `internal/console/handlers.go`; validasi model 1..200 unik NOCASE per provider, context > 0, cost ≥ 0 maks 6 desimal (integer micro-USD di DB); `DeleteProvider` sudah CASCADE ke `provider_models`.
- Done when: test registry/console membuktikan CRUD, pagination, validasi, 404 `not_found` untuk model yang bukan milik provider, 422 untuk cost negatif/desimal > 6, duplicate 409; response tidak pernah memuat secret.
- Proof: `go test ./internal/registry/ ./internal/console/ -run 'Model'`
- Touches: `internal/registry/registry.go`, `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: none (schema v4). Size: M.

### X4: Registry + console Probe (O18)

- Does: `ProbeModel(ctx, providerID, model)` di registry: satu attempt chat completion non-stream minimal ke `<base_url>/chat/completions` dengan connection enabled terpilih berbobot, timeout 30 s, ukur TTFT (byte pertama) + latency total, map status ke `openaiapi` code (`invalid_api_key` 401, `not_found` 404, `rate_limited` 429, `provider_unavailable` 5xx/timeout, `no_provider_configured` tanpa connection), tidak menulis `request_log`, tidak mengubah cooldown proxy; handler O18 `POST /admin/api/providers/{id}/probe`.
- Done when: test dengan stub provider membuktikan sukses, 401, 404, 429, 5xx, timeout, tanpa connection enabled, model tidak ada di `provider_models`, secret tidak bocor di message, `request_log` tidak bertambah.
- Proof: `go test ./internal/registry/ ./internal/console/ -run 'Probe'`
- Touches: `internal/registry/registry.go`, `internal/registry/probe.go` (baru), `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: X2, X3. Size: M.

### X5: UI Providers — sub-nav, header, dialogs key/provider

- Does: `Providers.tsx` mengikuti parity table `ui-system.md`: sub-nav item 56px (frame 28×28 + dot 8px + host mono 11), count + filter > 12, footer `Add new provider`; header: badge Enabled (`success-muted`), meta `N configuration keys` / `N models`, Enabled switch tetap ada; Create provider dialog (judul `Add provider`, description baru), Edit provider; Add/Edit key dialog (`API key` reveal, `Weight` 1..100 default 10, `Enabled`), Delete key Alert Dialog; row action menu `Update` / `Delete`; all toasts/copy persis spec.
- Done ketika: `bun run build` sukses, `go test ./internal/console/ -run UI` hijau.
- Proof: `go test ./internal/console/ -run UI && (cd internal/console/ui && bun run build)`
- Touches: `internal/console/ui/src/pages/Providers.tsx`, `internal/console/ui/src/lib/types.ts`, `internal/console/ui/src/lib/format.ts`
- Depends on: X2, X3. Size: L.

### X6: UI Providers — models table, model dialogs, Probe toast

- Does: tabel Models dari O14 (kolom Model/Context/Input/Output/Cache read/Cache write/Probe/Update, pagination 48px); Add/Update/Delete model dialogs; tombol Probe → O18 dengan timeout client 30 s, loading state + toast loading setelah 600 ms, toast sukses/gagal sesuai copy spec; phone: provider chooser Select, stacked model cards; Refresh models tetap disabled coming-from-backend.
- Done when: `ui_test.go` + `.verify/drives/f0-page.sh` mencakup label baru; `./scripts/verify.sh` hijau.
- Proof: `go test ./internal/console/ -run UI && ./scripts/verify.sh`
- Touches: `internal/console/ui/src/pages/Providers.tsx`, `internal/console/ui_test.go`, `.verify/drives/f0-page.sh`
- Depends on: X4, X5. Size: L.

### X7: UI System parity (sisa selisih vs Straye)

- Does: terapkan parity table `ui-system.md` untuk hal di luar Providers: sidebar `WORKSPACE` label, `AI GATEWAY` wordmark, account row; phone bottom nav label `Rules`/`Keys`; ukuran Switch/table header/row; pagination dipakai di semua tabel; route `/providers/:id` (opsional A5).
- Done when: `./scripts/ui-parity-check.sh` exit 0 dan `go test ./internal/console/ -run UI` hijau.
- Proof: `./scripts/ui-parity-check.sh && go test ./internal/console/ -run UI`
- Touches: `internal/console/ui/src/layouts/AppShell.tsx`, `internal/console/ui/src/components/ui/*`, `internal/console/ui/src/App.tsx`
- Depends on: X1. Size: M.

### X8: e2e + harness + docs final

- Does: perluas `.verify/drives/f2-providers.sh` (weight, models CRUD, probe via `.verify/stub-provider.py`) + `.verify/features/f2-providers.md`; e2e test di `test/e2e/e2e_test.go`; update `ui-system.md` status implementasi; jalankan semua gate.
- Done when: `make verify` dan `./scripts/verify.sh` hijau, hasil tercatat di commit message.
- Proof: `make verify && ./scripts/verify.sh`
- Touches: `.verify/drives/f2-providers.sh`, `.verify/features/f2-providers.md`, `test/e2e/e2e_test.go`, `docs/architecture/ui-system.md`
- Depends on: X4, X6, X7. Size: M.

**Checkpoint CP-X (final)** — setelah X8: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`; update `tasks/todo.md`.

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| X1 Tokens parity | S | none | `./scripts/ui-parity-check.sh` |
| X2 Weight + weighted proxy | M | none | `go test ./internal/registry/ ./internal/proxy/` |
| X3 provider_models CRUD | M | none | `go test ./internal/registry/ ./internal/console/ -run 'Model'` |
| X4 Probe O18 | M | X2, X3 | `go test ./internal/registry/ ./internal/console/ -run 'Probe'` |
| X5 UI Providers sub-nav/header/dialogs | L | X2, X3 | `go test ./internal/console/ -run UI` |
| X6 UI Providers models + Probe | L | X4, X5 | `go test ./internal/console/ -run UI && ./scripts/verify.sh` |
| X7 UI System parity | M | X1 | `./scripts/ui-parity-check.sh && go test ./internal/console/ -run UI` |
| X8 e2e + harness + docs | M | X4, X6, X7 | `make verify && ./scripts/verify.sh` |

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| W1 ADR-7 | S | none | `grep -c '^## Rejected options' docs/architecture/decisions/ADR-7-google-signin-only.md && grep -c 'ADR-7' docs/architecture/architecture.md` |
| W2 technology.md | S | W1 | `test -f docs/architecture/technology.md && grep -c 'ADR-7' docs/architecture/technology.md` |
| W3 schema v3 | M | W1 | `cmp -s docs/architecture/schema.sql internal/platform/schema.sql && ./scripts/data-check.sh` |
| W4 access google_sub | M | W3 | `go test ./internal/access/` |
| W5 Google OAuth | L | W4 | `go test ./internal/console/ -run Google` |
| W6 console API + env | L | W5 | `go test ./internal/console/ && ./scripts/arch-check.sh` |
| W7 UI pipeline + shell | L | W6 | `go test ./internal/console/ -run UI` |
| W8 Sign in + Dashboard | L | W7 | `go test ./internal/console/ -run UI` |
| W9 Providers + Logs | L | W8 | `go test ./internal/console/ -run UI` |
| W10 Routing rules + Virtual keys | L | W9 | `go test ./internal/console/ -run UI` |
| W11 docs + diagrams | L | W2, W6 | `./scripts/arch-check.sh && ./scripts/contract-check.sh && ./scripts/data-check.sh` |
| W12 e2e + harness + runbook | M | W11 | `go test ./test/e2e/ && make verify` |

## Routing v5 (2026-12-27) — Routing rules: halaman lengkap + domain backend (ADR-9)

Restated request: halaman Routing rules console punya semua kemampuan desain Straye (tabel rules ber-pagination, dialog create/edit target + fallback drag reorder, probe per target/fallback + chain probe, delete confirm) dan domain routing rules di backend Go (schema v5, CRUD admin O19–O24, resolusi rule identifier di proxy O1, `GET /v1/models` O25).

Rincian lengkap + asumsi A1–A6: `docs/architecture/plan.md` §Routing v5. Keputusan: [ADR-9](../docs/architecture/decisions/ADR-9-routing-rules.md). UI blueprint: `docs/architecture/ui-system.md` §"Routing rules page — Straye parity & backend design".

### Y1: Schema v5 + registry routing rules entity (O19–O23)

- Does: migrasi v4→v5 di `internal/platform` (tabel `routing_rules`, `routing_rule_hops`, kolom `request_log.routing_rule_id`/`resolved_model`); di `internal/registry/routing.go`: `RoutingRule`, `RouteHop`, `RoutingRuleView`, `RoutingHopView`, `RoutingRulesPage`, `RoutingRuleInput`; `ValidateIdentifier` regex `^[a-z0-9][a-z0-9.-]{0,47}$`; `ListRules(ctx, page, pageSize)`, `GetRule(ctx, id)`, `CreateRule(ctx, in)`, `UpdateRule(ctx, id, in)` (full replace identifier + target + fallbacks), `DeleteRule(ctx, id)`, `RoutingSnapshot() ([]RoutingRule, uint64)`, `ListAvailableModels() ([]string, error)` (rule identifiers + provider_models model ids, sorted, deduped); `SaveProvider`/`DeleteProvider`/`AddModel`/`UpdateModel`/`DeleteModel` juga meng-invalidate snapshot routing. Validation: identifier format, unique NOCASE → ErrConflict; provider harus ada (ErrNotFound), model harus ada di `provider_models` provider itu (ErrValidation); fallback maks 9; simpan hops posisi 0..N dalam satu transaksi.
- Done when: `go test ./internal/registry/ -run 'Routing'` hijau: create/get/list pagination/update/delete, duplikat identifier 409 `ErrConflict`, identifier invalid 422, provider tidak ada 404, model tidak ada 422, >9 fallback 422, hop tersimpan urut, delete rule cascade hops, delete provider tidak menghapus rule dan `RoutingSnapshot` tetap berisi rule dengan hop yatim (provider_missing), `ListAvailableModels` berisi identifier + model terdaftar unik terurut; data-check exit 0.
- Proof: `go test ./internal/registry/ -run 'Routing' && ./scripts/data-check.sh`
- Touches: `internal/registry/routing.go` (baru), `internal/registry/routing_test.go` (baru), `internal/registry/registry.go`, `internal/registry/models.go`, `internal/platform/platform.go`, `internal/platform/platform_test.go`, `scripts/data-check.sh`
- Depends on: none. Size: L.

### Y2: Proxy resolution + hop failover (O1)

- Does: di `internal/proxy`: `Proxy` memegang `RuntimeSnapshot`/`RoutingSnapshot` dari registry; setelah parse body, bila `req.Model` cocok dengan `routing_rules.identifier` (exact/case-insensitive): susun kandidat connection per hop berurutan (target position 0 lalu fallback 1..N) dengan `failover.order` per subset provider + cooldown yang sama; hop tanpa provider/enabled connection dianggap gagal tanpa memakai `maxAttempts`; rewrite hanya field `model` di body JSON yang dikirim ke provider (chain yang menjawab); `requestState` menyimpan `routingRuleID int64` dan `resolvedModel string`; log row mengisi `routing_rule_id` + `resolved_model`, `model` tetap nilai client. Rule identifier menang atas nama model mentah. Nama tanpa rule: perilaku lama tidak berubah. Stream path: resolusi sebelum first byte di `openStream`, tidak retry antar-hop setelah first byte.
- Done when: `go test ./internal/proxy/ -run 'Routing'` hijau: (a) target 500 → fallback 1 200: response 200, upstream fallback menerima `model: <fallback model>`, log row `model=<identifier>`, `routing_rule_id=<id>`, `resolved_model=<fallback model>`, `attempts` sesuai; (b) target 401/429/timeout → fallback; (c) target 400 (non-retryable) → 400 ke client tanpa mencoba fallback? — **spec: target 400 non-retryable dijalankan sesuai O1 saat ini; tetapi untuk rule chain, hop gagal (retryable atau non-200 non-2xx) lanjut ke hop berikutnya hanya bila `retryable`; 400 relay langsung**; test menegaskan; (d) semua hop gagal → 502 `provider_unavailable`, 1 log row, `resolved_model` NULL; (e) `maxAttempts=3` dihormati lintas hop; (f) model bukan rule → behavior lama (test lama tetap hijau); (g) stream pre-first-byte fallback.
- Proof: `go test ./internal/proxy/`
- Touches: `internal/proxy/handler.go`, `internal/proxy/stream.go`, `internal/proxy/failover.go`, `internal/proxy/proxy_test.go`, `internal/proxy/stream_test.go`, `internal/usagelog/usagelog.go` (`LogEvent`/`LogRow` field additive)
- Depends on: Y1. Size: L.

### Y3: Usage log additive columns (O4/O8/O12) + console `/v1/models` (O25)

- Does: `usagelog.LogEvent` dan `LogRow` mendapat `RoutingRuleID int64` (0 = NULL) / `ResolvedModel string` ("" = NULL) dengan JSON `routing_rule_id`/`resolved_model` nullable; insert/query mapping; `internal/proxy`: route `GET /v1/models` (`Proxy.ModelsHandler()`) memanggil `Registry.ListAvailableModels()` dan mengembalikan `{"object":"list","data":[{"id", "object":"model", "created", "owned_by":"goga"}]}`; auth API key sama dengan O1; method selain GET → 405 `invalid_request`; tidak menulis `request_log`. Update `cmd/goga/main.go` route wiring.
- Done when: `go test ./internal/usagelog/` hijau dengan kolom baru (NULL vs nilai); `go test ./internal/proxy/ -run 'Models'` hijau: tanpa key 401 `invalid_api_key`, key invalid 401, key expired 401, GET 200 memuat rule identifier dan model provider, urut, aliases tidak duplikat, method POST 405; `TestUnsupportedEndpoint` diperbarui ke `/v1/embeddings`; log row O8 memuat `routing_rule_id` dan `resolved_model`.
- Proof: `go test ./internal/usagelog/ ./internal/proxy/ -run 'Models|Routing|Log'`
- Touches: `internal/usagelog/usagelog.go`, `internal/usagelog/usagelog_test.go`, `internal/proxy/handler.go`, `internal/proxy/proxy_test.go`, `cmd/goga/main.go`, `pkg/openaiapi/types.go` (tipe `Model`/`ModelList` bila perlu)
- Depends on: Y1. Size: M.

### Y4: Registry + console — rule probe O24

- Does: `internal/registry/probe.go` (atau `routing_probe.go`): `ProbeRule(ctx, ruleID) (RuleProbeResult, error)` — cek rule ada (ErrRuleNotFound → 404 `not_found`), iterasi hop urut, per hop: provider ada & enabled? model masih ada di `provider_models`? ada enabled connection? (tidak → hasil hop `ok:false`, `error_code` `not_found`/`provider_not_found`/`no_provider_configured`, `http_status` 0, tanpa call upstream); selain itu pakai `probeOnce` dengan model hop (timeout 30 s, weighted pick connection), hasil per hop; berhenti di hop pertama `ok:true`; tanpa tulis `request_log`, tanpa sentuh cooldown proxy. Handler `POST /admin/api/routing-rules/{id}/probe` (O24) + `failRegistry` mapping `ErrRuleNotFound` → 404 `not_found`.
- Done when: `go test ./internal/registry/ ./internal/console/ -run 'Probe|RoutingRule'` hijau: target 200 → 1 hop ok; target 502 → fallback 1 200 → `ok:true`, `answered` hop 1, 2 hop results; semua gagal → `ok:false`, `answered:null`; provider/model hilang → hop error_code sesuai tanpa panggilan upstream; jumlah baris `request_log` sebelum = sesudah; unknown rule id 404 `not_found`; id non-angka 422; tanpa sesi 401.
- Proof: `go test ./internal/registry/ ./internal/console/ -run 'Probe|RoutingRule'`
- Touches: `internal/registry/probe.go` (atau `routing_probe.go`), `internal/registry/registry_test.go`, `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: Y1, Y2. Size: M.

### Y5: Console handlers O19–O23 routing rules CRUD

- Does: di `internal/console/handlers.go`: route `/admin/api/routing-rules` di `Handler()`; `GET` list (O19, query page/page_size 1..100), `POST` create (O20, decode body, 201), `GET /{id}` (O21), `PUT /{id}` (O22), `DELETE /{id}` (O23, 204), `POST /{id}/probe` (O24, dari Y4); body decode helper `registry.DecodeRoutingRuleInput` (ErrInvalidBody → 400 `invalid_request`); mapping error: `ErrRuleNotFound` → 404 `not_found`, `ErrNotFound` → 404 `provider_not_found`, `ErrConflict` → 409 `conflict`, `ErrValidation` → 422 `validation_failed`; id non-angka → 422 `validation_failed`.
- Done when: `go test ./internal/console/ -run 'RoutingRule'` hijau: list pagination, create 201 view, create duplicate 409, create invalid identifier/model/provider 422/404, get/put/delete, delete unknown 404, non-numeric id 422, tanpa sesi 401, response tidak memuat secret provider.
- Proof: `go test ./internal/console/ -run 'RoutingRule'`
- Touches: `internal/console/console.go`, `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: Y1, Y4. Size: M.

### Y6: UI Routing rules — list, table/cards, pagination, delete, toasts

- Does: `internal/console/ui/src/lib/types.ts` tambah `RoutingRuleHopView`, `RoutingRuleView`, `RoutingRulesPage`, `RuleProbeHop`, `RuleProbeResult`; `lib/probe.ts` (extract `probeReason` + `formatProbeLatency` dari `Providers.tsx` agar reusable); `pages/RoutingRules.tsx`: fetch O19 dengan pagination server-side (page/page_size), header title + caption `N rules · clients call the rule identifier instead of a model id` + `Create rule`; tabel desktop (kolom Rule identifier, Target, Fallbacks + `+N more`, Created at, Probe, Update, Ellipsis menu) dan stacked cards <md sesuai ui-system.md; empty state, loading skeleton 5 rows, error block `Could not load routing rules.` + Retry; Delete AlertDialog + O23; toasts `Rule created`/`Rule saved`/`Rule deleted`; Probe row memanggil O24 + toast copy spec.
- Done when: `bun run build` sukses; `go test ./internal/console/ -run UI` hijau (label `Create rule`, `Rule identifier`, `Routing target`, `Fallbacks`, `Add fallback`, `Delete rule` ada di bundle; teks placeholder `The backend has no routing-rule endpoint yet`/`coming from backend` untuk Routing rules hilang); `./scripts/ui-parity-check.sh` exit 0 (bila assertion label rule ditambahkan).
- Proof: `cd internal/console/ui && bun run build && cd - && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/pages/RoutingRules.tsx`, `internal/console/ui/src/lib/types.ts`, `internal/console/ui/src/lib/probe.ts` (baru), `internal/console/ui/src/pages/Providers.tsx` (pakai helper bersama), `internal/console/ui/src/components/ui/combobox.tsx` (baru), `internal/console/ui_test.go`, `scripts/ui-parity-check.sh`
- Depends on: Y5. Size: L.

### Y7: UI Routing rules — create/edit dialog, combobox, drag reorder, validation, probe per row

- Does: `components/ui/combobox.tsx` (Popover + Command, `role="combobox"`, `aria-expanded`, type-ahead, ↑↓ Enter Esc, item list, empty message); `RuleDialog` di `RoutingRules.tsx`: dialog 640px (`container-dialog-wide`) / sheet full-height <768px; fields Rule identifier (mono, max 48, helper, validation messages), ROUTING TARGET (Provider combobox, Model combobox disabled sampai provider dipilih, Probe → O18, Clear target X), FALLBACKS (caption `Tried top to bottom · drag to reorder`, rows dengan GripVertical handle, nomor, Provider/Model comboboxes, Probe → O18, Trash2 remove; drag-and-drop HTML5 + ArrowUp/ArrowDown keyboard + live region; `Add fallback`; duplicate pair hint `This fallback repeats an earlier target.`; list max-height 40vh scroll), error banner `role="alert"`, footer Cancel/Save (`Creating…`/`Saving…`), validasi client sesuai tabel spec, load models O14 per provider (page_size=100, `Loading models…`, empty `This provider has no models. Add models to the provider first.`), submit O20/O22.
- Done when: `bun run build` sukses; `go test ./internal/console/ -run UI` hijau; bundle memuat semua label dialog (`Add fallback`, `No fallbacks. The target is the only model tried.`, `Rule identifier must be unique.`, `Use lowercase letters, digits, hyphens and dots (max 48).`, `Remove fallback`, `Reorder fallback`).
- Proof: `cd internal/console/ui && bun run build && cd - && go test ./internal/console/ -run UI`
- Touches: `internal/console/ui/src/components/ui/combobox.tsx`, `internal/console/ui/src/pages/RoutingRules.tsx`, `internal/console/ui_test.go`
- Depends on: Y6. Size: L.

### Y8: e2e + harness + docs final

- Does: `test/e2e/e2e_test.go`: test baru `TestRoutingRules` — buat provider + model via admin API, buat rule (target + fallback), `GET /v1/models` memuat rule identifier + model, `POST /v1/chat/completions` dengan `model=<rule identifier>` mengarah ke stub provider (target 500 → fallback 200, assert log row via `/admin/api/logs`), probe rule via O24, update & delete rule; `.verify/drives/f2-providers.sh` (atau drive baru `f7-routing-rules.sh` + daftar di smoke.sh) mencakup CRUD rule, `/v1/models`, chat via alias; `.verify/features/f3-chat.md` update `/v1/models` sekarang 200; `docs/architecture/ui-system.md` gap table status diperbarui; `make verify` + `./scripts/verify.sh` hijau.
- Done when: semua command proof exit 0 dan output tercatat di commit message.
- Proof: `make verify && ./scripts/verify.sh`
- Touches: `test/e2e/e2e_test.go`, `.verify/drives/`, `.verify/features/`, `docs/architecture/ui-system.md`, `tasks/todo.md`
- Depends on: Y5, Y7. Size: M.

**Checkpoint CP-Y (final)** — setelah Y8: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`; update `tasks/todo.md`.

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| Y1 Routing schema v5 + registry CRUD/snapshot | L | none | `go test ./internal/registry/ -run 'Routing' && ./scripts/data-check.sh` |
| Y2 Proxy resolution + hop failover | L | Y1 | `go test ./internal/proxy/` |
| Y3 Usage log columns + `/v1/models` | M | Y1 | `go test ./internal/usagelog/ ./internal/proxy/ -run 'Models|Routing|Log'` |
| Y4 Rule probe O24 (registry + console) | M | Y1, Y2 | `go test ./internal/registry/ ./internal/console/ -run 'Probe|RoutingRule'` |
| Y5 Console routing rules CRUD O19–O23 | M | Y1, Y4 | `go test ./internal/console/ -run 'RoutingRule'` |
| Y6 UI list/table/cards/pagination/delete/probe | L | Y5 | `go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` |
| Y7 UI create/edit dialog + combobox + drag reorder | L | Y6 | `go test ./internal/console/ -run UI` |
| Y8 e2e + harness + docs final | M | Y5, Y7 | `make verify && ./scripts/verify.sh` |

## Routing v6 (2026-12-27) — Virtual keys: halaman lengkap + domain backend + UI System parity (ADR-10)

Restated request: halaman Virtual keys console Goga punya semua kemampuan desain Straye (tabel keys ber-pagination, dialog create/edit dengan Name, Expired, Scope providers+models & routing rules, tiga rate limit dengan reset period masing-masing, Allowed IPs, secret block sekali tampil) dan domain virtual keys di backend Go (perluasan `api_keys` + grant scope + rate limit + allowed IPs, penegakan scope di `/v1/models` dan `/v1/chat/completions`, rate limit & allowed IP di proxy, CRUD admin), dirancang lengkap sebagai dokumen arsitektur sebelum implementasi; UI System diselaraskan dengan Straye tanpa mengubah file Straye.

Rincian lengkap + asumsi A1–A7: `docs/architecture/plan.md` §Routing v6. Keputusan: [ADR-10](../docs/architecture/decisions/ADR-10-virtual-keys.md). UI blueprint: `docs/architecture/ui-system.md` §"Virtual keys page — Straye parity & backend design".

Aturan urutan: satu unit maju hanya bila check-nya hijau; check merah menghentikan urutan. Satu unit = satu commit.

### Z1: Schema v6 + migrasi v5→v6 + Access virtual key entity

- Does: di `internal/platform/platform.go`: `schemaVersion = 6`, `migrateV5toV6()` (rebuild `api_keys` v6: `name` DEFAULT `'key'` 1..64, `expires_at` nullable, `max_tokens`/`max_tokens_period`, `max_requests`/`max_requests_period`, `max_ips`/`max_ips_period`, `allowed_ips_json`, `updated_at`; backfill dari `id/user_id/key_prefix/key_hash/status/expires_at/revoked_at/created_at`; `DROP TABLE api_keys; ALTER TABLE api_keys_v6 RENAME TO api_keys`; `CREATE TABLE IF NOT EXISTS api_key_provider_models`, `api_key_routing_rules`); `docs/architecture/schema.sql` = `internal/platform/schema.sql` byte-identik; di `internal/access`: tipe `VirtualKeyView`, `VirtualKeyScopeView`, `VirtualKeyLimitsView`, `VirtualKeyInput`, `VirtualKeyPolicy`, `ModelPair`; `CreateVirtualKey(ctx, in) (IssuedVirtualKey, error)` (hash key, prefix 12, `expires_at` nil = Never, otomatis buat user internal bila `user_id` 0, insert grant tables dalam satu transaksi), `ListVirtualKeys(ctx, page, pageSize) (VirtualKeysPage, error)` (ORDER BY id, join grants), `GetVirtualKey(ctx, id)`, `UpdateVirtualKey(ctx, id, in)` (full replace grant dalam transaksi; revoked → ErrValidation `Revoked keys cannot be changed.`), `RevokeVirtualKey(ctx, id)` (idempoten, soft revoke; sama dengan RevokeAPIKey), `VirtualKeyPolicy(ctx, apiKeyID)` (cache in-mem + `InvalidatePolicies()`), `ValidateAPIKey` tetap (kembalikan `Principal.ExpiresAt` zero saat expires_at NULL); `IssueAPIKey` lama tetap jalan (`name` default `key`, `updated_at` diisi).
- Done before/after: `go test ./internal/platform/ ./internal/access/` hijau: `TestOpenAppliesSchemaV3` 12 tabel + v6 kolom/constraint, `TestMigrateV5toV6` (baris lama dipertahankan, nama backfill dari prefix, expires_at nullable, `.bak-6`), `TestSchemaMatchesDesign`; access tests: create virtual key → hash tersimpan, plaintext sekali; list/get/update tidak memuat plaintext; expired_at NULL valid; grant cascade saat hapus; policy cache invalidate; limit/period invalid → ErrValidation.
- Proof: `go test ./internal/platform/ ./internal/access/ && cmp -s docs/architecture/schema.sql internal/platform/schema.sql && ./scripts/data-check.sh`
- Touches: `internal/platform/platform.go`, `internal/platform/platform_test.go`, `internal/platform/schema.sql`, `docs/architecture/schema.sql`, `internal/access/access.go`, `internal/access/virtual_keys.go` (baru), `internal/access/access_test.go`, `scripts/data-check.sh`
- Depends on: none. Size: L.

### Z2: Proxy — penegakan policy virtual key + `/v1/models` ter-scope

- Does: di `internal/proxy`: helper `checkVirtualKey(c, principal, policy) (status int, code openaiapi.Code, message string)` yang menjalankan berurutan (a) allowed IPs terhadap `c.IP()` (parse `netip.Prefix`; kosong = semua), (b) rate limiter in-mem per `Principal.APIKeyID` (`rateLimiter` map key → `{windowStart, requests, tokens, ips map[string]struct{}}`; fixed window per `period` code `1m,5m,15m,30m,1h,6h,1d,7d,30d`; `max_requests` cek sebelum request; `max_ips` cek IP baru; `max_tokens` cek total tokens field; tambah token setelah response selesai via `addTokens`), (c) scope: `policy.Scope.Restricted` (ada grant) → `model` harus cocok rule identifier granted (`registry.RoutingSnapshot()` atau lookup id→identifier) atau `(provider_id, model)` granted di `provider_models`; selain itu 403 `model_not_allowed`. Dipanggil di `Handler` setelah `authenticate` + parse body, sebelum `candidates()`; penolakan menulis log row (status 403/429, error_code sesuai, attempts 1) dan amplop error tanpa upstream. `candidates()` saat restricted: untuk model mentah yang punya grant di sebagian provider, batasi connection ke provider yang punya grant `(provider_id, model)`; rule granted tetap memakai hops rule. `ModelsHandler` memakai `policy` untuk memfilter daftar `/v1/models` (unrestricted → `ListAvailableModels()`; restricted → `ListAvailableModelsFiltered(policy)` atau filter di proxy dari `ListAvailableModels` + grant set). Tambah kode `model_not_allowed` dan `ip_not_allowed` di `pkg/openaiapi/errors.go` (Status 403, errorType invalid_request_error).
- Done when: `go test ./internal/proxy/` hijau: key ber-scope `/v1/models` hanya menampilkan model & rule granted; chat ke model tak di-grant 403 `model_not_allowed` + 1 log row; chat ke rule tak di-grant 403; key legacy tanpa grant melihat semua; `allowed_ips` salah → 403 `ip_not_allowed`; `max_requests=2` → request ke-3 429 `rate_limited`; `max_ips=1` dengan 2 IP → IP kedua 429; `max_tokens` tercapai → request berikutnya 429; `X-Forwarded-For` palsu tidak mengubah hasil; provider tidak dipanggil saat 403/429; `TestUnsupportedEndpoint` masih mengharapkan `/v1/embeddings` 404; test `pkg/openaiapi` status kode baru.
- Proof: `go test ./pkg/openaiapi/ ./internal/proxy/`
- Touches: `internal/proxy/handler.go`, `internal/proxy/stream.go` (token accounting setelah stream selesai), `internal/proxy/ratelimit.go` (baru), `internal/proxy/proxy_test.go`, `internal/proxy/models_test.go`, `internal/proxy/stream_test.go`, `pkg/openaiapi/errors.go`, `pkg/openaiapi/errors_test.go`
- Depends on: Z1. Size: L.

### Z3: Console — API O26–O30 virtual keys CRUD

- Does: di `internal/console`: route `/admin/api/virtual-keys` di `Handler()`; `handleVirtualKeys`: `GET` list (O26, page/page_size), `POST` create (O27, validasi grant lintas Registry: provider via `ListProviders`/`providerExists`, model via `ListModels`/query, rule via `GetRule`; optional `user_id`), `GET /{id}` (O28), `PUT /{id}` (O29), `DELETE /{id}` (O30); helper `decodeVirtualKeyInput`, `buildVirtualKeyView` (join grant Access + provider/rule names Registry; `provider_missing`), mapping error: `ErrValidation` 422, `ErrConflict` 409, `ErrNotFound`/`ErrRuleNotFound` 404 `not_found`, `ErrProviderNotFound` 404 `provider_not_found`, `ErrUserNotFound` 404 `user_not_found`; invalidasi cache policy Access setelah tulis (Access melakukannya sendiri). `failAccess`/`failRegistry` melengkapi kode.
- Done when: `go test ./internal/console/ -run 'VirtualKey'` hijau: list pagination; create 201 dengan `api_key` sekali dan hash; create tanpa scope → 422; create model/rule/provider tak ada → 422/404; create name kosong → 422; create expired_at lewat → 422; update full replace grant + revoked → 422; delete idempoten 204 + unknown 404; list/get/update tidak membocorkan plaintext; tanpa sesi 401; grant cascade saat key dihapus.
- Proof: `go test ./internal/console/ -run 'VirtualKey'`
- Touches: `internal/console/console.go`, `internal/console/handlers.go`, `internal/console/virtual_keys.go` (baru), `internal/console/virtual_keys_test.go` (baru)
- Depends on: Z1, Z2 (kode error). Size: L.

### Z4: Wire consumers di `/v1/models` dan `/v1/chat/completions` + `cmd/goga`

- Does: pastikan `cmd/goga/main.go` tidak perlu route baru (sudah `/v1/models` + `/admin/api/*`); `Access.VirtualKeyPolicy` dipakai proxy; `request_log` log row 403/429 melewati `submitLog` (tidak ada perubahan skema log); update `tests/e2e/e2e_test.go` atau harness `.verify/drives/f4-keys.sh` agar key lama tanpa scope tetap 200 dan key scoped diuji; dokumentasikan `GET /v1/models` untuk key scoped.
- Done when: `go test ./...` hijau; `.verify/drives/f4-keys.sh` dan drive baru `.verify/drives/f8-virtual-keys.sh` (daftar di `.verify/smoke.sh` dan `.verify/features/README.md`) lulus; `./scripts/verify.sh` hijau.
- Proof: `make verify && ./scripts/verify.sh`
- Touches: `cmd/goga/main.go` (bila perlu), `test/e2e/e2e_test.go`, `.verify/drives/f4-keys.sh`, `.verify/drives/f8-virtual-keys.sh` (baru), `.verify/smoke.sh`, `.verify/features/f4-keys.md`, `.verify/features/f8-virtual-keys.md` (baru)
- Depends on: Z2, Z3. Size: M.

### Z5: UI Virtual keys — reusable components (ScopeChecklist, RateLimitRow) + types + format helpers

- Does: `lib/types.ts` tambah `VirtualKeyView`, `VirtualKeysPage`, `VirtualKeyScopeView`, `VirtualKeyLimitsView`, `VirtualKeyScopeInput`, `VirtualKeyLimitsInput`, `IssuedVirtualKey`; `lib/format.ts` tambah `formatScopeSummary`, `formatLimitsSummary`, `maskedKey(prefix)`, `formatExpiry(iso)`, `formatResetPeriod(code)`; `components/ui/scope-checklist.tsx` (daftar provider + model checkbox, indeterminate provider, `Select all models`, counts `aria-live="polite"`, empty copy, max-height 240px scroll); `components/ui/rate-limit-row.tsx` (Input number + Select period 9 pilihan, disabled `—` saat kosong).
- Done when: `cd internal/console/ui && bun run build` sukses (tsc + vite); komponen tidak di-import halaman lain selain VirtualKeys (Z6).
- Proof: `cd internal/console/ui && bun run build`
- Touches: `internal/console/ui/src/lib/types.ts`, `internal/console/ui/src/lib/format.ts`, `internal/console/ui/src/components/ui/scope-checklist.tsx` (baru), `internal/console/ui/src/components/ui/rate-limit-row.tsx` (baru)
- Depends on: none. Size: M.

### Z6: UI Virtual keys — list, table/cards, pagination, delete

- Does: `VirtualKeys.tsx` dibangun ulang sesuai Straye/spec: hapus daftar users + banner notice; fetch O26 dengan pagination server-side; header `Virtual keys` + caption `N keys · each key sees only the models and rules in its scope` + `Create virtual key`; tabel desktop 7 kolom (Name + KeyRound, Key masked mono `sk-goga-…`, Expires `Never`/date/`In Nd`/badge `Expired`, Scope summary, Rate limits summary, Created at, Update + Ellipsis menu Delete) + stacked cards `<md`; empty/loading/error states per spec; Delete AlertDialog → O30 + toast `Virtual key deleted`; pagination; toast `Virtual key created` / `Virtual key saved`.
- Done when: `bun run build` sukses; `go test ./internal/console/ -run UI` hijau (label baru ada di bundle; tidak ada lagi "coming from backend" untuk Virtual keys); `./scripts/ui-parity-check.sh` exit 0 (assertion VirtualKeys.tsx ditambahkan).
- Proof: `cd internal/console/ui && bun run build && cd - && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/pages/VirtualKeys.tsx`, `internal/console/ui_test.go`, `scripts/ui-parity-check.sh`
- Depends on: Z3, Z5. Size: L.

### Z7: UI Virtual keys — create/edit dialog, scope checklists, rate limits, allowed IPs, secret block

- Does: dialog 560px (`container-dialog`) / sheet full-height <768px: Name, Expired Select (`Never` default, 7/30/90 days, `Custom date…`), Scope section (Providers and models checklist dari `GET /admin/api/providers` + O14 per provider page_size 100, Routing rules checklist dari O19 page_size 100, counts, `Clear`, empty copy), Rate limits 3 baris + helper `0 or empty means unlimited`, Allowed IPs textarea mono 4 baris + validasi per baris `Line N is not a valid IP or CIDR range.`, validasi blocking sesuai spec, submit O27/O29, secret block menggantikan body setelah create (`Virtual key created`, warning, key + Copy → `Copied` 2s, scope reminder, footer `Done`), focus ke Copy.
- Done when: `bun run build` sukses; `go test ./internal/console/ -run UI` hijau mencakup label spec (`Store this key now. It will not be shown again.`, `Maximum tokens`, `Maximum requests`, `Maximum IPs`, `Reset period`, `Every 5 minutes`, `Every 6 hours`, `Line N is not a valid IP or CIDR range.`, `No providers yet. Add a provider before creating a key.`).
- Proof: `cd internal/console/ui && bun run build && cd - && go test ./internal/console/ -run UI`
- Touches: `internal/console/ui/src/pages/VirtualKeys.tsx`, `internal/console/ui_test.go`
- Depends on: Z6. Size: L.

### Z8: Docs akhir + harness + e2e

- Does: `docs/architecture/ui-system.md` status Virtual keys diperbarui ke implemented; `.verify/features/f4-keys.md` dan `f8-virtual-keys.md`; `scripts/verify.sh`/smoke mencakup drive baru; `tasks/todo.md` diperbarui.
- Done when: semua command proof exit 0 dan output tercatat di commit message.
- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh`
- Touches: `docs/architecture/ui-system.md`, `.verify/drives/`, `.verify/features/`, `.verify/smoke.sh`, `tasks/todo.md`
- Depends on: Z4, Z7. Size: M.

**Checkpoint CP-Z (final)** — setelah Z8: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`; update `tasks/todo.md`.

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| Z1 Schema v6 + Access virtual keys | L | none | `go test ./internal/platform/ ./internal/access/ && ./scripts/data-check.sh` |
| Z2 Proxy policy enforcement + scoped `/v1/models` | L | Z1 | `go test ./pkg/openaiapi/ ./internal/proxy/` |
| Z3 Console CRUD O26–O30 | L | Z1, Z2 | `go test ./internal/console/ -run 'VirtualKey'` |
| Z4 e2e + harness wiring | M | Z2, Z3 | `make verify && ./scripts/verify.sh` |
| Z5 UI reusable components + types | M | none | `cd internal/console/ui && bun run build` |
| Z6 UI list/table/cards/pagination/delete | L | Z3, Z5 | `go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` |
| Z7 UI dialog + scope + rate limits + secret | L | Z6 | `go test ./internal/console/ -run UI` |
| Z8 docs + harness + todos | M | Z4, Z7 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` |

## Routing v7 (2026-12-27) — Dashboard & Logs: halaman lengkap + enrichment log + UI System parity (ADR-11)

Restated request: halaman Dashboard dan Logs console Goga punya semua kemampuan desain Straye (Dashboard: caption `Last 24 hours · updated HH.MM.SS`, Refresh, 4 stat card ber-icon dengan konteks nyata dari O12, card Recent requests dengan `View all logs`, tabel 8 kolom + stacked cards phone, pagination 52px; Logs: caption jumlah request, filter Status/Time range + Reset, tabel 44px + stacked cards phone, detail sheet lengkap termasuk TTFT) dan backend Go menyediakan data yang ditampilkan (IP client, TTFT, nama provider/virtual key/rule, count, p95, error count, split input/output, perbandingan 24 jam sebelumnya) tanpa mengubah file Straye.

Rincian lengkap + asumsi A1–A7: `docs/architecture/plan.md` §Routing v7. Keputusan: [ADR-11](../docs/architecture/decisions/ADR-11-log-enrichment-dashboard-logs.md). UI blueprint: `docs/architecture/ui-system.md` §"Dashboard page — Straye parity & backend design" dan §"Logs page — Straye parity & backend design".

Aturan urutan: satu unit maju hanya bila check-nya hijau; check merah menghentikan urutan. Satu unit = satu commit.

### DA1: Schema v7 + migrasi v6→v7 (request_log.client_ip, request_log.ttft_ms)

- Does: `internal/platform/platform.go`: `schemaVersion = 7`, `migrateV6toV7()` (idempoten: cek `pragma_table_info('request_log')` untuk `client_ip` dan `ttft_ms`, `ALTER TABLE request_log ADD COLUMN client_ip TEXT`, `ALTER TABLE request_log ADD COLUMN ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0)`); `docs/architecture/schema.sql` = `internal/platform/schema.sql` byte-identik v7; backup `goga.db.bak-7`.
- Done when: `go test ./internal/platform/` hijau: `TestOpenAppliesSchemaV3` punya kolom baru nullable, `TestMigrateV6toV7` (baris lama NULL, `ttft_ms = -1` ditolak CHECK, `.bak-7`), `TestSchemaMatchesDesign`; `./scripts/data-check.sh` exit 0 dengan rehearsal v6→v7.
- Proof: `go test ./internal/platform/ && cmp -s docs/architecture/schema.sql internal/platform/schema.sql && ./scripts/data-check.sh`
- Touches: `internal/platform/platform.go`, `internal/platform/platform_test.go`, `internal/platform/schema.sql`, `docs/architecture/schema.sql`, `scripts/data-check.sh`
- Depends on: none. Size: M.

### DA2: Usage Log — LogEvent/LogRow enrichment columns, SummaryWindow (p95, split), Count (O32 data source)

- Does: `internal/usagelog/usagelog.go`: `LogEvent` + `ClientIP string`, `TTFTMS int`; `LogRow` + `ClientIP *string`, `TTFTMS *int`, `ProviderName string`, `VirtualKeyName string`, `RuleIdentifier string`; `insertBatch`/`Query` include `client_ip`, `ttft_ms`; `Summary` delegates to `SummaryWindow(ctx, from, to)` which returns `P95LatencyMS` (nearest-rank), `PromptTokens`, `CompletionTokens`; `Count(ctx, from, to) (int64, error)`; invalid window → `ErrValidation`.
- Done when: `go test ./internal/usagelog/` hijau: `TestQueryEnrichmentColumns` (client IP/TTFT/UA tersimpan dan NULL saat kosong), `TestSummaryWindowP95SplitAndCount` (p95 10 nilai = 1000, split 55/20, count 10, from > to → ErrValidation), test lama tetap hijau.
- Proof: `go test ./internal/usagelog/`
- Touches: `internal/usagelog/usagelog.go`, `internal/usagelog/usagelog_test.go`
- Depends on: DA1. Size: M.

### DA3: Proxy — client IP, TTFT, user agent di LogEvent

- Does: `internal/proxy/handler.go`: `requestState` + `clientIP`, `ttftMS` (default -1), `userAgent`; `st.clientIP = c.IP()` dan `st.userAgent = c.Get("User-Agent")` setelah auth; `attempt` mengukur byte pertama body upstream (first byte timestamp, dikembalikan lewat `upstreamResult.ttftMS`) dan `forwardNonStream` menyalin `last.ttftMS`; `internal/proxy/stream.go` `forwardStream` mencatat TTFT saat chunk SSE pertama di-flush; `submitLog` mengisi `ClientIP`, `TTFTMS`, `UserAgent`.
- Done when: `go test ./internal/proxy/` hijau termasuk `TestLogRecordsClientIPTTFTUserAgent`: `client_ip = 203.0.113.24` (socket peer) dengan `X-Forwarded-For: 198.51.100.7` palsu diabaikan, `user_agent = opencode/1.0`, `ttft_ms >= 0` dan `<= latency_ms`; test lama tetap hijau.
- Proof: `go test ./internal/proxy/`
- Touches: `internal/proxy/handler.go`, `internal/proxy/stream.go`, `internal/proxy/enrichment_test.go` (baru)
- Depends on: DA2. Size: M.

### DA4: Console — enrichment nama saat baca (O8/O12) + O32 log summary

- Does: `internal/console/logs.go` (baru): `logNameResolver` (providers via `Registry.ListProviders`, rules via `RoutingSnapshot`, virtual key names via `Access.GetVirtualKey`), `enrichLogRows(ctx, rows)`; route `GET /admin/api/logs/summary` → `handleLogsSummary` (O32, `from`/`to` opsional RFC3339, default 24 jam, 422 untuk format salah / from > to); `handleLogs` memanggil `enrichLogRows`; `handleDashboard` (O12) memakai `SummaryWindow` untuk jendela sekarang dan sebelumnya dan mengembalikan `errors`, `p95_latency_ms`, `prompt_tokens`, `completion_tokens`, `previous_total_requests`, `previous_success_requests`, `previous_avg_latency_ms`, `previous_total_tokens` + `recent` ter-enrich.
- Done when: `go test ./internal/console/ -run 'LogEnrichment'` hijau: O8 rows memuat `provider_name`, `virtual_key_name`, `rule_identifier`, `client_ip`, `ttft_ms`; O12 memuat field baru; O32 menghitung 2 baris default, 1 baris jendela sempit, 422 untuk format salah / from > to, 401 tanpa sesi; `go test ./internal/console/` tetap hijau.
- Proof: `go test ./internal/console/`
- Touches: `internal/console/handlers.go`, `internal/console/console.go`, `internal/console/logs.go` (baru), `internal/console/logs_test.go` (baru)
- Depends on: DA2. Size: M.

### DA5: UI — shared components (StatCard, StatusBadge, EmptyState), format helpers, types

- Does: `internal/console/ui/src/lib/types.ts` (LogRow + `client_ip`, `ttft_ms`, `provider_name`, `virtual_key_name`, `rule_identifier`; `DashboardMetrics` + field baru; `LogsSummary`); `lib/format.ts` (`formatPctDelta`, `formatClock`, `rangeLabel`, `formatTtft`); `components/ui/stat-card.tsx`, `components/ui/status-badge.tsx`, `components/ui/empty-state.tsx` (baru).
- Done when: `cd internal/console/ui && bun run build` sukses (tsc + vite).
- Proof: `cd internal/console/ui && bun run build`
- Touches: `internal/console/ui/src/lib/types.ts`, `internal/console/ui/src/lib/format.ts`, `internal/console/ui/src/components/ui/stat-card.tsx` (baru), `internal/console/ui/src/components/ui/status-badge.tsx` (baru), `internal/console/ui/src/components/ui/empty-state.tsx` (baru)
- Depends on: DA4. Size: M.

### DA6: UI — Dashboard rebuild sesuai Straye

- Does: `Dashboard.tsx`: header `Dashboard` + caption `Last 24 hours · updated HH.MM.SS` + Refresh (desktop text button, phone 40×40 icon); 4 `StatCard` ber-icon dengan konteks nyata (`+N% vs yesterday`/`−N% vs yesterday`/`No data for yesterday`, `N errors`, `p95 <latency>`, `input X · output Y`); card Recent requests: header `Recent requests` + `Newest first · 10 per page` + `View all logs` link ke `/logs`; tabel grid 8 kolom (`Time`, `Type`, `Model`+provider name, `Latency`, `Tokens`, `IP`, `Virtual key`, `Rule`) 44px rows; stacked cards phone; O32 total untuk `Page X of Y`; empty `No requests yet` / `Send a request with a virtual key and it will appear here.`; error `Could not load recent requests.` + Retry; skeleton 104px cards + 5 rows; pagination footer 52px.
- Done when: `bun run build` sukses; `go test ./internal/console/ -run UI` hijau (label `Last 24 hours · updated`, `View all logs`, `Newest first · 10 per page`, `No data for yesterday` ada di bundle); `./scripts/ui-parity-check.sh` exit 0.
- Proof: `cd internal/console/ui && bun run build && cd - && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/pages/Dashboard.tsx`, `internal/console/ui_test.go`, `scripts/ui-parity-check.sh`
- Depends on: DA5. Size: L.

### DA7: UI — Logs rebuild sesuai Straye

- Does: `Logs.tsx`: header `Logs` + caption `N requests · <range>` (O32) + phone top bar 56px + Refresh; filter bar Straye (`All statuses`, Time range dengan Calendar icon, custom range `From`/`To` + Apply + validasi, `Reset` ghost dengan X); tabel grid 7 kolom (`Time`, `Type`, `Model`+provider name, `Latency`, `Tokens`, `IP`, `Status`) 44px rows; stacked cards phone; detail sheet 420px kanan (bottom sheet phone) dengan `Request at <time>`, Status, Type, Model, Provider (nama), Routing rule, Latency (`1.2 s (TTFT N ms)`), Tokens + `(input · output)`, IP, Virtual key (nama), Error code, Attempts, User agent, Started at, Request id + Copy; empty states (`No requests in this time range.` / `No requests yet.`), error `Could not load logs.` + Retry; pagination 52px dengan O32 total.
- Done when: `bun run build` sukses; `go test ./internal/console/ -run UI` hijau (label `All statuses`, `Choose a start date on or before the end date.`, `Copied`, `TTFT` ada di bundle); `./scripts/ui-parity-check.sh` exit 0.
- Proof: `cd internal/console/ui && bun run build && cd - && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/pages/Logs.tsx`, `internal/console/ui_test.go`, `scripts/ui-parity-check.sh`
- Depends on: DA5. Size: L.

### DA8: e2e + harness + docs final

- Does: `test/e2e/e2e_test.go` (assert log row memuat `client_ip`, `ttft_ms`, `provider_name`; O12 field baru; O32); `.verify/drives/f5-logs.sh` (assert `client_ip`/`ttft_ms`/`provider_name`/`virtual_key_name`/`rule_identifier` ada pada row F3, O32 default/window/422); `.verify/drives/f6-dashboard.sh` (assert O12 field baru + label bundle baru); `.verify/features/f5-logs.md` dan `f6-dashboard.md` diperbarui (hapus gotcha `user_agent`, catat stream flag gap); `.verify/drives/f0-page.sh` label Dashboard/Logs baru.
- Done when: semua command proof exit 0 dan output tercatat di commit message.
- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh`
- Touches: `test/e2e/e2e_test.go`, `.verify/drives/f5-logs.sh`, `.verify/drives/f6-dashboard.sh`, `.verify/drives/f0-page.sh`, `.verify/features/f5-logs.md`, `.verify/features/f6-dashboard.md`, `docs/architecture/ui-system.md`, `tasks/todo.md`
- Depends on: DA4, DA6, DA7. Size: M.

**Checkpoint CP-DA (final)** — setelah DA8: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh`; update `tasks/todo.md`.

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| DA1 schema v7 + migrasi v6→v7 | M | none | `go test ./internal/platform/ && ./scripts/data-check.sh` |
| DA2 Usage Log enrichment + SummaryWindow + Count | M | DA1 | `go test ./internal/usagelog/` |
| DA3 Proxy client IP + TTFT + user agent | M | DA2 | `go test ./internal/proxy/` |
| DA4 Console enrichment + O12 + O32 | M | DA2 | `go test ./internal/console/` |
| DA5 UI shared components + format + types | M | DA4 | `cd internal/console/ui && bun run build` |
| DA6 Dashboard rebuild | L | DA5 | `go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` |
| DA7 Logs rebuild | L | DA5 | `go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` |
| DA8 e2e + harness + docs final | M | DA4, DA6, DA7 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` |

## Routing v8 (2026-12-27) — Remediasi seluruh temuan audit codebase

Restated request: seluruh temuan audit (kritis, tinggi, sedang, ringan) ditutup dengan perubahan yang dibuktikan check otomatis, dan repo tetap hijau di setiap unit. Nomor temuan merujuk laporan audit sesi (bagian 1.1–6).

Primary skill: `se-test-first` (setiap unit dimulai dari check yang merah tanpa perubahan), lalu `se-implement-in-slices`. Tidak ada perubahan kontrak publik `/v1` atau skema DB, sehingga `se-write-spec`/`se-deprecate-and-migrate` tidak terpicu. Perubahan pesan error console tidak mengubah bentuk amplop (`code`, `type`, `status` tetap), hanya isi `message`.

Pendekatan: urutkan risiko lebih dulu — database/keamanan data → kebenaran proxy → kebocoran memori → N+1 → dead code → DRY/refactor UI → docs/gate final. Setiap unit = satu commit; check merah menghentikan urutan (tidak dicatat lalu dilewati). Checkpoint menjalankan `scripts/verify.sh` penuh termasuk smoke.

### Asumsi dan pertanyaan terbuka (minta persetujuan sebelum A5/A16)

| # | Asumsi / pertanyaan | Dampak bila salah |
|---|---|---|
| P1 | A5 memilih opsi (a): tambah `GET /admin/api/me` untuk mengisi email di menu akun (sesuai `docs/design/ia.md`: account menu menampilkan email). Perlu persetujuan karena menambah satu operasi admin. | Bila owner menolak operasi baru: hapus `rememberAdminEmail`/`SESSION_KEY` dan tampilkan "Admin" secara eksplisit; update `ui-system.md`. |
| P2 | A16 mempertahankan tipe Published Language di `pkg/openaiapi/types.go` (`Completion`, `Chunk`, `Choice`, `Message`) karena `pkg/openaiapi` adalah kontrak publik yang didokumentasikan di contracts.md (dipakai test round-trip). Hanya `ErrQueueFull`, `FormatID`, `Dropped`, `Summary`, `LastReloadError`, `WithCooldown`, `var _ = http.MethodGet` yang dihapus. | Bila owner ingin `pkg/openaiapi` dipangkas, hapus juga tipe tersebut dan test-nya. |
| P3 | A16 mempertahankan `registryError.Unwrap` dan `CostUSD.UnmarshalJSON`? Tidak: keduanya dihapus bila tidak ada pemanggil (controller mengubah test yang relevan). | Bila ada kebutuhan JSON round-trip `ModelView` di masa depan, kembalikan `UnmarshalJSON`. |
| P4 | A8 menambah eviction cache `access.Store.policies` bila >1024 entri (LRU sederhana) — bukan TTL berbasis waktu agar tidak mengubah semantik invalidation yang sudah diuji. | Bila tidak diinginkan, cukup dokumentasikan batasnya di `docs/architecture/data.md`. |

### Dependency graph

```mermaid
flowchart TD
  A1[A1 pragma per koneksi] --> CP1[CP-A1]
  A2[A2 stream non-200 relay] --> CP1
  A3[A3 hapus ModelPairs mati] --> CP1
  A4[A4 pesan error console] --> CP1
  A5[A5 email admin menu akun]
  A6[A6 rate limiter eviction]
  A7[A7 failover/probe weights prune]
  A8[A8 idle timer + UI cursors]
  A9[A9 ListProviders 1 query] --> A10[A10 listVirtualKeys lookup 1x]
  A10 --> A11[A11 ListUsers/ListRules 1 query]
  A11 --> A12[A12 lookup model + batch nama key]
  A12 --> A13[A13 ProviderModelRefs sekali/cache]
  A13 --> A14[A14 RoutingSnapshot sekali]
  A14 --> CP2[CP-A2]
  A6 --> A15[A15 proxy request helper]
  A7 --> A15
  A15 --> A16[A16 dead code + simplify backend]
  A8 --> A17[A17 dead code frontend]
  A16 --> A18[A18 console handler helpers]
  A18 --> A19[A19 platform/registry helpers]
  A17 --> A20[A20 UI shared helpers + DRY]
  A20 --> A21[A21 pecah halaman besar]
  A19 --> CP3[CP-A3]
  A21 --> CP3
  CP3 --> A22[A22 docs + bundle + gate final]
  A22 --> CP4[CP-A4 final]
```

Paralel aman: A5, A6, A7, A8 (state proxy/UI), A17 (dead code UI). Harus berurutan: A1 → semua yang menyentuh `platform.DB`; A9 → A10 → A12 → A13 → A14 (jalur baca registry/console/proxy); A16 → A18 → A19 (refactor backend).

### Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP-A1 | A4 | `make verify` + `go test -race ./...` |
| CP-A2 | A14 | `make verify && ./scripts/verify.sh` |
| CP-A3 | A21 | `(cd internal/console/ui && bun run build) && make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` |
| CP-A4 | A22 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...` |

### Units

### A1: Platform — pragma SQLite berlaku di setiap koneksi pool (temuan 1.1, KRITIS)

- Does: `internal/platform/platform.go` `Open` membuka SQLite lewat DSN modernc.org/sqlite ber-`_pragma` (`busy_timeout(5000)`, `foreign_keys(1)`, `journal_mode(WAL)`, `synchronous(NORMAL)`) sehingga setiap koneksi baru pool menerapkannya; path di-encode sebagai URI `file:` (`url.URL{Scheme:"file", Path:...}`) agar path relatif/berspasi tetap benar. `prepare()` dipertahankan hanya untuk hal yang memang database-wide atau digantikan DSN.
- Done when: test baru `TestPragmasApplyToEveryPoolConnection` membuka 4 `db.Conn` paralel (memaksa 4 koneksi), keempatnya melaporkan `PRAGMA foreign_keys = 1` dan `PRAGMA busy_timeout = 5000`; test lama (`TestPragmasV2`, `TestOpenAppliesSchemaV3`, `TestOpenIdempotent`, semua `TestMigrate*`, `TestSchemaMatchesDesign`) hijau; `./scripts/data-check.sh` hijau.
- Proof: `go test ./internal/platform/ && go test -race ./internal/platform/ && ./scripts/data-check.sh`
- Touches: `internal/platform/platform.go`, `internal/platform/platform_test.go`
- Depends on: none. Size: S.

### A2: Proxy — stream non-retryable non-200 di-relay apa adanya (temuan 1.2, TINGGI)

- Does: `internal/proxy/stream.go` `forwardStream`/`openStream` tidak membuka `SendStreamWriter` untuk upstream non-200; body upstream dibaca (dibatasi `maxBodyBytes`), status, `Content-Type` dan body diteruskan seperti jalur non-stream, `st.status`/`st.errCode` diisi dari status (`codeForStatus`), `submitLog` dipanggil sekali. Failover pre-first-byte untuk 401/429/5xx/transport error tidak berubah.
- Done when: test baru `TestSSENonRetryable400Relayed` (upstream stream menjawab 400 + body JSON error) melihat client menerima status 400 dan body upstream, serta log row `status=400`, `error_code=invalid_request`; test baru `TestSSETarget400RelayedWithoutFallback` melihat fallback tidak dipanggil; semua test `internal/proxy/` hijau.
- Proof: `go test ./internal/proxy/ -run 'SSE|Routing' && go test ./internal/proxy/`
- Touches: `internal/proxy/stream.go`, `internal/proxy/stream_test.go`, `internal/proxy/routing_test.go`
- Depends on: none. Size: S.

### A3: Proxy/Access — hapus jalur scope `ModelPairs` yang tidak pernah diisi (temuan 1.3)

- Does: `internal/access/virtual_keys.go` menghapus `ModelPairs` dari `VirtualKeyScope`, `loadVirtualKeyPolicy`, `clonePolicy`; `internal/proxy/virtual_keys.go` `scopeDecision` hanya menilai grant lewat `grantedProviderModels`; pindahkan/pertahankan `ModelPair` hanya di paket yang benar-benar memakainya. Perilaku scope tidak berubah.
- Done when: `go test ./internal/access/ ./internal/proxy/` hijau; `grep -rn "ModelPairs" internal` = 0 hasil; `TestVirtualKeyScopeChat`, `TestVirtualKeyScopeRestrictsProviders`, `TestVirtualKeyScopedModelsEndpoint` tetap lulus.
- Proof: `go test ./internal/access/ ./internal/proxy/ && ! grep -rn "ModelPairs" internal --include='*.go'`
- Touches: `internal/access/virtual_keys.go`, `internal/proxy/virtual_keys.go`
- Depends on: none. Size: S.

### A4: Console — pesan error validasi tanpa prefix sentinel internal (temuan 1.4)

- Does: `internal/console/handlers.go` `failAccess`/`failRegistry`/`failUsage` membuang prefix sentinel (`access: validation failed: `, `registry: validation failed: `, `usagelog: validation failed: `) lewat helper `cleanErrMessage(err)` sehingga `error.message` hanya berisi pesan pengguna; `ErrConflict` Registry tidak lagi memberi pesan "nama provider atau connection secret sudah ada" untuk konflik routing rule/model (pesan per resource atau pesan umum). Kode dan status HTTP tidak berubah.
- Done when: test baru `TestConsoleErrorMessagesClean`: `POST /admin/api/virtual-keys` body invalid → 422 `validation_failed`, `message` tidak mengandung `"validation failed:"`; `POST /admin/api/routing-rules` identifier duplikat → 409 `conflict`, `message` tidak mengandung `"provider"`/`"connection secret"`; semua test `internal/console/` dan `test/e2e/` hijau.
- Proof: `go test ./internal/console/ ./test/e2e/`
- Touches: `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: none. Size: S.

### A5: UI/Console — email admin tampil di menu akun (temuan 1.5)

- Does (default P1-a): tambah `GET /admin/api/me` di `internal/console` yang mengembalikan `{"id": int64, "email": string}` untuk sesi admin valid (401 `unauthorized_admin` tanpa sesi); `internal/console/ui/src/lib/auth.tsx` memanggil `/me` di `refresh()` dan menghapus `SESSION_KEY`/`rememberAdminEmail`/`clearAdminEmail`; `AppShell.AccountMenu` menampilkan email dari response. Bila opsi (b) dipilih: hapus jalur `sessionStorage` dan tampilkan "Admin" secara eksplisit, update `docs/architecture/ui-system.md`.
- Done when: `go test ./internal/console/ -run 'TestMeEndpoint'` hijau (200 + email dengan sesi, 401 tanpa sesi); `cd internal/console/ui && bun run build` sukses; `go test ./internal/console/ -run UI` hijau.
- Proof: `go test ./internal/console/ && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI`
- Touches: `internal/console/console.go`, `internal/console/handlers.go`, `internal/console/console_test.go`, `internal/console/ui/src/lib/auth.tsx`, `internal/console/static/` (build)
- Depends on: none. Size: S.

### A6: Proxy — rate limiter tidak menahan state per key selamanya (temuan 2.1)

- Does: `internal/proxy/virtual_keys.go` `rateLimiter` menyimpan `lastUsed time.Time` per key; `take`/`addTokens` memperbaruinya; entri yang tidak aktif lebih dari jendela terpanjang (`30d`) dihapus. Tidak mengubah semantik fixed window yang sudah diuji.
- Done when: test baru `TestRateLimiterEvictsIdleKeys` (dengan `rl.now` palsu: pakai key 1..3, majukan 31 hari, panggil `take` untuk key 4, `len(rl.windows)` tidak memuat key 1..3); `TestVirtualKeyRateLimitRequests`, `TestVirtualKeyRateLimitIPs`, `TestVirtualKeyRateLimitTokens`, `TestVirtualKeyRateLimitWindowReset` hijau.
- Proof: `go test ./internal/proxy/ -run 'RateLimit'`
- Touches: `internal/proxy/virtual_keys.go`, `internal/proxy/virtual_keys_test.go`
- Depends on: none. Size: S.

### A7: Proxy/Registry — `failover.weights` dan `probeWeights` tidak tumbuh permanen (temuan 2.2)

- Does: `internal/proxy/failover.go` `order` memangkas `f.weights` untuk id yang tidak ada di `conns` saat `len(f.weights) > len(conns)`; `internal/registry/probe.go` `pickWeighted` memangkas `s.probeWeights` id yang tidak ada di `conns` (dan `Invalidate` tidak perlu menyentuh state proxy). Distribusi weighted round-robin tidak berubah.
- Done when: test baru `TestFailoverPrunesWeightsForRemovedConnections` (order dengan connection 1,2 lalu 1,3 → id 2 tidak ada di `f.weights`, distribusi weight tetap benar) dan `TestProbeWeightsPruned`; `TestWeightedSelection`, `TestRoundRobin`, `TestCooldownSkipsFailedConnection`, `TestProbeModelWeightedPick` hijau.
- Proof: `go test ./internal/proxy/ ./internal/registry/`
- Touches: `internal/proxy/failover.go`, `internal/proxy/proxy_test.go`, `internal/registry/probe.go`, `internal/registry/registry_test.go`
- Depends on: none. Size: S.

### A8: Proxy/UI — timer idle stream hanya untuk stream aktif; cursor UI dibatasi; cache policy dibatasi (temuan 2.3, 2.4, 2.5)

- Does: `internal/proxy/stream.go`: `time.AfterFunc` idle dibuat di dalam `SendStreamWriter` setelah `resp` didapat dengan `defer timer.Stop()` (bukan sebelum `openStream`). `internal/console/ui/src/pages/Dashboard.tsx` dan `Logs.tsx`: `cursors.current.length = next + 1` saat navigasi mundur, reset saat filter/pageSize/refresh berubah. `internal/access/virtual_keys.go`: cache `policies` dibatasi 1024 entri dengan eviction entri tertua (aturan P4).
- Done when: `go test ./internal/proxy/ -run SSE` hijau; test baru `TestVirtualKeyPolicyCacheBounded` (1025 key → `len(policies) <= 1024`); `(cd internal/console/ui && bun run build)` sukses; `go test ./internal/console/ -run UI` hijau.
- Proof: `go test ./internal/proxy/ -run SSE && go test ./internal/access/ && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI`
- Touches: `internal/proxy/stream.go`, `internal/proxy/stream_test.go`, `internal/access/virtual_keys.go`, `internal/access/access_test.go`, `internal/console/ui/src/pages/Dashboard.tsx`, `internal/console/ui/src/pages/Logs.tsx`, `internal/console/static/` (build)
- Depends on: none. Size: M.

### A9: Registry — `ListProviders` satu query JOIN (temuan 3.1 bagian registry)

- Does: `internal/registry/registry.go` `ListProviders` mengganti `SELECT id` + N×`GetProvider` (1+2N query) dengan 2 query: `SELECT id, name, base_url, enabled FROM providers ORDER BY id` dan `SELECT id, provider_id, api_key_prefix, enabled, weight FROM connections ORDER BY provider_id, id`, lalu group per provider.
- Done when: test baru `TestListProvidersMatchesGetProvider` (≥2 provider, masing-masing beberapa connection, urutan stabil, `Connections` tidak nil) hijau; test lama `internal/registry/` hijau; `s.GetProvider(ctx, id)` tidak lagi muncul di dalam body `ListProviders`.
- Proof: `go test ./internal/registry/`
- Touches: `internal/registry/registry.go`, `internal/registry/registry_test.go`
- Depends on: none. Size: S.

### A10: Console — `listVirtualKeys` memuat data referensi sekali per request (temuan 3.1 bagian console)

- Does: `internal/console/virtual_keys.go` mengekstrak `newVirtualKeyLookup(ctx)` yang memuat `providerNames`, `refByID`, `ruleNames` sekali; `buildVirtualKeyView` menerima lookup tersebut (bukan memanggil `Registry.ListProviders`/`ProviderModelRefs`/`RoutingSnapshot` per baris); `listVirtualKeys` dan `getVirtualKey` membuat lookup sekali per request.
- Done when: test baru `TestListVirtualKeysResolvesNames` (≥2 key dengan provider/model/rule berbeda) melihat semua nama ter-resolve; `go test ./internal/console/ -run VirtualKey` hijau; grep di `buildVirtualKeyView` menemukan 0 pemanggilan `ListProviders`/`ProviderModelRefs`/`RoutingSnapshot`.
- Proof: `go test ./internal/console/ -run 'VirtualKey' && ! grep -nE 'Registry\.(ListProviders|ProviderModelRefs|RoutingSnapshot)' internal/console/virtual_keys.go`
- Touches: `internal/console/virtual_keys.go`, `internal/console/virtual_keys_test.go`
- Depends on: A9. Size: S.

### A11: Access/Registry — `ListUsers` dan `ListRules` satu query (temuan 3.2, 3.3)

- Does: `internal/access/access.go` `ListUsers` → satu `SELECT ... FROM users ORDER BY id`; `internal/registry/routing.go` `ListRules` → satu query halaman `routing_rules` + satu query `routing_rule_hops` untuk id halaman, dikelompokkan di Go dengan helper yang sama dengan `GetRule`.
- Done when: test baru `TestListUsersMatchesGetUser` dan `TestListRulesMatchesGetRule` hijau; semua test `internal/access/` dan `internal/registry/` hijau; tidak ada `GetUser` di dalam loop `ListUsers` dan tidak ada `GetRule` di dalam loop `ListRules`.
- Proof: `go test ./internal/access/ ./internal/registry/`
- Touches: `internal/access/access.go`, `internal/access/access_test.go`, `internal/registry/routing.go`, `internal/registry/routing_test.go`
- Depends on: A9. Size: S.

### A12: Console/Access/Registry — lookup model langsung dan batch nama virtual key (temuan 3.4, 3.7)

- Does: `internal/registry/models.go` menambah `FindModelID(ctx, providerID, model) (int64, error)` (`SELECT id FROM provider_models WHERE provider_id = ? AND model = ? COLLATE NOCASE`, `ErrModelNotFound` bila tidak ada); `internal/console/virtual_keys.go` `findProviderModelID` memakainya (bukan loop `ListModels` per halaman 100); `internal/access/virtual_keys.go` menambah `VirtualKeyNames(ctx, ids []int64) (map[int64]string, error)` (satu query `WHERE id IN (...)`); `internal/console/logs.go` `newLogNameResolver` memakainya (bukan `GetVirtualKey` per key).
- Done when: test baru `TestVirtualKeyCreateModelBeyondFirst100` (provider dengan 105 model, grant model ke-105 → 201) dan `TestVirtualKeyNamesBatch` (id valid atau missing → map benar, id hilang diabaikan); `TestLogEnrichmentAndDashboardMetrics` dan semua test `internal/console/` hijau; `go test ./internal/access/ ./internal/registry/` hijau.
- Proof: `go test ./internal/access/ ./internal/registry/ ./internal/console/`
- Touches: `internal/registry/models.go`, `internal/access/virtual_keys.go`, `internal/console/virtual_keys.go`, `internal/console/logs.go`, test terkait
- Depends on: A11. Size: M.

### A13: Proxy/Registry — `ProviderModelRefs` sekali per request dan/atau cache generation (temuan 3.5)

- Does: `internal/proxy/virtual_keys.go`: `grantedProviderModels` menerima `refs []registry.ModelRef` yang diambil sekali per request di `Handler`/`ModelsHandler` (diteruskan ke `scopeDecision` dan `scopedModelIDs`), sehingga satu request chat tidak memicu query `provider_models` penuh berulang. Opsional: cache `ModelRefsSnapshot` di registry dengan invalidasi di `Invalidate()` (generation yang sama).
- Done when: `go test ./internal/proxy/ ./internal/registry/` hijau; grep menunjukkan `ProviderModelRefs()` dipanggil di handler maksimal 1× per request; test `TestModelsEndpoint*` dan semua `TestVirtualKeyScope*` hijau.
- Proof: `go test ./internal/proxy/ ./internal/registry/`
- Touches: `internal/proxy/handler.go`, `internal/proxy/virtual_keys.go`, `internal/proxy/models_test.go`, `internal/proxy/virtual_keys_test.go`, `internal/registry/models.go` (bila cache)
- Depends on: A12. Size: M.

### A14: Proxy/Registry — `RoutingSnapshot` dibaca sekali per request (temuan 3.6)

- Does: `internal/proxy/handler.go` `Handler` mengambil `rules, _ := p.registry.RoutingSnapshot()` sekali dan meneruskannya ke `candidates` dan `scopeDecision`; `internal/proxy/virtual_keys.go` `scopeDecision`/`scopedModelIDs` tidak memanggil `RoutingSnapshot()` lagi. Signature internal berubah, publik tidak.
- Done when: `go test ./internal/proxy/` hijau (termasuk semua `TestRouting*`); `grep -n "RoutingSnapshot()" internal/proxy/virtual_keys.go` = 0 hasil.
- Proof: `go test ./internal/proxy/ ./internal/registry/ && ! grep -n "RoutingSnapshot()" internal/proxy/virtual_keys.go`
- Touches: `internal/proxy/handler.go`, `internal/proxy/virtual_keys.go`
- Depends on: A13. Size: S.

### A15: Proxy — helper request upstream bersama dan simplifikasi auth (temuan 4.5, 5.5)

- Does: ekstrak `buildUpstreamRequest(ctx, st, body, cand, stream bool)` di `internal/proxy` yang dipakai `attempt` (`handler.go:386`) dan `streamAttempt` (`stream.go:158`) untuk URL `/chat/completions`, `rewriteModel`, header `Authorization`/`Content-Type`/`User-Agent`/`X-Request-Id` dan `Accept` khusus stream; hapus wrapper `Proxy.authenticate` (`handler.go:331-334`) dan kembalikan `authenticateFor` menjadi `(access.Principal, bool)` karena status tidak pernah dipakai pemanggil.
- Done when: `go vet ./...` hijau; `go test ./internal/proxy/` hijau; blok set header upstream hanya ada di satu fungsi (grep `Authorization", "Bearer "` satu lokasi di paket proxy non-test).
- Proof: `go vet ./... && go test ./internal/proxy/`
- Touches: `internal/proxy/handler.go`, `internal/proxy/stream.go`
- Depends on: A7. Size: S.

### A16: Backend — hapus dead code dan simplify (temuan 5.4, 5.5, 5.6, 5.7, 6)

- Does: hapus `usagelog.ErrQueueFull`, `usagelog.FormatID`, `usagelog.Store.Dropped`, `usagelog.Store.Summary` (ubah test `internal/usagelog/usagelog_test.go` ke `SummaryWindow`), `registry.Store.LastReloadError` (ubah test `internal/registry/registry_test.go` untuk assert error reload lewat `lastErr`? atau pertahankan dengan alasan; keputusan: hapus dan test memverifikasi snapshot tetap memakai data lama tanpa helper), `CostUSD.UnmarshalJSON`, `registryError.Unwrap`, `var _ = http.MethodGet` + import `net/http` di `internal/console/virtual_keys.go`, `WithCooldown` (`internal/proxy/handler.go:54-60`), `type UI struct{}`/`ui()` di `internal/console/pages.go` → fungsi langsung; hapus `onClick` mati pada tombol `Refresh models` yang `disabled` di `Providers.tsx:838-846` (atau buat tombol aktif dengan toast info — pilih: hapus `onClick` agar tidak ada cabang mati). Tipe `pkg/openaiapi` dipertahankan sesuai P2.
- Done when: `go vet ./...` hijau; `go test ./...` hijau; grep simbol terhapus = 0 hasil; `(cd internal/console/ui && bun run build)` sukses; `go test ./internal/console/ -run UI` hijau.
- Proof: `go vet ./... && go test ./... && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI`
- Touches: `internal/usagelog/usagelog.go`, `internal/usagelog/usagelog_test.go`, `internal/registry/registry.go`, `internal/registry/registry_test.go`, `internal/registry/models.go`, `internal/console/virtual_keys.go`, `internal/proxy/handler.go`, `internal/console/pages.go`, `internal/console/ui/src/pages/Providers.tsx`, `internal/console/static/` (build)
- Depends on: A15. Size: M.

### A17: Frontend — hapus dead code (temuan 6)

- Does: hapus `MoreIcon` (`AppShell.tsx:273`), `formatResetPeriod` (`format.ts:147`), tipe `UserRow`, `APIKeyView`, `IssuedAPIKey`, `VirtualKeyScopeInput`, `VirtualKeyLimitsInput` (`types.ts`), komponen `card.tsx`, `table.tsx`, `separator.tsx` (0 import), `Tooltip`/`TooltipTrigger`/`TooltipContent` dan `TooltipProvider` di `App.tsx` bila tidak dipakai, `AlertDialogTrigger`/`DialogTrigger` export bila tidak dipakai, varian `Badge` `warning`/`outline` dan `Button` size `lg` yang 0 pemakaian. Perbarui `docs/architecture/ui-system.md` tabel komponen shadcn agar sesuai kenyataan. `rememberAdminEmail` ditangani A5.
- Done when: `(cd internal/console/ui && bun run build)` sukses (tsconfig `noUnusedLocals`); grep simbol terhapus = 0; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/layouts/AppShell.tsx`, `internal/console/ui/src/lib/format.ts`, `internal/console/ui/src/lib/types.ts`, `internal/console/ui/src/App.tsx`, `internal/console/ui/src/components/ui/{card,table,separator,tooltip,alert-dialog,dialog,badge,button}.tsx`, `internal/console/static/` (build)
- Depends on: A8. Size: M.

### A18: Console backend — helper routing bersama (temuan 4.1, 5.2)

- Does: tambah helper di `internal/console` (mis. `helpers.go`): `parsePageQuery(c)` (default `page=1`, `page_size=10`, validasi 1..100 dengan pesan sama), `parseIDParam(raw, label)` (`sum` 422 `"id ... tidak valid"`), `decodeBodyOrFail`, `notFound(c)`; refactor `handleRoutingRules` (`handlers.go:247-345`), `handleProviderModels` (`handlers.go:471-546`) dan `listVirtualKeys` (`virtual_keys.go:129-159`) memakainya. Perilaku dan kode error tidak berubah.
- Done when: test baru `TestParsePageQuery` (tabel valid/invalid: `page=0`, `page_size=0`, `page_size=101`, `page=abc`) hijau; semua test `internal/console/` hijau; tiga handler tidak lagi mendefinisikan parsing page/page_size sendiri (grep `c.Query("page_size")` = 1 lokasi di produksi).
- Proof: `go test ./internal/console/`
- Touches: `internal/console/helpers.go` (baru), `internal/console/handlers.go`, `internal/console/virtual_keys.go`, `internal/console/console_test.go`
- Depends on: A16. Size: M.

### A19: Platform/Access/Registry — helper bersama `IsUniqueViolation`, `TSLayout`, `SaveProvider` terpecah (temuan 4.6, 4.7, 5.1)

- Does: pindahkan deteksi unique ke `internal/platform` `IsUniqueViolation(err)` (dipakai `internal/access` dan `internal/registry`, hapus `isUnique`/`isUniqueViolation` lokal); ekspor `platform.TSLayout`, `platform.FormatTS(t)`, `platform.ParseTS(s)` dan pakai di `access`, `registry`, `usagelog` (hapus `tsLayout`/`nowTS`/`formatTS` duplikat); pecah `registry.SaveProvider` (`internal/registry/registry.go:212-390`) dengan helper `applyConnections(tx, providerID, conns, ts)` dan persatukan cabang update connection (tanpa mengubah perilaku, `secret_enc` tetap di-set setelah id didapat).
- Done when: test baru `TestIsUniqueViolation` dan `TestFormatParseTSRoundTrip` hijau; test lama `internal/access/`, `internal/registry/`, `internal/usagelog/`, `internal/platform/` hijau; `SaveProvider` memakai helper dan jumlah baris fungsi turun (catat angka di commit).
- Proof: `go test ./internal/platform/ ./internal/access/ ./internal/registry/ ./internal/usagelog/`
- Touches: `internal/platform/platform.go`, `internal/platform/platform_test.go`, `internal/access/access.go`, `internal/registry/registry.go`, `internal/usagelog/usagelog.go`
- Depends on: A18. Size: M.

### A20: UI — shared helpers dan DRY (temuan 4.2, 4.3, 4.4, 4.5, 4.8, 4.9, 4.10, 4.12)

- Does: (a) `components/ui/inline-error.tsx` menggantikan `InlineError` di `Providers.tsx:74` dan `VirtualKeys.tsx:68` serta blok error inline serupa di `RoutingRules.tsx`; (b) `lib/logs.ts` berisi `rowTokens` dan `interface LogsPage` (dipakai `Dashboard.tsx` dan `Logs.tsx`); (c) hook `useProbe` di `lib/probe.ts` untuk `Providers.runProbe`, `RoutingRules.runProbe`, `RoutingRules.probeHop`; (d) gabungkan `probeReason`/`hopProbeReason` menjadi satu fungsi (input `{http_status,error_code,message}`); (e) `hostOf`/`providerHint` → satu helper di `lib/format.ts`; (f) `PAGE_SIZE = 10` di `lib/constants.ts` (dipakai 3 halaman); (g) `queryWindow` di `Logs.tsx` dihitung sekali per render (`useMemo`); (h) hapus import unused / `eslint-disable` dari `ScopeSelection` bila ada.
- Done when: `(cd internal/console/ui && bun run build)` sukses; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau; `grep -c "function InlineError" internal/console/ui/src` = 1 (hanya di komponen baru), `grep -c "function rowTokens" ...` = 1, `grep -c "function hostOf\|function providerHint" ...` = 1.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/components/ui/inline-error.tsx` (baru), `internal/console/ui/src/lib/logs.ts` (baru), `internal/console/ui/src/lib/probe.ts`, `internal/console/ui/src/lib/format.ts`, `internal/console/ui/src/lib/constants.ts` (baru), `internal/console/ui/src/pages/{Providers,RoutingRules,VirtualKeys,Dashboard,Logs}.tsx`, `internal/console/static/` (build)
- Depends on: A17. Size: M.

### A21: UI — pecah halaman besar menjadi komponen (temuan 5.3)

- Does: pecah `internal/console/ui/src/pages/Providers.tsx` (1718 baris) menjadi `ProviderDialog.tsx`, `KeyDialog.tsx`, `ModelDialog.tsx` dan section bila perlu; `RoutingRules.tsx` (1228 baris) → `RuleDialog.tsx`; `VirtualKeys.tsx` (1063 baris) → `VirtualKeyDialog.tsx` + `SecretBlock.tsx`. Tidak mengubah copy, label, `aria-label`, struktur visual, atau perilaku (semua string yang dicek `ui_test.go` dan `ui-parity-check.sh` tetap ada di file yang dicari script atau script diperbarui).
- Done when: `(cd internal/console/ui && bun run build)` sukses; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau; `wc -l` tiap file baru ≤ 700 baris (catat angka di commit).
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/pages/Providers.tsx`, `RoutingRules.tsx`, `VirtualKeys.tsx`, `internal/console/ui/src/pages/dialogs/*` (baru), `internal/console/static/` (build)
- Depends on: A20. Size: M.

### A22: Docs, bundle sinkron, dan gate final (temuan 1.5, 2.5, 4.12, 6)

- Does: perbarui `docs/architecture/ui-system.md` (daftar komponen shadcn sesuai pemakaian, halaman hasil pecahan), `docs/architecture/data.md`/`architecture.md` bila ada perubahan perilaku (batas cache policy), `tasks/todo.md`; jalankan `bun run build` terakhir agar `internal/console/static/` sinkron dengan `src`; jalankan semua gate.
- Done when: `make verify` exit 0, `./scripts/verify.sh` exit 0 (termasuk smoke F0–F8), `./scripts/ui-parity-check.sh` exit 0, `go test -race ./...` exit 0; tidak ada file terubah di luar daftar sentuh (`git status --short`).
- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...`
- Touches: `docs/architecture/ui-system.md`, `docs/architecture/architecture.md`, `docs/architecture/data.md`, `tasks/plan.md`, `tasks/todo.md`, `internal/console/static/` (build)
- Depends on: A19, A21. Size: M.

**Checkpoint CP-A4 (final)** — setelah A22: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh` + `go test -race ./...`; update `tasks/todo.md`.

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| A1 pragma per koneksi | S | none | `go test ./internal/platform/ && go test -race ./internal/platform/ && ./scripts/data-check.sh` |
| A2 stream non-200 relay | S | none | `go test ./internal/proxy/ -run 'SSE|Routing' && go test ./internal/proxy/` |
| A3 hapus ModelPairs mati | S | none | `go test ./internal/access/ ./internal/proxy/ && ! grep -rn "ModelPairs" internal --include='*.go'` |
| A4 pesan error console bersih | S | none | `go test ./internal/console/ ./test/e2e/` |
| A5 email admin di menu akun | S | none | `go test ./internal/console/ && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI` |
| A6 rate limiter eviction | S | none | `go test ./internal/proxy/ -run 'RateLimit'` |
| A7 failover/probe weights prune | S | none | `go test ./internal/proxy/ ./internal/registry/` |
| A8 idle timer + cursors + policy cache | M | none | `go test ./internal/proxy/ -run SSE && go test ./internal/access/ && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI` |
| A9 ListProviders 1 query | S | none | `go test ./internal/registry/` |
| A10 listVirtualKeys lookup sekali | S | A9 | `go test ./internal/console/ -run 'VirtualKey'` |
| A11 ListUsers/ListRules 1 query | S | A9 | `go test ./internal/access/ ./internal/registry/` |
| A12 lookup model langsung + batch nama key | M | A11 | `go test ./internal/access/ ./internal/registry/ ./internal/console/` |
| A13 ProviderModelRefs sekali/cache | M | A12 | `go test ./internal/proxy/ ./internal/registry/` |
| A14 RoutingSnapshot sekali | S | A13 | `go test ./internal/proxy/ ./internal/registry/` |
| A15 proxy request helper + auth | S | A7 | `go vet ./... && go test ./internal/proxy/` |
| A16 dead code + simplify backend | M | A15 | `go vet ./... && go test ./... && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI` |
| A17 dead code frontend | M | A8 | `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` |
| A18 console handler helpers | M | A16 | `go test ./internal/console/` |
| A19 platform/registry helpers + SaveProvider | M | A18 | `go test ./internal/platform/ ./internal/access/ ./internal/registry/ ./internal/usagelog/` |
| A20 shared helpers + DRY UI | M | A17 | `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` |
| A21 pecah halaman besar | M | A20 | `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh` |
| A22 docs + bundle + gate final | M | A19, A21 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...` |

## Routing v9 (2026-12-28) — Penutupan sisa temuan audit v8 (audit-verify 2026-12-27)

Restated request: seluruh temuan laporan audit codebase yang masih tersisa setelah v8 (temuan 4.11, paruh copy-on-write 3.6, sisa literal 4.7, helper 5.2 yang belum dibuat, sisa cabang 5.1, sisa komponen besar 5.3, sisa dead code A16 dan docs drift) ditutup dengan perubahan yang dibuktikan check otomatis, dan repo tetap hijau di setiap unit.

Bukti sisa (diverifikasi 2026-12-28 di HEAD 44d686c): 4.11 tidak disebut di `tasks/plan.md`/`tasks/todo.md` (0 hasil) sementara 3 `<table>` + 3 `role="table"` + 6 wrapper card identik masih ada; `Snapshot`/`RoutingSnapshot` masih `make`+`copy` per panggilan; literal `"2006-01-02T15:04:05.000Z"` masih 2× di luar const `TSLayout`; `helpers.go` hanya berisi `parsePageQuery`+`parseIDParam` dengan 16 string 404 dan 10 string body-JSON identik; `updateConnection` masih 4 `UPDATE connections`; `Providers.tsx` 1166 baris (>700); field `dropped`+`mu` di `usagelog.go` dan 2 dependency npm tak terpakai masih ada; `ProviderView` TS punya `created_at`/`updated_at` yang tidak dikirim backend; docs masih menyebut `ErrQueueFull`, `usagelog.Summary`, gap token yang sudah ada, dan "Models table ... no backend implementation yet".

Primary skill: `se-test-first` (tiap unit mulai dari check merah), lalu `se-implement-in-slices`. Tidak ada perubahan kontrak `/v1` atau skema DB; O7/O3 hanya penegasan teks read-only.

### Asumsi dan pertanyaan terbuka (minta persetujuan sebelum mulai A23)

| # | Asumsi / pertanyaan | Dampak bila salah |
|---|---|---|
| P1 | A26 (3.6 COW): `Snapshot()`/`RoutingSnapshot()` mengembalikan slice snapshot internal (tanpa salin per panggilan); pemanggil wajib menganggapnya read-only, reload mengganti slice (copy-on-write). `ProviderModelRefs()` tetap menyalin karena test `TestProviderModelRefsCacheInvalidated` mengunci kontrak mutation-safe. | Bila owner ingin semua pemanggil tetap dapat memutasi hasil, batalkan A26 dan dokumentasikan biaya salin per request di O3. |
| P2 | A33: `ProviderView.created_at`/`updated_at` di `types.ts` dihapus (backend O7 tidak pernah mengirimnya; UI tidak membacanya). Alternatif: tambahkan field ke backend + kontrak O7 (menambah operasi/field publik). | Bila owner ingin field itu ada, A33 jadi perubahan kontrak O7 (tambah field + docs + test). |
| P3 | A32: nama file baru `internal/console/ui/src/pages/sections/ProviderKeysSection.tsx` dan `ProviderModelsSection.tsx`; `scripts/ui-parity-check.sh` diubah agar ikut grep file section (pola sama seperti dialog). | Bila owner ingin nama lain/lokasi lain, ganti nama sebelum A32. |
| P4 | A34: ADR-5/ADR-11 hanya diberi anotasi koreksi (bukan menulis ulang keputusan); keputusan aslinya tetap. | Bila owner ingin ADR lama tidak disentuh sama sekali, A34 hanya memperbaiki ui-system.md, contracts.md, dan .verify/features. |
| P5 | Di luar cakupan (tidak ditandai laporan): `Logs.tsx` 728 baris (>700) tidak dipecah; `TooltipProvider` tetap dipertahankan (dipakai `App.tsx`). | Bila owner ingin Logs ikut dipecah, tambahkan unit setelah A32. |

### Dependency graph

```mermaid
flowchart TD
  A23[A23 shared native table markup] --> A24[A24 shared grid header + TableCard]
  A24 --> A25[A25 RuleDialog banner pakai InlineError]
  A25 --> CP1[CP-V9-1]
  A26[A26 snapshot COW tanpa copy] --> CP2[CP-V9-2]
  A27[A27 literal timestamp → FormatTS] --> CP2
  CP2 --> A28[A28 notFound helper 404]
  A28 --> A29[A29 decode body helper 400]
  A29 --> A30[A30 parseID helper + pesan model_id]
  A30 --> CP3[CP-V9-3]
  CP3 --> A31[A31 updateConnection satu jalur]
  A31 --> A32[A32 pecah Providers jadi section]
  A32 --> A33[A33 sisa dead code + deps + tipe]
  A33 --> A34[A34 docs sync + tick todo]
  A34 --> CP4[CP-V9-4 final]
```

Paralel aman: A26, A27, A31 (file berbeda). Harus berurutan: A23 → A24 (komponen bersama di `table.tsx`); A28 → A29 → A30 (semua menyentuh `helpers.go`/`handlers.go`); A32 setelah A24 (Providers.tsx sama); A34 terakhir.

### Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP-V9-1 | A25 | `make verify && go test -race ./...` |
| CP-V9-2 | A27 | `make verify && ./scripts/verify.sh` |
| CP-V9-3 | A30 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` |
| CP-V9-4 | A34 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...` |

### Units

### A23: UI — markup `<table>` native memakai komponen bersama (temuan 4.11 bagian 1)

- Does: tambah `internal/console/ui/src/components/ui/table.tsx` berisi `TableCard` (wrapper `overflow-hidden rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)]`), `Table`, `TableHead` (`<thead className="bg-[var(--color-muted)]">`) dan `TH` (kelas standar `text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--color-muted-foreground)]` + prop align/width/children); pakai di 2 tabel `Providers.tsx` (Configuration keys ~596, Models ~824) dan 1 tabel `RoutingRules.tsx` (~222) beserta wrapper card-nya. Tidak mengubah copy, label, `scope="col"`, `aria-label`, ukuran baris, atau urutan kolom.
- Done when: `grep -rn '<table' internal/console/ui/src/pages/*.tsx` = 0; `grep -rn '<thead className="bg-\[var(--color-muted)\]"' internal/console/ui/src/pages/*.tsx` = 0; `grep -rn 'overflow-hidden rounded-\[var(--radius-lg)\]' internal/console/ui/src/pages/Providers.tsx internal/console/ui/src/pages/RoutingRules.tsx` = 0; bundle build sukses; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau (string Providers tetap ada di file yang dicari script).
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -rn '<table' internal/console/ui/src/pages/*.tsx | wc -l)" -eq 0`
- Touches: `internal/console/ui/src/components/ui/table.tsx` (baru), `internal/console/ui/src/pages/Providers.tsx`, `internal/console/ui/src/pages/RoutingRules.tsx`, `internal/console/static/` (build)
- Depends on: none. Size: M.

### A24: UI — header grid `role="table"` dan wrapper card memakai komponen bersama (temuan 4.11 bagian 2)

- Does: tambah `GridTableHeader` (baris header `role="row"` berkelas `grid ... bg-[var(--color-muted)] px-4` dengan array kolom + align kanan untuk kolom numerik) di `table.tsx`; ganti baris header `role="table"` di `Dashboard.tsx` (~34), `Logs.tsx` (~572), `VirtualKeys.tsx` (~181) dan ganti 3 wrapper `overflow-hidden rounded-[var(--radius-lg)] ...` (Dashboard ~407, Logs ~565, VirtualKeys ~171) dengan `TableCard`. Markup sel/baris lain tidak berubah.
- Done when: `grep -rn 'bg-\[var(--color-muted)\] px-4' internal/console/ui/src/pages/*.tsx` = 0; `grep -rn 'overflow-hidden rounded-\[var(--radius-lg)\]' internal/console/ui/src/pages/*.tsx` = 0; build + UI tests + parity hijau.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -rn 'bg-\[var(--color-muted)\] px-4' internal/console/ui/src/pages/*.tsx | wc -l)" -eq 0 && test "$(grep -rn 'overflow-hidden rounded-\[var(--radius-lg)\]' internal/console/ui/src/pages/*.tsx | wc -l)" -eq 0`
- Touches: `internal/console/ui/src/components/ui/table.tsx`, `internal/console/ui/src/pages/Dashboard.tsx`, `internal/console/ui/src/pages/Logs.tsx`, `internal/console/ui/src/pages/VirtualKeys.tsx`, `internal/console/static/` (build)
- Depends on: A23. Size: M.

### A25: UI — banner error RuleDialog memakai `InlineError` (sisa temuan 4.2)

- Does: ganti blok `<div role="alert" className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] ...">{bannerError}</div>` di `internal/console/ui/src/pages/dialogs/RuleDialog.tsx` (~373-380) dengan `<InlineError message={bannerError} />` (komponen yang sama, kelas identik).
- Done when: `grep -c 'bg-\[var(--color-destructive-muted)\]' internal/console/ui/src/pages/dialogs/RuleDialog.tsx` = 0 dan `grep -c '<InlineError'` ≥ 1; build + UI tests + parity hijau.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -c 'bg-\[var(--color-destructive-muted)\]' internal/console/ui/src/pages/dialogs/RuleDialog.tsx)" -eq 0`
- Touches: `internal/console/ui/src/pages/dialogs/RuleDialog.tsx`, `internal/console/static/` (build)
- Depends on: A24. Size: XS.

### A26: Registry — snapshot immutable, tanpa salin per panggilan (sisa temuan 3.6)

- Does: `internal/registry/registry.go` `Snapshot()` dan `internal/registry/routing.go` `RoutingSnapshot()` mengembalikan slice `s.snapshot`/`s.routingSnapshot` langsung (tanpa `make`+`copy` per panggilan); reload tetap membangun slice baru lalu menukar pointer di bawah lock (copy-on-write). Perbarui teks `docs/architecture/contracts.md` O3: slice yang dikembalikan read-only dan dipakai bersama, pemanggil tidak boleh memutasi; reload mengganti slice. `ProviderModelRefs()` tidak diubah (tetap menyalin; test mutation-safety dipertahankan).
- Done when: test baru `TestSnapshotNoCopyPerCall` dan `TestRoutingSnapshotNoCopyPerCall`: dua panggilan dalam generasi sama berbagi backing array (`&snap1[0] == &snap2[0]`; untuk rule juga `&rules1[0].Hops[0] == &rules2[0].Hops[0]`), setelah `Invalidate()` backing array baru dan slice lama tetap berisi nilai lama; tidak ada `out := make([]Connection` / `out := make([]RoutingRule` di kedua fungsi; semua test registry/proxy/console hijau dan `go test -race ./internal/registry/` hijau.
- Proof: `go test ./internal/registry/ ./internal/proxy/ ./internal/console/ && go test -race ./internal/registry/ && ! grep -n 'out := make(\[\]Connection\|out := make(\[\]RoutingRule' internal/registry/registry.go internal/registry/routing.go`
- Touches: `internal/registry/registry.go`, `internal/registry/routing.go`, `internal/registry/registry_test.go`, `internal/registry/routing_test.go`, `docs/architecture/contracts.md`
- Depends on: none. Size: M.

### A27: Platform/UsageLog — literal layout timestamp tersisa pakai `platform.FormatTS` (sisa temuan 4.7)

- Does: ganti `time.Now().UTC().Format("2006-01-02T15:04:05.000Z")` di `internal/platform/platform.go:224` (`recordVersion`, pakai `FormatTS(...)`) dan di `internal/usagelog/usagelog.go:333` (`PurgeOnce` cutoff, pakai `platform.FormatTS(...)`) sehingga literal hanya ada di definisi `TSLayout`.
- Done when: literal `"2006-01-02T15:04:05.000Z"` muncul tepat 1× di Go non-test (const `TSLayout`); `go test ./internal/platform/ ./internal/usagelog/` hijau.
- Proof: `go test ./internal/platform/ ./internal/usagelog/ && test "$(grep -rn '"2006-01-02T15:04:05.000Z"' internal pkg cmd --include='*.go' | grep -v _test | wc -l)" -eq 1`
- Touches: `internal/platform/platform.go`, `internal/usagelog/usagelog.go`
- Depends on: none. Size: XS.

### A28: Console — helper `notFound(c)` menggantikan 16 respons 404 berulang (temuan 5.2 bagian 1)

- Does: tambah `func (k *Console) notFound(c fiber.Ctx) error` di `internal/console/helpers.go` yang mengembalikan `404 not_found "resource admin tidak dikenal"`; ganti 16 pemanggilan identik di `console.go` (1), `handlers.go` (12), `virtual_keys.go` (3).
- Done when: string `"resource admin tidak dikenal"` muncul 1× di Go non-test (hanya `helpers.go`); test baru `TestNotFoundHelper` (rute admin tak dikenal → 404 `not_found` dengan pesan sama) hijau; semua test console/e2e hijau.
- Proof: `go test ./internal/console/ ./test/e2e/ && test "$(grep -rn 'resource admin tidak dikenal' internal/console/*.go | grep -v _test | wc -l)" -eq 1`
- Touches: `internal/console/helpers.go`, `internal/console/console.go`, `internal/console/handlers.go`, `internal/console/virtual_keys.go`, `internal/console/console_test.go`
- Depends on: none (setelah CP-V9-2). Size: S.

### A29: Console — helper decode body menggantikan 10 penanganan body invalid (temuan 5.2 bagian 2)

- Does: tambah helper di `helpers.go` (mis. `decodeBodyOrFail(c, label, decode func([]byte) error)` untuk decoder registry/virtual key dan `bindBodyOrFail(c, dst, label)` untuk `c.Bind().Body`) yang memetakan body invalid ke `400 invalid_request` dengan teks pesan yang ada (`"body bukan JSON <label> yang valid"`, tanpa label bila kosong); ganti 10 blok di `handlers.go` (user, apikey, probe, routing rule ×2, provider, model ×2) dan `virtual_keys.go` (×2). Semua teks pesan per resource identik dengan sebelumnya.
- Done when: string `body bukan JSON` hanya ada di `helpers.go`; test baru `TestInvalidBodyMessages` memeriksa tiap resource (user, apikey generik, probe, routing rule, provider, model, virtual key) → 400 `invalid_request` dengan pesan persis lama; `c.Bind().Body` hanya dipanggil di `helpers.go`; semua test console/e2e hijau.
- Proof: `go test ./internal/console/ ./test/e2e/ && test "$(grep -rn 'body bukan JSON' internal/console/*.go | grep -v _test | wc -l)" -eq 1 && test "$(grep -rn 'c.Bind().Body' internal/console/*.go | grep -v _test | wc -l)" -eq 1`
- Touches: `internal/console/helpers.go`, `internal/console/handlers.go`, `internal/console/virtual_keys.go`, `internal/console/console_test.go`
- Depends on: A28. Size: S.

### A30: Console — helper parse ID untuk sisa 9 `strconv.ParseInt` + pesan `model_id` (temuan 5.2 bagian 3)

- Does: perluas `helpers.go` (mis. `parseIDMsg(raw, msg string)` atau `parseIDParam` dengan pesan eksplisit) agar 9 pemanggilan `strconv.ParseInt` di `handlers.go` (user_id ×2, id apikey, id provider ×4 — `PUT /providers/{id}` harus tetap menerima id 0 untuk create, id query user_id di logs) memakai helper dengan pesan persis seperti sekarang; pulihkan pesan `model_id tidak valid` (kini berubah jadi `id model tidak valid` sejak A18) lewat helper tersebut. `auth.go` (parse klaim token) tidak disentuh.
- Done when: `grep -c 'strconv.ParseInt'` di `handlers.go` dan `virtual_keys.go` = 0; test baru `TestParseIDHelpers` (non-angka/0/negatif untuk tiap pesan) hijau; test lama `PUT /admin/api/providers/0` (create), `/providers/abc/models`, `/routing-rules/abc`, `/virtual-keys/abc` tetap hijau; `go test ./internal/console/ ./test/e2e/` hijau.
- Proof: `go test ./internal/console/ ./test/e2e/ && test "$(grep -rn 'strconv.ParseInt' internal/console/handlers.go internal/console/virtual_keys.go | wc -l)" -eq 0`
- Touches: `internal/console/helpers.go`, `internal/console/handlers.go`, `internal/console/virtual_keys.go`, `internal/console/console_test.go`
- Depends on: A29. Size: S.

### A31: Registry — `updateConnection` satu jalur UPDATE dinamis (sisa temuan 5.1)

- Does: tulis ulang `updateConnection` (`internal/registry/registry.go:330-367`) agar membangun daftar `SET` dinamis (atau satu UPDATE metadata enabled/weight/updated_at + satu UPDATE secret hanya bila `APIKey != ""`), menghapus 4 cabang SQL yang nyaris identik; perilaku tersimpan (secret, fingerprint, prefix, enabled, weight, updated_at) tidak berubah.
- Done when: `updateConnection` memuat ≤2 `UPDATE connections`; test baru `TestUpdateConnectionCombinations` (tabel: APIKey kosong/isi × Weight nil/isi) memverifikasi weight dipertahankan/diubah, fingerprint secret dipertahankan/diubah, enabled berubah; semua test registry hijau dan `go tool cover` untuk `updateConnection` 100%.
- Proof: `go test ./internal/registry/ && test "$(sed -n '/^func (s \*Store) updateConnection/,/^}/p' internal/registry/registry.go | grep -c 'UPDATE connections')" -le 2`
- Touches: `internal/registry/registry.go`, `internal/registry/registry_test.go`
- Depends on: none (setelah CP-V9-3). Size: S.

### A32: UI — pecah `Providers.tsx` menjadi section ≤700 baris (sisa temuan 5.3)

- Does: pindahkan `<section aria-label="Configuration keys">` (~551-760) ke `internal/console/ui/src/pages/sections/ProviderKeysSection.tsx` dan `<section aria-label="Models">` (~761-1069) ke `ProviderModelsSection.tsx` dengan props/callback yang sama (selected, models*, probing, runProbe, dialog openers, delete targets) sehingga `Providers.tsx` ≤700 baris; perbarui `scripts/ui-parity-check.sh` agar ikut grep file section untuk string Providers (pola sama dengan dialog). Tidak mengubah copy, label, `aria-label`, struktur visual, atau perilaku.
- Done when: `wc -l internal/console/ui/src/pages/Providers.tsx` ≤ 700 dan tiap file baru ≤ 700 (catat angka di commit); build + UI tests + parity hijau; `./scripts/verify.sh` (smoke f0–f8) hijau.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(wc -l < internal/console/ui/src/pages/Providers.tsx)" -le 700`
- Touches: `internal/console/ui/src/pages/Providers.tsx`, `internal/console/ui/src/pages/sections/ProviderKeysSection.tsx` (baru), `internal/console/ui/src/pages/sections/ProviderModelsSection.tsx` (baru), `scripts/ui-parity-check.sh`, `internal/console/static/` (build)
- Depends on: A24 (dan A25). Size: M.

### A33: Sisa dead code — field `dropped`/`mu`, dependency npm tak terpakai, drift tipe `ProviderView` (sisa temuan 6/A16/A17)

- Does: hapus field `dropped` + `mu sync.Mutex` dan lock di `Submit` pada `internal/usagelog/usagelog.go` (yatim setelah `Store.Dropped()` dihapus di A16); hapus dependency `@radix-ui/react-separator` dan `@radix-ui/react-tabs` dari `internal/console/ui/package.json` + `bun.lock`; hapus `created_at`/`updated_at` dari `ProviderView` di `internal/console/ui/src/lib/types.ts` agar sama dengan `registry.ProviderView` (O7).
- Done when: tidak ada `dropped`/`s.mu` di `usagelog.go`; tidak ada `react-separator`/`react-tabs` di package.json/bun.lock; `ProviderView` TS punya 5 field (`id,name,base_url,enabled,connections`); `go test ./internal/usagelog/ ./internal/console/`, `go test -race ./internal/usagelog/`, `bun install --frozen-lockfile && bun run build`, `ui-parity-check.sh` hijau.
- Proof: `go test ./internal/usagelog/ ./internal/console/ && go test -race ./internal/usagelog/ && (cd internal/console/ui && bun install --frozen-lockfile && bun run build) && ! grep -q 'react-separator\|react-tabs' internal/console/ui/package.json internal/console/ui/bun.lock && ! grep -n 'dropped\|s\.mu' internal/usagelog/usagelog.go`
- Touches: `internal/usagelog/usagelog.go`, `internal/console/ui/package.json`, `internal/console/ui/bun.lock`, `internal/console/ui/src/lib/types.ts`, `internal/console/static/` (build)
- Depends on: A32 (hindari konflik build static). Size: S.

### A34: Docs sinkron dengan kode + tick todo v9 (docs drift v8/v9)

- Does: perbarui `docs/architecture/ui-system.md` (hapus klaim gap token `--opacity-muted/--opacity-disabled/--font-weight-*/fontFeature-numeric/--ease-linear/--text-body--letter-spacing` yang sudah ada di `globals.css`; perbaiki jumlah var `@theme` ke angka nyata; ganti `usagelog.Summary(ctx, from)` → `usagelog.SummaryWindow(ctx, from, to)`; ganti baris "Models table ... no backend implementation yet" menjadi implemented X1–X8), `docs/architecture/contracts.md` (O4 Failures: buang simbol `ErrQueueFull` yang sudah dihapus A16, jelaskan fallback sinkron saat antrean penuh), `docs/architecture/decisions/ADR-5-...md` (hapus `ErrQueueFull` dari checklist), `ADR-11-...md` (anotasi `Summary(ctx, from)` dihapus A16; hanya `SummaryWindow`), `.verify/features/f6-dashboard.md` (rujuk `SummaryWindow`); tick `tasks/todo.md` v9.
- Done when: `grep -rn 'ErrQueueFull\|usagelog\.Summary\b\|98 vars\|no backend implementation yet\|belum didefinisikan\|belum ada di'` di `docs/` dan `.verify/features/` = 0; `./scripts/contract-check.sh`, `./scripts/arch-check.sh`, `./scripts/data-check.sh`, `./scripts/ui-parity-check.sh` exit 0; semua kotak v9 di `tasks/todo.md` `[x]`.
- Proof: `! grep -rn 'ErrQueueFull\|usagelog\.Summary\b\|98 vars\|no backend implementation yet\|belum didefinisikan\|belum ada di' docs/ .verify/features/ && ./scripts/contract-check.sh && ./scripts/arch-check.sh && ./scripts/data-check.sh && ./scripts/ui-parity-check.sh`
- Touches: `docs/architecture/ui-system.md`, `docs/architecture/contracts.md`, `docs/architecture/decisions/ADR-5-async-request-log-1-day-retention.md`, `docs/architecture/decisions/ADR-11-log-enrichment-dashboard-logs.md`, `.verify/features/f6-dashboard.md`, `tasks/todo.md`
- Depends on: A33 (dan semua unit sebelumnya). Size: M.

**Checkpoint CP-V9-4 (final)** — setelah A34: `make verify` + `./scripts/verify.sh` + `./scripts/ui-parity-check.sh` + `go test -race ./...`; update `tasks/todo.md`.

| Unit | Size | Depends on | Proof |
|---|---|---|---|
| A23 shared native table markup | M | none | `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -rn '<table' internal/console/ui/src/pages/*.tsx | wc -l)" -eq 0` |
| A24 shared grid header + TableCard | M | A23 | `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -rn 'bg-\[var(--color-muted)\] px-4' internal/console/ui/src/pages/*.tsx | wc -l)" -eq 0` |
| A25 RuleDialog banner InlineError | XS | A24 | `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -c 'bg-\[var(--color-destructive-muted)\]' internal/console/ui/src/pages/dialogs/RuleDialog.tsx)" -eq 0` |
| A26 snapshot COW tanpa salin | M | none | `go test ./internal/registry/ ./internal/proxy/ ./internal/console/ && go test -race ./internal/registry/ && ! grep -n 'out := make(\[\]Connection\|out := make(\[\]RoutingRule' internal/registry/registry.go internal/registry/routing.go` |
| A27 literal timestamp → FormatTS | XS | none | `go test ./internal/platform/ ./internal/usagelog/ && test "$(grep -rn '"2006-01-02T15:04:05.000Z"' internal pkg cmd --include='*.go' | grep -v _test | wc -l)" -eq 1` |
| A28 notFound helper 404 | S | none | `go test ./internal/console/ ./test/e2e/ && test "$(grep -rn 'resource admin tidak dikenal' internal/console/*.go | grep -v _test | wc -l)" -eq 1` |
| A29 decode body helper 400 | S | A28 | `go test ./internal/console/ ./test/e2e/ && test "$(grep -rn 'body bukan JSON' internal/console/*.go | grep -v _test | wc -l)" -eq 1` |
| A30 parseID helper + pesan model_id | S | A29 | `go test ./internal/console/ ./test/e2e/ && test "$(grep -rn 'strconv.ParseInt' internal/console/handlers.go internal/console/virtual_keys.go | wc -l)" -eq 0` |
| A31 updateConnection satu jalur | S | none | `go test ./internal/registry/ && test "$(sed -n '/^func (s \*Store) updateConnection/,/^}/p' internal/registry/registry.go | grep -c 'UPDATE connections')" -le 2` |
| A32 pecah Providers jadi section | M | A24 | `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(wc -l < internal/console/ui/src/pages/Providers.tsx)" -le 700` |
| A33 sisa dead code + deps + tipe | S | A32 | `go test ./internal/usagelog/ ./internal/console/ && go test -race ./internal/usagelog/ && (cd internal/console/ui && bun install --frozen-lockfile && bun run build)` |
| A34 docs sync + tick todo | M | A33 | `! grep -rn 'ErrQueueFull\|usagelog\.Summary\b\|98 vars\|no backend implementation yet\|belum didefinisikan\|belum ada di' docs/ .verify/features/ && ./scripts/contract-check.sh && ./scripts/arch-check.sh && ./scripts/data-check.sh && ./scripts/ui-parity-check.sh` |

## Routing v10 (2026-12-28) — Penutupan regresi dan sisa audit v8/v9 secara nyata

Restated request: semua temuan yang masih tersisa/regresi setelah remediasi v8/v9 (R1 path DB relatif, R2 bobot failover multi-hop, R3 sisa InlineError, R4 sisa wrapper empty-state/card, R5 docs drift ui-system, R6 sisa blok parseID 422, R7 tipe openaiapi dead di produksi, R8 TooltipProvider tanpa konsumen, R9 ketidaksesuaian plan/di luar cakupan) ditutup dengan perubahan yang dibuktikan check otomatis, dan repo tetap hijau di setiap unit.

Bukti sisa (diverifikasi 2026-12-28 di HEAD `f9b0959`, branch `dev`, working tree bersih):
1. **R1 (KRITIS, regresi A1):** `internal/platform/platform.go:138-140` `sqliteDSN` memakai `url.URL{Scheme:"file", Path:path}` tanpa `OmitHost`, sehingga path relatif menghasilkan `file://goga.db?...`. `modernc.org/sqlite` menolak: `SQL logic error: invalid uri authority`. Binary build dengan `GOGA_DB` default `goga.db` (`cmd/goga/main.go:54`, `README.md:24`) exit 1: `platform: inspect schema_migrations: SQL logic error: invalid uri authority: goga.db?...`. `TestPragmasApplyToEveryPoolConnection` memakai `t.TempDir()` (absolut), jadi lolos.
2. **R2 (TINGGI, regresi A7):** `internal/proxy/failover.go:49-59` `order` memangkas `f.weights` terhadap `conns` (subset per hop). `internal/proxy/handler.go:229-240` memanggil `order(subset)` per hop pada routing rule, sehingga panggilan hop fallback memangkas bobot connection hop target setiap request. Uji sementara: weight 10:20 satu hop tanpa fallback → `[2 1 2 2 1 2]`; dengan fallback → `[2 2 2 2 2 2]`. `internal/registry/probe.go:128-137` `pickWeighted` punya pola sama (pemangkasan terhadap `conns` provider yang di-probe).
3. **R3 (RENDAH, sisa 4.2):** `internal/console/ui/src/pages/dialogs/VirtualKeyDialog.tsx:359-365` menyalin kelas `InlineError` (`rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 ...`) alih-alih memakai `<InlineError>`.
4. **R4 (RENDAH, sisa 4.11):** 5 blok empty-state `flex flex-col items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--color-border)] bg-[var(--color-card)] ... text-center` masih inline di `Providers.tsx:447`, `sections/ProviderKeysSection.tsx:63`, `Logs.tsx:536`, `RoutingRules.tsx:209`, `VirtualKeys.tsx:161`, padahal `components/ui/empty-state.tsx` ada (dipakai Dashboard/Logs); 2 blok error card `items-start ... p-6` juga inline di `RoutingRules.tsx:202`, `VirtualKeys.tsx:154`.
5. **R5 (RENDAH, docs drift):** `docs/architecture/ui-system.md:18` masih menyebut "rows marked **gap**" padahal grep `\*\*gap\*\*` = 0; tabel shadcn (`ui-system.md:36-62`) belum mencantumkan `components/ui/table.tsx` (`Table/TableHead/TH/TableCard/GridTableHeader`, dipakai 6 file).
6. **R6 (RENDAH, sisa 5.2):** 12 blok identik `if err != nil { return k.fail(c, 422, openaiapi.CodeValidationFailed, err.Error()) }` di `internal/console/handlers.go:122,154,171,188,209,232,239,250,302,429,504` dan `internal/console/virtual_keys.go:106`.
7. **R7 (RENDAH, assumption P2):** `pkg/openaiapi/types.go:22,30,40` (`Choice`, `Completion`, `Chunk`) hanya dipakai `pkg/openaiapi/errors_test.go:100-148`; tidak ada kode produksi. (`Message` TETAP dipakai `ChatRequest.Messages []Message` di `pkg/openaiapi/types.go:52` — bukan dead code.)
8. **R8 (RENDAH, assumption P5):** `internal/console/ui/src/App.tsx:3,38,61` membungkus app dengan `TooltipProvider`; `components/ui/tooltip.tsx` hanya mengekspor `TooltipProvider`; `@radix-ui/react-tooltip` di `internal/console/ui/package.json:23` dan `bun.lock:19,115`; 0 konsumen Tooltip.
9. **R9 (INFO):** `tasks/plan.md:1120` menulis `ProviderView` TS "6 field" (padahal 5: `internal/console/ui/src/lib/types.ts:64-70`); `internal/console/ui/src/pages/Logs.tsx` 721 baris (>700, P5).

Primary skill: `se-test-first` (setiap unit mulai dari check yang merah tanpa perubahan), lalu `se-implement-in-slices`. Tidak ada perubahan kontrak publik `/v1` atau skema DB.

### Asumsi dan keputusan (perlu persetujuan owner sebelum mulai)

| # | Asumsi / keputusan | Dampak bila owner menolak |
|---|---|---|
| P1 | R7: hapus `openaiapi.Choice`, `Completion`, `Chunk` + `TestCompletionAndChunkRoundTrip` dan helper `ptr` di `pkg/openaiapi/errors_test.go`; `Message` dipertahankan karena dipakai `ChatRequest`. Kontrak wire O1 tetap didokumentasikan di `contracts.md` dan divalidasi `contract-check.sh`; `ChatRequest`, `Usage`, `Message`, `Model`, `ModelList`, error envelope tetap ada. | Bila owner ingin tipe itu tetap ada: batalkan A40 dan catat sebagai keputusan permanen di docs (temuan 6 bagian itu tetap "retained by decision"). |
| P2 | R8: hapus `TooltipProvider` dari `App.tsx`, hapus `components/ui/tooltip.tsx`, hapus `@radix-ui/react-tooltip` dari `package.json` + `bun.lock` (`bun install` lalu `bun run build`), perbarui `docs/architecture/ui-system.md:51`. | Bila owner ingin TooltipProvider tetap ada: batalkan A41 dan biarkan sebagai keputusan P5 permanen. |
| P3 | R9: `Logs.tsx` 721 baris: pecah `DetailSheet` (baris 89-186) ke `internal/console/ui/src/pages/dialogs/DetailSheet.tsx` agar `Logs.tsx` ≤ 700 baris dan konsisten dengan konvensi `pages/dialogs/`. | Bila owner menerima Logs.tsx >700: batalkan A39 dan koreksi P5 di plan agar mencatat angka 721 yang diterima. |
| P4 | R2: pruning bobot `failover.weights`/`probeWeights` memakai daftar seluruh connection aktif (bukan subset hop). `failover.order(conns, live)` menerima `live` = seluruh connection snapshot; `pickWeighted(conns, live)` menerima `live` = seluruh id connection aktif. Perilaku cooldown dan maxAttempts tidak berubah. | Bila owner ingin pruning hanya saat `Invalidate()`: ganti desain A36 agar proxy/registry memanggil `Prune(live)` di jalur invalidasi; tetap harus membersihkan terhadap seluruh connection aktif. |
| P5 | R1: `sqliteDSN` memakai `url.URL{Scheme:"file", Path:path, OmitHost:true}` (relatif → `file:goga.db`, absolut → `file:/tmp/a%20b/goga.db`). Test regresi wajib memakai `t.Chdir(t.TempDir())` agar path relatif benar-benar diuji, termasuk lewat binary e2e. | Tidak ada alasan menolak; tanpa perbaikan ini binary tidak bisa start dengan default README. |

### Dependency graph

```mermaid
flowchart TD
  A35[A35 fix sqliteDSN relatif + tests] --> CP1[CP-V10-1]
  A36[A36 fix prune bobot failover/probe] --> CP1
  A37[A37 sisa InlineError + EmptyState/ErrorState]
  A38[A38 buang blocks parseID 422]
  A39[A39 pecah DetailSheet Logs <=700]
  A40[A40 hapus tipe openaiapi dead]
  A41[A41 hapus TooltipProvider + dep]
  A42[A42 docs drift + koreksi plan]
  CP1 --> CP2[CP-V10-2]
  A37 --> A39
  A37 --> A41
  A37 --> A42
  A38 --> A42
  A39 --> A42
  A40 --> A42
  A41 --> A42
  A39 --> CP3[CP-V10-3]
  A40 --> CP3
  A41 --> CP4[CP-V10-4 final]
  A42 --> CP4
```

Paralel aman: A35, A36 (file berbeda: platform vs proxy/registry), A37 (UI), A38 (console), A40 (pkg/openaiapi). Harus berurutan: A37 → A39 (keduanya `Logs.tsx`/bundle), A37 → A41 (bundle), A42 terakhir (docs setelah semua perilaku final).

### Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP-V10-1 | A36 | `make verify && go test -race ./...` (memastikan R1/R2 tertutup dan tidak ada regresi data/proxy) |
| CP-V10-2 | A38 | `make verify && ./scripts/verify.sh && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI` |
| CP-V10-3 | A40 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh` |
| CP-V10-4 | A42 | final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && go test -race ./...` |

### Units

### A35: Platform — perbaiki DSN SQLite untuk path relatif (regresi A1 / temuan 1.1)

- Does: ubah `sqliteDSN` di `internal/platform/platform.go:138-151` agar `url.URL` menyertakan `OmitHost: true` (relatif `"goga.db"` → `"file:goga.db?_pragma=..."`, absolut `"/tmp/a b/goga.db"` → `"file:/tmp/a%20b/goga.db?_pragma=..."`, berspasi tetap ter-encode). Tambahkan test regresi `TestOpenRelativePath` di `internal/platform/platform_test.go` yang `t.Chdir(t.TempDir())`, memanggil `Open(Config{Path: "goga.db"})`, `Open(Config{Path: "./sub/x.db"})`, dan `Open(Config{Path: "dir with space/y.db"})`, memastikan ketiganya berhasil, pragma terpasang, dan file dibuat di direktori yang benar. Tambahkan e2e test `TestRelativeDBPathStartup` di `test/e2e/e2e_test.go` yang `t.Chdir(t.TempDir())` lalu menjalankan binary dengan `GOGA_DB=goga.db` (path relatif) dan memastikan `/healthz` 200 (gagal sebelum perbaikan dengan `invalid uri authority`).
- Done when: `TestOpenRelativePath` dan `TestRelativeDBPathStartup` baru gagal pada kode lama (`invalid uri authority`) dan hijau setelah perubahan; `TestPragmasApplyToEveryPoolConnection` tetap hijau; binary hasil build start normal dengan `GOGA_DB` default relatif.
- Proof: `go test ./internal/platform/ -run 'TestOpenRelativePath|TestPragmasApplyToEveryPoolConnection' -count=1 && go test ./test/e2e/ -run TestRelativeDBPathStartup -count=1`
- Touches: `internal/platform/platform.go`, `internal/platform/platform_test.go`, `test/e2e/e2e_test.go`
- Depends on: none. Size: S.

### A36: Proxy/Registry — pruning bobot berbasis seluruh connection aktif, bukan subset hop (regresi A7 / temuan 2.2)

- Does: `internal/proxy/failover.go` `order(conns []registry.Connection, live []registry.Connection)` memangkas `f.weights` terhadap `live` (bukan `conns` subset hop); `internal/proxy/handler.go` `candidates` meneruskan snapshot penuh `conns` sebagai `live` ke setiap `p.fo.order(subset, conns)` dan `p.fo.order(filtered, conns)`. `internal/registry/probe.go` `pickWeighted(conns []Connection, live []Connection)` memangkas `s.probeWeights` terhadap `live`; `ProbeModel` dan `probeHop` memuat `live` dari seluruh connection aktif (query `SELECT c.id, c.provider_id, c.weight FROM connections c JOIN providers p ON p.id = c.provider_id WHERE p.enabled = 1 AND c.enabled = 1` atau helper `probeLiveConnections`). Tambahkan test regresi:
  - `TestFailoverWeightsKeptAcrossHopSubsets` di `internal/proxy/proxy_test.go`: `f.order([]Connection{c1,c2}, live)` lalu `f.order([]Connection{c3}, live)` (live = c1,c2,c3) → `f.weights` tetap berisi id 1 dan 2; distribusi 10:20 atas `c1,c2` selama 300 permintaan = 100/200.
  - `TestRoutingRuleWeightedSplitWithFallback` di `internal/proxy/routing_test.go`: rule dengan target provider 2 connection weight 10:20 + fallback provider; 6 request → connection target dipilih 2× connection 1 dan 4× connection 2, fallback tidak dipanggil (sebelum perbaikan: 6× connection 1).
  - `TestProbeWeightsKeptAcrossProviders` di `internal/registry/registry_test.go`: `pickWeighted(connsA, live)` lalu `pickWeighted(connsB, live)` dengan `live` = gabungan A+B mempertahankan entri `connsA`.
- Done when: ketiga test baru gagal pada kode saat ini dan hijau setelah perubahan; semua test `internal/proxy/` dan `internal/registry/` hijau; `TestWeightedSelection` (10:20 = 100/200) tetap hijau.
- Proof: `go test ./internal/proxy/ ./internal/registry/ -count=1 && go test -race ./internal/proxy/ ./internal/registry/ -count=1`
- Touches: `internal/proxy/failover.go`, `internal/proxy/handler.go`, `internal/proxy/proxy_test.go`, `internal/proxy/routing_test.go`, `internal/registry/probe.go`, `internal/registry/routing_probe.go`, `internal/registry/registry_test.go`
- Depends on: none. Size: M.

### A37: UI — ganti sisa banner InlineError dan wrapper empty-state/error card dengan komponen bersama (sisa temuan 4.2 dan 4.11)

- Does: (a) di `internal/console/ui/src/pages/dialogs/VirtualKeyDialog.tsx:359-365` ganti `<div role="alert" className="rounded-[var(--radius-md)] bg-[var(--color-destructive-muted)] px-3 py-2 text-sm text-[var(--color-destructive-muted-foreground)]">Revoked keys cannot be changed.</div>` dengan `<InlineError message="Revoked keys cannot be changed." />`; (b) pakai `EmptyState` (`internal/console/ui/src/components/ui/empty-state.tsx`, boleh ditambah prop `titleClassName`/`className`) untuk 5 empty-state berulang di `Providers.tsx:447`, `sections/ProviderKeysSection.tsx:63`, `Logs.tsx:536`, `RoutingRules.tsx:209`, `VirtualKeys.tsx:161`, dan komponen baru `internal/console/ui/src/components/ui/error-state.tsx` (judul + tombol Retry) untuk 2 error card identik di `RoutingRules.tsx:202` dan `VirtualKeys.tsx:154`; (c) tidak mengubah string, heading, ukuran, atau perilaku.
- Done when: `grep -rn 'bg-\[var(--color-destructive-muted)\] px-3 py-2' internal/console/ui/src` hanya 1 hasil (komponen `inline-error.tsx`); `grep -rn 'flex flex-col items-center gap-2 rounded-\[var(--radius-lg)\]' internal/console/ui/src/pages` = 0 hasil; `grep -rn 'flex flex-col items-start gap-3 rounded-\[var(--radius-lg)\]' internal/console/ui/src/pages` = 0 hasil; `bun run build` sukses; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -rn 'bg-\[var(--color-destructive-muted)\] px-3 py-2' internal/console/ui/src | wc -l)" -eq 1 && test "$(grep -rn 'flex flex-col items-center gap-2 rounded-\[var(--radius-lg)\]' internal/console/ui/src/pages | wc -l)" -eq 0`
- Touches: `internal/console/ui/src/pages/dialogs/VirtualKeyDialog.tsx`, `internal/console/ui/src/components/ui/empty-state.tsx`, `internal/console/ui/src/components/ui/error-state.tsx` (baru), `internal/console/ui/src/pages/{Providers,RoutingRules,VirtualKeys,Logs}.tsx`, `internal/console/ui/src/pages/sections/ProviderKeysSection.tsx`, `internal/console/static/` (build)
- Depends on: none. Size: M.

### A38: Console — helper `parseIDOrFail` menggantikan 12 blok parseID + 422 berulang (sisa temuan 5.2)

- Does: tambahkan helper di `internal/console/helpers.go` (mis. `func (k *Console) parseIDOrFail(c fiber.Ctx, raw, msg string, allowZero bool) (int64, bool, error)`) yang menjalankan `parseID` dan bila error menulis `422 validation_failed` dengan `err.Error()`; ganti 12 blok identik di `internal/console/handlers.go:122,154,171,188,209,232,239,250,302,429,504` dan `internal/console/virtual_keys.go:106`. Tambahkan unit test `TestParseIDOrFail` (non-angka/0/negatif → 422 dengan pesan persis; nilai valid → id benar); pesan error dan kode tetap persis sama.
- Done when: `grep -rn 'CodeValidationFailed, err.Error()' internal/console/*.go | grep -v _test` = 0 hasil; semua test `internal/console/` dan `test/e2e/` hijau; `TestParseIDHelpers` dan semua test pesan id (`id ... tidak valid`, `user_id tidak valid`, `model_id tidak valid`) tetap hijau.
- Proof: `go test ./internal/console/ ./test/e2e/ -count=1 && test "$(grep -rn 'CodeValidationFailed, err\.Error()' internal/console/*.go | grep -v _test | wc -l)" -eq 0`
- Touches: `internal/console/helpers.go`, `internal/console/handlers.go`, `internal/console/virtual_keys.go`, `internal/console/console_test.go`
- Depends on: none (urut setelah A37 untuk konflik checkpoint). Size: S.

### A39: UI — pecah `DetailSheet` dari `Logs.tsx` agar ≤700 baris (sisa P5 / R9)

- Does: pindahkan `function DetailSheet` (`internal/console/ui/src/pages/Logs.tsx:89-186`) ke `internal/console/ui/src/pages/dialogs/DetailSheet.tsx` (export `DetailSheet`), impor di `Logs.tsx`; tidak mengubah markup, string, atau perilaku. Perbarui `scripts/ui-parity-check.sh` agar grep string Logs (`Request details`, `Close request detail`, `TTFT`, `Copy request id`, `Copied`) mencakup `Logs.tsx` dan `DetailSheet.tsx` bila string pindah file (script saat ini grep hanya `LOGS_JSX` di baris 136-142). Tambahkan file `DetailSheet.tsx` ke `docs/architecture/ui-system.md:66` daftar dialog.
- Done when: `wc -l internal/console/ui/src/pages/Logs.tsx` ≤ 700; `grep -n '^function DetailSheet' internal/console/ui/src/pages/Logs.tsx` = 0; `bun run build` sukses; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(wc -l < internal/console/ui/src/pages/Logs.tsx)" -le 700`
- Touches: `internal/console/ui/src/pages/Logs.tsx`, `internal/console/ui/src/pages/dialogs/DetailSheet.tsx` (baru), `scripts/ui-parity-check.sh`, `docs/architecture/ui-system.md`, `internal/console/static/` (build)
- Depends on: A37. Size: S.

### A40: Published language — hapus tipe `openaiapi` yang tidak dipakai produksi (temuan 6 / P1)

- Does: hapus `Choice`, `Completion`, `Chunk` dari `pkg/openaiapi/types.go` dan test `TestCompletionAndChunkRoundTrip` + helper `ptr` di `pkg/openaiapi/errors_test.go`; pertahankan `Message` (dipakai `ChatRequest.Messages []Message` di `types.go:52`), `Usage`, `ChatRequest`, `Model`, `ModelList`, dan seluruh error envelope. Perbarui komentar paket bila perlu.
- Done when: `grep -rn 'type \(Choice\|Completion\|Chunk\) struct' pkg/openaiapi --include='*.go'` = 0 hasil; `grep -rn 'openaiapi\.\(Choice\|Completion\|Chunk\)' internal pkg cmd test --include='*.go'` = 0 hasil; `go test ./pkg/openaiapi/ ./internal/proxy/ ./test/e2e/ -count=1` hijau; `./scripts/arch-check.sh` dan `./scripts/contract-check.sh` hijau.
- Proof: `go test ./pkg/openaiapi/ ./internal/proxy/ ./test/e2e/ -count=1 && ./scripts/arch-check.sh && ./scripts/contract-check.sh && test "$(grep -rn 'type \(Choice\|Completion\|Chunk\) struct' pkg/openaiapi --include='*.go' | wc -l)" -eq 0`
- Touches: `pkg/openaiapi/types.go`, `pkg/openaiapi/errors_test.go`
- Depends on: none. Size: XS.

### A41: UI — hapus `TooltipProvider` dan dependency `@radix-ui/react-tooltip` yang tanpa konsumen (temuan 6 / P2)

- Does: hapus import/wrapper `<TooltipProvider>` di `internal/console/ui/src/App.tsx:3,38,61`, hapus `internal/console/ui/src/components/ui/tooltip.tsx`, hapus `"@radix-ui/react-tooltip"` dari `internal/console/ui/package.json:23`, jalankan `bun install` agar `bun.lock` sinkron lalu `bun run build`; perbarui `docs/architecture/ui-system.md:51` (hapus baris TooltipProvider).
- Done when: `grep -rn "TooltipProvider\|react-tooltip" internal/console/ui/src internal/console/ui/package.json internal/console/ui/bun.lock docs/architecture/ui-system.md` = 0 hasil; `bun install --frozen-lockfile && bun run build` sukses; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau.
- Proof: `(cd internal/console/ui && bun install --frozen-lockfile && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -rn 'TooltipProvider\|react-tooltip' internal/console/ui/src internal/console/ui/package.json internal/console/ui/bun.lock docs/architecture/ui-system.md | wc -l)" -eq 0`
- Touches: `internal/console/ui/src/App.tsx`, `internal/console/ui/src/components/ui/tooltip.tsx` (hapus), `internal/console/ui/package.json`, `internal/console/ui/bun.lock`, `docs/architecture/ui-system.md`, `internal/console/static/` (build)
- Depends on: A37. Size: S.

### A42: Docs — perbaiki drift `ui-system.md` dan koreksi plan A33 (R5, R9)

- Does: perbarui `docs/architecture/ui-system.md:18` (hapus klaim "rows marked **gap**" yang sudah tidak ada); tambahkan `Table`/`TableHead`/`TH`/`TableCard`/`GridTableHeader` (`src/components/ui/table.tsx`), `EmptyState`/`ErrorState` ke tabel komponen; perbarui `tasks/plan.md:1120` dari "6 field" → "5 field"; perbarui daftar `ui-system.md:66` bila A37/A39 menambah file; catat keputusan owner tentang konflik penomoran 4.12 (lihat catatan).
- Done when: `grep -n '\*\*gap\*\*' docs/architecture/ui-system.md` = 0; baris A33 di `tasks/plan.md` (baris 1120) berbunyi "5 field" dan tidak lagi "6 field"; `./scripts/contract-check.sh && ./scripts/arch-check.sh && ./scripts/data-check.sh && ./scripts/ui-parity-check.sh` exit 0.
- Proof: `! grep -n '\*\*gap\*\*' docs/architecture/ui-system.md && sed -n '1120p' tasks/plan.md | grep -q "5 field" && ! sed -n '1120p' tasks/plan.md | grep -q "6 field" && ./scripts/contract-check.sh && ./scripts/arch-check.sh && ./scripts/data-check.sh && ./scripts/ui-parity-check.sh`
- Touches: `docs/architecture/ui-system.md`, `tasks/plan.md`, `tasks/todo.md`
- Depends on: A37, A39, A40, A41. Size: S.

### Catatan tambahan yang harus dikonfirmasi owner:

- **4.12 laporan audit versi awal vs laporan final:** laporan audit versi awal (sebelum revisi) punya butir berbeda per nomor (mis. 4.12 = pesan error ID/EN campur, 4.5 = `isUnique`, 4.6 = timestamp, 4.10 = card/table/separator, 4.11 = queryWindow). Laporan final yang dirujuk `tasks/plan.md` v8 menomori 4.12 = `queryWindow` dan sudah ditutup A20. Bila owner ingin butir "pesan error Bahasa Indonesia vs Inggris tidak konsisten" juga ditutup, tambahkan unit terpisah (bukan bagian v10 ini) karena menyentuh pesan kontrak & test UI. Catat keputusan owner sebelum A42.
- **`TooltipProvider`** (P2) dan **tipe `openaiapi` Choice/Completion/Chunk** (P1) sebelumnya diputuskan dipertahankan di v9; v10 memilih menghapusnya agar temuan 6 ditutup nyata. Unit A40/A41 bisa dibatalkan tanpa memengaruhi A35–A39 bila owner memilih mempertahankan.

## Routing v11 (2026-12-28) — Perbaikan temuan issue: layout console (konten center) + Refresh models provider

Restated request: dua temuan issue pada console yang dijalankan di `http://<host>/admin` dan `/admin/providers` harus ditutup tuntas, tanpa menyentuh file desain Straye:

1. **Layout `/admin`**: container konten diatur center (`mx-auto` + `max-w`), sehingga pada desktop 1920 konten tidak memenuhi ruang yang tersisa. Konten harus mengisi ruang yang tersedia, bukan di-center.
2. **Layout `/admin/providers`**: efek yang sama membuat sub sidebar provider ikut terdorong ke tengah; sub sidebar harus menempel ke tepi sidebar utama dan konten utama mengisi sisanya.
3. **`Refresh models`**: belum ada dukungan refresh/fetch model list (`/models`) milik provider; tombol di-hardcode `disabled`. Fitur harus berfungsi nyata (bukan mock), dengan backend Go + UI + bukti otomatis.

Primary skill: `se-plan-verifiable-units` untuk urutan unit, `se-test-first` untuk tiap unit (check merah dulu), dan `arch-record-decision` untuk satu-satunya kemampuan baru yang mahal dibalik: operasi admin `POST /admin/api/providers/{id}/models/refresh` (**ADR-12**), karena ADR-8 secara eksplisit menaruh discovery model di luar cakupannya (`docs/architecture/plan.md:106`, asumsi A2 + falsifier).

Konteks pemetaan kode: indeks `codebase-memory` untuk worktree ini (4108 node, 19353 edge) dipakai untuk menelusuri `internal/registry` → `internal/console` → `internal/console/ui/src`. Semua nomor baris di bawah diverifikasi pada HEAD `bc84b10`.

### Bukti temuan (terukur, 2026-12-28)

| # | Temuan | Bukti | Akar masalah |
|---|---|---|---|
| I1 | Konten `/admin` di-center, menyisakan ruang mati di kanan | Diukur 1920×927 (Chromium, bundle di `internal/console/static/`): `main#main` `x=440`, `width=1280`, `right=1720`; `aside[aria-label="Primary"]` 0–240. Straye `evidence/dashboard-desktop.jpg` (1440×900): konten mulai `x=273` dan memenuhi sampai `x=1409` | `internal/console/ui/src/layouts/AppShell.tsx:254` `mx-auto w-full max-w-[var(--container-content)]` pada `<main id="main">`; `:208` `mx-auto` pada wrapper flex |
| I2 | Sub sidebar Providers tidak menempel ke sidebar utama | Diukur 1920×927: `nav[aria-label="Providers"]` `x=472`, `width=260` (harus `x=240`); `section[aria-label="Provider detail"]` `x=756`, `right=1688`. Straye `evidence/providers-desktop.jpg`: sub-nav 240–500, konten 533–1409 | Sub-nav dirender **di dalam** `<main>` yang ber-padding (`Providers.tsx:316-318`, `:314`), jadi tidak mungkin full-height/flush; ditambah `<main>` yang di-center (I1) |
| I3 | `Refresh models` tidak berfungsi | `internal/console/ui/src/pages/sections/ProviderModelsSection.tsx:59-70` `<Button … disabled>` tanpa `onClick`; `docs/architecture/ui-system.md:87,152,175` menyatakan tombol "remains disabled"; `docs/architecture/contracts.md` tidak punya operasi discovery model (O14–O18 hanya CRUD + probe) | Belum ada operasi admin, method registry, dan wiring UI; ADR-8 menunda dengan falsifier di `docs/architecture/plan.md:106` |
| I4 | Tidak ada check yang bisa membuktikan layout | `scripts/ui-parity-check.sh` hanya `grep` string; `.verify/drives/f0-page.sh` hanya status/asset; `.verify/README.md:108-109` mencatat "SPA tidak di-drive headless browser" | Harness gap: I1/I2 tidak punya command proof, sehingga regresi layout tidak tertangkap |

### Asumsi dan keputusan yang perlu persetujuan owner sebelum mulai

| # | Asumsi / keputusan | Bila owner menolak |
|---|---|---|
| P1 | **Semantik refresh = sinkronisasi penuh (provider sebagai sumber kebenaran), keputusan owner 2026-12-28.** Model id yang belum ada di `provider_models` ditambahkan (`context_tokens`/4 biaya = NULL); model yang sebelumnya ada tetapi **tidak lagi** dikembalikan provider dihapus (`DELETE`, mis. `glm-5.3-flash` yang sudah tidak tersedia); baris yang ada di kedua sisi **tidak diubah** (context/biaya manual dipertahankan — biaya tetap tidak pernah auto-detect). Catatan: ini menggantikan keputusan awal "upsert, tidak pernah menghapus"; edge case `specs/providers.md` "Must not clear existing manually added models" direvisi oleh ADR-12 (file desain tidak diubah; revisi dicatat di `docs/architecture/ui-system.md`) | — (sudah diputuskan owner; perubahan balik berarti ADR-12 baru) |
| P2 | **Bentuk kegagalan O34 = HTTP 200 `ok:false`** dengan `error_code` dari daftar tertutup yang sudah ada (`invalid_api_key`, `not_found`, `rate_limited`, `provider_unavailable`, `no_provider_configured`), konsisten dengan O18 (probe). Kegagalan request yang tidak valid tetap memakai amplop biasa (401/403/400/422/404/500) | Bila owner ingin amplop 502 untuk kegagalan upstream: ubah kontrak O34 sebelum R11-3 |
| P3 | **Batas refresh**: satu connection enabled dipilih berbobot (state terpisah dari proxy, seperti probe), timeout 10 s (bukan 30 s: discovery bukan pengukuran), body maksimum 2 MiB, maksimum 1000 id unik per refresh, id > 200 karakter / kosong diabaikan dan dilaporkan sebagai `skipped` | Bila owner ingin angka lain: ubah konstanta di unit R11-2 tanpa ubah kontrak |
| P4 | **Layout = isi ruang tersisa.** `--container-content` (1280) tidak lagi menjadi `max-width` kolom konten app shell; konten mengisi sisa lebar setelah sidebar (dan sub sidebar). Ini deviasi sadar dari `docs/design/language.md:15` atas instruksi owner, dicatat di `docs/architecture/ui-system.md` (file desain Straye tidak diubah) | Bila owner ingin tetap dibatasi 1280 tetapi rata kiri (bukan center): ganti `w-full` → `w-full max-w-[var(--container-content)]` tanpa `mx-auto` di R11-4 |
| P5 | **Sub sidebar Providers menjadi kolom penuh** setinggi viewport, menempel ke sidebar utama (`border-r`), dengan header + footer sticky; judul halaman `Providers` pindah ke header sub-nav pada desktop dan h1 konten dihapus (sesuai artboard Straye). Di <1024px perilaku sekarang (chooser Select + tombol `+`) dipertahankan | Bila owner ingin h1 konten dipertahankan: tambahkan kembali h1 di R11-6, layout sub-nav tidak berubah |
| P6 | **Harness layout baru**: `internal/console/ui/scripts/layout-check.mjs` + `scripts/ui-layout-check.sh` memakai `playwright-core` (devDependency, tidak masuk binary) dan Chromium sistem (`CHROME_PATH`, fallback `/usr/bin/chromium`). Dijalankan di checkpoint dan CI opsional, **bukan** di `make verify` (bun/Chromium tidak dijamin ada di semua mesin) | Bila owner menolak dependency JS baru: hapus R11-0 dan ganti proof I1/I2 dengan pemeriksaan manual bertanggal di `docs/architecture/reviews/` (kehilangan regression guard) |

### Dependency graph

```mermaid
flowchart TD
  R0[R11-0 harness layout: check merah]
  R1[R11-1 ADR-12 + contracts O34 + index] --> CP1[CP-R11-1 docs gate]
  R1 --> R2[R11-2 registry DiscoverModels full sync]
  R2 --> R3[R11-3 console POST models/refresh]
  R3 --> CP2[CP-R11-2 backend gate]
  R0 --> R4[R11-4 AppShell fill + PageContainer + Dashboard/Logs]
  R4 --> R5[R11-5 RoutingRules/VirtualKeys/NotFound]
  R5 --> R6[R11-6 Providers sub-nav flush/full-height]
  R6 --> CP3[CP-R11-3 layout gate]
  R3 --> R7[R11-7 UI Refresh models]
  R6 --> R7
  R7 --> R8[R11-8 e2e + harness + docs + bundle]
  CP3 --> R8
  R8 --> CP4[CP-R11-4 final gate]
```

Paralel aman: R11-0 (harness) ∥ R11-1 (docs) ∥ R11-2 (registry). Harus berurutan: R11-1 → R11-2 → R11-3 (kontrak sebelum dua sisi); R11-4 → R11-5 → R11-6 (satu shell, satu build bundle per langkah); R11-7 menunggu R11-3 dan R11-6 (butuh endpoint + tata letak final); R11-8 terakhir.

### Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP-R11-1 | R11-1 | `./scripts/contract-check.sh && ./scripts/arch-check.sh && ./scripts/data-check.sh` (O34 punya 7 field + contoh JSON valid, jumlah operasi naik, tidak ada regresi skema) |
| CP-R11-2 | R11-3 | `make verify && go test -race ./...` (registry + console hijau, `request_log` tidak bertambah oleh refresh) |
| CP-R11-3 | R11-6 | `./scripts/ui-layout-check.sh && ./scripts/ui-parity-check.sh && (cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/verify.sh` |
| CP-R11-4 | R11-8 | final gate: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` |

### Units

### R11-0: Harness layout — check browser yang bisa gagal (menutup I4)

- Does: menambahkan harness layout deterministik yang menjalankan bundle `internal/console/static` di server stub (respons `/admin/api/me`, `/providers`, `/providers/{id}/models`, `/dashboard`, `/logs`, `/logs/summary`), lalu mengukur `main#main`, `aside[aria-label="Primary"]`, `nav[aria-label="Providers"]`, `section[aria-label="Provider detail"]` pada viewport 1920×927, 1440×900, 1280×900, 1024×768, 768×1024, 390×844, 320×640; menulis `internal/console/ui/scripts/layout-check.mjs` (playwright-core, `CHROME_PATH` atau `/usr/bin/chromium`, `prefers-reduced-motion: reduce`, animasi dimatikan) dan `scripts/ui-layout-check.sh` (mode `--report` = cetak angka & exit 0; mode ketat = exit 1 bila melanggar); menambahkan `playwright-core` sebagai devDependency UI.
- Done when: `./scripts/ui-layout-check.sh --report` mencetak `main.x=440 main.width=1280 subnav.x=472` pada 1920×927 (reproduksi I1/I2), dan `./scripts/ui-layout-check.sh` **exit 1** dengan pesan pelanggaran `content not filling remaining width` + `provider sub-nav not flush with the primary sidebar`; pada 390×844 tidak ada horizontal overflow (`document.scrollWidth <= innerWidth`) dan sidebar rail 64px pada 768/900.
- Proof: `(cd internal/console/ui && bun install --frozen-lockfile) && ./scripts/ui-layout-check.sh --report; echo "strict:"; ./scripts/ui-layout-check.sh; test $? -eq 1`
- Touches: `internal/console/ui/scripts/layout-check.mjs` (baru), `scripts/ui-layout-check.sh` (baru), `internal/console/ui/package.json`, `internal/console/ui/bun.lock`
- Depends on: none. Size: S.

### R11-1: ADR-12 + kontrak O34 + indeks/fitness (design untuk Refresh models)

- Does: menulis `docs/architecture/decisions/ADR-12-provider-model-discovery.md` (Status/Date/Deciders/Related; Context tanpa solusi; Options ≥2 + Rejected beralasan — termasuk opsi "upsert tanpa menghapus" yang ditolak karena model list harus menampilkan data aktual provider, dan opsi "auto-detect context/biaya" yang ditolak karena bertentangan dengan brief; Decision: op O34, **sinkronisasi penuh**: insert id baru, delete id yang tidak lagi ada di provider, update tidak menyentuh context/biaya manual, satu connection enabled berbobot, timeout 10 s, body ≤ 2 MiB, ≤ 1000 id, `ok:false` 200 dengan kode tertutup; Consequences harder + checks; asumsi P1–P3); menambahkan **O34** `POST /admin/api/providers/{id}/models/refresh` di `docs/architecture/contracts.md` (7 field + contoh request/response JSON valid + baris di tabel Konsumen + klasifikasi **non-breaking** di §Aturan perubahan); menaut ADR-12 di `docs/architecture/architecture.md`; menambah baris coverage ADR-12 di `docs/architecture/fitness.md`.
- Done when: ADR-12 punya seksi `## Rejected options`; `docs/architecture/contracts.md` punya `### O34` dengan 7 field; `./scripts/contract-check.sh` exit 0 dan melaporkan **34 operasi**; `architecture.md` menaut ADR-12 dan O34; `fitness.md` memuat baris ADR-12.
- Proof: `./scripts/contract-check.sh && ./scripts/arch-check.sh && ./scripts/data-check.sh && test "$(grep -c '^### O[0-9]' docs/architecture/contracts.md)" -eq 34 && grep -q 'ADR-12' docs/architecture/architecture.md && grep -q '^## Rejected options' docs/architecture/decisions/ADR-12-provider-model-discovery.md && grep -q 'ADR-12' docs/architecture/fitness.md`
- Touches: `docs/architecture/decisions/ADR-12-provider-model-discovery.md` (baru), `docs/architecture/contracts.md`, `docs/architecture/architecture.md`, `docs/architecture/fitness.md`
- Depends on: none. Size: M.

### R11-2: Registry — `DiscoverModels` (fetch `/models` + sinkronisasi penuh) (I3, backend)

- Does: menambahkan `internal/registry/discover.go` dengan `func (s *Store) DiscoverModels(ctx context.Context, providerID int64) (ModelDiscovery, error)`: validasi provider ada (`ErrNotFound`), ambil connection enabled berbobot (state sendiri, pola `probeLiveConnections`/`pickWeighted`), `GET <base_url>/models` dengan `Authorization: Bearer <secret>` + `Accept: application/json`, timeout 10 s, `io.LimitReader` 2 MiB, parse `{"data":[{"id":…}]}`, dedupe case-insensitive, buang id kosong/>200 karakter (hitung `Skipped`), batasi 1000 id, lalu **satu transaksi sinkronisasi penuh**: `INSERT` id yang belum ada (context/biaya NULL) **dan** `DELETE` baris provider itu yang id-nya tidak lagi dikembalikan provider (model hilang seperti `glm-5.3-flash`); baris yang ada di kedua sisi tidak disentuh (context/biaya manual utuh); `s.Invalidate()` sekali; kembalikan `ModelDiscovery{OK, ProviderID, Fetched, Added, Removed, Existing, Skipped, Total, ErrorCode, Message}`. Kegagalan upstream dipetakan ke kode tertutup (`invalid_api_key`, `not_found`, `rate_limited`, `provider_unavailable`, `no_provider_configured`) dengan `OK:false` dan **tanpa** membocorkan secret/body mentah.
- Done when: test baru hijau — sukses menambah 2 model baru + menghapus 1 model yang tidak lagi dikembalikan (`Added=2`, `Removed=1`, `Existing=1`, biaya/context baris yang tersisa utuh); refresh kedua `Added=0 Removed=0`; 401/404/429/5xx/timeout → `OK:false` + kode yang tepat; tanpa connection enabled → `no_provider_configured`; body bukan JSON/`data` hilang → `provider_unavailable` **tanpa** perubahan DB; id > 200 karakter masuk `Skipped`; hapus model yang jadi target routing rule **tidak** menghapus rule (FK sengaja tanpa FK — konsisten ADR-9, assert tersisa 1 rule + hop unresolvable); `DiscoverModels` **tidak** menulis `request_log` (assert jumlah baris); tidak ada secret di `Message`.
- Proof: `go test ./internal/registry/ -run 'DiscoverModels' -count=1 && go test -race ./internal/registry/ -count=1`
- Touches: `internal/registry/discover.go` (baru), `internal/registry/discover_test.go` (baru)
- Depends on: R11-1. Size: M.

### R11-3: Console — `POST /admin/api/providers/{id}/models/refresh` (O34)

- Does: menambahkan cabang `parts[1]=="models" && parts[2]=="refresh"` di `handleProviders` (sebelum `modelIDStr` dianggap id) yang hanya menerima `POST`, memanggil `Registry.DiscoverModels`, dan mengembalikan JSON O34 apa adanya (200, termasuk `ok:false`); id provider tidak valid → 422 `validation_failed`, provider tidak ada → 404 `provider_not_found`, tanpa sesi → 401 `unauthorized_admin`, method lain → 404 `not_found` (konsisten dengan cabang `/probe`).
- Done when: test console baru hijau — refresh sukses menambah model baru dan menghapus model yang tidak lagi ada (`GET /models` setelah refresh menampilkan list aktual); `ok:false` untuk upstream 401 dengan body 200 dan kode `invalid_api_key`; 404 provider, 422 id non-numerik, 401 tanpa sesi, 404 untuk `PUT`/`GET` pada path refresh; `request_log` tidak bertambah.
- Proof: `go test ./internal/console/ -run 'ProviderModelRefresh' -count=1 && go test ./internal/console/ -count=1`
- Touches: `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: R11-2. Size: S.

### R11-4: AppShell — konten mengisi ruang tersisa + `PageContainer` (I1)

- Does: menghapus `mx-auto`/`max-w-[var(--container-content)]` dari `<main id="main">` dan `mx-auto` dari wrapper (`AppShell.tsx:208,254`), memindahkan padding/`pb` milik halaman ke komponen baru `internal/console/ui/src/components/layout/page-container.tsx` (`<PageContainer>` dengan `className`, `bleed` untuk dua kolom penuh), lalu memigrasikan `Dashboard.tsx` dan `Logs.tsx` ke `PageContainer`; membangun ulang bundle.
- Done when: `./scripts/ui-layout-check.sh` tidak lagi melaporkan `content not filling remaining width` untuk `/admin` dan `/admin/logs` pada 1920×927/1440×900/1280×900 (`main.right ≥ viewport - 32px - 1`, `main.x == aside.right`); `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau.
- Proof: `(cd internal/console/ui && bun run build) && ./scripts/ui-layout-check.sh && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/layouts/AppShell.tsx`, `internal/console/ui/src/components/layout/page-container.tsx` (baru), `internal/console/ui/src/pages/Dashboard.tsx`, `internal/console/ui/src/pages/Logs.tsx`, `internal/console/static/` (build)
- Depends on: R11-0. Size: M.

### R11-5: Halaman list lain ikut `PageContainer` (I1, konsistensi)

- Does: memigrasikan `RoutingRules.tsx`, `VirtualKeys.tsx`, dan `NotFound.tsx` ke `PageContainer` (tanpa mengubah markup/string/perilaku), membangun ulang bundle.
- Done when: layout-check hijau untuk `/admin/routing-rules` dan `/admin/virtual-keys` pada semua viewport uji; `go test ./internal/console/ -run UI` dan `./scripts/ui-parity-check.sh` hijau; `grep -c 'mx-auto w-full max-w' internal/console/ui/src/pages/*.tsx` = 0.
- Proof: `(cd internal/console/ui && bun run build) && ./scripts/ui-layout-check.sh && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/pages/RoutingRules.tsx`, `internal/console/ui/src/pages/VirtualKeys.tsx`, `internal/console/ui/src/pages/NotFound.tsx`, `internal/console/static/` (build)
- Depends on: R11-4. Size: S.

### R11-6: Providers — sub sidebar menempel & setinggi viewport (I2)

- Does: memindahkan sub sidebar dari dalam `<main>` ber-padding ke region dua kolom milik halaman (`<PageContainer bleed>` → `flex` dengan `nav` `h-dvh`/`sticky` `border-r` `w-[260px]` + `section` detail ber-padding `px-8`), mengekstrak sub sidebar menjadi `internal/console/ui/src/pages/sections/ProviderSubNav.tsx` (header `Providers` + count + caption, filter >12, list item 56px dengan frame 28×28 + dot 8px, footer sticky `Add new provider`), menghapus h1 konten pada ≥1024px (judul pindah ke header sub-nav, sesuai `evidence/providers-desktop.jpg`), mempertahankan chooser Select + tombol `+` di <1024px; memperbarui `docs/architecture/ui-system.md` (sub sidebar full-height/flush + catatan deviasi P4/P5); membangun ulang bundle.
- Done when: layout-check melaporkan `subnav.x == aside.right` (240), `subnav.width == 260`, `subnav.height == viewport height`, `detail.x == subnav.right + 32` dan `main.right ≥ viewport - 32px - 1` pada 1920/1440/1280; tidak ada overflow horizontal pada 320/390/768; `go test ./internal/console/ -run UI` hijau; `./scripts/ui-parity-check.sh` hijau.
- Proof: `(cd internal/console/ui && bun run build) && ./scripts/ui-layout-check.sh && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/pages/Providers.tsx`, `internal/console/ui/src/pages/sections/ProviderSubNav.tsx` (baru), `docs/architecture/ui-system.md`, `internal/console/static/` (build)
- Depends on: R11-5. Size: M.

### R11-7: UI — `Refresh models` berfungsi (I3, frontend)

- Does: mengaktifkan tombol `Refresh models` di `ProviderModelsSection.tsx` (state `refreshing`, spinner + label `Fetching…`, `aria-busy`, disabled selama flight), memanggil O34 lewat `Providers.tsx` (handler `refreshModels`), menampilkan hasil sesuai copy `specs/providers.md` (disesuaikan sinkronisasi penuh): sukses `Fetched N models from <provider>.` saat `Added>0`, `Removed N unavailable models.` saat `Removed>0` (satu toast gabungan bila keduanya), `Models already up to date.` bila tidak ada perubahan, info `The provider returned no models. Add one manually.` bila provider kosong; gagal → banner `Could not fetch models from the provider. <reason>.` + `Retry` di atas tabel (memakai `ErrorState`/`InlineError` yang ada); setelah sukses selalu reload O14 dari halaman 1 (list kini menampilkan data aktual, termasuk penghapusan); caption `N models` di header ikut terbarui; menambah tipe `ModelRefreshResult` di `lib/types.ts`; menambah assertion bundle di `ui_test.go` dan `scripts/ui-parity-check.sh`; membangun ulang bundle.
- Done when: `ui_test.go` memuat string baru (`Fetching…`, `Fetched `, `Removed `, `Models already up to date.`, `Could not fetch models from the provider.`, `/models/refresh`) dan tidak lagi memuat penanda tombol mati; `ui-parity-check.sh` meng-assert tombol refresh punya handler; `go test ./internal/console/ -run UI` hijau.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI && ./scripts/ui-parity-check.sh && test "$(grep -c 'models/refresh' internal/console/ui/src/pages/sections/ProviderModelsSection.tsx internal/console/ui/src/pages/Providers.tsx | awk -F: '{s+=$2} END{print s}')" -ge 1`
- Touches: `internal/console/ui/src/pages/sections/ProviderModelsSection.tsx`, `internal/console/ui/src/pages/Providers.tsx`, `internal/console/ui/src/lib/types.ts`, `internal/console/ui_test.go`, `scripts/ui-parity-check.sh`, `internal/console/static/` (build)
- Depends on: R11-3, R11-6. Size: M.

### R11-8: e2e + harness + docs sinkron + gate final

- Does: menambah e2e (`test/e2e/e2e_test.go`) yang menjalankan binary + stub provider `/models` lalu memastikan refresh menambah model baru, menghapus model yang tidak lagi dikembalikan, dan chat memakai model tersisa; memperluas `.verify/drives/f2-providers.sh` (refresh sukses `added>0 removed>0`, refresh kedua `added=0 removed=0`, upstream 401 → `ok:false` dan DB tidak berubah, biaya/context manual baris tersisa tidak tertimpa) + `.verify/features/f2-providers.md`; menyinkronkan `docs/architecture/ui-system.md` (Refresh models live + sinkronisasi penuh, sub sidebar full-height, deviasi `container.content`, komponen `PageContainer`/`ProviderSubNav`, revisi edge case "Must not clear"), `docs/architecture/building-blocks.md` (Registry exposes `DiscoverModels`), dan `docs/architecture/data.md` (tidak ada perubahan skema — dicatat eksplisit); menandai `docs/architecture/plan.md:106` A2 sebagai terjawab oleh ADR-12; mencentang `tasks/todo.md` v11.
- Done when: `./scripts/verify.sh` hijau (smoke memuat drive f2 yang diperluas); `go test ./test/e2e/ -run 'RefreshModels'` hijau; `grep -c 'Refresh models' docs/architecture/ui-system.md` tidak lagi mengandung "remains disabled"; `grep -c 'DiscoverModels' docs/architecture/building-blocks.md` ≥ 1.
- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...`
- Touches: `test/e2e/e2e_test.go`, `.verify/drives/f2-providers.sh`, `.verify/features/f2-providers.md`, `docs/architecture/ui-system.md`, `docs/architecture/building-blocks.md`, `docs/architecture/plan.md`
- Depends on: R11-7. Size: M.

### Risiko dan mitigasi

| Risiko | Mitigasi |
|---|---|
| Playwright/Chromium tidak ada di mesin lain → gate palsu | `scripts/ui-layout-check.sh` gagal keras dengan pesan prasyarat; tidak dimasukkan ke `make verify`; dicatat di `fitness.md` sebagai gate manual/CI opsional |
| Rebuild `internal/console/static/` menghasilkan diff besar & hash asset berubah | Satu unit = satu build; hash baru dibaca dari `index.html` oleh `.verify` (sudah begitu), tidak ada path hardcode |
| `ui_test.go` string assertion pecah karena string pindah file | Assertion diarahkan ke file yang tepat (`ProviderModelsSection.tsx` vs `Providers.tsx`) dan diverifikasi di R11-7 |
| Refresh menghapus baris yang menjadi target routing rule / virtual key grant | Delete cascade sengaja tidak ada (ADR-9): rule tetap ada dengan hop unresolvable dan failover berjalan; grant yatim dianggap tidak ada (ADR-10); kedua perilaku di-assert di test R11-2 dan drive R11-8 |
| Refactor layout menyentuh 6 halaman | Dipecah R11-4/R11-5/R11-6 dengan layout-check sebagai jaring; tiap langkah hijau sendiri |
| Menyimpang dari `docs/design/*` (file Straye tidak boleh diubah) | Semua deviasi hanya di `docs/architecture/ui-system.md` dengan alasan + instruksi owner |

### Catatan
- Tidak ada unit yang mengubah file desain di `/data/home/projects/design/goga` (sesuai out-of-scope issue).
- Tidak ada perubahan skema DB; ADR-12 hanya menambah operasi admin (non-breaking per ADR-4).
- Plan v10 sudah seluruhnya tercentang sebelum bagian ini ditambahkan; tidak ada unit incomplete yang tertimpa.

## Routing v12 (2026-12-29) — Penutupan seluruh issue terbuka code review 2026-12-29 (#10, #11, #12, #13, #14, #15)

Restated request: enam issue terbuka dari code review 2026-12-29 harus ditutup tuntas secara sistematis — DRY (#10), N+1 query (#11), memory/timer React (#12), audit dead code (#13), perbaikan aman tanpa perubahan UX (#14, gabungan #10–#12), dan catatan sentral (#15) — tanpa mengubah response schema, status code, urutan error, teks UI, atau perilaku pengguna, dengan `./scripts/verify.sh` hijau di setiap unit.

Primary skill: `se-plan-verifiable-units` untuk urutan unit, `se-test-first` untuk tiap unit (karakterisasi dulu, lalu refactor), dan `se-review-change` untuk review diff sebelum unit ditutup. Tidak ada ADR baru: tidak ada kontrak, skema, atau keputusan arsitektur yang berubah — hanya ekstraksi helper, batching query, dan satu sumber kebenaran untuk daftar `reset_period`.

Konteks pemetaan kode: verifikasi ulang pada HEAD `35fdbc8` (worktree ini) dengan `grep -rn`/`grep -row` + pembacaan source langsung + `./scripts/verify.sh` (hijau, `verify: OK (all stages)`, baseline 2026-12-29). Nomor baris di bawah diverifikasi pada HEAD ini; beberapa nomor di issue sudah bergeser sedikit, jadi unit mengacu pada nama fungsi/simbol, bukan baris.

### Bukti temuan (terukur, 2026-12-29, HEAD 35fdbc8)

| # | Temuan | Bukti | Akar masalah |
|---|---|---|---|
| I1 | `SummaryWindow` menghitung p95 untuk window yang tidak dipakai | `internal/console/handlers.go:398,402` memanggil `SummaryWindow` dua kali; `internal/usagelog/usagelog.go:471-513` menjalankan aggregate + p95 scan tiap call; `prev.P95LatencyMS` tidak dibaca di `handlers.go:408-422` | Tidak ada opsi untuk menonaktifkan p95 |
| I2 | Validasi hop routing N+1 | `internal/registry/routing.go:101-147` (`validateHopInput` per hop: `providerExists` + `SELECT COUNT(*) ... provider_models`); 10 hop + `ruleExists` = 21 query | Validasi per hop, bukan batch `IN` |
| I3 | `probeHop` ~4 query/hop | `internal/registry/routing_probe.go:92-145`: provider, model, `probeConnections`, `probeLiveConnections` per hop | Preload tidak dilakukan sebelum loop |
| I4 | `saveConnections` per-ID | `internal/registry/registry.go:211-215,304-310`: `SELECT COUNT(*)` + `DELETE` per ID (~4C+2 query) | Full-replace ditulis per baris |
| I5 | Discovery ~1000 INSERT/DELETE + `existingInSlice` O(M·N) | `internal/registry/discover.go:182-205` + `existingInSlice` di akhir file | Satu statement per baris, lookup linier |
| I6 | Enrichment log 4 query/halaman | `internal/console/logs.go:29-71` (`ListProviders` 2 query + `RoutingSnapshot` + `VirtualKeyNames`); pola sama di `internal/console/virtual_keys.go:216-236` | Tidak ada name-map `id→name` |
| I7 | Weighted round-robin dua implementasi | `internal/registry/probe.go:145-176` (`pickWeighted`) vs `internal/proxy/failover.go:42-99` (`order`): prune live, `w<=0→1`, akumulasi, seleksi, pengurangan `total` | Tidak ada helper bersama; state/mutex tetap per-package |
| I8 | Fallback error envelope byte-identik di dua package | `grep -rn 'internal_error' internal/console/auth.go internal/proxy/handler.go` → literal sama di `auth.go:54` dan `handler.go:599`; `openaiapi.NewError`/`Status` sudah ada di `pkg/openaiapi/errors.go` | Tidak ada `MarshalEnvelope` |
| I9 | Validasi nama model + query `COUNT(*)` di 4 tempat | `internal/registry/models.go:143-153`, `probe.go:46-61`, `routing.go:103-123`, `routing_probe.go:113-118` | Helper `normalizeModelName`/`modelRegistered` belum ada; mapping error berbeda per caller |
| I10 | Reset period 4 sumber | `internal/access/virtual_keys.go:22-26` (`ValidPeriods` map), `internal/console/ui/src/lib/format.ts:134-144` (`RESET_PERIODS`), CHECK SQL di `docs/architecture/schema.sql:49,51,53` dan `internal/platform/schema.sql:49,51,53`; `md5sum` kedua schema identik (`08f32e25…`) | Tidak ada generator / hash check |
| I11 | Paging duplikat, batas sudah drift | `registry/models.go:200-214`, `registry/routing.go:165-176`, `access/virtual_keys.go:244-255,777`, `console/helpers.go:20-36` (1-100) vs `console/handlers.go:460` (limit 1-200) | Validasi + `offset := (page-1)*pageSize` ditulis ulang |
| I12 | Migrasi "add column if missing" duplikat | `internal/platform/platform.go:384-397` vs `480-499` (+ single check `:284-290,324-333,422-431`) | `hasColumn`/`addColumnsIfMissing` belum ada |
| I13 | `from is after to` + inclusivity tidak konsisten | `internal/usagelog/usagelog.go:356,474,521` (`<=` vs `<`) | `windowWhere` belum ada |
| I14 | Fixture DB tes di 4 package / 6 call site | `access_test.go:18-26,201`, `registry_test.go:22-32,219`, `usagelog_test.go:14-37`, `console_test.go:51-77` (semua `platform.Open(platform.Config{Path: filepath.Join(t.TempDir(), "goga.db")})`) | `platform.OpenTestDB(t)` belum ada |
| I15 | Builder request HTTP tes duplikat | `internal/proxy/proxy_test.go:138-151` (`testEnv.do`) vs `internal/proxy/virtual_keys_test.go:52-66` (pola sama, `fiberTestConfig()` di `:399`) | Helper bersama belum ada |
| I16 | Dua halaman CRUD admin hampir klon | `ui/src/pages/RoutingRules.tsx:79-109,144-158` vs `ui/src/pages/VirtualKeys.tsx:65-94,96-110`; guard `if (deleting) return` di `RoutingRules.tsx:145` dan `VirtualKeys.tsx:97` (verifikasi konteks tiap handler di unit) | `useAdminList` belum ada; guard `!deleting` harus dipertahankan eksplisit |
| I17 | Timer copy tanpa cleanup | `ui/src/pages/dialogs/SecretBlock.tsx:20` dan `DetailSheet.tsx:38`: `setTimeout(() => setCopied(false), 2000)` tanpa `clearTimeout` | State update setelah unmount |
| I18 | Dead code: tidak ditemukan | Audit 2026-12-29 (grep eksak + `go vet`); `codebase-memory` tidak terhubung | Gap metodologi saja, bukan defect |

### Asumsi dan keputusan yang perlu persetujuan owner sebelum mulai

| # | Asumsi / keputusan | Bila owner menolak |
|---|---|---|
| P1 | **Tidak ada perubahan perilaku.** Semua unit adalah refactor/query-batch dengan response, status, urutan error, dan teks UI identik. Setiap unit diawali test karakterisasi (atau test yang sudah ada) yang hijau sebelum refactor; unit tidak boleh mengubah kontrak di `docs/architecture/contracts.md` | Bila ada item yang ternyata butuh perubahan perilaku, berhenti di unit itu dan buat ADR/issue baru — jangan mengubah diam-diam |
| P2 | **Sumber tunggal reset period = `pkg/periods`** (Go, ordered list + set valid). Generator `cmd/gen-reset-periods` (Go, tanpa dependensi) menghasilkan `ui/src/lib/resetPeriods.ts` (menggantikan `RESET_PERIODS` di `format.ts`) dan `docs/architecture/schema.sql` dari `internal/platform/schema.sql`; `scripts/source-truth-check.sh` (dipanggil dari `scripts/verify.sh`) memverifikasi keduanya sinkron. `access.ValidPeriods` diturunkan dari `pkg/periods`, bukan dihapus sebagai API | Bila owner ingin JSON sebagai sumber: ganti `pkg/periods` dengan file JSON + generator yang sama; unit R12-11 tidak berubah bentuk |
| P3 | **Helper weighted = `pkg/weighted.PickIndex`** (murni, state map diteruskan pemanggil yang memegang mutex): input index/bobot/live-set/skip-predikat, mengembalikan index terpilih; prune live, `w<=0→1`, akumulasi dan pengurangan `total` pindah ke sana. `probe` memakai `skip=nil`; `failover.order` memakai `skip=cooling` lalu tetap mengurutkan hot-then-cooled seperti sekarang. Boundary ini ditulis eksplisit di doc comment | Bila owner ingin helper mengembalikan urutan penuh: `failover.order` tetap mengimplementasikan ordering sendiri (unit R12-3 tidak berubah) |
| P4 | **Paging: batas dipertahankan per caller.** `pkg/paging.Normalize(page, pageSize, max)` mengembalikan sentinel error (`ErrPageTooLow`, `ErrPageSizeOutOfRange`); tiap caller memformat pesan errornya sendiri (teks Bahasa Indonesia di console, Inggris di registry/access) dan batas `max` tetap 100 untuk paging list, 200 untuk `limit` log. `pkg/paging.Offset(page, pageSize)` menggantikan `(page-1)*pageSize` | Bila owner ingin batas disatukan: ubah `max` per call site di R12-10 dan catat di `docs/architecture/data.md` |
| P5 | **Probe upstream tetap berurutan** (kontrak O24): `probeHop` hanya preload data (provider/model/connections/live) dengan `IN (...)` sebelum loop; tidak ada paralelisasi fetch upstream | — (kontrak, bukan pilihan) |
| P6 | **#13 ditutup sebagai "no defect found"** setelah audit ulang ringan di R12-13 (grep eksak + `go vet` + `codebase-memory` bila terhubung). Tidak ada kode yang dihapus di unit ini | Bila audit ulang menemukan dead code nyata: buat unit baru, jangan diam-diam hapus di R12-13 |
| P7 | **Satu unit = satu commit** (`se-commit-and-branch`), urutan sesuai dependency graph; checkpoint merah menghentikan sequence | — |

### Urutan unit dan dependency graph

```mermaid
flowchart TD
  R120[R12-0 baseline + karakterisasi] --> R121[R12-1 p95 window prev]
  R120 --> R122[R12-2 MarshalEnvelope]
  R120 --> R123[R12-3 weighted helper]
  R122 --> CP1[CP-R12-1]
  R123 --> CP1
  R121 --> CP1
  R120 --> R124[R12-4 model validation helpers]
  R124 --> R125[R12-5 batch validasi hop routing]
  R125 --> R126[R12-6 preload probeHop]
  R126 --> R127[R12-7 batch saveConnections]
  R127 --> R128[R12-8 batch discover]
  R128 --> R129[R12-9 enrichment name-map]
  R129 --> CP2[CP-R12-2]
  R120 --> R1210[R12-10 paging/windowWhere/migrasi/fixture]
  R1210 --> R1211[R12-11 reset-period source of truth]
  R1211 --> R1212[R12-12 UI timers + useAdminList]
  R1212 --> R1213[R12-13 docs + penutupan issue]
  CP2 --> R1210
  R1213 --> CP3[CP-R12-4 final gate]
```

Urutan sengaja: unit termurah dan paling aman dulu (p95, envelope, weighted), helper bersama sebelum batching yang memakainya (model helpers → hop validation → probe preload), lalu batching penyimpanan, enrichment, helper platform, source-of-truth, UI terakhir (karena butuh rebuild bundle), dan penutupan issue di akhir. `make verify` + `./scripts/verify.sh` harus hijau setelah setiap unit.

### R12-0: Baseline + karakterisasi guardrail

- Does: mencatat baseline terukur (sudah diambil 2026-12-29: `./scripts/verify.sh` → `verify: OK (all stages)`, `git status` bersih di HEAD `35fdbc8`); menambah test karakterisasi yang mengunci perilaku yang akan disentuh: (a) fallback envelope `auth.go`/`handler.go` byte-identik dengan `NewError(reqID, CodeInternalError, "internal")` + marshal; (b) urutan error validasi hop (target sebelum fallback) di `registry/routing_test.go`; (c) `TestSummaryWindowP95SplitAndCount` tetap hijau sebagai jangkar p95. Test ini hanya menambah assertion, tidak mengubah kode produksi.
- Done when: ketiga test karakterisasi hijau; `git diff` hanya menambah test.
- Proof: `go test ./internal/proxy/ ./internal/console/ ./internal/registry/ ./internal/usagelog/ -run 'Test.*(Envelope|Fallback|RoutingRuleValidation|SummaryWindowP95)' -count=1` (nama test disesuaikan yang ditambahkan) && `./scripts/verify.sh`
- Touches: `internal/proxy/*_test.go`, `internal/console/*_test.go`, `internal/registry/routing_test.go`, `internal/usagelog/usagelog_test.go`
- Depends on: none. Size: S.

### R12-1: Lewati p95 untuk window sebelumnya (#11, #14)

- Does: menambah `SummaryWindowWithP95(ctx, from, to, withP95 bool)` (atau opsi) di `internal/usagelog/usagelog.go`; `SummaryWindow` menjadi wrapper `withP95=true`. `internal/console/handlers.go` memanggil dengan `withP95=false` untuk window sebelumnya (`prev`), `true` untuk window saat ini. Payload response tidak berubah (field `p95_latency_ms` berasal dari `sum`, bukan `prev`).
- Done when: `go test ./internal/usagelog/ -run TestSummaryWindow` hijau; test baru membuktikan `withP95=false` mengembalikan `P95LatencyMS == 0` dengan agregat lain identik; grep menunjukkan satu-satunya pemanggil p95 adalah window saat ini.
- Proof: `go test ./internal/usagelog/ ./internal/console/ -count=1 && ./scripts/verify.sh`
- Touches: `internal/usagelog/usagelog.go`, `internal/usagelog/usagelog_test.go`, `internal/console/handlers.go`
- Depends on: R12-0. Size: S.

### R12-2: `openaiapi.MarshalEnvelope` + satukan fallback (#10, #14)

- Does: menambah `MarshalEnvelope(env *Envelope) []byte` di `pkg/openaiapi/errors.go` (marshal error → fallback literal yang sama persis dengan yang ada sekarang); `internal/console/auth.go` `failCode` dan `internal/proxy/handler.go` `writeErrorBody`/`mustJSON` memakai helper ini; derivasi status tetap via `openaiapi.Status`. Literal fallback tidak lagi ada di dua package.
- Done when: test karakterisasi R12-0 tetap hijau; `grep -rn 'internal_error' internal/console internal/proxy` tidak lagi mengembalikan literal envelope; `go vet ./...` bersih.
- Proof: `go test ./pkg/openaiapi/ ./internal/console/ ./internal/proxy/ -count=1 && ./scripts/verify.sh`
- Touches: `pkg/openaiapi/errors.go`, `pkg/openaiapi/errors_test.go`, `internal/console/auth.go`, `internal/proxy/handler.go`
- Depends on: R12-0. Size: S.

### R12-3: Helper weighted round-robin bersama (#10)

- Does: menambah `pkg/weighted` (`PickIndex(ids []int64, weights []int, live map[int64]bool, state map[int64]int, skip func(id int64) bool) int`): prune `state` terhadap `live`, `w<=0→1`, akumulasi, seleksi, pengurangan `total`; `skip` (cooling di proxy, `nil` di probe) memfilter sebelum akumulasi. `registry.pickWeighted` dan `proxy.failover.order` memakai helper ini; state/mutex tetap milik masing-masing package. Doc comment menulis eksplisit boundary skip-cooldown.
- Done when: test unit `pkg/weighted` membuktikan distribusi bobot, prune live, `w<=0→1`, dan skip; test probe (`TestProbeModel*`) dan failover/proxy (`TestRouting*`, `TestProxy*`) hijau tanpa perubahan perilaku.
- Proof: `go test ./pkg/weighted/ ./internal/registry/ ./internal/proxy/ -count=1 && ./scripts/verify.sh`
- Touches: `pkg/weighted/weighted.go`, `pkg/weighted/weighted_test.go`, `internal/registry/probe.go`, `internal/proxy/failover.go`
- Depends on: R12-0. Size: M.

### R12-4: Helper validasi model bersama (#10)

- Does: menambah `normalizeModelName(model string) (string, error)` (trim, kosong, `> modelNameMax`) dan `modelRegistered(ctx, providerID, model) (bool, error)` (`SELECT COUNT(*) ... COLLATE NOCASE`) di `internal/registry/models.go` (atau file bersama yang diimpor `probe.go`/`routing.go`/`routing_probe.go`). Caller mempertahankan mapping errornya sendiri (`ErrModelNotFound` vs `ErrValidation` vs `"not_found"`).
- Done when: test karakterisasi validasi model hijau; tidak ada duplikasi query `COUNT(*) ... provider_models` di empat tempat lagi; perilaku error per caller tidak berubah (test yang ada hijau).
- Proof: `go test ./internal/registry/ -count=1 && ./scripts/verify.sh`
- Touches: `internal/registry/models.go`, `internal/registry/probe.go`, `internal/registry/routing.go`, `internal/registry/routing_probe.go`
- Depends on: R12-0. Size: M.

### CP-R12-1: Checkpoint DRY inti

- Does: gate setelah R12-1–R12-4.
- Done when: `make verify && ./scripts/verify.sh && go test -race ./...` hijau; tidak ada diff di `internal/console/static/` (belum ada unit UI).
- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`
- Touches: none (gate only).
- Depends on: R12-1, R12-2, R12-3, R12-4. Size: S.

### R12-5: Batch validasi hop routing (#11, #14)

- Does: mengganti `validateHopInput` per hop di `internal/registry/routing.go:101-147` dengan preload: satu `SELECT id FROM providers WHERE id IN (...)` dan satu query model `IN` (case-folded, via `modelRegistered` batch atau query `IN` + map), lalu evaluasi urutan error target-then-fallback di Go (provider tidak ditemukan → model tidak ditemukan, per hop, sesuai urutan saat ini). `ruleExists` tetap satu query. Worst case 10 hop: 21 query → 3 query.
- Done when: `TestRoutingRuleValidation` dan `TestRoutingRuleCRUD` hijau, termasuk kasus hop target tidak valid + fallback tidak valid (target dilaporkan dulu); test baru menghitung jumlah query via `EXPLAIN`/instrumentasi atau assertion perilaku yang setara (error pertama sama).
- Proof: `go test ./internal/registry/ -run 'TestRouting' -count=1 && ./scripts/verify.sh`
- Touches: `internal/registry/routing.go`, `internal/registry/routing_test.go`
- Depends on: R12-4. Size: M.

### R12-6: Preload `probeHop` (#11)

- Does: sebelum loop di `internal/registry/routing_probe.go:67-145`, preload provider/model/connections/live dengan `IN (...)` (satu query per kategori); `probeHopWithState` membaca dari map preload, bukan query per hop. Probe upstream tetap berurutan dan berhenti di 200 pertama (kontrak O24 — tidak ada paralelisasi fetch). Kegagalan preload tidak mengabort request: `ProbeRule` jatuh kembali ke `probeHop` per-hop (seperti sebelum R12-6), sehingga kegagalan DB dilaporkan per-hop (`provider_unavailable`), bukan `ErrStoreUnavailable` whole-request.
- Done when: test probe routing (`TestRoutingRuleProbe*` atau setara) hijau; urutan hop dan hasil `RuleProbeHop` identik; tidak ada `probeConnections`/`probeLiveConnections` di dalam loop preload; `TestProbeRulePreloadFailureFallsBackPerHop` mengunci semantik per-hop saat preload gagal.
- Proof: `go test ./internal/registry/ -run 'Test.*Probe' -count=1 && ./scripts/verify.sh`
- Touches: `internal/registry/routing_probe.go`, `internal/registry/routing_probe_test.go` (atau file test yang ada)
- Depends on: R12-5. Size: M.

### R12-7: Batch `saveConnections` (#11, #14)

- Does: mengganti `SELECT COUNT(*)` + `DELETE` per ID di `internal/registry/registry.go:211-215,304-310` dengan satu `SELECT id FROM connections WHERE provider_id = ?` + satu `DELETE ... WHERE provider_id = ? AND id IN (...)`. `LastInsertId` untuk enkripsi AAD pada `insertConnection` dipertahankan.
- Done when: test save provider/connections hijau (full-replace: connection lama terhapus, yang baru tersimpan, enkripsi tetap valid); tidak ada loop per-ID untuk delete.
- Proof: `go test ./internal/registry/ -run 'Test.*(Provider|Connection)' -count=1 && ./scripts/verify.sh`
- Touches: `internal/registry/registry.go`, `internal/registry/registry_test.go`
- Depends on: R12-6. Size: M.

### R12-8: Batch discovery + map case-folded (#11, #14)

- Does: `internal/registry/discover.go:182-205`: multi-row `INSERT`/`DELETE` bertahap dengan batas ~999 variabel SQLite (chunking), `existingInSlice` O(M·N) diganti map case-folded. `added`/`removed`/`total`, urutan, dan satu transaksi tetap sama; batas `discoverMaxIDs` (1000) dipertahankan.
- Done when: `TestDiscoverModels*` hijau (termasuk `TestDiscoverModelsFullSync`, `TestDiscoverModelsKeepsReferencesToRemovedModel`); tidak ada INSERT/DELETE per baris di loop.
- Proof: `go test ./internal/registry/ -run 'TestDiscover' -count=1 && ./scripts/verify.sh`
- Touches: `internal/registry/discover.go`, `internal/registry/discover_test.go`
- Depends on: R12-7. Size: M.

### R12-9: Name-map `id→name` enrichment log (#11, #14)

- Does: menambah name-map satu query (`SELECT id, name FROM providers WHERE id IN (...)`, pola sama dengan `access/virtual_keys.go:308` yang sudah ada) di `internal/console/logs.go` dan pola serupa di `internal/console/virtual_keys.go:216-236`; `ListProviders` (2 query) dan `RoutingSnapshot` tidak lagi dipanggil per halaman untuk enrichment. Deleted provider tetap resolve ke `""`.
- Done when: test enrichment (`internal/proxy/enrichment_test.go`, `internal/console/logs_test.go`) hijau; provider yang dihapus tetap menampilkan `""`; jumlah query per halaman turun dari 4 ke 1–2 (dibuktikan test atau komentar terukur).
- Proof: `go test ./internal/console/ ./internal/proxy/ -count=1 && ./scripts/verify.sh`
- Touches: `internal/console/logs.go`, `internal/console/virtual_keys.go`, `internal/console/logs_test.go`
- Depends on: R12-8. Size: M.

### CP-R12-2: Checkpoint N+1 selesai

- Does: gate setelah R12-5–R12-9.
- Done when: `make verify && ./scripts/verify.sh && go test -race ./...` hijau; tidak ada query per-item tersisa di jalur console/registry yang dicakup #11.
- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`
- Touches: none (gate only).
- Depends on: R12-9. Size: S.

### R12-10: Helper platform/usagelog/test bersama (#10)

- Does: empat ekstraksi independen dalam satu unit:
  1. `pkg/paging.Normalize(page, pageSize, max int) (int, int, error)` + `Offset(page, pageSize) int` (P4); dipakai `registry/models.go`, `registry/routing.go`, `access/virtual_keys.go`, `console/helpers.go` — pesan error per caller dipertahankan.
  2. `windowWhere(from, to time.Time, toInclusive bool) (string, []any, error)` di `internal/usagelog` menggantikan `from is after to` di tiga tempat (`:356,474,521`) dan predicate `<=` vs `<` (verifikasi: `SummaryWindow` `>= from`/`< to`; `Count` dan `List` keyset tetap apa adanya bila predicate berbeda).
  3. `hasColumn`/`addColumnsIfMissing` di `internal/platform/platform.go` menggantikan loop migrasi duplikat (`:384-397`, `:480-499`, single check `:284-290,324-333,422-431`).
  4. `platform.OpenTestDB(t)` menggantikan fixture duplikat di 4 package / 6 call site; builder request HTTP tes bersama untuk `proxy_test.go` dan `virtual_keys_test.go` (`fiberTestConfig` sudah satu — satukan `do`/`newRequest` bila duplikat masih ada).
- Done when: semua test yang ada hijau; `grep -rn 'filepath.Join(t.TempDir(), "goga.db")' internal/*/*_test.go` hanya mengembalikan definisi fixture (`OpenTestDB` di `platform.go` dan `tempDBPath` di `platform_test.go` — package platform sendiri tidak bisa memakai `OpenTestDB` karena fixture itu dibangun di atas `Open`); pesan error paging/window identik.
- Proof: `go test ./... -count=1 && ./scripts/verify.sh`
- Touches: `pkg/paging/`, `internal/usagelog/usagelog.go`, `internal/platform/platform.go`, `internal/registry/models.go`, `internal/registry/routing.go`, `internal/access/virtual_keys.go`, `internal/console/helpers.go`, test fixtures
- Depends on: CP-R12-2. Size: L.

### R12-11: Sumber tunggal reset period + generator + hash check (#10, #14)

- Does: `pkg/periods` menjadi sumber tunggal (ordered list 9 kode + label/short untuk UI + set valid). `access.ValidPeriods` diturunkan darinya. `cmd/gen-reset-periods` menghasilkan `ui/src/lib/resetPeriods.ts` (menggantikan `RESET_PERIODS` di `format.ts`) dan `docs/architecture/schema.sql` dari `internal/platform/schema.sql`. `scripts/source-truth-check.sh` (dipanggil dari `scripts/verify.sh`) memverifikasi: TS hasil generate cocok dengan `pkg/periods`, dan kedua file schema identik (`cmp`). Bentuk CHECK SQL tidak berubah.
- Done when: `go test ./pkg/periods/ ./internal/access/ -count=1` hijau; `scripts/source-truth-check.sh` hijau dan gagal bila file diubah manual; `ui-parity-check.sh` tetap hijau.
- Proof: `go run ./cmd/gen-reset-periods && git diff --exit-code && ./scripts/source-truth-check.sh && (cd internal/console/ui && bun run build) && ./scripts/verify.sh`
- Touches: `pkg/periods/`, `cmd/gen-reset-periods/`, `internal/access/virtual_keys.go`, `internal/console/ui/src/lib/format.ts`, `internal/console/ui/src/lib/resetPeriods.ts`, `docs/architecture/schema.sql`, `scripts/source-truth-check.sh`, `scripts/verify.sh`
- Depends on: R12-10. Size: M.

### R12-12: Timer copy + `useAdminList` (#12, #10, #14)

- Does: (1) `ui/src/pages/dialogs/SecretBlock.tsx` dan `DetailSheet.tsx`: simpan timer di `useRef`, `clearTimeout` di cleanup `useEffect` pada `copied` (atau clear sebelum jadwal baru); teks "Copied" tetap 2 detik. (2) Ekstrak `ui/src/hooks/useAdminList` dari `RoutingRules.tsx` dan `VirtualKeys.tsx` (state list/loading/deleting/deleteTarget + `confirmDelete`); guard `if (deleting) return` dan `onOpenChange={(o) => !o && !deleting && setDeleteTarget(null)}` dipertahankan eksplisit di hook (verifikasi konteks `VirtualKeys.tsx:97` — bila guard itu bukan di `confirmDelete`, hook tetap mewajibkannya). Rebuild bundle `internal/console/static/`.
- Done when: `bun run build` hijau; `ui_test.go` + `ui-parity-check.sh` hijau; `grep -rn 'setTimeout' ui/src/pages/dialogs/` tidak ada lagi tanpa cleanup; guard `!deleting` ada di hook dan kedua halaman tidak lagi menduplikasi logika delete.
- Proof: `(cd internal/console/ui && bun run build) && go test ./internal/console/ -run UI -count=1 && ./scripts/ui-parity-check.sh && ./scripts/verify.sh`
- Touches: `ui/src/pages/dialogs/SecretBlock.tsx`, `ui/src/pages/dialogs/DetailSheet.tsx`, `ui/src/hooks/useAdminList.ts`, `ui/src/pages/RoutingRules.tsx`, `ui/src/pages/VirtualKeys.tsx`, `internal/console/static/`
- Depends on: R12-11. Size: M.

### R12-13: Docs + penutupan issue (#13, #15)

- Does: (1) Audit ulang dead code ringan: `go vet ./...` + `grep -row` referensi eksak untuk deklarasi non-test, dan `codebase-memory` `search_graph(max_degree=0, exclude_entry_points=true)` + `check_index_coverage` bila MCP terhubung; catat hasilnya di komentar #13 dan tutup sebagai "no defect found" (P6). (2) Sinkronkan `docs/architecture/building-blocks.md` (helper baru: `pkg/weighted`, `pkg/paging`, `pkg/periods`, `platform.OpenTestDB`), `docs/architecture/fitness.md` (gate `source-truth-check`), dan `docs/architecture/data.md` (sumber tunggal reset period + batching discovery) bila ada klaim yang berubah. (3) Centang seluruh `tasks/todo.md` v12 dan tutup issue #10, #11, #12, #14, #15 di GitHub (hanya setelah CP-R12-4 hijau).
- Done when: audit ulang tercatat; docs tidak lagi menyebut pola lama; semua issue #10–#15 tertutup dengan referensi commit.
- Proof: `go vet ./... && grep -rn 'pickWeighted\|mustJSON' internal/ pkg/ | wc -l` (17 di HEAD 5be7487: satu wrapper `pickWeighted` di `registry/probe.go` di atas `pkg/weighted`, dipakai 4 pemanggil produksi — `probe.go`, `discover.go`, dan `routing_probe.go` dua kali (`probeHop` yang dipulihkan sebagai fallback preload + `probeHopWithState`); 1 definisi `mustJSON` di `proxy/handler.go` untuk payload non-envelope + 3 hit di `proxy_test.go` — bukan duplikat, lihat R12-3/R12-2) && `make verify && ./scripts/verify.sh`
- Touches: `docs/architecture/building-blocks.md`, `docs/architecture/fitness.md`, `docs/architecture/data.md`, `tasks/todo.md`
- Depends on: R12-12. Size: S.

### CP-R12-4: Final gate

- Does: gate akhir seluruh routing v12.
- Done when: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` hijau; `git status` hanya memuat diff unit v12; semua issue #10–#15 tertutup.
- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...`
- Touches: none (gate only).
- Depends on: R12-13. Size: S.

### Risiko dan mitigasi

| Risiko | Mitigasi |
|---|---|
| Batch `IN` mengubah urutan error validasi hop | Test karakterisasi R12-0 + `TestRoutingRuleValidation`; evaluasi urutan error tetap di Go setelah preload (R12-5) |
| `pkg/weighted` mengubah distribusi bobot (prune/skip) | Test unit distribusi + `TestProbeModel*` dan test failover hijau sebelum commit; state/mutex tetap per-package |
| `windowWhere` menyamakan predicate `<=` vs `<` yang sengaja berbeda | Parameter `toInclusive` eksplisit; `List` keyset (`started_at < ? OR (started_at = ? AND request_id < ?)`) tidak disentuh kecuali terbukti sama |
| Generator reset-period menyentuh CHECK SQL | `internal/platform/schema.sql` tetap sumber; `docs/architecture/schema.sql` hasil copy terverifikasi `cmp`; `data-check.sh` tetap gate |
| `useAdminList` kehilangan guard `!deleting` yang hanya di satu halaman | Guard diwajibkan di hook (bukan di halaman) dan diverifikasi dengan grep + `ui-parity-check`; `deleting` state tetap di hook |
| Rebuild bundle menghasilkan diff besar | Satu unit = satu build (R12-11/R12-12); hash asset dibaca dari `index.html` oleh `.verify` |
| Issue ditutup sebelum gate hijau | Penutupan issue hanya di R12-13 setelah CP-R12-4; `gh issue close` bukan bukti — commit + gate adalah buktinya |

### Catatan
- Tidak ada unit yang mengubah kontrak API, skema DB, atau perilaku pengguna (P1); tidak ada ADR baru.
- Plan v11 sudah seluruhnya tercentang sebelum bagian ini ditambahkan; tidak ada unit incomplete yang tertimpa.
- #14 adalah indeks gabungan: semua itemnya tercakup oleh unit #10/#11/#12 di atas; tidak ada unit khusus #14.

## Routing v13 (2026-12-31) — Penutupan seluruh temuan code review 2026-12-31

Restated request: seluruh temuan code review 2026-12-31 (dead code, memory leak/cache, duplikasi DRY, performa hot path, kejujuran status error, security kecil) harus ditutup tuntas tanpa sisa — tidak ada temuan yang ditunda, dikecualikan, atau ditandai "follow-up" — dengan `./scripts/verify.sh` hijau di setiap unit.

Primary skill: `se-plan-verifiable-units` untuk urutan unit, `se-test-first` untuk tiap unit (karakterisasi dulu, lalu perbaikan), `se-review-change` untuk review diff sebelum unit ditutup, dan `se-harden-security` untuk unit cookie/redirect. Tidak ada ADR baru: tidak ada kontrak API, skema DB, atau perilaku pengguna yang berubah — hanya perbaikan internal, ekstraksi helper, dan pengetatan security yang tidak mengubah alur sukses.

Konteks pemetaan kode: verifikasi ulang pada HEAD `5c8f8a2` (worktree bersih) dengan `grep`, pembacaan source langsung, dan dua repro test sementara (sudah dihapus): LRU eviction (`policies=1024 order=1024` → setelah burst 8 goroutine pada satu key + satu load baru: `policies=1 order=1`) dan `SummaryWindow` zero-window (`usagelog: store unavailable: SQL logic error: incomplete input (1)`). Nomor baris di bawah mengacu pada simbol/fungsi, bukan baris, karena baris bisa bergeser.

### Bukti temuan (terukur, 2026-12-31, HEAD 5c8f8a2)

| # | Temuan | Bukti | Akar masalah |
|---|---|---|---|
| E1 | `SummaryWindow`/`SummaryWindowWithP95` dengan window nol menghasilkan SQL invalid | `internal/usagelog/usagelog.go:552` `FROM request_log WHERE `+`where` kosong; repro: `SQL logic error: incomplete input (1)`; `Count` di `:589-593` sudah menangani `where == ""` → `1=1` | `SummaryWindowWithP95` tidak punya fallback `1=1` seperti `Count` |
| E2 | LRU policy cache: concurrent miss burst menghapus seluruh cache | `internal/access/virtual_keys.go:435-465`: miss di-append tanpa cek duplikat; eviction `for len(s.policyOrder) >= policyCacheMax { delete(s.policies, oldest) }` menghapus 1024 entri; repro: `policies=1024` → burst 8 goroutine pada satu key → load baru: `policies=1` | Duplikat di `policyOrder` (setiap goroutine miss yang lolos generation check meng-append id yang sama) |
| E3 | `parseChatRequest` mem-parse seluruh body 4 MB | `internal/proxy/handler.go:211-230` `json.Unmarshal(body, &req)` dengan `Messages []map[string]json.RawMessage`; 8.0 ms + 4.2 MB alokasi per 4 MB body (benchmark sementara sesi review) | Decode penuh padahal proxy hanya butuh `model`, ada tidaknya `messages` non-kosong, dan `stream`; `modelValueSpan`/`skipJSONValue` sudah ada di file yang sama |
| E4 | `parseUsage` mem-parse seluruh body respons lagi | `internal/proxy/handler.go:712-720` `json.Unmarshal(body, &v)`; 5.96 ms + 4 MB alokasi untuk respons 4 MB | Decode penuh untuk satu field top-level |
| E5 | Body upstream > 32 MB dipotong diam-diam lalu dikirim 200 utuh | `internal/proxy/handler.go:604-622` `io.LimitReader(resp.Body, maxBodyBytes)` + `if int64(len(buf)) >= maxBodyBytes { break }`; sisa body tidak di-drain, status tetap 200, `error_code` kosong, JSON terpotong ke client | Tidak ada penanda truncation/error setelah batas tercapai |
| E6 | Stream yang gagal sebelum byte pertama mengirim 200 kosong | `internal/proxy/stream.go:100-120`: `if finalErr != nil && firstByteSent` — bila upstream 200 lalu putus sebelum byte pertama, client menerima `200` body 0 byte tanpa event error/`[DONE]` | Kondisi error mid-stream mensyaratkan `firstByteSent`; kasus pre-first-byte tidak ditangani |
| E7 | `bytes.Contains(line, []byte("[DONE]"))` false positive | `internal/proxy/stream.go:70`: konten token yang memuat teks `[DONE]` menandai `wroteDone=true` sehingga `data: [DONE]` tidak ditulis saat stream error | Pencocokan substring, bukan payload exact setelah `data:` |
| E8 | Alokasi per line di stream | `internal/proxy/stream.go:64` `reader.ReadBytes('\n')`; 500 chunk: 2014 alloc / 207 KB; `ReadSlice` 1012 alloc / 150 KB (benchmark sementara sesi review) | `ReadBytes` mengalokasikan buffer baru tiap baris; `w.Write` menyalin byte sebelum buffer berubah, jadi `ReadSlice` aman selama line < `sseBuf` |
| E9 | `failover.order` mengalokasikan slice `out` per request | `internal/proxy/failover.go:76-96` `out := make([]registry.Connection, n)`; `liveScratch`/`idsScratch`/`weightScratch` sudah di-pool | `out` tidak di-pool padahal pola scratch sudah ada |
| E10 | Cookie sesi tidak pernah `Secure` | `internal/console/auth.go:200,231,454,462`: hanya `HTTPOnly` + `SameSite`; `grep Secure` → 0 hasil; deployment HTTPS (`GOGA_PUBLIC_URL=https://…`) tetap mengirim cookie lewat HTTP | Tidak ada penurunan dari konfigurasi publik HTTPS |
| E11 | `safeReturnPath` menerima `/\evil.com` | `internal/console/auth.go:293-298`: hanya menolak `//`, tidak menolak `\`; Chromium/WebKit menormalisasi `\` ke `/` sehingga menjadi protocol-relative redirect | Tidak ada penolakan backslash / validasi `url.Parse` |
| E12 | Query `IN (...)` dibangun ulang di 8+ tempat | `internal/registry/discover.go:190,212`, `registry.go:325`, `routing.go:193,232,309`, `routing_probe.go:188,225`, `access/virtual_keys.go:302`; 10 site `strings.Join(placeholders` | Tidak ada helper `platform.InClause(n)` / arg builder |
| E13 | `clonePolicy` + `cloneI64` + `cloneStr` duplikat | `internal/access/virtual_keys.go:536-565`: tiga helper dengan pola sama `if v == nil { return nil }; out := *v; return &out` | Tidak ada generic `clonePtr[T any]` |
| E14 | `OpenTestDB` membawa `testing` ke binary production | `internal/platform/platform.go:106`; `go run deadcode ./...` → unreachable func `OpenTestDB`; binary 25,008,822 → 24,975,716 bytes tanpa import (~33 KB) | Fixture test didefinisikan di file production tanpa build tag |
| E15 | Dead code: `mustJSON`, `periods.Valid/Codes/SQLList/join` | `go run deadcode ./...` → `mustJSON` (`internal/proxy/handler.go:776`, hanya dipakai `proxy_test.go:707`), `periods.Valid/Codes/SQLList/join` (`pkg/periods/periods.go:43-70`, tanpa caller di `internal/`/`cmd/`); `scripts/source-truth-check.sh` meng-hardcode CHECK string | Deklarasi tidak dipakai produksi |
| E16 | `openaiapi.ChatRequest` tidak direferensikan | `grep -rn ChatRequest --include=*.go` → hanya deklarasi di `pkg/openaiapi/types.go:24` (dokumen sebagai "published minimal wire example") | Dead type yang diklaim publik tanpa pemakai; perlu diputuskan: hapus atau dipakai |
| E17 | Duplikasi UI: `useAdminList` + `Pagination` + probe toast + copy timer | `Dashboard.tsx:190-283` vs `Logs.tsx:110-235` (cursors + `goToPage` + `onRefresh`); `Providers.tsx:299` vs `RuleDialog.tsx:261` (toast probe identik); `DetailSheet.tsx:32-43` vs `SecretBlock.tsx:11-25` (timer copy identik) | Tidak ada hook/helper bersama |
| E18 | Observability tipis: `slog` hanya 1 tempat | `grep -rn "slog\." internal --include=*.go` (non-test) → 1 hasil (`usagelog.go:187`); `internal/registry/registry.go:152` `s.dirty = false` tanpa log; `internal/proxy` tidak mencatat drop/error | Kegagalan reload snapshot dan drop tidak terlihat di log |

### Asumsi dan keputusan

| # | Asumsi / keputusan | Bila owner menolak |
|---|---|---|
| P1 | Semua perbaikan bersifat internal: tidak ada perubahan response schema, status code, urutan error, teks UI, atau perilaku pengguna pada jalur sukses. | Unit yang mengubah perilaku (E5/E6) perlu keputusan kontrak terpisah. |
| P2 | E6: kasus gagal sebelum byte pertama tetap `200` sesuai kontrak O4, tetapi tulis event error + `[DONE]` (bukan 200 kosong). Alternatifnya mengubah status menjadi 502 — itu perubahan kontrak dan butuh ADR. | Tetap tulis event error + `[DONE]`; jangan ubah status. |
| P3 | E5: setelah batas 32 MB tercapai, drain sisa body (`io.Copy(io.Discard, resp.Body)`) dan tandai `error_code`/502 bila truncated — memilih kejujuran status (502) daripada 200 terpotong. | Bila owner ingin tetap 200, minimal drain + log warning. |
| P4 | E16: `openaiapi.ChatRequest` dihapus karena tidak ada pemakai produksi (pola yang sama dengan A40). | Pertahankan sebagai contoh wire bila memang bagian published language; tambahkan test yang memakainya. |
| P5 | E17: ekstraksi `useAdminList` hanya untuk state list/delete, bukan seluruh halaman; toast probe disatukan ke `lib/probe.ts`; timer copy menjadi `useCopyToClipboard`. | — |
| P6 | E18: menambah `slog` di titik kegagalan yang tidak terlihat (reload snapshot, drop, error failover) tanpa mengubah perilaku. | — |

### Units

### E1: `SummaryWindow` zero-window fallback `1=1`

- Does: `SummaryWindowWithP95` memakai `1=1` saat `where` kosong (sama seperti `Count`), sehingga window nol mengembalikan agregat seluruh tabel, bukan SQL invalid.
- Done when: test baru `SummaryWindow(zero, zero)` mengembalikan hasil tanpa error; test yang ada hijau.
- Proof: `go test ./internal/usagelog/ -count=1`
- Touches: `internal/usagelog/usagelog.go`, `internal/usagelog/usagelog_test.go`
- Depends on: none. Size: XS.

### E2: LRU policy cache: miss duplicate guard + eviction aman

- Does: miss hanya meng-append id bila belum ada di `policyOrder`; eviction menghapus id yang masih ada di `policies` dan berhenti saat `len(s.policies) < policyCacheMax` (atau memakai `container/list` + map). Burst 8 goroutine pada satu key tidak lagi menghapus seluruh cache.
- Done when: test karakterisasi (1024 key, burst 8 goroutine, load baru) menunjukkan `policies` tetap ≥ 1023 setelah eviction; test akses yang ada hijau.
- Proof: `go test ./internal/access/ -count=1`
- Touches: `internal/access/virtual_keys.go`, `internal/access/access_test.go`
- Depends on: none. Size: S.

### CP-V13-1: Checkpoint setelah E1–E2

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

### E3: `parseChatRequest` scanner top-level

- Does: ganti `json.Unmarshal` dengan scanner top-level yang memakai `modelValueSpan` + `skipJSONValue` (1 alloc): cari `model` (string non-kosong), `messages` (array non-kosong), `stream` (bool opsional); parity dengan 9 bentuk message yang ada.
- Done when: test parity (content string, content parts, null, tool_calls, stream true/false, model kosong, messages kosong, invalid JSON) hijau; `go test ./internal/proxy/ -count=1` hijau; body 4 MB memakai ≤ 1 KB alokasi (dibuktikan dengan test `testing.AllocsPerRun` atau benchmark).
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestParseChatRequest|TestChat'`
- Touches: `internal/proxy/handler.go`, `internal/proxy/proxy_test.go`
- Depends on: none. Size: M.

### E4: `parseUsage` scanner streaming

- Does: ganti `json.Unmarshal` dengan `json.Decoder.Token()` atau scan byte-level sampai key `usage` top-level; nilai `choices` dilewati tanpa decode ke struct besar.
- Done when: test parity (usage ada/tidak, body invalid, nested usage di choices) hijau; respons 4 MB memakai ≤ 1 KB alokasi.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestParseUsage'`
- Touches: `internal/proxy/handler.go`, `internal/proxy/proxy_test.go`
- Depends on: E3. Size: S.

### E5: Body upstream > 32 MB: drain + error jujur

- Does: setelah batas `maxBodyBytes` tercapai, drain sisa body dengan `io.Copy(io.Discard, resp.Body)` (memori tetap terbatas) dan tandai hasil sebagai truncated; handler menolak dengan 502 `provider_unavailable` + `error_code` (sesuai P3), bukan 200 terpotong.
- Done when: test dengan body > `maxBodyBytes` menunjukkan client menerima 502 + error envelope, log mencatat `error_code`; test body ≤ batas tidak berubah.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestBodyCap|TestForwardNonStream'`
- Touches: `internal/proxy/handler.go`, `internal/proxy/proxy_test.go`
- Depends on: none. Size: S.

### E6: Stream pre-first-byte error + `[DONE]` exact match

- Does: (1) saat `finalErr != nil` dan `!firstByteSent`, tetap tulis event error + `data: [DONE]` (status 200 sesuai O4, P2); (2) ganti `bytes.Contains(line, []byte("[DONE]"))` dengan exact payload check setelah `CutPrefix("data:")` + `TrimSpace` (pola yang sudah ada di `usageFromEvent`).
- Done when: test stream putus sebelum byte pertama menerima event error + `[DONE]`; test konten token yang memuat `[DONE]` tidak menandai `wroteDone`.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestStream'`
- Touches: `internal/proxy/stream.go`, `internal/proxy/stream_test.go`
- Depends on: none. Size: S.

### E7: Stream `ReadSlice` dengan fallback

- Does: ganti `reader.ReadBytes('\n')` dengan `reader.ReadSlice('\n')`; bila `err == bufio.ErrBufferFull`, fallback ke `ReadBytes`/`ReadString` untuk line panjang; `w.Write` tetap menyalin byte sebelum buffer berubah.
- Done when: test stream 500 chunk: alokasi turun (test `testing.AllocsPerRun`/benchmark) dan hasil byte-identik dengan sebelumnya; line > `sseBuf` tetap benar.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestStream' && go test ./internal/proxy/ -bench BenchmarkStream -benchtime=1x`
- Touches: `internal/proxy/stream.go`, `internal/proxy/stream_test.go`
- Depends on: E6. Size: S.

### E8: `failover.order` scratch buffer

- Does: `out` slice dipool di `failover` (field scratch seperti `idsScratch`), dikembalikan dengan menyalin ke caller sebelum unlock; tidak ada alokasi per request.
- Done when: test `order` tetap benar (distribusi bobot, cooldown di tail, semua cooling); alokasi per request turun (benchmark).
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestFailover|TestOrder'`
- Touches: `internal/proxy/failover.go`, `internal/proxy/proxy_test.go`
- Depends on: none. Size: S.

### CP-V13-2: Checkpoint setelah E3–E8

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

### E9: Cookie `Secure` dari konfigurasi HTTPS

- Does: set `Secure: true` pada `goga_session` dan state cookie saat `GOGA_PUBLIC_URL`/`RedirectURI` ber-skema `https://`; HTTP lokal tetap `Secure: false` agar dev berfungsi.
- Done when: test dengan konfigurasi https menghasilkan cookie `Secure`; konfigurasi http tetap tidak.
- Proof: `go test ./internal/console/ -count=1 -run 'TestCookie|TestAuth'`
- Touches: `internal/console/auth.go`, `internal/console/auth_test.go`
- Depends on: none. Size: S.

### E10: `safeReturnPath` menolak backslash

- Does: tolak `\` di path (atau validasi via `url.Parse` sehingga `Host == ""`); `/\evil.com` kembali ke `/admin/`.
- Done when: test `safeReturnPath` untuk `/ok`, `//evil`, `/\evil`, `\\evil`, `http://evil` sesuai.
- Proof: `go test ./internal/console/ -count=1 -run 'TestSafeReturnPath'`
- Touches: `internal/console/auth.go`, `internal/console/auth_test.go`
- Depends on: E9. Size: XS.

### E11: Helper `IN (...)` bersama

- Does: ekstrak builder placeholder `IN (...)` + args ke `platform` (atau `pkg/paging`) dan ganti 8–10 site `strings.Join(placeholders` di `registry`/`access`; perilaku query identik.
- Done when: semua test `registry`/`access` hijau; `grep -rn 'strings.Join(placeholders' internal` → 0.
- Proof: `go test ./internal/registry/ ./internal/access/ -count=1 && ! grep -rn 'strings.Join(placeholders' internal`
- Touches: `internal/platform/platform.go`, `internal/registry/*.go`, `internal/access/virtual_keys.go`
- Depends on: none. Size: M.

### E12: `clonePtr[T any]` menggantikan `cloneI64`/`cloneStr`

- Does: satu generic `clonePtr[T any]` (atau inline `out := *v; return &out`); `clonePolicy` memakainya.
- Done when: test `access` hijau; helper lama hilang.
- Proof: `go test ./internal/access/ -count=1`
- Touches: `internal/access/virtual_keys.go`
- Depends on: E11. Size: XS.

### E13: `OpenTestDB` keluar dari binary production

- Does: pindahkan `OpenTestDB` ke file test helper (build tag `//go:build test` atau `platform/testdb_test.go` + helper per-package) sehingga `testing` tidak lagi di-import file production; 6+ pemanggil diperbarui.
- Done when: `go build ./...` sukses tanpa `testing` di binary (dibuktikan dengan `go version -m`/`strings` atau `go list -deps`), `go test ./...` hijau.
- Proof: `go test ./... -count=1 && go build -o /tmp/goga ./cmd/goga && ! strings /tmp/goga | grep -q 'testing\.'`
- Touches: `internal/platform/platform.go`, `internal/platform/testdb_test.go` (baru), 6 test files
- Depends on: none. Size: S.

### E14: Hapus dead code `mustJSON` + `periods.Valid/Codes/SQLList/join`

- Does: hapus `mustJSON` (assert dipindah ke `MarshalEnvelope` di `proxy_test.go`); hapus `Valid`/`Codes`/`SQLList`/`join` dari `pkg/periods` bila tidak ada pemakai produksi (cek ulang `grep`); `scripts/source-truth-check.sh` tidak bergantung padanya (hardcoded CHECK string).
- Done when: `go run deadcode ./...` tidak lagi melaporkan symbol-symbol itu; test hijau; `./scripts/source-truth-check.sh` hijau.
- Proof: `go test ./pkg/periods/ ./internal/proxy/ -count=1 && ./scripts/source-truth-check.sh`
- Touches: `pkg/periods/periods.go`, `pkg/periods/periods_test.go`, `internal/proxy/handler.go`, `internal/proxy/proxy_test.go`
- Depends on: none. Size: S.

### E15: Putuskan `openaiapi.ChatRequest`

- Does: sesuai P4 — hapus `ChatRequest` bila tidak ada pemakai (atau tambahkan test yang memakainya sebagai published example); jangan biarkan deklarasi tanpa pemakai.
- Done when: `grep -rn ChatRequest` hanya mengembalikan pemakai nyata atau kosong; test `openaiapi` hijau.
- Proof: `go test ./pkg/openaiapi/ -count=1`
- Touches: `pkg/openaiapi/types.go`, `pkg/openaiapi/errors_test.go`
- Depends on: E14. Size: XS.

### CP-V13-3: Checkpoint setelah E9–E15

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

### E16: UI DRY: `useAdminList`, toast probe, timer copy

- Does: (1) ekstrak `useAdminList` dari `RoutingRules.tsx` dan `VirtualKeys.tsx` (state list/loading/deleting/deleteTarget + `confirmDelete` dengan guard `!deleting`); (2) satukan toast probe `Providers.tsx:299` dan `RuleDialog.tsx:261` ke helper di `lib/probe.ts`; (3) satukan timer copy `DetailSheet.tsx` dan `SecretBlock.tsx` menjadi `useCopyToClipboard`; rebuild bundle `internal/console/static/`.
- Done when: `bun run build` hijau; `bun test tests` hijau; `ui_test.go` + `ui-parity-check.sh` hijau; tidak ada lagi `setTimeout` copy tanpa cleanup di dua dialog; toast probe hanya satu implementasi.
- Proof: `(cd internal/console/ui && bun run build && bun test tests) && go test ./internal/console/ -run UI -count=1 && ./scripts/ui-parity-check.sh`
- Touches: `internal/console/ui/src/hooks/useAdminList.ts` (baru), `ui/src/lib/probe.ts`, `ui/src/pages/RoutingRules.tsx`, `ui/src/pages/VirtualKeys.tsx`, `ui/src/pages/Providers.tsx`, `ui/src/pages/dialogs/RuleDialog.tsx`, `ui/src/pages/dialogs/DetailSheet.tsx`, `ui/src/pages/dialogs/SecretBlock.tsx`, `internal/console/static/`
- Depends on: E11. Size: L.

### E17: Observability: `slog` di titik kegagalan tak terlihat

- Does: tambah log `slog` di (1) reload snapshot gagal (`registry.go:152` `s.dirty = false`), (2) drop/error failover di proxy, (3) error store di `usagelog` yang selama ini ditelan; tanpa mengubah perilaku.
- Done when: `go vet ./...` bersih; test proxy/registry/usagelog hijau; log muncul di test yang memicu kegagalan.
- Proof: `go test ./internal/registry/ ./internal/proxy/ ./internal/usagelog/ -count=1`
- Touches: `internal/registry/registry.go`, `internal/proxy/failover.go`/`handler.go`, `internal/usagelog/usagelog.go`
- Depends on: E16. Size: S.

### E18: Docs sinkron + final gate

- Does: sinkronkan `docs/architecture/building-blocks.md` (helper baru `clonePtr`, `InClause`, `useAdminList`, `useCopyToClipboard`), `docs/architecture/fitness.md` bila gate berubah, `docs/architecture/data.md` bila klaim berubah; centang `tasks/todo.md` v13.
- Done when: docs tidak menyebut pola lama; `tasks/todo.md` v13 tercentang; final gate hijau.
- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...`
- Touches: `docs/architecture/building-blocks.md`, `docs/architecture/fitness.md`, `docs/architecture/data.md`, `tasks/todo.md`
- Depends on: E17. Size: S.

### Risiko dan mitigasi

| Risiko | Mitigasi |
|---|---|
| Scanner top-level `parseChatRequest` salah parse bentuk message baru | Parity test 9 bentuk message sebelum refactor; body invalid → 400 sama seperti sebelumnya |
| `parseUsage` scanner gagal menemukan `usage` di respons aneh (whitespace, urutan key) | Test parity dengan JSON compact/pretty/urutan berbeda; fallback ke `json.Unmarshal` bila scan gagal |
| E5 mengubah 200→502 untuk body >32 MB | Sesuai P3; bila owner menolak, minimal drain + warning log, status tetap 200 |
| E6 menambah `[DONE]` pada 200 kosong | Sesuai O4 dan P2; test stream putus sebelum byte pertama |
| LRU eviction mengubah semantik cache | Test karakterisasi: 1024 key + burst + load baru; `policies` tetap ≥ 1023, hot key tetap ada |
| `ReadSlice` rusak untuk line > `sseBuf` | Fallback eksplisit ke `ReadBytes` saat `ErrBufferFull`; test line panjang |
| `out` scratch di `failover.order` bocor/race | Copy ke caller sebelum unlock; `go test -race ./...` |
| Cookie `Secure` mematahkan dev HTTP | Hanya aktif bila konfigurasi https; test dua konfigurasi |
| UI extraction mengubah perilaku guard delete | `!deleting` guard di hook; `bun test` + `ui-parity-check` |
| Docs drift | `source-truth-check.sh` tetap gate; E18 sinkronkan |

### Catatan
- Semua unit v12 sudah tercentang sebelum bagian ini ditambahkan; tidak ada unit incomplete yang tertimpa.
- Tidak ada unit yang mengubah kontrak API, skema DB, atau ADR; semua perbaikan internal + pengetatan security.
- Urutan: correctness/stability (E1–E2), hot path (E3–E8), security (E9–E10), DRY/dead code (E11–E15), UI (E16), observability (E17), docs (E18).

## Routing v14 (2027-01-01) — Penutupan seluruh temuan review 2027-01-01 (dead code, DRY, performa, stabilitas)

Restated request: seluruh temuan review 2027-01-01 (dead code `failover.order`, duplikasi scanner JSON/cache snapshot/hook pagination, performa `ValidateAPIKey`/`ListAvailableModels`/`Query`/`scopeDecision`/`clonePolicy`/stream SSE, race window `ScopeDecision`, celah validasi `allowed_ips` saat load) harus ditutup tuntas tanpa sisa — tidak ada temuan yang ditunda, dikecualikan, atau ditandai "follow-up" — dengan `./scripts/verify.sh` hijau di setiap unit.

Primary skill: `se-plan-verifiable-units` untuk urutan unit, `se-test-first` untuk tiap unit (karakterisasi dulu, lalu perbaikan), `se-review-change` untuk review diff sebelum unit ditutup, dan `se-harden-security` untuk unit validasi `allowed_ips` dan O25 rate limit.

Konteks pemetaan kode: verifikasi pada HEAD `ea575e7` (worktree bersih kecuali `tasks/plan.md` yang memang sudah staged sebelumnya) dengan pembacaan source langsung, `deadcode`, `dupl`, `go vet`, dan benchmark sementara (sudah dihapus). Nomor baris di bawah mengacu pada simbol/fungsi, bukan baris, karena baris bisa bergeser.

### Bukti temuan (terukur, 2027-01-01, HEAD ea575e7)

| # | Temuan | Bukti | Akar masalah |
|---|---|---|---|
| G1 | `failover.order` hanya dipakai test/benchmark, bukan produksi | `go run golang.org/x/tools/cmd/deadcode@latest ./internal/... ./cmd/... ./pkg/...` → `internal/proxy/failover.go:52:20: unreachable func: failover.order`; produksi memakai `orderEach` (`handler.go:380,396`) | Dua API untuk satu operasi; `orderEach` sudah menghapus alokasi per-request (tujuan v13 E8) |
| G2 | Tiga salinan loop scanner JSON top-level | `internal/proxy/handler.go:216` (`parseChatRequest`), `:426` (`modelValueSpan`), `:854` (`topLevelValue`) — `keyStart := i` muncul 3×; ketiganya memindai objek JSON dengan `skipJSONString`/`skipJSONValue`/`isStringKey` yang sama | Tidak ada helper `scanTopLevelKeys`; setiap perbaikan parser harus diterapkan tiga kali |
| G3 | Dua cache snapshot dengan struktur identik | `internal/registry/registry.go:114,131` (`Snapshot`/`reloadOnce`) vs `internal/registry/routing.go:529,545` (`RoutingSnapshot`/`reloadRoutingOnce`): RLock → cek dirty → single-flight → reload → swap; keduanya di-invalidate bersama oleh `Invalidate()` (`registry.go:102`) | Tidak ada generic `snapshot[T]`; dua mutex (`reload`, `routingReload`) |
| G4 | Dua hook pagination cursor duplikat di UI | `Dashboard.tsx:227-295` vs `Logs.tsx:187-265`: `cursors.current`, `loadFirst`, `goToPage`, `hasNext`, `pageLoading`, toast error yang sama (`"Could not refresh..."` muncul 2× di tiap file = 4 total) | `useAdminList` ada untuk RoutingRules/VirtualKeys tapi tidak dipakai di Dashboard/Logs |
| G5 | `ValidateAPIKey` 17 µs, 36 alloc di setiap request | `internal/access/access.go:212`; terukur: **17.073 ns/op, 1.112 B/op, 36 allocs/op**; `VirtualKeyPolicy` cache-hit hanya **66 ns** — autentikasi 250× lebih mahal dari bagian lain hot path; kontrak O2 menetapkan budget 10 ms p99 dan ~70 rps puncak, hasil tidak di-cache | Lookup DB + join users + parse timestamp di setiap request |
| G6 | `ListAvailableModels` 0,58 ms, 193 KB, 2.052 alloc per request `/v1/models` | `internal/registry/routing.go:605` menjalankan 2 query SQL penuh (`SELECT identifier FROM routing_rules` + `SELECT model FROM provider_models`) **setiap** `GET /v1/models`; terukur pada 5 provider/1.000 model: **0,58 ms, 193.211 B/op, 2.052 allocs/op**; O25 menetapkan budget < 10 ms, volume 20 rps | Tidak ada cache per generasi, padahal `generation` sudah ada dan di-bump oleh semua tulis |
| G7 | `Query` dengan `status_group=error` memindai seluruh tabel | `internal/usagelog/usagelog.go:387`; `EXPLAIN QUERY PLAN`: `SCAN USING INDEX idx_rl_started` + `TEMP B-TREE` tanpa filter index; terukur pada 100.000 baris (1 hari): **17–25 ms** vs 0,2 ms tanpa filter; filter `model` full table scan (**0,6 ms**) | Tidak ada partial index untuk predikat `status <> 200 OR error_code <> ''` dan `status = 200 AND error_code = ''`; hipotesis index komposit `(started_at, request_id)` dan `(status, started_at)` **terbukti tidak membantu** (24,5/25,0 ms) — hanya partial index yang menurunkan ke **0,19 ms** |
| G8 | `scopeDecision` mengalokasi 44 KB per request ber-scope | `internal/proxy/virtual_keys.go:225-296`; `grantedProviderModels` membangun `map[int64]modelPair` berisi **semua** refs (500 baris) hanya untuk mencari 100 id grant; `scopeDecision` juga membangun `grantedRules` dan `providers` map per request; terukur: **18.175 ns/op, 43.880 B/op, 6 allocs**; `scopedModelIDs` **19.299 ns/op, 46.448 B/op, 14 allocs** | Scan linear atas seluruh refs + map sementara per request; `ProviderModelRefs` sudah ada tapi belum by-id map |
| G9 | `clonePolicy` mengalokasi 944 B/4 alloc per cache hit | `internal/access/virtual_keys.go:549`; terukur dengan 100 grant: **308 ns/op, 944 B/op, 4 allocs/op** | Clone defensif 6 slice + 6 pointer di setiap read padahal policy immutable (copy-on-write seperti `Snapshot`) |
| G10 | Stream SSE 1.258 ns + 1 alokasi per baris | `internal/proxy/stream.go:80-83`; `usageFromEvent` + `isDoneEvent` keduanya `bytes.TrimSpace` + `CutPrefix`, dan `usageFromEvent` melakukan `json.Unmarshal` penuh meski 99,9% chunk tidak punya `usage`; terukur: **1.258 ns/op, 8 B/op, 1 alloc/op** per baris → 1.000 token = ~1,3 ms CPU per stream | Tidak ada gate cepat sebelum unmarshal; double `TrimSpace`/`CutPrefix` |
| G11 | `allowed_ips` tidak divalidasi saat load (hanya saat write) | `internal/access/virtual_keys.go:607-618` memvalidasi `AllowedIPs` saat input, tapi `scanVirtualKey` (`:839`) hanya `json.Unmarshal` ke `[]string` tanpa `parseIPOrCIDR`; `loadVirtualKeyPolicy` (`:527`) memvalidasi saat decode → DB berisi entri invalid membuat policy gagal load | Dua jalur baca yang tidak berbagi validasi |
| G13 | `candidates` rule path mengalokasi 12 KB/21 alloc per request | `internal/proxy/handler.go:366-398`; terukur rule 3 hop + 30 conns: **8.063 ns/op, 12.080 B/op, 21 allocs/op**; raw model 30 conns: **2.974 ns/op, 2.688 B/op, 1 alloc/op** | `subset := make([]registry.Connection, 0)` per hop + `filtered` slice + `out` slice per request |
| G12 | `GET /v1/models` tidak melewati rate limit virtual key | `internal/proxy/handler.go:571` (`ModelsHandler`) memanggil `authenticateFor` lalu `loadPolicy` tapi tidak pernah `checkVirtualKey`; `Handler` O1 melakukannya (`:170`); `grep checkVirtualKey` di `ModelsHandler` → 0 | O25 tidak menyebut rate limit — perlu keputusan owner (P6) |

### Asumsi dan keputusan

| # | Asumsi / keputusan | Bila owner menolak |
|---|---|---|
| P1 | Semua perbaikan bersifat internal: tidak ada perubahan response schema, status code, urutan error, teks UI, atau perilaku pengguna pada jalur sukses. | Unit yang mengubah perilaku (G12) perlu keputusan kontrak terpisah. |
| P2 | G5: cache `hash(rawKey) → Principal` dengan TTL 30 s; invalidate oleh `RevokeAPIKey`, `RevokeVirtualKey`, `UpdateVirtualKey`; key yang di-revoke lewat SQL manual terlihat paling lambat 30 s. | Bila owner menolak TTL, lakukan cache hanya pada hasil lookup by hash tanpa expiry — tetapi revocation jadi tidak langsung. |
| P3 | G7: partial index `idx_rl_error ON request_log (started_at, request_id) WHERE status <> 200 OR error_code <> ''` dan `idx_rl_success ... WHERE status = 200 AND error_code = ''`; migrasi v8→v9 additive (`IF NOT EXISTS`), rollback restore menghapus keduanya. | Index komposit biasa tidak membantu (terbukti 24,5 ms); bila owner menolak migrasi, filter `status_group` tetap 17–25 ms di 100k baris. |
| P4 | G9: `clonePolicy` dihapus; policy dianggap immutable dan di-swap lewat `putPolicyLocked` (copy-on-write), sama seperti `Snapshot`/`ProviderModelRefs`. | Bila owner khawatir mutation oleh caller, pertahankan clone hanya untuk slice (bukan pointer) — 308 ns → ~100 ns. |
| P5 | G8: `ProviderModelRefs` mengembalikan juga `map[int64]ModelRef` by-id yang dibangun sekali per generasi; `scopeDecision` lookup langsung, bukan scan. | Bila owner menolak menambah API, cache map di `Proxy` per generasi — lebih banyak state. |
| P6 | G12: O25 **tidak** kena rate limit (keputusan owner) karena kontrak O25 tidak menyebutnya dan client coding memanggil `/v1/models` saat start; celah didokumentasikan di `docs/architecture/contracts.md` sebagai "O25 tidak melewati checkVirtualKey". | Bila owner ingin rate limit, ubah ke unit terpisah dengan perubahan kontrak + ADR. |

### Dependency graph

```mermaid
flowchart TD
  G1[G1 hapus failover.order] --> G10[G10 gate SSE]
  G2[G2 scanTopLevelKeys] --> G8[G8 refs by-id]
  G5[G5 cache ValidateAPIKey] --> G9[G9 clonePolicy hapus]
  G3[G3 generic snapshot] --> G6[G6 cache ListAvailableModels]
  G6 --> G8
  G7[G7 partial index v9] --> G12[G12 O25 decision]
  G4[G4 UI pagination hook] --> G12
  G10 --> CP1[CP-V14-1]
  G8 --> CP2[CP-V14-2]
  G9 --> CP2
  CP1 --> CP3[CP-V14-3 final]
  CP2 --> CP3
```

### Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP-V14-1 | G1–G4, G13 | `make verify && ./scripts/verify.sh && go test -race ./...` |
| CP-V14-2 | G5–G9 | `make verify && ./scripts/verify.sh && go test -race ./...` |
| CP-V14-3 | G10–G12 | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` |

### Units

#### G1: Hapus dead code `failover.order`

- Does: hapus `func (f *failover) order(...)` dari `failover.go`; migrasikan semua pemanggil test/benchmark ke `orderEach` (callback); tidak ada API ganda.
- Done when: `go run golang.org/x/tools/cmd/deadcode@latest ./internal/... ./cmd/... ./pkg/...` tidak lagi melaporkan `failover.order`; `grep -rn '\.order(' internal/proxy` → 0; semua test proxy hijau.
- Proof: `go run golang.org/x/tools/cmd/deadcode@latest ./internal/... ./cmd/... ./pkg/... 2>&1 | grep -c 'failover.order' | grep -q '^0$' && go test ./internal/proxy/ -count=1`
- Touches: `internal/proxy/failover.go`, `internal/proxy/proxy_test.go`, `internal/proxy/bench_test.go`
- Depends on: none. Size: XS.

#### G2: Satu helper `scanTopLevelKeys` menggantikan tiga scanner JSON

- Does: ekstrak loop top-level JSON object (key span + value span) ke satu helper di `handler.go`; `parseChatRequest`, `modelValueSpan`, dan `topLevelValue` memanggilnya dengan callback `func(key []byte, val []byte) bool`; perilaku identik (termasuk trailing comma, string escape, malformed tail).
- Done when: `grep -c 'keyStart := i' internal/proxy/handler.go` → 1; test `TestParseChatRequestShapes`/`TestParseUsageShapes`/`TestRewriteModel*` hijau; body 4 MB tetap ≤ 1 KB alokasi (benchmark `BenchmarkParseChatRequest4MB`).
- Proof: `test "$(grep -c 'keyStart := i' internal/proxy/handler.go)" -eq 1 && go test ./internal/proxy/ -count=1 -run 'TestParseChatRequest|TestParseUsage|TestRewriteModel'`
- Touches: `internal/proxy/handler.go`
- Depends on: none. Size: M.

#### G3: Satu generic snapshot cache di Registry

- Does: ekstrak pola RLock→dirty→single-flight→reload→swap ke satu generic `snapshot[T]` (atau satu struct `cache[T]` dengan `dirty`/`reload` lock); `Snapshot`/`RoutingSnapshot`/`ProviderModelRefs` memakainya; `Invalidate()` tetap menandai semua dirty; dua mutex `reload`/`routingReload` menjadi satu per cache.
- Done when: `grep -c 'sync.RWMutex' internal/registry/registry.go` → 1 (bukan 2); test `TestSnapshot*`/`TestRoutingSnapshot*`/`TestProviderModelRefs*` hijau; `go vet` bersih.
- Proof: `test "$(grep -c 'sync.RWMutex' internal/registry/registry.go)" -eq 1 && go test ./internal/registry/ -count=1 -run 'TestSnapshot|TestRoutingSnapshot|TestProviderModelRefs'`
- Touches: `internal/registry/registry.go`, `internal/registry/routing.go`, `internal/registry/models.go`, `internal/registry/registry_test.go`
- Depends on: none. Size: M.

#### G4: Hook `useCursorList` menggantikan pagination duplikat di Dashboard/Logs

- Does: ekstrak state cursor pagination (`cursors`, `loadFirst`, `goToPage`, `hasNext`, `pageLoading`, toast error) ke `src/hooks/useCursorList.ts`; `Dashboard.tsx` dan `Logs.tsx` memakainya; toast `"Could not refresh..."` menjadi satu konstanta.
- Done when: `grep -rc 'Could not refresh' internal/console/ui/src/pages/*.tsx` → 0 (pindah ke hook); `bun run build` hijau; `bun test tests` hijau; `ui_test.go` hijau.
- Proof: `(cd internal/console/ui && bun run build && bun test tests) && go test ./internal/console/ -run UI -count=1`
- Touches: `internal/console/ui/src/hooks/useCursorList.ts` (baru), `ui/src/pages/Dashboard.tsx`, `ui/src/pages/Logs.tsx`, `internal/console/static/`
- Depends on: none. Size: M.

#### CP-V14-1: Checkpoint setelah G1–G4

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

#### G5: Cache `ValidateAPIKey` (hash → Principal, TTL 30 s)

- Does: `Store` menyimpan cache `map[string]cachedPrincipal` dengan TTL 30 s (atau generasi) dan `sync.RWMutex`; `ValidateAPIKey` mengembalikan cache hit tanpa DB; `RevokeAPIKey`/`RevokeVirtualKey`/`UpdateVirtualKey` meng-invalidate cache (sudah memanggil `InvalidatePolicies`, tambah `InvalidateKeyCache`); key yang di-revoke lewat SQL manual terlihat paling lambat 30 s (P2).
- Done when: test baru `TestValidateAPIKeyCached` menunjukkan panggilan kedua tidak menyentuh DB (mis. hitung query dengan hook atau bandingkan hasil dengan DB yang ditutup), cache hit ≤ 200 ns, test `TestValidateAPIKey*`/`TestRevoke*` hijau.
- Proof: `go test ./internal/access/ -count=1 -run 'TestValidateAPIKey|TestRevoke'`
- Touches: `internal/access/access.go`, `internal/access/virtual_keys.go`, `internal/access/access_test.go`
- Depends on: none. Size: S.

#### G6: Cache `ListAvailableModels` per generasi registry

- Does: `ListAvailableModels` mengembalikan hasil cache per `generation` (pola sama dengan `ProviderModelRefs`); `Invalidate()` menandai dirty; cache-hit 0 query.
- Done when: test `TestListAvailableModelsCache` (panggil 2×, hitung query dengan `EXPLAIN` atau bandingkan hasil) hijau; `TestListAvailableModels` hijau; `BenchmarkListAvailableModels` (baru) ≤ 5 µs/op.
- Proof: `go test ./internal/registry/ -count=1 -run 'TestListAvailableModels' && go test ./internal/registry/ -bench BenchmarkListAvailableModels -benchtime=1x`
- Touches: `internal/registry/routing.go`, `internal/registry/routing_test.go`
- Depends on: G3. Size: S.

#### G7: Partial index `request_log` untuk `status_group` (migrasi v9)

- Does: migrasi v8→v9 menambah `idx_rl_error ON request_log (started_at, request_id) WHERE status <> 200 OR error_code <> ''` dan `idx_rl_success ON request_log (started_at, request_id) WHERE status = 200 AND error_code = ''`; `schemaVersion` 8→9; `docs/architecture/schema.sql` + `internal/platform/schema.sql` disinkronkan (byte-identical); `scripts/data-check.sh` mendapat rehearsal v8→v9 + rollback; `Query` dengan `status_group=error` memakai index (plan menunjukkan `SCAN USING INDEX idx_rl_error`).
- Done when: `EXPLAIN QUERY PLAN` untuk `status_group=error` menampilkan `idx_rl_error`; benchmark 100k baris turun dari 17–25 ms ke ≤ 1 ms; `TestSchemaMatchesDesign` hijau; `./scripts/data-check.sh` hijau; migrasi v8→v9 rehearsal hijau.
- Proof: `go test ./internal/platform/ -run TestSchemaMatchesDesign -count=1 && ./scripts/data-check.sh && go test ./internal/usagelog/ -run TestQueryStatusGroup -count=1`
- Touches: `internal/platform/schema.sql`, `docs/architecture/schema.sql`, `internal/platform/platform.go` (schemaVersion + migrateV8toV9), `scripts/data-check.sh`, `internal/usagelog/usagelog_test.go`
- Depends on: none. Size: M.

#### G8: `ProviderModelRefs` by-id map + `scopeDecision` lookup langsung

- Does: `ProviderModelRefs` (atau fungsi baru `ProviderModelRefsByID`) mengembalikan `map[int64]ModelRef` yang dibangun sekali per generasi; `scopeDecision`/`scopedModelIDs`/`grantedProviderModels` memakai lookup langsung, bukan scan 500 refs; map sementara per request dihapus atau di-pool.
- Done when: benchmark `scopeDecision` turun dari 18 µs/44 KB/6 allocs ke ≤ 2 µs/≤ 2 KB/≤ 2 allocs; test `TestVirtualKeyScope*`/`TestModelsEndpoint*` hijau.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestVirtualKey|TestModelsEndpoint|TestScope' && go test ./internal/proxy/ -bench BenchmarkScopeDecision -benchtime=1x`
- Touches: `internal/registry/models.go`, `internal/proxy/virtual_keys.go`, `internal/proxy/handler.go`, `internal/proxy/bench_test.go`
- Depends on: G2, G3, G6. Size: M.

#### G13: `candidates` rule path: hapus alokasi per hop + filter tanpa subset

- Does: `candidates` (`internal/proxy/handler.go:366-398`) berhenti membangun `subset := make([]registry.Connection, 0)` per hop dan `filtered` saat `scopeRawModel`; `orderEach` menerima predicate filter (bukan slice) sehingga filter provider/scope dilakukan di dalam loop yang sudah ada; `out` memakai kapasitas `len(conns)` sekali.
- Done when: benchmark `candidates` dengan rule 3 hop + 30 conns turun dari 8,0 µs/12,1 KB/21 alloc ke ≤ 3 µs/≤ 2 KB/≤ 3 alloc; test `TestRoutingRuleWinsOverRawModel`/`TestRoutingRuleWeightedSplitWithFallback` hijau.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestRouting|TestCandidates' && go test ./internal/proxy/ -bench BenchmarkCandidates -benchtime=1x`
- Touches: `internal/proxy/handler.go`, `internal/proxy/failover.go`, `internal/proxy/bench_test.go`
- Depends on: G1. Size: S.

#### G9: Hapus `clonePolicy` (policy immutable + copy-on-write)

- Does: `VirtualKeyPolicy` dianggap immutable setelah `putPolicyLocked` (copy-on-write seperti `Snapshot`); `VirtualKeyPolicy` mengembalikan policy tanpa clone 6 slice + 6 pointer; `clonePolicy` dihapus; caller yang memutasi policy (jika ada) menyalin sendiri.
- Done when: `grep -c clonePolicy internal/access/virtual_keys.go` → 0; cache hit dengan 100 grant turun dari 308 ns/944 B/4 allocs ke ≤ 100 ns/≤ 100 B/≤ 1 alloc; test `TestVirtualKeyPolicy*` hijau; `go test -race ./internal/access/` hijau.
- Proof: `test "$(grep -c clonePolicy internal/access/virtual_keys.go)" -eq 0 && go test ./internal/access/ -count=1 -run 'TestVirtualKeyPolicy' && go test -race ./internal/access/`
- Touches: `internal/access/virtual_keys.go`, `internal/access/access_test.go`
- Depends on: G5. Size: S.

#### CP-V14-2: Checkpoint setelah G5–G9

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

#### G10: Gate cepat `usageFromEvent` + `isDoneEvent` di stream SSE

- Does: `usageFromEvent` memeriksa `bytes.Contains(payload, []byte("\"usage\""))` sebelum `json.Unmarshal`; `isDoneEvent` dibaca lebih dulu (atau kedua helper berbagi satu `CutPrefix("data:")` + `TrimSpace`); hasil byte-identik dengan sebelumnya.
- Done when: benchmark per baris SSE turun dari 1.258 ns/8 B/1 alloc ke ≤ 200 ns/0 B/0 alloc; test `TestSSE*` hijau; line dengan konten `"usage"` palsu tetap benar.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestSSE|TestStream' && go test ./internal/proxy/ -bench BenchmarkSSE -benchtime=1x`
- Touches: `internal/proxy/stream.go`, `internal/proxy/stream_test.go`
- Depends on: G1. Size: S.

#### G11: Validasi `allowed_ips` saat load (bukan hanya saat write)

- Does: `scanVirtualKey` (atau `loadVirtualKeyPolicy`) memvalidasi setiap entri `allowed_ips_json` dengan `parseIPOrCIDR`, sama seperti `validateVirtualKeyInput`; entri invalid → `ErrStoreUnavailable` dengan pesan jelas (bukan policy rusak yang lolos ke proxy); test unit untuk DB berisi JSON invalid.
- Done when: test `TestVirtualKeyAllowedIPsLoadInvalid` mengembalikan error; test `TestVirtualKeyAllowedIPsLoadValid` hijau; `go test ./internal/access/ -count=1` hijau.
- Proof: `go test ./internal/access/ -count=1 -run 'TestVirtualKeyAllowedIPs'`
- Touches: `internal/access/virtual_keys.go`, `internal/access/access_test.go`
- Depends on: none. Size: S.

#### G12: Keputusan O25 rate limit + dokumentasi

- Does: sesuai P6 — **tidak** menambah rate limit ke `GET /v1/models` (kontrak O25 tidak menyebutnya; client coding memanggilnya saat start); dokumentasikan di `docs/architecture/contracts.md` bahwa O25 tidak melewati `checkVirtualKey` (allowed IP + rate limit) dan alasannya; tambahkan assertion test bahwa `ModelsHandler` tidak memanggil `checkVirtualKey` (atau dokumentasikan di test).
- Done when: `docs/architecture/contracts.md` memuat kalimat eksplisit; `go test ./internal/proxy/ -run TestModelsEndpoint -count=1` hijau; tidak ada perubahan perilaku.
- Proof: `go test ./internal/proxy/ -count=1 -run 'TestModelsEndpoint' && grep -q 'tidak melewati checkVirtualKey' docs/architecture/contracts.md`
- Touches: `docs/architecture/contracts.md`, `internal/proxy/handler.go` (komentar), `internal/proxy/models_test.go` (assertion)
- Depends on: G7, G8. Size: XS.

#### CP-V14-3: Final gate

- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...`

### Risiko dan mitigasi

| Risiko | Mitigasi |
|---|---|
| G1: `order` dihapus, test/benchmark yang memakainya gagal | Migrasi semua 7 call site ke `orderEach`; test distribusi bobot/cooldown tetap jalan |
| G2: scanner baru salah parse bentuk message baru | Test parity `TestParseChatRequestShapes` + `TestParseUsageShapes` + `TestRewriteModel*` sebelum refactor; body invalid → 400 sama |
| G3: generic snapshot mengubah semantik dirty/generation | Test `TestSnapshotGeneration`/`TestSnapshotSingleFlightConcurrent`/`TestSnapshotNoCopyPerCall` hijau; `go test -race` |
| G4: hook pagination mengubah perilaku guard delete | Guard `!deleting` tetap di `useCursorList`; `bun test` + `ui_test.go` |
| G5: cache key yang di-revoke lewat SQL manual masih lolos ≤ 30 s | TTL 30 s; invalidate eksplisit dari semua API tulis; dokumentasikan di P2 |
| G6: cache `ListAvailableModels` basi setelah tulis | `Invalidate()` sudah di-bump oleh semua tulis (provider/model/rule); test `TestSnapshotGeneration` |
| G7: partial index tidak dipakai SQLite | Sudah dibuktikan: `SCAN USING INDEX idx_rl_error`; rehearsal data-check memverifikasi |
| G8: refs by-id stale setelah provider/model dihapus | Cache by-id dibangun per generasi, sama seperti `modelRefs`; dangling grant di-drop |
| G9: policy dimutasi caller | `putPolicyLocked` copy-on-write; test `-race`; bila ragu, clone slice saja (P4) |
| G10: gate `Contains` false negative untuk usage dengan escape | Test parity JSON compact/pretty/urutan key; fallback ke `json.Unmarshal` bila gate lolos |
| G11: load policy gagal untuk DB yang sudah ada dengan JSON invalid | Error jelas `ErrStoreUnavailable`; test unit; migrasi data tidak perlu |
| G12: dokumentasi drift | `grep` assertion di proof; `source-truth-check.sh` tetap gate |
| G13: predicate filter di `orderEach` mengubah urutan/hop | Test distribusi bobot + cooldown + rule hop; `go test -race` |

### Catatan

- Semua unit v13 sudah tercentang sebelum bagian ini ditambahkan; tidak ada unit incomplete yang tertimpa.
- G7 menambah migrasi skema v8→v9 (additive: `CREATE INDEX IF NOT EXISTS`) — perlu ADR? Tidak: ADR-4 additive-only, index bukan perubahan kontrak; `data-check.sh` diupdate.
- G5/G6/G8 mengubah internal state cache — perlu review `se-review-change` untuk race (`go test -race`).
- Urutan: dead code/DRY (G1–G4), performa cache (G5–G9, G13), stream + validasi + keputusan (G10–G12).

## Routing v15 (2027-01-01) — Penutupan tuntas temuan review 2027-01-01 (dead code, leak, DRY, performa, stabilitas)

Restated request: seluruh temuan review 2027-01-01 di HEAD `d4027cb` harus ditutup tuntas tanpa sisa — tidak ada dead code, tidak ada cache yang bocor/di-clear total, tidak ada duplikasi helper, tidak ada jalur yang mengabaikan context atau menyimpan kegagalan selamanya, dan halaman dashboard/logs tidak lagi scan penuh — dengan `./scripts/verify.sh` hijau di setiap unit.

Primary skill: `se-plan-verifiable-units` untuk urutan unit, `se-test-first` untuk tiap unit (karakterisasi dulu, lalu perbaikan), `se-review-change` untuk review diff sebelum unit ditutup.

Konteks pemetaan kode: verifikasi pada HEAD `d4027cb` (worktree bersih) dengan pembacaan source langsung, `deadcode`, `dupl`, `EXPLAIN QUERY PLAN`, dan probe sekali-pakai (sudah dihapus). Nomor baris mengacu pada simbol/fungsi karena baris bisa bergeser.

### Bukti temuan (terukur, 2027-01-01, HEAD d4027cb)

| # | Temuan | Bukti | Akar masalah |
|---|---|---|---|
| H1 | Kegagalan reload snapshot di-cache untuk seluruh generation | `internal/registry/snapshot.go:74-76`; probe: 5 panggilan `get()` pada satu generation dengan loader error → **1 panggilan loader**; `ListAvailableModels` memakai `getErr` sehingga mengembalikan error itu | Satu error DB transien membuat `/v1/models` 500 dan semua scope check gagal sampai ada write console yang membump generation |
| H2 | Dua loader snapshot mengabaikan `ctx` (timeout 2 s tidak berlaku) | `internal/registry/models.go:309` (`loadModelRefs(context.Context)`) dan `internal/registry/routing.go:578` (`loadAvailableModels(context.Context)`) memanggil `s.db.Query(...)` tanpa context, padahal `snapshot.go:64` membuat `context.WithTimeout` | Query yang macet (SQLite busy/lock) menahan goroutine dan single-flight lock tanpa batas |
| H3 | Dead code `Store.ProviderModelRefs` | `go run golang.org/x/tools/cmd/deadcode@latest ./internal/... ./cmd/... ./pkg/...` → `internal/registry/models.go:297:17: unreachable func: Store.ProviderModelRefs`; caller hanya `internal/registry/registry_test.go:773-805` | Sisa G8: produksi memakai `ProviderModelRefsByID()` |
| H4 | `modelRefIndex.list` hanya dipakai oleh H3 | `grep -rn '\.list\b' internal/registry` → satu-satunya pembaca `models.go:298` (method H3); tidak ada pemakaian produksi lain | Setelah H3 dihapus, `list` dan `modelRefIndex` sendiri jadi dead |
| H5 | Duplikasi helper `appendUniqueID` vs `appendUniqueInt64` | `internal/console/logs.go:65` dan `internal/console/virtual_keys.go:369` identik byte-per-byte (linear scan `[]int64`) | Tidak ada helper bersama |
| H6 | Duplikasi pemetaan status upstream → `(code, message)` | `internal/registry/probe.go:200-214` dan `internal/registry/discover.go:47-58` menulis switch 401/404/429/default yang sama; pesan `not_found` berbeda (disengaja per konteks) | Tidak ada helper bersama |
| H7 | Duplikasi parsing `from`/`to` RFC3339 | `internal/console/logs.go:96-106` dan `internal/console/handlers.go:485-495` menulis loop `time.Parse(time.RFC3339)` identik | Tidak ada helper bersama |
| H8 | `keyCache` di-clear total saat 1024 entri | `internal/access/access.go:298` (`if len(s.keyCache) >= keyCacheMax { s.keyCache = make(...) }`); probe: 1500 key aktif → 952 entri tersisa, pass kedua **18,5 µs/op** (tanpa cache hit) vs hit **169 ns** | Bukan LRU; cache auth praktis mati di atas 1024 key aktif |
| H9 | Aggregate `SummaryWindow` memindai tabel | `internal/usagelog/usagelog.go:550-560`; `EXPLAIN QUERY PLAN` → `SEARCH request_log USING INDEX idx_rl_started (started_at>? AND started_at<?)` lalu baca setiap baris (bukan covering). Probe 200k row: **132 ms**; setelah covering index `(started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens)`: **52 ms** (−61%) | Tidak ada covering index; p95 sendiri sudah benar (`INDEXED BY idx_rl_latency_started`, ~67 ms di 1M row) — koreksi dari laporan sebelumnya |
| H10 | Filter `model` / `error_code` tanpa index | `internal/platform/schema.sql:164-172` hanya `idx_rl_started`, `idx_rl_user_started`, `idx_rl_latency_started`, `idx_rl_error`, `idx_rl_success`; probe: `Query model filter` dan `error_code filter` → `SEARCH ... idx_rl_started` + `USE TEMP B-TREE FOR LAST TERM OF ORDER BY` (366/404 µs di 100k) | Sort setelah scan window |
| H11 | `DB.Path()` tanpa caller | `internal/platform/platform.go:135`; `grep -rn '\.Path()' --include='*.go' .` → tidak ada pemanggil di luar `c.Path()` milik fiber | Method sisa |
| H12 | Probe cache policy: hit menserialisasi writer | `internal/access/virtual_keys.go:444-450`: setiap hit mengambil `s.polMu.Lock()` untuk `touchPolicyLocked`; probe 1/8/32 worker: 47 / 81 / 85 ns/op | Kontensi lock; `touchPolicyLocked` linear scan `policyOrder` |

### Asumsi dan keputusan

| # | Asumsi / keputusan | Bila owner menolak |
|---|---|---|
| P1 | Semua perbaikan internal: tidak ada perubahan response schema, status code, urutan error, teks UI, atau perilaku pengguna pada jalur sukses. | Unit yang mengubah perilaku perlu keputusan kontrak terpisah. |
| P2 | H1: kegagalan load tidak di-cache per generation; request berikutnya mencoba lagi (retry). Perilaku `nilOnFail` tetap (nil saat gagal) dan `failLog` tetap. | Bila retry tiap request dianggap terlalu berat, pakai TTL error sangat pendek (1 s) — tetap unit yang sama. |
| P3 | H9: covering index `idx_rl_cover ON request_log (started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens)` via migrasi v9→v10 additive (`IF NOT EXISTS`), rollback restore menghapusnya; `data-check.sh` diperbarui. | Bila owner menolak migrasi, aggregate tetap 132 ms di 200k row. |
| P4 | H10: composite index `(model, started_at)` dan `(error_code, started_at)` — pola sama dengan `(user_id, started_at)`; migrasi v9→v10 (satu unit dengan H9 agar satu migrasi). | Bila owner menolak dua index tambahan, filter model/error tetap sort temp. |
| P5 | H8: `keyCache` diubah ke LRU dengan batas `keyCacheMax`, pola sama dengan `policyCache` (`virtual_keys.go:479`). | Bila owner ingin tetap clear-on-full, minimal dokumentasikan degradasi >1024 key. |
| P6 | H12: `touchPolicyLocked` diubah agar hit tidak mengambil write lock bila urutan sudah paling baru (cek RLock dulu) — atau tetap, karena 85 ns/op sudah jauh di bawah budget 10 ms p99. | Bila owner menerima kontensi saat ini, H12 bisa ditutup dengan dokumen saja. |
| P7 | H6: helper bersama `classifyUpstreamStatus(status int, subject string)`; pesan `not_found` disengaja berbeda (model vs model list) → parameter `subject`. | Bila owner ingin pesan identik, ubah parameter. |

### Dependency graph

```mermaid
flowchart TD
  H3[H3 hapus ProviderModelRefs] --> H4[H4 hapus list/modelRefIndex]
  H1[H1 retry snapshot gagal] --> H2[H2 ctx di loader]
  H5[H5 appendUniqueID] --> H7[H7 parse from/to]
  H6[H6 classifyUpstreamStatus] --> H2
  H9[H9 covering index v10] --> H10[H10 index model/error_code]
  H8[H8 keyCache LRU] --> H12[H12 policy hit lock]
  H1 --> CP1[CP-V15-1]
  H4 --> CP1
  H7 --> CP1
  H6 --> CP1
  H10 --> CP2[CP-V15-2]
  H8 --> CP2
  H12 --> CP2
  H11[H11 hapus DB.Path] --> CP2
  CP1 --> CP3[CP-V15-3 final]
  CP2 --> CP3
```

### Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP-V15-1 | H1–H7 | `make verify && ./scripts/verify.sh && go test -race ./...` |
| CP-V15-2 | H8–H12 | `make verify && ./scripts/verify.sh && go test -race ./...` |
| CP-V15-3 | H13 (docs) | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` |

### Units

#### H1: Retry snapshot load yang gagal (jangan cache error per generation)

- Does: `snapshot.getErr` tidak menyimpan `err` sebagai state "sudah dimuat" untuk generation ini; bila load gagal, `loaded=false` (atau `gen` tidak di-set) sehingga request berikutnya mencoba lagi. `nilOnFail` dan `failLog` tetap.
- Done when: test baru `TestSnapshotRetryAfterFailure` menunjukkan 5 `get()` pada satu generation dengan loader error → **5** panggilan loader (bukan 1); test `TestSnapshotSingleFlightConcurrent` dan `TestSnapshotNoCopyPerCall` tetap hijau.
- Proof: `go test ./internal/registry -count=1 -run 'TestSnapshot'`
- Touches: `internal/registry/snapshot.go`, `internal/registry/registry_test.go`
- Depends on: none. Size: XS.

#### H2: Loader snapshot memakai `QueryContext(ctx, ...)`

- Does: `loadModelRefs` dan `loadAvailableModels` meneruskan `ctx` ke `s.db.QueryContext(ctx, ...)`; timeout 2 s dari `snapshot.getErr` berlaku.
- Done when: kedua loader memakai `QueryContext`; `go test ./internal/registry -count=1` hijau; test baru dengan `context.WithTimeout` yang sudah expired → loader mengembalikan error context (bukan menggantung).
- Proof: `go test ./internal/registry -count=1 -run 'TestLoadModelRefsContext|TestLoadAvailableModelsContext|TestSnapshot'`
- Touches: `internal/registry/models.go`, `internal/registry/routing.go`, `internal/registry/registry_test.go`
- Depends on: H1. Size: XS.

#### H3: Hapus dead code `Store.ProviderModelRefs`

- Does: hapus method `ProviderModelRefs()` dari `models.go`; migrasikan 6 assertion di `registry_test.go:767-805` ke `ProviderModelRefsByID()` (semantik copy-on-write dan urutan tetap diuji lewat map by-id).
- Done when: `deadcode` tidak lagi melaporkan `ProviderModelRefs`; `grep -rn 'ProviderModelRefs(' internal` → 0; test registry hijau.
- Proof: `go run golang.org/x/tools/cmd/deadcode@latest ./internal/... ./cmd/... ./pkg/... 2>&1 | grep -c 'ProviderModelRefs' | grep -q '^0$' && go test ./internal/registry -count=1`
- Touches: `internal/registry/models.go`, `internal/registry/registry_test.go`
- Depends on: none. Size: XS.

#### H4: Hapus `modelRefIndex.list` dan tipe yang jadi dead

- Does: setelah H3, `modelRefIndex.list` tidak punya pembaca; hapus `list` (atau seluruh `modelRefIndex` bila hanya berisi `byID` → ganti dengan `map[int64]ModelRef`).
- Done when: `grep -rn '\.list\b' internal/registry` → 0 (di luar test yang dihapus); `deadcode` tidak melaporkan `modelRefIndex`; test registry hijau.
- Proof: `go run golang.org/x/tools/cmd/deadcode@latest ./internal/... ./cmd/... ./pkg/... 2>&1 | grep -c 'modelRefIndex\|\.list' | grep -q '^0$' && go test ./internal/registry -count=1`
- Touches: `internal/registry/models.go`, `internal/registry/registry_test.go`
- Depends on: H3. Size: XS.

#### H5: Satu helper `appendUniqueInt64` menggantikan `appendUniqueID`

- Does: hapus `appendUniqueID` dari `logs.go`; pakai `appendUniqueInt64` (atau pindahkan ke `internal/console/helpers.go` sebagai `appendUniqueInt64`) di ketiga call site `logs.go:36,39,42`.
- Done when: `grep -rn 'appendUniqueID' internal/console` → 0; `go test ./internal/console -count=1` hijau.
- Proof: `go test ./internal/console -count=1 -run 'TestLogs' && test "$(grep -rc 'appendUniqueID' internal/console/*.go | grep -v ':0$' | wc -l)" -eq 0`
- Touches: `internal/console/logs.go`, `internal/console/virtual_keys.go`
- Depends on: none. Size: XS.

#### H6: Satu helper `classifyUpstreamStatus` untuk probe dan discover

- Does: ekstrak switch status → `(code, message)` ke `internal/registry/status.go` (atau helper di `probe.go`); `probe.go:200-214` dan `discover.go:47-58` memanggilnya; parameter `subject` mempertahankan pesan `not_found` yang berbeda.
- Done when: hanya satu switch status di `internal/registry`; test `TestProbeResult` dan `TestDiscoverModels` hijau; pesan `not_found` probe tetap `"Model not found at this provider."`, discover tetap `"Model list not found at this provider."`.
- Proof: `go test ./internal/registry -count=1 -run 'TestProbe|TestDiscover' && test "$(grep -rc 'http.StatusTooManyRequests' internal/registry/*.go | grep -v ':0$' | wc -l)" -le 1`
- Touches: `internal/registry/probe.go`, `internal/registry/discover.go`, `internal/registry/registry_test.go`
- Depends on: none. Size: S.

#### H7: Satu helper parsing `from`/`to` RFC3339

- Does: ekstrak loop `time.Parse(time.RFC3339)` ke `parseTimeQuery(c, name) (time.Time, bool)` di `internal/console`; dipakai `logs.go:96-106` dan `handlers.go:485-495`; pesan error identik (`"<name> harus RFC3339"`).
- Done when: `grep -c 'time.Parse(time.RFC3339' internal/console/logs.go internal/console/handlers.go` → 0 masing-masing (di luar helper); test console hijau.
- Proof: `go test ./internal/console -count=1 -run 'TestLogs|TestSummary'`
- Touches: `internal/console/logs.go`, `internal/console/handlers.go`, `internal/console/console_test.go`
- Depends on: H5. Size: S.

#### CP-V15-1: Checkpoint setelah H1–H7

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

#### H8: `keyCache` LRU (evict entri tertua, bukan clear total)

- Does: ganti `if len(s.keyCache) >= keyCacheMax { s.keyCache = make(...) }` dengan eviction LRU (list/map ganda) yang membuang satu entri tertua; `InvalidateKeyCache` tetap clear total (write key).
- Done when: test baru `TestKeyCacheLRUEvictsOldest`: isi 1024+1 key → entri tertua terbuang, 1024 entri tersisa; `go test -race ./internal/access` hijau.
- Proof: `go test ./internal/access -count=1 -run 'TestValidateAPIKey|TestKeyCache' && go test -race ./internal/access`
- Touches: `internal/access/access.go`, `internal/access/access_test.go`
- Depends on: none. Size: S.

#### H9: Covering index `idx_rl_cover` (migrasi v9→v10)

- Does: tambah `CREATE INDEX IF NOT EXISTS idx_rl_cover ON request_log (started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens)` ke `schema.sql` + `migrateV9toV10` additive; update `scripts/data-check.sh` (v10 create/rollback); `schemaVersion = 10`.
- Done when: test baru `TestSummaryAggregateUsesCoveringIndex` menjalankan `EXPLAIN QUERY PLAN` untuk query aggregate `SummaryWindow` → `USING COVERING INDEX idx_rl_cover` (gagal tanpa index); `data-check.sh` hijau.
- Proof: `go test ./internal/usagelog -count=1 -run 'TestSummaryAggregateUsesCoveringIndex|TestSummary' && ./scripts/data-check.sh`
- Touches: `internal/platform/schema.sql`, `internal/platform/platform.go`, `scripts/data-check.sh`, `internal/usagelog/p95_bench_test.go`
- Depends on: none. Size: S.

#### H10: Composite index filter `model` dan `error_code` (satu migrasi dengan H9)

- Does: `CREATE INDEX IF NOT EXISTS idx_rl_model_started ON request_log (model, started_at)` dan `idx_rl_error_code_started ON request_log (error_code, started_at)` di `schema.sql` + `migrateV9toV10`; update `data-check.sh`.
- Done when: test baru `TestQueryPlanModelAndErrorCode` menjalankan `EXPLAIN QUERY PLAN` untuk `WHERE model = ?` → `USING INDEX idx_rl_model_started` dan untuk `WHERE error_code = ?` → `USING INDEX idx_rl_error_code_started`, keduanya tanpa `TEMP B-TREE`; test hijau tanpa perubahan index (fails without it).
- Proof: `go test ./internal/usagelog -count=1 -run 'TestQueryPlanModelAndErrorCode|TestQueryFilter' && ./scripts/data-check.sh`
- Touches: `internal/platform/schema.sql`, `internal/platform/platform.go`, `scripts/data-check.sh`
- Depends on: H9. Size: S.

#### H11: Hapus dead code `DB.Path()`

- Does: hapus `func (d *DB) Path() string` dari `platform.go` (tidak ada pemanggil).
- Done when: `grep -rn 'func (d \*DB) Path' internal/platform` → 0; `go test ./internal/platform -count=1` hijau.
- Proof: `go test ./internal/platform -count=1`
- Touches: `internal/platform/platform.go`
- Depends on: none. Size: XS.

#### H12: Hit `VirtualKeyPolicy` tidak mengambil write lock bila urutan sudah paling baru

- Does: di `VirtualKeyPolicy`, cek di bawah RLock apakah `id` sudah berada di ujung `policyOrder` (paling baru) — bila ya, return tanpa `Lock()`; bila tidak, ambil `Lock()` seperti sekarang. Perilaku LRU identik.
- Done when: benchmark `BenchmarkVirtualKeyPolicyHit` turun dari ~47 ns/op (1 worker) ke ≤ 30 ns/op, atau setidaknya tidak lebih lambat; `go test -race ./internal/access` hijau.
- Proof: `go test ./internal/access -count=1 -run 'TestVirtualKeyPolicy' && go test -race ./internal/access`
- Touches: `internal/access/virtual_keys.go`, `internal/access/access_test.go`
- Depends on: H8. Size: XS.

#### CP-V15-2: Checkpoint setelah H8–H12

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

#### H13: Dokumentasi keputusan dan sinkronisasi docs

- Does: dokumentasikan keputusan P2 (retry on failure), P3/P4 (index v10), P5 (LRU key cache), P6 (lock policy) di `docs/architecture/` sesuai format yang ada; pastikan `schema.sql` dan `docs/architecture/schema.sql` byte-identical; update `tasks/todo.md` centang semua unit v15.
- Done when: `./scripts/source-truth-check.sh` hijau; `diff internal/platform/schema.sql docs/architecture/schema.sql` → 0.
- Proof: `./scripts/source-truth-check.sh && diff internal/platform/schema.sql docs/architecture/schema.sql`
- Touches: `docs/architecture/`, `internal/platform/schema.sql`, `docs/architecture/schema.sql`, `tasks/todo.md`
- Depends on: H1–H12. Size: XS.

#### CP-V15-3: Final gate

- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...`

### Risiko dan mitigasi

| Risiko | Mitigasi |
|---|---|
| H1: retry tiap request bisa membebani DB saat error berulang | Timeout 2 s per load; error transient jarang; `failLog` tetap. Bila owner khawatir, P2 tawarkan TTL error 1 s. |
| H2: loader mengembalikan error context setelah timeout | Error dibungkus `ErrStoreUnavailable` seperti sebelumnya; test eksplisit untuk timeout. |
| H3: test `ProviderModelRefs` hilang | 6 assertion dipindah ke `ProviderModelRefsByID()` dengan semantik sama (copy-on-write, urutan). |
| H9/H10: migrasi v10 | Additive `IF NOT EXISTS`; rollback restore menghapus index; `data-check.sh` memverifikasi create + rollback. |
| H8: LRU mengganti clear-on-full | `go test -race ./internal/access`; test eviction tertua. |
| H12: perubahan lock | Cek `policyOrder` di bawah RLock; bila race, fallback ke perilaku lama. |
| H13: docs drift | `source-truth-check.sh` + `diff` di proof. |

### Catatan

- Semua unit v14 sudah tercentang sebelum bagian ini ditambahkan; tidak ada unit incomplete yang tertimpa.
- H9/H10 menambah migrasi skema v9→v10 (additive, index saja) — mengikuti ADR-4 (additive-only) dan pola v9 (G7).
- H1/H2/H8/H12 mengubah internal state cache — perlu `go test -race`.
- Urutan: correctness/stabilitas (H1–H2), dead code/DRY (H3–H7, H11), performa (H9–H10, H8, H12), docs (H13).

## Routing v16 (2027-01-01) — Penutupan tuntas temuan deep review 2027-01-01: dead code, memory, DRY, N+1, performa, stabilitas

Restated request: seluruh temuan deep review 2027-01-01 pada HEAD `d9e44e5` ditutup tuntas tanpa sisa — tidak ada dead code, tidak ada memory leak atau pertumbuhan tanpa batas, tidak ada duplikasi helper/query, tidak ada N+1 query, performa tinggi (hot path tetap ~ns, tidak ada scan tabel/loop query), dan stabilitas (tidak ada hang, race, atau kegagalan yang ditelan) — dengan `./scripts/verify.sh` hijau di setiap unit.

Primary skill: `se-plan-verifiable-units` untuk urutan unit, `se-test-first` untuk tiap unit (karakterisasi/failing test dulu, lalu perbaikan), `se-review-change` untuk review diff sebelum unit ditutup.

Konteks pemetaan kode: verifikasi pada HEAD `d9e44e5` (worktree bersih) dengan pembacaan source langsung, `deadcode -test` (0 temuan), `dupl` (0 clone), benchmark sekali-pakai (sudah dihapus), dan `go test ./internal/proxy -run TestZZ` untuk reproduksi hang. Nomor baris mengacu pada simbol/fungsi karena baris bisa bergeser.

### Bukti temuan (terukur, 2027-01-01, HEAD d9e44e5)

| # | Temuan | Bukti | Akar masalah |
|---|---|---|---|
| K1 | **Hang**: provider kirim header lalu stall body (non-stream) | `internal/proxy/handler.go:675-691` (`io.LimitReader(resp.Body, …)` tanpa batas waktu); probe `TestZZNonStreamBodyStall`: upstream flush header lalu blok → request **>3 s** dengan `Timeouts{Connect:300ms, Idle:300ms}` | Tidak ada read deadline per-attempt; `c.Context()` = `context.Background()` (fasthttp `Done()` hanya close saat shutdown), jadi cancel tidak datang dari client |
| K2 | Registry refs snapshot gagal → map kosong | `internal/registry/registry.go:95` (`nilOnFail: true`); `models.go:290`; `snapshot.go:78-80`; `proxy/handler.go:182` | DB error sesaat → `ProviderModelRefsByID()` = nil → key ber-scope dapat **403 `model_not_allowed`** (seharusnya 503) |
| K3 | `ListVirtualKeys` N+1: grant per key | `internal/access/virtual_keys.go:252-295` → `grantMap` `:784-806` **2 query per key** (provider_models + routing_rules); `GetVirtualKey` `:333-348` → `grantIDs` `:764-782` **2 query per key** | Tidak ada batch grant map untuk key yang sudah ada |
| K4 | `resolveVirtualKeyInput` N+1 per grant | `internal/console/virtual_keys.go:460-500` + `:523` → per pair: `GetProvider` (`registry.go:389-410`, 2 query) + `FindModelID` (`models.go:267-276`, 2 query) + `GetRule` per rule; 20 grant + 5 rule ≈ **90 query** sebelum write | Validasi per item, bukan batch, dan di luar transaksi |
| K5 | Dead surface hook & state UI | `internal/console/ui/src/hooks/useCursorList.ts:118-133` (return `fetchCurrent`/`applyCurrent`/`setPageSize`/`runRefresh`; Dashboard hanya memakai 4, Logs 6); `useAdminList.ts:80` (`setItems` tak dibaca); `useCopyToClipboard.ts:28` (`setCopied` hanya DetailSheet) | Escape hatch yang tidak dipakai |
| K6 | N+1 request UI: dialog virtual key | `internal/console/ui/src/pages/dialogs/VirtualKeyDialog.tsx:127-150` → setiap open: `1 (providers) + 1 (rules) + N (models per provider)` dalam `Promise.all`; `Providers.tsx:175-183` refetch `/models` tiap ganti provider; `RuleDialog.tsx:92-104` per provider saat dipilih | Tidak ada batch models endpoint; tidak ada cache lintas dialog |
| K7 | Duplikasi helper/query | `internal/registry/routing.go:273-352` vs `:354-400` (perakitan hop `ListRules`/`GetRule`); `routing.go:430,:479` (loop insert hop); `internal/proxy/handler.go:655-668` vs `internal/proxy/stream.go:190-207` (attempt: `st.attempts++`, `st.conn=&conn`, `buildUpstreamRequest`, `client.Do`); `useCursorList.ts` + `pages/Dashboard.tsx:180-233` vs `pages/Logs.tsx:134-201` (pairing summary+page); `Dashboard.tsx:212`/`Logs.tsx:140-165` (URLSearchParams from/to) | Tidak ada helper bersama |
| K8 | `providerExists` selalu dijalankan sebelum query utama | `internal/registry/models.go:183,227,268,336,381,405`; `probe.go:52`; `discover.go:61` | 2 query per operasi admin model; tidak signifikan runtime, tapi redundan |
| K9 | ErrorHandler selalu `internal_error` + `request_id: ""` | `cmd/goga/main.go:152-161` | Client tidak bisa bedakan 404/405/413 dari 500 |
| K10 | Admin auth: 1 DB read per request console | `internal/console/auth.go:493` (`GetAdmin(c.Context(), cl.ID)`); tidak ada cache seperti `keyCache` | Polling dashboard + navigasi menambah round-trip + kontensi writer |
| K11 | Migrasi jalan di pool 4 koneksi | `internal/platform/platform.go:152` (`SetMaxOpenConns(4)`), `:299-333,:353-372,:473-508` (`PRAGMA`/`BEGIN`/`COMMIT` via `d.Exec` terpisah) | Laten (single-threaded saat startup), tetapi tidak dijamin satu koneksi |
| K12 | Duplikasi insert grant per row + re-read | `internal/access/virtual_keys.go:750-762` (`insertGrants` 1 Exec per row); `:401-410` (DELETE per tabel); `internal/console/virtual_keys.go:150-166,183-197` (create/update re-read key); `routing.go:430,479` (loop insert hop) | Banyak statement dalam transaksi |
| K13 | Query aggregate dashboard per refresh | `internal/console/handlers.go:415-430` (3 query + enrich) + `internal/usagelog/usagelog.go:552-607` (p95 scan) | Refresh dashboard memanggil 6 query; belum N+1, tetapi bisa dipaginate/cached |

### Asumsi dan keputusan

| # | Asumsi / keputusan | Bila owner menolak |
|---|---|---|
| Q1 | Semua perbaikan internal: tidak ada perubahan response schema, status code, urutan error, teks UI, atau perilaku pengguna pada jalur sukses — kecuali K1 (batas waktu) dan K2 (kode error 403→503), yang memang perbaikan kontrak error. | Unit yang mengubah kontrak perlu keputusan terpisah. |
| Q2 | K1: tambahkan `readIdleTimeout` per-attempt untuk non-stream (default 120 s, sama dengan stream idle), bukan total deadline; timeout → failover ke candidate berikutnya (retryable) lalu 502 bila habis. | Bila owner ingin total deadline, pakai `context.WithTimeout` per attempt — tetap unit yang sama. |
| Q3 | K2: `refs` snapshot diubah agar `nilOnFail: false` (pertahankan nilai valid terakhir) + error diteruskan; `scopeDecision` membalas 503 `apikey_store_unavailable` saat map gagal dimuat, bukan 403. | Bila owner memilih tetap 403, dokumentasikan sebagai perilaku yang disengaja. |
| Q4 | K3/K4: batch grant map (`SELECT api_key_id, provider_model_id … WHERE api_key_id IN (…)`) dan batch validasi provider/model/rule dalam satu transaksi. | Bila owner menolak, N+1 tetap ada. |
| Q5 | K5/K6: hapus export hook yang tak dipakai; batch models endpoint (O14 tetap, tapi UI memakai endpoint batch baru O36 `GET /admin/api/models?provider_ids=…` atau ambil dari snapshot) — perlu keputusan kontrak. | Bila owner menolak endpoint baru, pakai cache in-memory per sesi dialog + `Promise.all` yang sudah ada. |
| Q6 | K7: helper bersama `assembleHops`, `sendAttempt`, `buildWindowQuery`, `useLogPagePairing`. | — |
| Q7 | K9: ErrorHandler memetakan `*fiber.Error` ke kode `openaiapi` yang sesuai (404 `not_found`, 405 `invalid_request`, 413 `invalid_request`), `request_id` dari header. | Bila owner ingin tetap `internal_error`, tutup K9 sebagai docs saja. |
| Q8 | K10: cache admin row TTL 30 s (pola `keyCache`), invalidasi saat admin write (`BindGoogleSub`, seed). | — |
| Q9 | K11: pin satu `*sql.Conn` untuk seluruh urutan migrasi (`d.Conn(ctx)`), atau `SetMaxOpenConns(1)` sementara saat migrate. | — |
| Q10 | K13: dashboard cukup pakai satu endpoint O12 yang sudah ada; tidak menambah endpoint. | — |

### Dependency graph

```mermaid
flowchart TD
  K1[K1 non-stream idle timeout] --> CP1[CP-V16-1]
  K2[K2 refs snapshot gagal] --> CP1
  K3[K3 batch grant map] --> K4[K4 batch validasi grant]
  K4 --> CP1
  K5[K5 hapus dead surface hook] --> K6[K6 batch models + cache UI]
  K6 --> CP2[CP-V16-2]
  K7[K7 helper bersama DRY] --> CP2
  K8[K8 providerExists] --> CP2
  K9[K9 ErrorHandler kode benar] --> K10[K10 cache admin row]
  K10 --> K11[K11 pin koneksi migrasi]
  K11 --> K12[K12 batch insert grant]
  K12 --> CP2
  K13[K13 dashboard aggregate] --> CP3[CP-V16-3]
  CP2 --> CP3
  CP3 --> K14[K14 docs sinkron]
  K14 --> CP4[CP-V16-4 final]
```

### Checkpoints

| CP | Setelah | Isi |
|---|---|---|
| CP-V16-1 | K1–K4 | `make verify && ./scripts/verify.sh && go test -race ./...` |
| CP-V16-2 | K5–K8 | `make verify && ./scripts/verify.sh && (cd internal/console/ui && bun test tests) && go test -race ./...` |
| CP-V16-3 | K9–K13 | `make verify && ./scripts/verify.sh && go test -race ./...` |
| CP-V16-4 | K14 (docs) | `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...` |

### Units

#### K1: Batas waktu baca non-stream (read idle deadline per attempt)

- Does: tambahkan `readIdleTimeout` (default 120 s, field `Timeouts.Idle`) di `Proxy.attempt` untuk jalur non-stream: setiap `Read` di-reset timer; bila lewat → batalkan request (context) dan kembalikan error retryable sehingga failover ke candidate berikutnya, lalu 502 bila habis.
- Done when: test baru `TestNonStreamBodyStallFailsOver` (stub upstream flush header lalu blok body) selesai < 1 s dengan `Timeouts{Idle: 300ms}` dan status 502/attempt berikutnya; tanpa perubahan test tersebut **gagal (timeout 3 s)**.
- Proof: `go test ./internal/proxy -count=1 -run 'TestNonStreamBodyStallFailsOver|TestNonStreamSuccess'`
- Touches: `internal/proxy/handler.go`, `internal/proxy/proxy_test.go`
- Depends on: none. Size: S.

#### K2: Registry refs snapshot tidak mengosongkan map saat DB error

- Does: ubah `snapshot[map[int64]ModelRef]` agar `nilOnFail: false` (pertahankan nilai valid terakhir) dan kembalikan error ke caller; `scopeDecision`/`scopedModelIDs` memakai `ProviderModelRefsByID()` yang mengembalikan `(map, error)` → handler membalas 503 `apikey_store_unavailable` bila error; `ListAvailableModels` tetap.
- Done when: test baru `TestProviderModelRefsKeepsLastValidOnError` (loader error setelah snapshot valid → map lama dipertahankan) dan `TestScopeDecisionDBErrorReturns503` (key ber-scope + DB error → 503, bukan 403) hijau; tanpa perubahan keduanya gagal.
- Proof: `go test ./internal/registry -count=1 -run 'TestProviderModelRefs' && go test ./internal/proxy -count=1 -run 'TestScopeDecision|TestModels'`
- Touches: `internal/registry/registry.go`, `internal/registry/models.go`, `internal/registry/snapshot.go`, `internal/proxy/handler.go`, `internal/proxy/virtual_keys.go`, `internal/proxy/models_test.go`
- Depends on: none. Size: M.

#### K3: Harness query counter + batch grant map untuk list virtual key

- Does: (a) `platform.DB` menghitung query lewat override `QueryContext`/`QueryRowContext`/`ExecContext` (flag hitung aktif hanya di test, exposed `platformtest.CountQueries`) — harness yang dipakai K3/K4/K12/K13; (b) `ListVirtualKeys` memakai satu query `api_key_provider_models` + satu query `api_key_routing_rules` untuk seluruh halaman (bukan `grantMap` per key).
- Done when: `TestQueryCounter` (1 query = 1 hitungan) hijau; `TestListVirtualKeysQueryCount` untuk 10 key → ≤ 4 query (sebelum: 2 + 2×10 = 22); `TestListVirtualKeys` tetap hijau.
- Proof: `go test ./internal/platform -count=1 -run 'TestQueryCounter' && go test ./internal/access -count=1 -run 'TestListVirtualKeys|TestGetVirtualKey'`
- Touches: `internal/platform/platform.go`, `internal/platform/platformtest/db.go`, `internal/access/virtual_keys.go`, `internal/access/virtual_keys_test.go`
- Depends on: none. Size: S.

#### K4: Batch validasi grant di resolveVirtualKeyInput

- Does: `resolveVirtualKeyInput` mengumpulkan semua `provider_id`, `(provider_id, model)`, dan `rule_id` lalu memvalidasi dengan satu query `IN (…)` per kategori (via `Registry.ValidateGrants` baru), dijalankan dalam satu transaksi; `GetProvider`/`FindModelID`/`GetRule` tetap ada untuk caller lain.
- Done when: test baru `TestResolveVirtualKeyInputBatchQueries` (20 grant + 5 rule → ≤ 6 query, sebelum ~90) hijau; test error mapping `provider_not_found`/`not_found`/`validation_failed` tetap hijau.
- Proof: `go test ./internal/console -count=1 -run 'TestResolveVirtualKeyInput|TestVirtualKey'`
- Touches: `internal/console/virtual_keys.go`, `internal/registry/registry.go`, `internal/registry/models.go`, `internal/registry/routing.go`, `internal/console/virtual_keys_test.go`
- Depends on: K3. Size: M.

#### CP-V16-1: Checkpoint setelah K1–K4

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

#### K5: Hapus dead surface hook & state UI

- Does: `useCursorList` hanya mengembalikan field yang dipakai (`fetchCurrent`/`applyCurrent` tetap untuk Logs; hapus yang tak dipakai dari Dashboard), hapus `setItems` dari `useAdminList`, hapus `setCopied` dari `useCopyToClipboard` (DetailSheet memakai `copied` + reset via key/row), dan bersihkan destructure tak terpakai di `Dashboard.tsx`/`Logs.tsx`.
- Done when: `cd internal/console/ui && ./node_modules/.bin/tsc -b --force` exit 0 dengan `noUnusedLocals`/`noUnusedParameters` aktif; `bun test tests` hijau; `grep -rn 'setItems\|setCopied' internal/console/ui/src` → hanya pemakaian internal hook.
- Proof: `cd internal/console/ui && ./node_modules/.bin/tsc -b --force && bun test tests`
- Touches: `internal/console/ui/src/hooks/useCursorList.ts`, `useAdminList.ts`, `useCopyToClipboard.ts`, `pages/Dashboard.tsx`, `pages/Logs.tsx`, `pages/dialogs/DetailSheet.tsx`
- Depends on: none. Size: S.

#### K6: Batch models endpoint + cache lintas dialog UI

- Does: tambah endpoint batch `GET /admin/api/models?provider_ids=1,2` (O36, additive) yang mengembalikan `{models: [{provider_id, model, …}]}` dalam satu query; `VirtualKeyDialog`/`RuleDialog`/`Providers` memakainya (1 request untuk semua provider) dan meng-cache hasil di sesi dialog; `Providers.tsx` memakai cache saat ganti provider. Bagian kontrak O36 (7 field) ditulis sekaligus agar `contract-check.sh` tetap hijau.
- Done when: test baru `TestBatchModelsEndpoint` (2 provider → 1 query, response sesuai) hijau; `./scripts/contract-check.sh` hijau dengan O36 ada; `bun test tests` + `tsc -b --force` hijau; jumlah request saat membuka VirtualKeyDialog dengan 3 provider turun dari 5 ke 2 (dihitung di test helper UI).
- Proof: `go test ./internal/console -count=1 -run 'TestBatchModels' && ./scripts/contract-check.sh && (cd internal/console/ui && bun test tests && ./node_modules/.bin/tsc -b --force)`
- Touches: `internal/console/handlers.go`, `internal/console/console.go`, `internal/registry/models.go`, `docs/architecture/contracts.md`, `internal/console/ui/src/lib/api.ts`, `pages/dialogs/VirtualKeyDialog.tsx`, `pages/dialogs/RuleDialog.tsx`, `pages/Providers.tsx`, `internal/console/ui/tests/*.test.ts`
- Depends on: K5. Size: M.

#### K7: Helper bersama DRY (hop, attempt, window query, pairing)

- Does: ekstrak (a) `assembleHops` untuk `ListRules`/`GetRule`, (b) `sendAttempt` untuk `handler.attempt`/`stream.streamAttempt`, (c) `buildWindowQuery` untuk Dashboard/Logs, (d) hook `useLogPagePairing` untuk pairing summary+page; perilaku identik.
- Done when: `dupl -threshold 30` tetap 0 clone; semua test `go test ./internal/registry ./internal/proxy ./internal/console` hijau; `bun test tests` hijau; grep menunjukkan hanya satu definisi helper.
- Proof: `go test ./internal/registry ./internal/proxy ./internal/console -count=1 && (cd internal/console/ui && bun test tests)`
- Touches: `internal/registry/routing.go`, `internal/proxy/handler.go`, `internal/proxy/stream.go`, `internal/console/ui/src/pages/Dashboard.tsx`, `Logs.tsx`, `hooks/useLogPagePairing.ts` (baru)
- Depends on: none. Size: M.

#### K8: `providerExists` digabung ke query utama

- Does: `FindModelID`/`ListModels`/`AddModel`/`UpdateModel`/`DeleteModel`/`ProbeModel`/`DiscoverModels` mengandalkan hasil query utama (0 row → `ErrNotFound`/`ErrModelNotFound`) tanpa `SELECT COUNT(*)` terpisah; perilaku error identik.
- Done when: test `TestFindModelIDUnknownProvider` (1 query, error sama) hijau; `go test ./internal/registry ./internal/console` hijau.
- Proof: `go test ./internal/registry ./internal/console -count=1 -run 'TestFindModelID|TestListModels|TestProbeModel|TestDiscover'`
- Touches: `internal/registry/models.go`, `internal/registry/probe.go`, `internal/registry/discover.go`
- Depends on: none. Size: S.

#### CP-V16-2: Checkpoint setelah K5–K8

- Proof: `make verify && ./scripts/verify.sh && (cd internal/console/ui && bun test tests) && go test -race ./...`

#### K9: ErrorHandler memetakan kode yang benar + request_id

- Does: `cmd/goga/main.go` ErrorHandler memetakan `*fiber.Error` (404→`not_found`, 405/400→`invalid_request`, 413→`invalid_request`) dan mengisi `request_id` dari header `X-Request-Id` (atau buat baru); fallback 500 tetap `internal_error`.
- Done when: test baru `TestErrorHandlerCodes` (404/405/413/500) hijau; test `TestMustJSONEnvelopeBytes` tetap hijau.
- Proof: `go test ./cmd/goga ./internal/proxy -count=1 -run 'TestErrorHandler|TestMustJSON'`
- Touches: `cmd/goga/main.go`, `cmd/goga/main_test.go`
- Depends on: none. Size: XS.

#### K10: Cache admin row di sesi console

- Does: `CookieSession.Authenticate` memakai cache TTL 30 s (pola `keyCache`) keyed by admin id; invalidasi saat `BindGoogleSub`/seed admin menulis.
- Done when: test baru `TestAdminSessionCache` (2 request → 1 `GetAdmin`; write → 2) hijau; `go test ./internal/console -count=1` hijau.
- Proof: `go test ./internal/console -count=1 -run 'TestAdminSessionCache|TestAuth'`
- Touches: `internal/console/auth.go`, `internal/console/auth_test.go`
- Depends on: none. Size: S.

#### K11: Migrasi memakai satu koneksi ter-pin

- Does: `platform.migrate` menjalankan seluruh urutan step lewat `d.Conn(ctx)` (atau `SetMaxOpenConns(1)` sementara), sehingga `PRAGMA foreign_keys`, `BEGIN`, `COMMIT` selalu di koneksi yang sama.
- Done when: test baru `TestMigrateSingleConnection` (koneksi pool dipaksa berpindah; migrasi tetap sukses dan `foreign_keys=1` di semua 4 koneksi) hijau; `TestMigrateV2toV3` tetap hijau.
- Proof: `go test ./internal/platform -count=1 -run 'TestMigrate|TestOpen'`
- Touches: `internal/platform/platform.go`, `internal/platform/platform_test.go`
- Depends on: none. Size: S.

#### K12: Batch insert grant + hindari re-read key

- Does: `insertGrants` memakai satu `INSERT INTO … VALUES (?,?),…` per tabel (bukan Exec per row); `CreateVirtualKey` membangun view dari input (bukan `GetVirtualKey` ulang) sehingga tidak ada SELECT setelah write; `createVirtualKey`/`updateVirtualKey` di console memakai view dari `Access` (tanpa `GetVirtualKey` kedua).
- Done when: test baru `TestInsertGrantsBatch` (20 grant → 2 statement) hijau; `TestCreateVirtualKeyQueryCount` → ≤ 4 statement total, 0 SELECT setelah insert (sebelum ≥ 8).
- Proof: `go test ./internal/access ./internal/console -count=1 -run 'TestInsertGrants|TestVirtualKey'`
- Touches: `internal/access/virtual_keys.go`, `internal/console/virtual_keys.go`, `internal/access/virtual_keys_test.go`
- Depends on: K3. Size: S.

#### K13: Dashboard refresh memakai agregat tunggal

- Does: ganti dua panggilan `SummaryWindow` (window sekarang + previous) dengan satu query kondisional `SUM(CASE WHEN started_at >= ? …)` yang mengembalikan kedua aggregate dalam satu scan; `recent` 10 baris dan p95 tetap seperti sekarang (p95 hanya untuk window sekarang). Kontrak O12 tidak berubah.
- Done when: test baru `TestDashboardQueryCount` → ≤ 4 query sebelum enrich (sebelum: 2 aggregate + 1 previous + 1 query + 2 p95 = 6); `TestDashboard` hijau dan angka previous identik dengan test lama.
- Proof: `go test ./internal/uselog ./internal/console -count=1 -run 'TestDashboard|TestSummary'`
- Touches: `internal/usagelog/usagelog.go`, `internal/console/handlers.go`, `internal/console/logs_test.go`
- Depends on: K3. Size: S.

#### CP-V16-3: Checkpoint setelah K9–K13

- Proof: `make verify && ./scripts/verify.sh && go test -race ./...`

#### K14: Dokumentasi keputusan dan sinkronisasi docs

- Does: dokumentasikan keputusan Q2–Q10 di `docs/architecture/` sesuai format yang ada; update `docs/architecture/contracts.md` (O1 timeout read idle, O36 batch models, error code 503 untuk refs gagal); pastikan `schema.sql` byte-identical; centang semua unit v16 di `tasks/todo.md`.
- Done when: `./scripts/source-truth-check.sh` hijau; `diff internal/platform/schema.sql docs/architecture/schema.sql` → 0; `./scripts/contract-check.sh` hijau.
- Proof: `./scripts/source-truth-check.sh && ./scripts/contract-check.sh && diff internal/platform/schema.sql docs/architecture/schema.sql`
- Touches: `docs/architecture/contracts.md`, `docs/architecture/`, `tasks/todo.md`
- Depends on: K1–K13. Size: XS.

#### CP-V16-4: Final gate

- Proof: `make verify && ./scripts/verify.sh && ./scripts/ui-parity-check.sh && ./scripts/ui-layout-check.sh && go test -race ./...`

### Risiko dan mitigasi

| Risiko | Mitigasi |
|---|---|
| K1: read-idle timeout bisa memutus respons lambat yang sah | Default 120 s (sama dengan stream idle); reset tiap Read; test stub stall + respons sah tetap lolos |
| K2: perubahan 403→503 | Test eksplisit; dokumentasi kontrak diperbarui di K14 |
| K4/K6: perubahan kontrak endpoint baru (O36) | Additive; `contract-check.sh` + test baru; bila owner menolak, pakai cache UI saja |
| K7: refactor helper mengubah perilaku | Karakterisasi test dulu (failing test), lalu refactor; `dupl` tetap 0 |
| K11: migrasi pada koneksi pin | Test migrasi v2→v3 dan fresh DB; `go test -race ./internal/platform` |
| K5: hapus export hook bisa memecah TS | `tsc -b --force` dengan `noUnusedLocals`/`noUnusedParameters` |

### Catatan

- Semua unit v15 sudah tercentang sebelum bagian ini ditambahkan; tidak ada unit incomplete yang tertimpa.
- Tidak ada migrasi skema baru (kecuali bila K6 butuh index — saat ini tidak).
- K1/K2/K10/K11 mengubah state/context — perlu `go test -race`.
- Urutan: stabilitas/korektness (K1–K4), UI dead/DRY/N+1 (K5–K8), stabilitas/error/perf (K9–K13), docs (K14).
- Estimasi total: 12 unit + 4 checkpoint; unit terbesar M (≤ 5 file), tidak ada XL.

## Routing v17 (2027-01-02) — CI pada alur dev → staging → main + image GHCR per channel

Restated request: setiap perubahan melewati alur branch `dev` → PR `staging` → PR `main` dengan gate `scripts/verify.sh` yang sama seperti lokal, dan branch `staging`/`main` mempublikasikan image Docker dari GHCR (beta dari staging, stable dari main; dev tidak publish) sehingga user cukup `docker pull`.

Primary skill: `se-automate-gates` (pipeline) + `se-ship-release` (channel, rollback); keputusan di **ADR-14**.

- **Asumsi**: branch protection (required check `Verify`, 1 approval, larangan force-push/direct push) dipasang pemilik di UI GitHub — file repo tidak bisa memaksanya; langkahnya di `docs/architecture/ci-cd.md`.
- **Asumsi**: `ghcr.io/<owner>/goga` dibuat saat publish pertama dan visibility diubah public oleh pemilik.

| Unit | Done when | Proof |
|---|---|---|
| I1 Dockerfile multi-arch | build stage `--platform=$BUILDPLATFORM`, `GOOS=$TARGETOS GOARCH=$TARGETARCH`, image amd64 lulus docker smoke, buildx dua platform exit 0 | `docker buildx build --platform linux/amd64 --load -t goga:smoke . && IMG=goga:smoke .verify/docker-smoke.sh local && docker buildx build --platform linux/amd64,linux/arm64 -t goga:multi .` |
| I2 publish workflow GHCR | `.github/workflows/publish.yml` jalan pada push `staging`/`main` saja, memanggil `ci.yml`, build amd64 + smoke container sebelum push multi-arch; tag `beta`/`sha-<7>` (staging), `stable`/`latest`/`sha-<7>` (main); ref lain gagal; actionlint exit 0 | `docker run --rm -v "$PWD:/repo" -w /repo rhysd/actionlint:latest .github/workflows/publish.yml` |
| I3 ci.yml baru | trigger push `dev` + PR `staging`/`main` + `workflow_call`; satu job `Verify` = `scripts/verify.sh` dengan Go dari `go.mod` dan Bun 1.5.0 (`--frozen-lockfile --ignore-scripts`); actionlint exit 0 | `docker run --rm -v "$PWD:/repo" -w /repo rhysd/actionlint:latest .github/workflows/ci.yml && ./scripts/verify.sh` |
| I4 Docs + handoff | ADR-14, `ci-cd.md`, README (pull GHCR + channel), `fitness.md`, indeks `architecture.md`, plan/todo v17; semua tautan ada; verify exit 0 | `./scripts/verify.sh` |
| **CP-V17-1** | final gate | `./scripts/verify.sh && docker run --rm -v "$PWD:/repo" -w /repo rhysd/actionlint:latest .github/workflows/ci.yml .github/workflows/publish.yml && docker buildx build --platform linux/amd64,linux/arm64 -t goga:multi . && docker buildx build --platform linux/amd64 --load -t goga:smoke . && IMG=goga:smoke .verify/docker-smoke.sh local` |
