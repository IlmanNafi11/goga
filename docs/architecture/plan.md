# Architecture work plan — Goga

## Routing v2 — konsep user/auth admin (2026-12-21)

Restated request: Goga memperbaiki konsep user & auth — hanya admin terotentikasi yang mengakses console; CRUD user murni pendataan customer tanpa kaitan identitas Auth0; tidak ada mekanisme bootstrap-apikey (admin di-seed sekali saat deployment, password diatur saat login pertama); console satu page berubah jadi multi-page dengan sidebar responsive; apikey diterbitkan dari halaman detail user tanpa input user_id; CRUD provider tanpa input id; semua menu berupa data table + tombol "Tambah [Entitas]" dengan dialog create.

Primary skill: `arch-record-decision` — keputusan mahal dibalik (mengubah skema `users`/`admins`, model auth console, dan menghapus mekanisme bootstrap): ADR-6. Propagasi wajib: `arch-design-interfaces` (contracts.md: operasi admin baru + klasifikasi breaking ADR-4), `arch-design-data` (data.md + schema.sql v2: drop `users.auth0_sub`, kolom password admin), `se-plan-verifiable-units` (tasks/plan.md v2 untuk implementasi). UI (sidebar, dialog, data table) = implementasi U10-v2; kontrak datanya tetap contracts.md.

| Unit | Done when | Proof |
|---|---|---|
| D1 ADR-6 | docs/architecture/decisions/ADR-6-admin-local-auth-no-bootstrap.md ada: Status/Date/Deciders/Related, Options ≥2 + rejected, Decision (admin = tabel admins + password bcrypt; user = pendataan customer tanpa kolom IdP; tidak ada bootstrap route), Consequences harder + check; menaut balik artifact yang berubah | grep -c '^## Rejected options' docs/architecture/decisions/ADR-6-*.md && grep -c 'ADR-6' docs/architecture/architecture.md |
| D2 contracts | contracts.md: seksi auth admin (login/password-first-login), O9 login, O10 set-password-first, O11 create user (tanpa auth0_sub), O5 masuk detail user, klasifikasi perubahan breaking di aturan ADR-4; contract-check tetap OK | ./scripts/contract-check.sh |
| D3 data + schema v2 | schema.sql v2 (users tanpa auth0_sub; admins berisi email+password_hash+must_change_password) + data.md (owner, shape, NULL, invariant password-hash, migrasi expand/contract step 1-6 + rollback); data-check OK | ./scripts/data-check.sh |
| D4 domain + building-blocks + fitness | domain.md (definisi User/Admin/baru: first login, seeded admin; invariants baru: admins.password_hash bcrypt, tanpa plaintext), building-blocks.md (Admin Console exposes auth), fitness.md (aturan D-satu-tabel-satu-owner tetap; C3 tetap) konsisten dengan ADR-6 | ./scripts/arch-check.sh && grep -c 'first login' docs/architecture/domain.md |
| D5 tasks v2 | tasks/plan.md punya blok "v2" berunit bernomor (migrasi, auth backend, console API, UI multi-page) dengan Does/Done when/Proof/Touches/Depends on; tasks/todo.md menampungnya | awk '/^### V/{n++}END{exit(n>=6?0:1)}' tasks/plan.md |
| D6 gate | arch-check + contract-check + data-check exit 0; index architecture.md konsisten (jumlah tautan vs file dijelaskan) | ./scripts/arch-check.sh && ./scripts/contract-check.sh && ./scripts/data-check.sh |

Asumsi (pemilik belum dipertanyakan): (1) satu admin (solo maintainer, constraints.md) — seeding via env satu email cukup; (2) password hash memakai bcrypt via `golang.org/x/crypto` (sudah indirect dep, gratis, open-source); (3) Auth0 tetap dipakai untuk login admin (constraint Q2), tetapi bukan satu-satunya — fallback password lokal dibutuhkan karena bootstrap apikey dihapus. Falsifier A1: ada admin kedua → seeding env jadi daftar, mekanisme sama. Falsifier A3: pemilik memutuskan Auth0 penuh tanpa password lokal → ADR-6 direvisi.

