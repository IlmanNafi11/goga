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
