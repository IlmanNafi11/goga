# Data — Goga

Skema: [schema.sql](schema.sql) (v10, 2027-01-01 — covering index aggregate `idx_rl_cover` dan composite index filter `idx_rl_model_started`/`idx_rl_error_code_started` di `request_log`, di atas v9 `idx_rl_error`/`idx_rl_success`, v8 `idx_rl_latency_started`, v7 [ADR-11](decisions/ADR-11-log-enrichment-dashboard-logs.md), v6 [ADR-10](decisions/ADR-10-virtual-keys.md), v5 [ADR-9](decisions/ADR-9-routing-rules.md), v4 [ADR-8](decisions/ADR-8-provider-models-weight-probe.md) dan v3 [ADR-7](decisions/ADR-7-google-signin-only.md)). Kontrak bentuk: [contracts.md](contracts.md). Semua keputusan di file ini mengikuti constraint stack (SQLite tunggal, tanpa service lain).

Perubahan v9 → v10: tiga index baru di `request_log` — `idx_rl_cover ON request_log (started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens)` agar aggregate `SummaryWindow` (COUNT, SUM status, AVG latency, SUM token) dihitung langsung dari index tanpa lookup per baris (132 ms → 52 ms pada 200k baris), serta `idx_rl_model_started ON request_log (model, started_at, request_id)` dan `idx_rl_error_code_started ON request_log (error_code, started_at, request_id)` agar filter `model`/`error_code` (O8) dan urutan halaman `started_at DESC, request_id DESC` dilayani satu index, bukan `idx_rl_started` + temp b-tree (plan v15 H9/H10). Tidak ada kolom/tabel yang berubah, tanpa backfill; backup `.bak-10` dibuat sebelum langkah.

Perubahan v8 → v9: dua partial index baru di `request_log` — `idx_rl_error ON request_log (started_at, request_id) WHERE status <> 200 OR error_code <> ''` dan `idx_rl_success ON request_log (started_at, request_id) WHERE status = 200 AND error_code = ''` — agar filter `status_group` (O8) dilayani langsung oleh index, bukan `SCAN` + temp b-tree (17–25 ms pada 100k baris). Tidak ada kolom/tabel yang berubah, tanpa backfill; backup `.bak-9` dibuat sebelum langkah.

Perubahan v7 → v8: satu indeks baru `idx_rl_latency_started ON request_log (latency_ms, started_at)` agar `SummaryWindow` menghitung p95 nearest-rank (`ORDER BY latency_ms LIMIT 1 OFFSET n`) dalam urutan indeks, bukan sortir+OFFSET seluruh window (~1 s pada 1 juta baris). Tidak ada kolom/tabel yang berubah, tanpa backfill; backup `.bak-8` dibuat sebelum langkah.

Perubahan v6 → v7 (ADR-11): `request_log` mendapat dua kolom nullable baru — `client_ip TEXT` (NULL = tidak diketahui; selain itu IP peer socket `c.IP()`, bukan `X-Forwarded-For`) dan `ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0)` (NULL = tidak ada jawaban / gagal sebelum first byte; selain itu ms dari awal request ke byte pertama dari provider). Tidak ada tabel lain yang berubah; nama tampilan (`provider_name`, `virtual_key_name`, `rule_identifier`) tidak disimpan — di-resolve saat baca oleh Admin Console dari `providers.name`, `api_keys.name`, `routing_rules.identifier`.

Perubahan v5 → v6 (ADR-10): `api_keys` mendapat `name` (DEFAULT `'key'`, 1..64), `expires_at` menjadi **nullable** (NULL = `Never`), tiga pasang kolom rate limit (`max_tokens`/`max_tokens_period`, `max_requests`/`max_requests_period`, `max_ips`/`max_ips_period`, periode ∈ 9 nilai, limit > 0, pasangan limit/period harus sama-sama NULL atau terisi), `allowed_ips_json` (NULL = semua IP), dan `updated_at`; dua tabel grant baru `api_key_provider_models(api_key_id → api_keys ON DELETE CASCADE, provider_model_id)` dan `api_key_routing_rules(api_key_id → api_keys ON DELETE CASCADE, rule_id)` tanpa FK ke tabel Registry (sengaja). Tabel lain tidak berubah.

Perubahan v4 → v5 (ADR-9): tabel baru `routing_rules` (alias client-facing `identifier` unik NOCASE, lowercase, 1..48) dan `routing_rule_hops` (hop target posisi 0 + fallback posisi 1..N, PK `(rule_id, position)`, FK `rule_id` cascade, `provider_id` tanpa FK). `request_log` mendapat dua kolom nullable: `routing_rule_id` (NULL = tanpa rule) dan `resolved_model` (NULL = tidak ada hop yang menjawab). Tabel lain tidak berubah.

Perubahan v3 → v4 (ADR-8): `connections` mendapat kolom `weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100)`; tabel baru `provider_models` (model manual per provider + context + 4 biaya manual dalam micro-USD). `users`, `admins`, `api_keys`, `providers`, `request_log` tidak berubah.

Perubahan v2 → v3 (ADR-7): `admins` menjadi allowlist Google-only — hanya `id`, `email` (unik, lowercase), `google_sub` (unik, nullable), `created_at`, `updated_at`; `password_hash`, `must_change_password`, dan `auth0_sub` dihapus. Tidak ada password yang disimpan. `users`, `api_keys`, `providers`, `connections`, `request_log` tidak berubah.

## Owner per entitas (satu penulis, tidak ada penulis kedua)