Catatan implementasi berjalan: endpoint `POST /admin/api/bootstrap` di beta hidup karena `GOGA_BOOTSTRAP_ADMIN` ter-set dan DB fresh; key hasilnya sudah direvoke dan bootstrap kini 409. Env `GOGA_BOOTSTRAP_ADMIN` wajib dihapus saat deploy v2 (U-V1).

Restated request: Goga ada sebagai single-binary gateway OpenAI-compatible (Go/Fiber, SQLite, Auth0 admin auth) yang meneruskan request client coding ke provider OpenAI-compatible, dengan manajemen user/apikey/provider dan logging per request, secara andal dan hemat resource.

Routed skill sequence: `arch-interview-constraints` → `arch-define-quality-attributes` → `arch-model-domain` → `arch-design-module-boundaries` → `arch-design-interfaces` → `arch-design-data` → `arch-record-decision` → `arch-define-fitness-functions` (selesai 2026-12-21; semua bukti di bawah terverifikasi exit 0 pada 2026-12-21). Routing v2 (konsep user/auth admin, UI multi-page) di atas: primary `arch-record-decision` + propagasi contracts/data/tasks.

## Routing implementasi (2026-12-21)

Fase sekarang: implementasi. Routed ke `se-plan-verifiable-units` — artifact `tasks/plan.md` (12 unit berurutan dengan done-when + command proof + 4 checkpoint) dan checklist `tasks/todo.md`. Check yang membaca artifact: unit maju hanya bila proof command-nya exit 0; sequence berhenti pada check merah. Kalau implementasi menemukan desain salah, route kembali ke `arch-route-work` — jangan menyimpang diam-diam dari `docs/architecture/`.

## Work list — implementasi (aktif)

| Unit | Done when | Proof |
|---|---|---|
| U0 | `go.mod` + `pkg/openaiapi` + Makefile verify; R5 aktif, uji negatif gate merah lalu hijau | `make verify` |
| U1 | `internal/platform.Open`: WAL + busy_timeout + migrasi idempoten + backup restore | `go test ./internal/platform/` |
| U2 | Access: hash-only apikey, `ValidateAPIKey` + sentinel error, revoke idempoten | `go test ./internal/access/` |
| U3 | Registry: secret AES-256-GCM, `Snapshot` + generation, single-flight reload | `go test ./internal/registry/` |
| U4 | Usage Log: async batch flush ≤250 ms, purge 1 hari, 1 baris/request, query O8 | `go test ./internal/usagelog/` |
| U5 | Proxy non-stream: failover error-only ≤3 percobaan pre-first-byte, amplop error, log 1 baris | `go test ./internal/proxy/` |
| U6 | Proxy SSE: passthrough sejak first byte, error mid-stream = event + `[DONE]` | `go test ./internal/proxy/ -run SSE` |
| U7 | `cmd/goga` binary: e2e stream+non-stream, persisten antar restart, graceful shutdown | `go test ./test/e2e/` |
| U8 | Console API O5–O8 persis kontrak dengan session stub | `go test ./internal/console/` |
| U9 | Auth0 admin session: tanpa sesi 401 `unauthorized_admin` | `go test ./internal/console/ -run Auth` |
| U10 | Console UI: publish-once, provider tanpa pre-fill secret, log terlihat ≤250 ms | `go test ./internal/console/ -run UI` |
| U11 | Docker build+run, volume persisten, runbook 0 langkah manual | `docker build -t goga .` + smoke |

## Work list — desain (selesai)