| Entitas / tabel | Owner (satu-satunya penulis) | Pembaca lain |
|---|---|---|
| `users` | Access | Admin Console (via API Access) |
| `admins` | Access | — |
| `api_keys`, `api_key_provider_models`, `api_key_routing_rules` | Access | Usage Log (FK cascade baca-saja via join, tidak pernah menulis); Proxy membaca policy lewat API Access (`VirtualKeyPolicy`), tidak pernah menulis |
| `providers`, `connections`, `provider_models`, `routing_rules`, `routing_rule_hops` | Provider Registry | Proxy (Snapshot in-mem untuk providers/connections/routing rules), Admin Console (via API Registry) |
| `request_log` | Usage Log | Admin Console (query read), Proxy tidak pernah membaca log |
| `schema_migrations` | platform (satu-satunya penulis, saat startup) | semua (baca versi) |

Dua penulis pada satu tabel = defect. Bila kebutuhan muncul, tabel dipindah ownership-nya lewat expand/contract, bukan ditulis dari dua module.

## Shape (ringkas; DDL lengkap di schema.sql)

| Tabel | Field kunci | Nullability (arti NULL) |
|---|---|---|
| `users` | `id` PK autoincrement, `email` unique lowercase | `name` NULL = belum diisi admin (v2: tanpa kolom IdP — user murni pendataan customer, ADR-6) |
| `admins` | `email` unique lowercase, `google_sub` unique opsional | `google_sub` NULL = admin allowlisted (lewat seed `GOGA_BOOTSTRAP_ADMIN`) yang belum pernah login Google; terisi saat login Google pertama sukses dan tidak berubah setelahnya (ADR-7) |
| `api_keys` | `key_hash` unique (hex sha-256), `key_prefix`, `name` (1..64, default `'key'`), `status('active'\|'revoked')`, `expires_at`, `max_tokens`/`max_tokens_period`, `max_requests`/`max_requests_period`, `max_ips`/`max_ips_period`, `allowed_ips_json` | `expires_at` NULL = `Never` (ADR-10; selain itu waktu habis); `revoked_at` NULL = belum dicabut; `max_*` NULL = unlimited, non-NULL > 0 dan period terisi salah satu dari `1m,5m,15m,30m,1h,6h,1d,7d,30d`; `allowed_ips_json` NULL = semua IP; CHECK: `status='active'` ⇔ `revoked_at` NULL, `(max_x IS NULL) = (max_x_period IS NULL)` |
| `api_key_provider_models` | `api_key_id` FK cascade, `provider_model_id` (tanpa FK) | grant scope per provider model; `provider_model_id` yatim = grant tidak berlaku saat resolusi (hapus provider/model tidak menyentuh Access) |
| `api_key_routing_rules` | `api_key_id` FK cascade, `rule_id` (tanpa FK) | grant scope per routing rule; `rule_id` yatim = grant tidak berlaku saat resolusi |
| `providers` | `name` unique NOCASE, `base_url` (https atau localhost http) | — |
| `connections` | `provider_id` FK, `secret_enc` (AES-256-GCM), `secret_fingerprint` unique per provider, `weight` 1..100 default 10 | — (`weight` NOT NULL; default 10 diisi saat insert bila klien tidak mengirim) |
| `provider_models` | `provider_id` FK cascade, `model` (unique per provider, NOCASE, 1..200), `context_tokens`, `input_cost_usd`, `output_cost_usd`, `cache_read_usd`, `cache_write_usd` | `context_tokens` NULL = `-` (tidak diketahui); `*_usd` NULL = `-` (tidak diisi); `0` adalah nilai nyata (gratis/mis. cache write gratis). Biaya dalam micro-USD per 1M token (integer; 1 USD = 1.000.000 micro-USD) agar tidak ada float untuk uang |
| `routing_rules` | `id` PK autoincrement, `identifier` UNIQUE COLLATE NOCASE, lowercase, 1..48 (regex `[a-z0-9][a-z0-9.-]{0,47}` ditegakkan di Go) | — (`identifier`/`created_at`/`updated_at` NOT NULL) |
| `routing_rule_hops` | `rule_id` FK cascade ke `routing_rules`, `position` (0 = target, 1..N = fallback), `provider_id` tanpa FK, `model` NOCASE 1..200 | — (`provider_id` sengaja tanpa FK: provider boleh terhapus dan hop menjadi unresolvable → proxy lanjut hop berikutnya, ADR-9) |
| `request_log` | `request_id` PK (`req_`+ULID), `status` (HTTP ke client), `error_code` ('' = sukses), `attempts` 1–3, `routing_rule_id`, `resolved_model`, `client_ip`, `ttft_ms` | `provider_id`/`connection_id` NULL = ditolak sebelum connection dipilih; `prompt_tokens`/`completion_tokens` NULL = provider tidak melaporkan usage; `user_agent` NULL = client tidak mengirim UA; `routing_rule_id` NULL = tidak memakai routing rule; `resolved_model` NULL = tidak ada hop yang menjawab (ADR-9); `client_ip` NULL = tidak diketahui (baris lama sebelum v7 / tidak diisi) (ADR-11); `ttft_ms` NULL = tidak ada jawaban atau gagal sebelum first byte (ADR-11) |

## Field yang wajib punya aturan

| Kind | Field | Aturan |
|---|---|---|
| Time | semua timestamp | TEXT RFC3339 UTC berakhiran `Z`; `started_at` presisi milidetik. Tidak pernah waktu lokal tanpa zona |
| Identity | semua `id` | INTEGER AUTOINCREMENT, dibuat SQLite; id yang terhapus tidak dipakai ulang; `request_id` dibuat proxy, `req_`+ULID, unik global |
| Personal data | `users.email`, `request_log.user_id` (+ UA, model, `client_ip`), `admins.email` | retensi `request_log` 1 hari (purge batch per menit, LIMIT 500); `users` dihapus admin → `ON DELETE CASCADE` membersihkan api_key + log; pembaca data pribadi hanya console (sesi admin Google) |
| Money | `provider_models.input_cost_usd`, `output_cost_usd`, `cache_read_usd`, `cache_write_usd` | integer micro-USD per 1M token (USD per 1M × 1.000.000), selalu integer di DB; currency USD tetap. Konversi ke number di JSON kontrak (O14–O16), maks 6 desimal; `0` ≠ NULL |
| Soft delete | `users.is_active`, `api_keys.status`, `providers.enabled`, `connections.enabled` | nilai `0`/`'revoked'` = ditolak runtime tapi baris + riwayat log tetap; setiap query auth/runtime harus memfilternya (divalidasi test Access/Registry) |
| Status | `api_keys.status` | transisi satu arah `active → revoked`; tidak ada kembali ke active (cabut = terbitkan key baru) |
| Secret | `admins` (tidak ada kolom secret) | tidak ada password/hash password di skema v3 (ADR-7); kredensial admin hanya Google + keanggotaan allowlist |
| State | `admins.google_sub` | NULL = allowlisted, belum login Google; terisi sekali saat login Google pertama sukses (`BindGoogleSub`), satu arah — sub lain untuk admin yang sama ditolak 403 |

## Invariants (DB vs kode)

| Invariant | Enforced di | Checked by |
|---|---|---|
| Apikey plaintext tidak pernah tersimpan (hanya sha-256) | kode Access (hash saat tulis) | data-check assert + test Access |
| `key_hash` unik global | DB (UNIQUE) | constraint SQLite |
| Kolom password tidak ada di `admins`; admin hanya allowlist email + `google_sub` unik | DB (skema v3) | data-check (assert `password_hash`/`must_change_password` tidak ada; negatif duplikat email & `google_sub`) + test platform/access |
| Admin seed idempoten: startup menambah row allowlist hanya bila email belum ada; row lama tidak pernah diubah saat seed | kode platform/wiring (satu penulis `admins` = Access) | test platform/e2e restart ganda (row tunggal, `google_sub` tak berubah) |
| `google_sub` yang sudah terikat ke satu admin tidak bisa diikat ke admin lain | DB (UNIQUE) + kode Access (`BindGoogleSub` → `ErrConflict`) | data-check (negatif duplikat `google_sub`) + test Access |
| `status='active'` ⇔ belum revoked | DB (CHECK `(status='active') = (revoked_at IS NULL)`, dua arah) | constraint SQLite |
| Secret connection tidak pernah plaintext di DB | kode Registry (AES-GCM saat tulis, decrypt hanya saat forward) | data-check assert (byte bukan `sk-` ASCII) |
| `connections.weight` selalu 1..100 | DB (CHECK `weight BETWEEN 1 AND 100`, DEFAULT 10) | data-check: insert weight 0 dan 101 ditolak; default insert tanpa weight = 10 |
| `(provider_id, model)` unik case-insensitive di `provider_models` | DB (UNIQUE `(provider_id, model)` + `COLLATE NOCASE`) | data-check: insert `gpt-4o` lalu `GPT-4o` pada provider sama ditolak; provider lain boleh model sama |
| Biaya model tersimpan sebagai integer micro-USD, bukan teks/float | DB (kolom INTEGER) + kode Registry (parse desimal tanpa float) | data-check: nilai 2500000 dibaca kembali 2500000; negatif ditolak CHECK |
| `provider_models` ikut terhapus saat provider dihapus | DB (FK `ON DELETE CASCADE`) | data-check: hapus provider → 0 baris model tersisa |
| `routing_rules.identifier` unik global case-insensitive, lowercase, 1..48, non-kosong | DB (UNIQUE + COLLATE NOCASE + CHECK length/lower) + kode Registry (regex `^[a-z0-9][a-z0-9.-]{0,47}$`) | data-check: duplikat `FAST-CHAT`, uppercase `Fast-Chat`, dan string kosong ditolak; test registry 422 untuk format salah |
| Rate limit virtual key selalu pasangan lengkap dan valid: `max_* > 0`, period salah satu dari 9 nilai, limit tanpa period tidak mungkin | DB (CHECK `max_x IS NULL OR max_x > 0`, CHECK `max_x_period IN (…)`, CHECK `(max_x IS NULL) = (max_x_period IS NULL)`) + kode Access | data-check negatif: limit 0 ditolak, period `'2m'` ditolak, limit tanpa period ditolak, period tanpa limit ditolak; test access 422 |
| `expires_at` virtual key boleh NULL (`Never`); `status='active'` tetap ⇔ belum revoked | DB (kolom nullable) + kode Access (`ValidateAPIKey` hanya cek expiry bila `expires_at` non-NULL) | data-check: insert `expires_at NULL` diterima; test access: key tanpa expiry valid; key revoked tetap 401 |
| Grant scope ikut terhapus saat virtual key dihapus; hapus provider/model/rule tidak menyentuh grant tables | DB (FK `api_key_id ON DELETE CASCADE`; tanpa FK ke `provider_models`/`routing_rules`) | data-check: hapus key → 0 grant tersisa; insert grant dengan `provider_model_id`/`rule_id` yang tidak ada diterima |
| Validasi target grant dilakukan saat tulis (Console memanggil Registry): provider/model/rule yang tidak ada ditolak | kode Console (O27/O29) + Access menyimpan grant apa adanya | test console: grant ke provider/model/rule tak ada → 404/422 |
| Satu rule punya tepat satu target (position 0) dan fallback berurutan (1..N); tidak ada posisi negatif/duplikat | DB (PK `(rule_id, position)`, CHECK `position >= 0`) + kode Registry (selalu insert pos 0..N dalam satu transaksi) | data-check: duplikat `(rule_id, position)` dan position -1 ditolak; test registry: jumlah hop = 1 + jumlah fallback dan tersimpan urut |
| Menghapus routing rule menghapus semua hop-nya | DB (FK `rule_id ON DELETE CASCADE`) | data-check: hapus rule → 0 hop tersisa |
| Menghapus provider tidak menghapus routing rule; hop yang provider/modelnya hilang dianggap gagal saat resolusi | tidak ada FK di `provider_id` (disengaja) + kode proxy/registry | data-check: insert hop dengan `provider_id` yang tidak ada diterima; test proxy: rule dengan target provider terhapus jatuh ke fallback |
| Probe tidak menulis baris `request_log` | kode Console/Registry (probe tidak memanggil UsageLog) | test console: jumlah baris `request_log` sebelum/sesudah probe sama |
| `connections (provider_id, fingerprint)` unik — dua connection tidak berisi key yang sama | DB (UNIQUE) | constraint SQLite |
| `error_code=''` ⇔ status 200, kecuali error mid-stream SSE (200 + kode) | DB (CHECK `status=200 OR error_code<>''`) | constraint SQLite |
| `connection_id` tanpa `provider_id` tidak mungkin | DB (CHECK) | constraint SQLite |
| Tepat satu log row per request selesai | kode (UsageLog penulis tunggal, antrean 1 event/request) | integration test hitung baris; PK request_id |
| Purge harian tak pernah menghapus log < 24 jam | kode (kalkulasi cutoff) | data-check (retensi assert) |
| `request_log.client_ip` adalah IP peer socket (`c.IP()`), tidak pernah `X-Forwarded-For`; `request_log.ttft_ms` kosong atau ≥ 0 | kode Proxy (`requestState.clientIP`, `requestState.ttftMS`) + DB (CHECK `ttft_ms IS NULL OR ttft_ms >= 0`) | test proxy `TestLogRecordsClientIPTTFTUserAgent` (XFF palsu diabaikan) + data-check negatif `ttft_ms = -1` ditolak |
| Nama tampilan di baris log (`provider_name`, `virtual_key_name`, `rule_identifier`) tidak disimpan, di-resolve saat baca; target yang sudah dihapus menghasilkan `""` (UI `-`) | kode Admin Console (`enrichLogRows`, `internal/console/logs.go`) | test console `TestLogEnrichmentAndDashboardMetrics` |