```
constraints | done when docs/architecture/constraints.md punya 5 seksi (Goal, Constraints, Assumptions, Open questions, Deciders), setiap baris Constraints punya Kind+Source+What-it-forbids, setiap asumsi punya falsifier+cara konfirmasi, dan tak ada open question tanpa unit yang diblok | proof awk -F'|' '/^## Constraints/{s=1;next}/^## /{s=0}s&&/^\|[[:space:]]*[A-Za-z]/{c=$2;gsub(/[[:space:]]/,"",c);if(c!="Constraint"){n++;if(NF<6)f++}}END{printf "%d rows, %d incomplete\n",n,f;exit((n>0&&f==0)?0:1)}' docs/architecture/constraints.md
quality-attributes | done when docs/architecture/quality-attributes.md punya tabel ranking ≤5 atribut, tiap skenario 6 bagian terisi angka/kondisi bernama, tiap trade-off menyebut lean + cost, tiap skenario punya check; grep -E "p[0-9]{2}|99\.|ms|rps|per second" mengembalikan ≥1 baris per atribut ranking, dan pemilik mengonfirmasi angka target | proof grep -E "p[0-9]{2}|99\.|ms|rps|per second" docs/architecture/quality-attributes.md | wc -l && grep -c "target, belum terukur" docs/architecture/quality-attributes.md && grep -cE "^\| [1-5] \|" docs/architecture/quality-attributes.md
domain | done when docs/architecture/domain.md punya tabel Terms (1 definisi/istilah), Boundaries dengan 4 test, Context map dengan shape tiap baris, Invariants dengan tepat 1 boundary + 1 check; tiap boundary lolos ≥3/4 test; nama boundary akan dipakai identik di building-blocks.md | proof awk -F'|' '/^## Invariants/{s=1;next}/^## /{s=0}s&&/^\|[[:space:]]*[A-Za-z]/{if($2~/Invariant/)next;n++;if($3==""||$4==""||index($3,"/"))bad++}END{printf "%d invariants, %d bad\n",n,bad;exit((n>0&&bad==0)?0:1)}' docs/architecture/domain.md && awk -F'|' '/^## Boundaries/{s=1;next}/^## /{s=0}s&&/^\|[[:space:]]*[A-Za-z]/{if($2~/Boundary/)next;n++;if($7+0<3)bad++}END{printf "%d boundaries, %d under 3/4\n",n,bad;exit((n>0&&bad==0)?0:1)}' docs/architecture/domain.md && awk -F'|' '/^## Context map/{s=1;next}/^## /{s=0}s&&/^\|[[:space:]]*[A-Za-z]/{if($2~/Upstream/)next;n++;if($5==""||$5~/^[[:space:]]*$/)bad++}END{printf "%d map rows, %d empty shape\n",n,bad;exit((n>0&&bad==0)?0:1)}' docs/architecture/domain.md
building-blocks | done when docs/architecture/building-blocks.md punya dependency table (Setiap module trace ke boundary domain.md dengan nama identik), coupling level tiap edge tanpa level 4-5, escape hatch dengan removed-by, internal path tiap module dinamai, dan scripts/arch-check.sh gagal saat forbidden import disisipkan lalu bersih lagi | proof ./scripts/arch-check.sh && grep -cE '^\| [A-Za-z].*\| `internal/' docs/architecture/building-blocks.md && grep -c '^| ' docs/architecture/building-blocks.md
contracts | done when docs/architecture/contracts.md punya satu seksi per operasi dengan 7 field (Intent, Input, Output, Failures, Idempotency, Timeout & retry, Volume), tiap failure punya kode mesin + langkah caller, satu contoh request/response JSON valid per operasi, error shape tunggal, aturan breaking change dengan perubahan nyata terklasifikasi, dan scripts/contract-check.sh gagal saat field di-rename di producer | proof ./scripts/contract-check.sh && grep -c '^### O[0-9]' docs/architecture/contracts.md && grep -cF '| **Idempotency** |' docs/architecture/contracts.md
data | done when docs/architecture/data.md punya owner per entitas (satu penulis), shape semua tabel dari schema.sql dengan arti tiap NULL, invariants dengan "where enforced" DB vs kode, consistency choice + konsekuensi user-visible, migration table expand/contract dengan verifikasi + rollback per baris, dan rehearsal rollback nyata di salinan DB | proof ./scripts/data-check.sh && grep -c '^| [0-9] ' docs/architecture/data.md && grep -c 'CREATE TABLE' docs/architecture/schema.sql
decisions | done when docs/architecture/decisions/ punya ADR bernomor runut (tiap file: Status salah satu dari 5 nilai, Date, Deciders, Related, Context tanpa solusi, Options ≥2 + Rejected dengan alasan, Decision, Consequences berisi harder + check), nomor terakhir = nomor di judul, dan semua ADR muncul di index architecture.md dengan nomor/title/status/date serta artifact yang diubah menaut balik | proof ls docs/architecture/decisions/ | sort | tail -1 && grep -c '^## Rejected options' docs/architecture/decisions/ADR-*.md && grep -c 'decisions/ADR-' docs/architecture/architecture.md
fitness | done when docs/architecture/fitness.md punya rule table (source artifact yang ada, mekanisme, runs, failure means), coverage gap, bukti deliberate violation di review file, CI workflow menjalankan ketiga script dengan timeout, dan semua check exit 0 di tree saat ini | proof ./scripts/arch-check.sh && ./scripts/contract-check.sh && ./scripts/data-check.sh && test -f .github/workflows/ci.yml && grep -c '^| [RCD][0-9]' docs/architecture/fitness.md && grep -c '^| QA-' docs/architecture/fitness.md
implementation | done when tasks/plan.md punya unit bernomor dengan Does/Done when/Proof/Touches/Depends on, dependensi berurutan bottom-up (platform sebelum boundary, boundary sebelum proxy/console), checkpoint tiap 2–3 unit, tasks/todo.md menautkan plan, dan docs/architecture/architecture.md menautkan kedua file tasks | proof awk '/^### Unit/{n++}END{exit(n>=11?0:1)}' tasks/plan.md && awk '/^- \[ \]/{u++}END{exit(u>=11?0:1)}' tasks/todo.md && grep -c 'tasks/plan.md' docs/architecture/architecture.md && grep -c 'tasks/' docs/architecture/plan.md
```

Catatan: angka target `quality-attributes` sudah dikonfirmasi pemilik 2026-12-20; remain unmeasured sampai benchmark slice pertama.

## Assumptions implementasi (turunan tasks/plan.md)

- Asumsi: toolchain Go tersedia di mesin kerja (terverifikasi: go1.27.1). Falsifier: `command -v go` kosong — U0 dan seluruh sequence berhenti.
- Asumsi: driver `modernc.org/sqlite` memenuhi perilaku WAL + busy_timeout yang diasumsikan data.md. Falsifier: test U1 gagal; fallback sesuai constraint: `mattn/go-sqlite3` (CGO).
- Asumsi: mekanisme sesi Auth0 free-tier cukup untuk U9 (callback PKCE atau verifikasi JWT). Falsifier: kuota/fitur Auth0 berubah — U9 dipecah, U8–U10 tetap jalan dengan session stub.
- Open question berjalan: budget infra US$/bulan (pemilik repo) — hanya memblokir pemilihan host di U11+, tidak memblokir U0–U10.

## Assumptions daftar desain (bukan fakta)

- Asumsi: maintainer tunggal / tim kecil; pemilik repo adalah satu-satunya decider. Falsifier: ada stakeholder lain yang bisa menolak desain.
- Asumsi: tidak ada deadline eksternal yang sudah dijanjikan ke pihak ketiga. Falsifier: ada tanggal komitmen ke user/client.
- Asumsi (sudah dicatat di constraints.md): volume trafik cukup untuk satu SQLite; retensi log 1 hari membatasi ukuran log.

`scripts/arch-check.sh`, `scripts/contract-check.sh`, `scripts/data-check.sh` sudah ada dan menjadi baris terakhir yang wajib lulus di setiap review; `.github/workflows/ci.yml` menjalankan ketiganya.