## Consistency

- **Strong, satu transaksi** untuk `api_keys`, `providers`, `connections`, `users`, `admins`: tulis via console harus langsung terlihat (terbitkan key lalu langsung dipakai; ubah connection lalu Snapshot baru). Konsekuensi user-visible: setelah PUT provider sukses, request berikutnya memakai connection baru — tidak ada jeda.
- **Read-your-writes untuk cache Registry**: generation bump saat `Invalidate()`; reload single-flight; bila reload gagal, proxy memakai snapshot sebelumnya. Staleness terburuk = 1 request, dan nilainya adalah snapshot valid terakhir, bukan data kosong. `ProviderModelRefsByID` di-cache per generation yang sama (invalidasi di `Invalidate()`). Kegagalan load tidak di-cache: request berikutnya mencoba lagi (plan v15 H1), dan loader memakai `QueryContext(ctx)` sehingga timeout 2 s berlaku (plan v15 H2).
- **Cache policy Virtual Key di Access**: `VirtualKeyPolicy` di-cache in-memory, dibuang seluruhnya oleh `InvalidatePolicies()` pada setiap write key/grant, dan dibatasi 1024 entri dengan eviction LRU (entri paling lama tidak dipakai keluar lebih dulu) agar jumlah key unik tidak menumbuhkan memori tanpa batas. Hit yang sudah paling baru tidak mengambil write lock; hanya reorder LRU yang mengambilnya (plan v15 H12).
- **Cache autentikasi di Access**: `ValidateAPIKey` menyimpan principal tervalidasi per sha-256 raw key selama 30 s; semua write key (revoke, update, create) memanggil `InvalidateKeyCache`. Batasnya 1024 entri dengan eviction LRU, bukan clear total, sehingga burst di atas 1024 key tidak mematikan cache (plan v15 H8).
- **Eventual, stated lag ≤ 250 ms** untuk `request_log`: antrean batch flush tiap 250 ms; konsekuensi user-visible: log permintaan yang baru selesai bisa belum terlihat di console maksimal 250 ms; crash dapat kehilangan baris log beberapa ratus ms terakhir (diterima di quality-attributes rank 2; response client tidak pernah ikut hilang).
- Lag punya bound dan reconciler: flush timer + fallback insert sinkron saat antrean penuh; tidak ada jalur "eventual tanpa batas".

## Reset period — satu sumber (R12-11)

Daftar 9 kode reset-period (`1m` … `30d`) hanya didefinisikan di `pkg/periods`.
`access.ValidPeriods` diturunkan darinya; `internal/console/ui/src/lib/resetPeriods.ts`
dan `docs/architecture/schema.sql` (salinan byte-identik `internal/platform/schema.sql`)
dihasilkan oleh `cmd/gen-reset-periods`. Bentuk CHECK SQL tidak berubah; kebenaran
silang dijaga `scripts/source-truth-check.sh` di `verify.sh`. Discovery model
(R12-8) menulis/menghapus dalam satu multi-row INSERT / satu DELETE `IN` per
sinkronisasi, bukan per baris.

## ADR-12: no schema change

Provider model discovery (O34) reads provider `/models` and writes only existing `provider_models` rows in one transaction: insert new ids with NULL manual columns, delete stale ids, leave rows present on both sides untouched. Schema v7 is unchanged; no migration or rollback step is added.

## Migration v9 → v10

Perubahan additive: tiga index di `request_log` (plan v15 H9/H10). `platform.Open` menyalin DB ke `goga.db.bak-10` sebelum langkah pertama bila versi 10 belum tercatat, lalu menjalankan langkah ini (idempoten):

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand index | ya | `CREATE INDEX IF NOT EXISTS idx_rl_cover ON request_log (started_at, status, error_code, latency_ms, prompt_tokens, completion_tokens)`, `idx_rl_model_started ON request_log (model, started_at, request_id)`, `idx_rl_error_code_started ON request_log (error_code, started_at, request_id)` | `sqlite_master` punya ketiga indeks; baris lama tidak berubah; `EXPLAIN QUERY PLAN` aggregate memakai `COVERING INDEX idx_rl_cover` dan filter `model`/`error_code` memakai index composite tanpa temp b-tree | `DROP INDEX idx_rl_cover; DROP INDEX idx_rl_model_started; DROP INDEX idx_rl_error_code_started` atau restore `.bak-10` |
| 2 record | ya | `schema_migrations` versi 10 dicatat (`v10-log-aggregate-filter-indexes`) | `SELECT COUNT(*) FROM schema_migrations WHERE version = 10` = 1 | hapus row versi 10 (lalu ulangi) atau restore `.bak-10` |

Rehearsal: `scripts/data-check.sh` (bagian `v9 -> v10 migration rehearsal`) dan `internal/platform/platform_test.go` `TestMigrateV9toV10`.

## Migration v8 → v9

Perubahan additive: dua partial index di `request_log` untuk filter `status_group` (O8, plan v14 G7). `platform.Open` menyalin DB ke `goga.db.bak-9` sebelum langkah pertama bila versi 9 belum tercatat, lalu menjalankan langkah ini (idempoten):

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand index | ya | `CREATE INDEX IF NOT EXISTS idx_rl_error ON request_log (started_at, request_id) WHERE status <> 200 OR error_code <> ''` dan `idx_rl_success ... WHERE status = 200 AND error_code = ''` | `sqlite_master` punya kedua indeks; baris lama tidak berubah; `EXPLAIN QUERY PLAN` memakai `idx_rl_error`/`idx_rl_success` | `DROP INDEX idx_rl_error; DROP INDEX idx_rl_success` atau restore `.bak-9` |
| 2 record | ya | `schema_migrations` versi 9 dicatat (`v9-log-status-partial-index`) | `SELECT COUNT(*) FROM schema_migrations WHERE version = 9` = 1 | hapus row versi 9 (lalu ulangi) atau restore `.bak-9` |

Rehearsal: `scripts/data-check.sh` (bagian `v8 -> v9 migration rehearsal`) dan `internal/platform/platform_test.go` `TestMigrateV8toV9`.

## Migration v7 → v8

Perubahan additive: satu indeks di `request_log` untuk p95 (`SummaryWindow`). `platform.Open` menyalin DB ke `goga.db.bak-8` sebelum langkah pertama bila versi 8 belum tercatat, lalu menjalankan langkah ini (idempoten):

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand index | ya | `CREATE INDEX IF NOT EXISTS idx_rl_latency_started ON request_log (latency_ms, started_at)` | `sqlite_master` punya indeks `idx_rl_latency_started`; baris lama tidak berubah | `DROP INDEX idx_rl_latency_started` atau restore `.bak-8` |
| 2 record | ya | `schema_migrations` versi 8 dicatat (`v8-log-p95-index`) | `SELECT COUNT(*) FROM schema_migrations WHERE version = 8` = 1 | hapus row versi 8 (lalu ulangi) atau restore `.bak-8` |

Rehearsal: `scripts/data-check.sh` (bagian `v7 -> v8 migration rehearsal`) dan `internal/platform/platform_test.go` `TestMigrateV7toV8`.

## Migration v6 → v7 (ADR-11)

Perubahan additive: dua kolom nullable baru di `request_log`. `platform.Open` menyalin DB ke `goga.db.bak-7` sebelum langkah pertama bila versi 7 belum tercatat, lalu menjalankan langkah ini (idempoten):

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand `request_log.client_ip` | ya | `ALTER TABLE request_log ADD COLUMN client_ip TEXT` — semua baris lama otomatis NULL | `PRAGMA table_info(request_log)` punya kolom `client_ip`; baris lama terbaca NULL | `ALTER TABLE request_log DROP COLUMN client_ip` (SQLite ≥ 3.35) atau restore `.bak-7` |
| 2 expand `request_log.ttft_ms` | ya | `ALTER TABLE request_log ADD COLUMN ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0)` — semua baris lama NULL | kolom ada; insert `ttft_ms = -1` ditolak CHECK | `ALTER TABLE request_log DROP COLUMN ttft_ms` atau restore `.bak-7` |
| 3 record | ya | `schema_migrations` versi 7 dicatat (`v7-log-enrichment`) | `SELECT COUNT(*) FROM schema_migrations WHERE version = 7` = 1 | hapus row versi 7 (lalu ulangi) atau restore `.bak-7` |

Karena kedua langkah hanya menambah kolom nullable, tidak ada backfill dan tidak ada dual write. Rehearsal: `scripts/data-check.sh` membangun DB v6, menambahkan kedua kolom, membuktikan baris lama terbaca NULL, `ttft_ms = -1` ditolak, nilai `client_ip`/`ttft_ms` tersimpan, dan restore `.bak-6` mengembalikan baris v6. `internal/platform/platform_test.go` `TestMigrateV6toV7` mengulang jalur yang sama lewat `platform.Open` + backup `.bak-7`.

## Migration v5 → v6 (ADR-10)

Perluasan `api_keys` + dua tabel grant baru. `platform.Open` menyalin DB ke `goga.db.bak-6` sebelum langkah pertama bila versi 6 belum tercatat, lalu menjalankan langkah ini (idempoten). SQLite tidak mengubah nullability kolom yang sudah ada lewat `ALTER COLUMN`, jadi `api_keys` dibangun ulang dengan pola expand/contract di dalam satu transaksi (foreign_keys OFF selama swap, sama seperti migrasi v1→v2):

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand | ya | `CREATE TABLE api_keys_v6` dengan bentuk `schema.sql` v6 (`name` DEFAULT `'key'`, `expires_at` nullable, 6 kolom limit/period + 3 CHECK pasangan, `allowed_ips_json`, `updated_at`) | tabel ada | `DROP TABLE api_keys_v6` |
| 2 backfill | ya | `INSERT INTO api_keys_v6(id, user_id, name, key_hash, key_prefix, status, expires_at, revoked_at, created_at, updated_at) SELECT id, user_id, substr(key_prefix,1,64), key_hash, key_prefix, status, expires_at, revoked_at, created_at, created_at FROM api_keys` — id/prefix/hash/status/expiry dipertahankan, `name` diisi dari `key_prefix` | `COUNT(api_keys_v6)` = `COUNT(api_keys)` lama; setiap `key_hash` lama ada | idempoten / abaikan |
| 3 contract | ya | `PRAGMA foreign_keys=OFF; DROP TABLE api_keys; ALTER TABLE api_keys_v6 RENAME TO api_keys; PRAGMA foreign_keys=ON`; FK `request_log.api_key_id`/`user_id` sudah merujuk nama `api_keys` dan validasi ulang dengan `PRAGMA foreign_key_check` = 0 baris | `PRAGMA table_info(api_keys)` = 14 kolom v6; `PRAGMA foreign_key_check` kosong; `schema_migrations` v6 = 1 | restore `goga.db.bak-6` |
| 4 expand grants | ya | `CREATE TABLE IF NOT EXISTS api_key_provider_models (...)`, `api_key_routing_rules (...)` sesuai `schema.sql` | `sqlite_master` punya kedua tabel | `DROP TABLE` atau restore `.bak-6` |
| 5 record | ya | `schema_migrations` versi 6 dicatat (`v6-virtual-keys`) | `SELECT COUNT(*) FROM schema_migrations WHERE version = 6` = 1 | hapus row versi 6 (lalu ulangi) atau restore `.bak-6` |

Karena langkah 1–4 hanya menambah/mengganti bentuk dengan backfill langsung, tidak ada dual write. Rehearsal: `scripts/data-check.sh` menerapkan skema v6, menegakkan constraint virtual key (limit 0 ditolak, period `'2m'` ditolak, limit tanpa period ditolak, period tanpa limit ditolak, `expires_at` NULL diterima, grant cascade saat key dihapus, grant yatim diterima), dan `internal/platform/platform_test.go` `TestMigrateV5toV6` mengulang migrasi v5→v6 lewat `platform.Open` + backup `.bak-6` dengan baris `api_keys` lama dipertahankan.

## Migration v4 → v5 (ADR-9)

Perubahan additive: tambah tabel `routing_rules` + `routing_rule_hops` dan dua kolom nullable di `request_log`. `platform.Open` menyalin DB ke `goga.db.bak-5` sebelum langkah pertama bila versi 5 belum tercatat, lalu menjalankan langkah ini (idempoten):

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand `routing_rules` + `routing_rule_hops` | ya | `CREATE TABLE IF NOT EXISTS routing_rules (...)` dan `routing_rule_hops (...)` sesuai `schema.sql` | `sqlite_master` punya kedua tabel; insert/select/hapus berfungsi | `DROP TABLE routing_rule_hops; DROP TABLE routing_rules;` atau restore `.bak-5` |
| 2 expand `request_log` columns | ya | `ALTER TABLE request_log ADD COLUMN routing_rule_id INTEGER` dan `ALTER TABLE request_log ADD COLUMN resolved_model TEXT` — semua baris lama otomatis NULL | `PRAGMA table_info(request_log)` punya kedua kolom; baris lama terbaca dengan NULL | `ALTER TABLE request_log DROP COLUMN routing_rule_id; ALTER TABLE request_log DROP COLUMN resolved_model;` (SQLite ≥ 3.35) atau restore `.bak-5` |
| 3 record | ya | `schema_migrations` versi 5 dicatat (`v5-routing-rules`) | `SELECT COUNT(*) FROM schema_migrations WHERE version = 5` = 1 | hapus row versi 5 (lalu ulangi) atau restore `.bak-5` |

Karena kedua langkah hanya menambah (bukan mengubah/menghapus), tidak ada backfill dan tidak ada dual write. Rehearsal: `scripts/data-check.sh` menerapkan skema v5, menegakkan constraint routing rules (identifier unik NOCASE/lowercase/non-kosong, posisi hop unik dan ≥ 0, cascade hop saat rule dihapus, `provider_id` tanpa FK boleh menunjuk provider yang tidak ada), dan `internal/platform/platform_test.go` `TestMigrateV4toV5` mengulang migrasi v4→v5 lewat `platform.Open` + backup `.bak-5`.

## Migration v3 → v4 (ADR-8)

Perubahan additive: tambah kolom `connections.weight` dan tabel `provider_models`. `platform.Open` menyalin DB ke `goga.db.bak-4` sebelum langkah pertama bila versi 4 belum tercatat, lalu menjalankan langkah ini (idempoten):

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand `weight` | ya | `ALTER TABLE connections ADD COLUMN weight INTEGER NOT NULL DEFAULT 10 CHECK (weight BETWEEN 1 AND 100)` — semua baris lama otomatis bernilai 10 | `PRAGMA table_info(connections)` punya kolom `weight`; `SELECT COUNT(*) FROM connections WHERE weight BETWEEN 1 AND 100` = jumlah baris | `ALTER TABLE connections DROP COLUMN weight` (SQLite ≥ 3.35) atau restore `.bak-4` |
| 2 expand `provider_models` | ya | `CREATE TABLE IF NOT EXISTS provider_models (...)` sesuai `schema.sql` | `sqlite_master` punya tabel `provider_models`; insert/read/delete berfungsi | `DROP TABLE provider_models` atau restore `.bak-4` |
| 3 record | ya | `schema_migrations` versi 4 dicatat (`v4-provider-models-weight`) | `SELECT COUNT(*) FROM schema_migrations WHERE version = 4` = 1 | hapus row versi 4 (lalu ulangi) atau restore `.bak-4` |

Catatan nama backup: `platform.Open` menyalin file ke `<db>.bak-<schemaVersion>` (sekarang `schemaVersion = 4`, jadi `.bak-4`); tabel migrasi lama di bawah tetap mencatat nama backup pada saat migrasi itu ditulis (`.bak-3`, `.bak-2`).

Karena kedua langkah hanya menambah (bukan mengubah/menghapus), tidak ada backfill dan tidak ada dual write. Rehearsal: `scripts/data-check.sh` membangun DB v3 (skema v3 asli dari commit `2c1682e`), menerapkan v4, lalu membuktikan kolom `weight` default 10, CHECK weight menolak 0/101, duplikat `(provider_id, model)` case-insensitive ditolak, model provider lain boleh sama, hapus provider cascade ke `provider_models`, dan restore `.bak-4` mengembalikan data. `internal/platform/platform_test.go` `TestMigrateV3toV4` mengulang jalur yang sama lewat `platform.Open`.

## Migration v2 → v3 (ADR-7; skema terganti sebelum ada data produksi)

`admins` berubah bentuk: drop kolom password, `auth0_sub` → `google_sub`. Backup file DB `.bak-3` dibuat sebelum langkah apa pun (`platform.Open`), dijalankan sekali saat startup v3:

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand | ya | Buat `admins_v3` (`id`, `email`, `google_sub` UNIQUE, `created_at`, `updated_at`) | `SELECT COUNT(*) FROM admins_v3` = `SELECT COUNT(*) FROM admins` | `DROP TABLE admins_v3` |
| 2 backfill | ya | `INSERT INTO admins_v3(id, email, google_sub, created_at, updated_at) SELECT id, lower(email), auth0_sub, created_at, updated_at FROM admins` — id dan email dipertahankan, `auth0_sub` lama dipindah ke `google_sub` | `COUNT(admins_v3)` = COUNT lama; sample: `SELECT COUNT(*) FROM admins_v3 WHERE google_sub IS NULL` = jumlah admin yang belum pernah login | idempoten / abaikan |
| 3 contract | ya | `DROP TABLE admins`; `ALTER TABLE admins_v3 RENAME TO admins`; backup `.bak-3` sudah ada; `schema_migrations` versi 3 dicatat | `PRAGMA table_info(admins)` = 5 kolom (`id,email,google_sub,created_at,updated_at`); `schema_migrations` versi 3 = 1 | restore file `goga.db.bak-3` |
| 4 seed allowlist | ya | Bila `GOGA_BOOTSTRAP_ADMIN` ter-set dan email belum terdaftar di `admins`: insert row (`google_sub` NULL). Skip bila sudah ada — tidak pernah menimpa | restart ganda = row tunggal, `google_sub` tak berubah | hapus row seed (manual, runbook) |

Rollback: restore file `.bak-3` (copy sebelum migrasi, WAL checkpoint dulu) lalu jalankan binary v2. `users`, `api_keys`, `providers`, `connections`, `request_log` tidak disentuh migrasi ini. Rehearsal tercatat di `scripts/data-check.sh` (bagian `v2 -> v3 migration rehearsal`: kolom password terhapus, `auth0_sub` terbawa ke `google_sub`, `NULL` dipertahankan) dan `internal/platform/platform_test.go` (`TestMigrateV2toV3`).

## Migration v1 → v2 (ADR-6; skema terganti sebelum ada data produksi)

Deployment saat ini (beta) berisi data uji, bukan produksi. Strategi: migrasi expand/contract penuh, dijalankan startup v2:

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand | ya | Buat tabel `admins_v2` bentuk baru; salin `admins` lama (email + `auth0_sub`, `password_hash` NULL, `must_change_password=1`) | `SELECT COUNT(*) FROM admins_v2` = COUNT lama | drop `admins_v2` |
| 2 drop `users.auth0_sub` | ya | SQLite tidak mendukung `DROP COLUMN` lama: buat `users_v2` tanpa kolom itu, `INSERT ... SELECT` semua kolom lain, ganti nama | `COUNT(users_v2)` = COUNT users; FK `api_keys`/`request_log` di-recreate dan menghitung sama | restore `.bak` file DB |
| 3 contract | ya | Rename `admins_v2` → `admins`; drop tabel lama; backup `.bak-2` dibuat sebelum langkah apa pun | schema_migrations versi 2 tercatat | restore `.bak-2` |
| 4 seed admin | ya | Bila `GOGA_BOOTSTRAP_ADMIN` ter-set dan email belum terdaftar di `admins`: insert row (hash NULL, flag 1). Skip bila sudah ada — tidak pernah menimpa | restart ganda = row tunggal | hapus row seed (manual, runbook) |

Rollback: restore file `.bak-2` (copy startup, data.go mengikuti mekanisme yang sudah di-rehearse). Key apikey/revoke milik `api_keys` tidak tersentuh migrasi ini.

## Migration (expand–contract; v1 = fondasi, langkah di bawah untuk perubahan berikutnya)

Aturan: satu langkah satu change; backfill idempoten + resumable; drop hanya setelah satu siklus deploy penuh tanpa pembaca; langkah destruktif selalu change sendiri.

| Step | Ships alone | What it does | Verified by | Rollback |
|---|---|---|---|---|
| 1 expand | ya | Tambah tabel/kolom nullable (`schema.sql` penuh; `schema_migrations` mencatat versi) | tabel + kolom ada; tulis lama masih jalan | `DROP TABLE`/drop kolom baru (rehearsed di data-check) |
| 2 dual write | ya | Tulis bentuk lama + baru | mismatch count = 0 (query verifikasi) | berhenti menulis bentuk baru |
| 3 backfill | ya | Isi data lama dalam batch 500 (`UPDATE … WHERE <kolom> IS NULL LIMIT 500`, loop) | `SELECT COUNT(*) … WHERE <kolom> IS NULL` = 0 | tidak perlu (idempoten) |
| 4 switch read | ya | Baca bentuk baru (flag) | error rate + sampel perbandingan lama/baru | balikkan flag |
| 5 stop old write | ya | Hapus jalur tulis lama | tidak ada penulis lama selama 1 siklus deploy | pulihkan jalur (change terpisah) |
| 6 contract | ya | Drop kolom/tabel lama | skema cocok; 0 pembaca | restore dari backup file DB (di luar jam traffic) |

Verifikasi backfill (wajib nol sebelum switch):

```sql
-- contoh untuk kolom baru X pada tabel T:
SELECT COUNT(*) FROM T WHERE X IS NULL;  -- harus 0 setelah backfill
```

## Rollback — di-rehearse (bukan klaim)

- Mekanisme: sebelum tiap langkah migrasi, platform menyalin `goga.db` → `goga.db.bak-<versi>` (file copy; WAL checkpoint dulu). Rollback langkah 1–5 = berhenti + jalankan ulang binary versi lama dengan DB hasil restore copy tersebut. Rollback langkah 6 (drop) = restore `goga.db.bak-<versi>` di luar jam traffic (kebijakan kontrak `/v1` menutup kemungkinan kebutuhan ini di jalur data inti).
- **Rehearsal tercatat 2026-12-21** (`scripts/data-check.sh`, salinan DB di /tmp, bukan produksi): apply skema v1 (6 tabel + indeks + 4 CHECK teruji negatif), seed 1 user + 1 key + 1 provider + 1 connection + 2 log, verifikasi (hash 64-hex, fingerprint, unique api_key gagal, status 200 ⇔ error_code ''), rollback = restore `.bak` → data seed hilang, re-apply migrasi idempoten (`CREATE TABLE IF NOT EXISTS` jalan dua kali tanpa error). Output lengkap tersimpan di log review unit ini.
- Batas rehearsal: kunci AES-256-GCM diuji sebagai byte acak non-ASCII (bukan plaintext `sk-`), bukan enkripsi berfungsi penuh; purge worker belum di-rehearse (belum ada kode) — checked by-nya test Usage Log saat implementasi.

## Verifikasi menyeluruh

`scripts/data-check.sh` (deterministik, python3 sqlite3, DB di /tmp): apply `schema.sql` v4, assert bentuk `admins` (kolom `password_hash`/`must_change_password` tidak ada; `google_sub` ada; urutan kolom persis `id,email,google_sub,created_at,updated_at`) dan bentuk `connections.weight` + `provider_models`, negatif-test CHECK & UNIQUE (duplikat `key_hash`, duplikat `admins.email`, duplikat `admins.google_sub` ditolak; banyak `google_sub` NULL boleh; status 200 + error_code≠'' ditolak; connection tanpa provider ditolak; weight 0/101 ditolak; default weight 10; duplikat `(provider_id, model)` case-insensitive ditolak; cascade delete provider → provider_models; biaya negatif ditolak), assert `key_hash` 64-hex & secret bukan ASCII `sk-`, hitung log per request, purge 1 hari, restore backup, rehearsal migrasi v2→v3 dan v3→v4, dan re-apply idempoten. Return non-zero bila ada assert gagal.

Keputusan terkait: [ADR-1](decisions/ADR-1-sqlite-single-binary.md) (SQLite tunggal di dalam binary), [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md) (writer log async, retensi 1 hari), [ADR-8](decisions/ADR-8-provider-models-weight-probe.md) (weight + provider_models + probe).

