# Domain — Goga

Sumber istilah: brief proyek + interview pemilik 2026-12-20 (Q1–Q6) + quality-attributes.md. Repo masih kosong — tidak ada istilah yang diambil dari nama class/tabel.

## Terms (satu definisi per istilah)

| Term | Definisi |
|---|---|
| Client | Aplikasi coding milik pengguna (opencode, claude code, codex) yang mengirim request OpenAI-compatible ke base URL Goga |
| Goga API key (apikey) | Credential yang Goga terbitkan untuk satu User; identitas pemanggil; disimpan hashed; punya masa expired |
| User | Customer yang didata admin di Goga dan bisa diberi apikey; tidak punya akses console dan tidak punya identitas IdP ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)) |
| Admin | Operator console yang email Google-nya ada di allowlist tabel `admins` (di-seed dari `GOGA_BOOTSTRAP_ADMIN`, email saja); login hanya lewat direct Google OAuth/OIDC, tanpa password ([ADR-7](decisions/ADR-7-google-signin-only.md)) |
| Google sign-in | Login admin via Authorization Code + PKCE ke Google OAuth milik Goga: `/admin/api/auth/google` → Google → `/admin/api/auth/callback`; ID token Google diverifikasi (RS256, iss, aud, exp, nonce, email_verified) lalu sesi Goga diterbitkan |
| Allowlist | Tabel `admins` (email unik lowercase) = daftar email Google yang boleh masuk console; email di luar daftar ditolak 403 `forbidden_admin` |
| `google_sub` | Subject Google (`sub` pada ID token) yang terikat ke satu baris `admins` pada login Google pertama sukses; NULL = allowlisted tetapi belum pernah login; satu sub hanya bisa terikat ke satu admin |
| Provider | Layanan LLM upstream OpenAI-compatible custom yang didaftarkan admin |
| Connection | Satu entri API key milik satu Provider; satu Provider bisa punya banyak connection (mis. OpenRouter × 3); setiap connection punya `weight` (1..100, default 10) yang menentukan porsi traffic |
| Provider model | Model yang didaftarkan manual pada satu Provider beserta context window dan biaya input/output/cache read/cache write (USD per 1M token) — diisi manual, tidak pernah di-auto-detect; `0` = gratis, NULL = `-` ([ADR-8](decisions/ADR-8-provider-models-weight-probe.md)) |
| Probe | Uji operator-triggered yang mengirim satu chat completion non-stream minimal ke satu Provider lewat satu connection enabled, mengukur TTFT + latency + status; bukan health-check berkala dan tidak menulis log ([ADR-3](decisions/ADR-3-error-only-connection-failover.md), [ADR-8](decisions/ADR-8-provider-models-weight-probe.md)) |
| Failover | Pindah ke connection/provider berikutnya saat error 401/429/5xx/timeout, hanya sebelum first byte diteruskan |
| Request log (log) | Satu baris per Client request yang selesai (sukses atau gagal final): model, status, token, latency; retry internal tidak membuat baris baru |
| Token usage | Jumlah token prompt/completion yang dilaporkan provider, dicatat di log |
| Expiry | Waktu habis masa berlaku apikey; lewat expiry → ditolak, tanpa perlu dihapus |
| Base URL | Endpoint OpenAI-compatible yang Goga expose ke Client |
| Model | Nama model yang diminta Client; bila cocok dengan sebuah rule identifier, itu adalah alias yang di-resolve oleh proxy ke hop-hop rule; selain itu diteruskan apa adanya ke Provider (Goga tidak punya katalog model otomatis, tetapi Provider Registry menyimpan daftar model manual per Provider — nama model, context, biaya — sebagai data referensi untuk UI dan routing rules ([ADR-8](decisions/ADR-8-provider-models-weight-probe.md)) |
| Routing rule | Alias client-facing yang dipegang admin: satu `identifier` unik + satu target (provider + model) + fallback berurutan (provider + model masing-masing). Client memanggil rule dengan mengirim `model: <identifier>`; proxy mecoba target lalu fallback 1..N saat hop gagal ([ADR-9](decisions/ADR-9-routing-rules.md)) |
| Rule identifier | Nama unik global (lowercase, `[a-z0-9][a-z0-9.-]{0,47}`, maks 48) yang dilihat Client; muncul di `GET /v1/models` bersama model terdaftar dan dipakai sebagai nilai `model` di request |
| Target / Fallback (hop) | Hop milik Routing rule: `position 0` = target, `position 1..N` = fallback yang dicoba berurutan. Hop menyimpan `provider_id` (tanpa FK) + `model`; provider/model yang hilang atau mati dianggap hop gagal |
| Rule probe | Uji operator-triggered (`POST /admin/api/routing-rules/{id}/probe`) yang mencoba hop berurutan sampai satu menjawab HTTP 200, melaporkan hasil per hop; tidak menulis `request_log`, tidak menyentuh cooldown proxy, tanpa prober background |

Term dengan dua makna dipisah: "apikey" selalu berarti kunci Goga milik User; kunci milik Provider selalu disebut "connection". Kata "key" sendiri tidak dipakai tanpa awalan.

## Boundaries (empat test per boundary)

| Boundary | Owns state | Owns a term | Changes alone | Fails alone | Tests passed |
|---|---|---|---|---|---|
| Access | Ya: tabel user + apikey (hashed) + admin allowlist (`email`, `google_sub`) | "apikey", "User", "Expiry", "Allowlist" | Ya: kebijakan expiry/hash/allowlist berubah sendiri | Tidak: proxy tak bisa auth siapa pun | 3/4 |
| Provider Registry | Ya: tabel provider + connection + provider_models + routing_rules + routing_rule_hops | "Provider", "Connection", "Provider model", "Weight", "Probe", "Routing rule", "Rule identifier", "Target", "Fallback" | Ya: tambah field provider/model/rule tanpa sentuh proxy | Ya: cache in-mem tetap melayani forward | 4/4 |
| Gateway Proxy | Ya: state request in-flight (pilihan connection, timer); tidak menulis tabel lain | "Failover", "Base URL" | Ya: strategi failover berubah sendiri | Tidak: ini data plane, mati = semua mati | 3/4 |
| Usage Log | Ya: tabel request log; satu-satunya penulis log | "Request log", "Token usage", "retensi" | Ya: skema log/retensi berubah sendiri | Ya: proxy tetap melayani (log async; gagal tulis log tidak gagalkan request, rank 2 > kelengkapan log) | 4/4 |
| Admin Console | Ya: tabel `admins` (allowlist email + `google_sub` terikat) lewat Access; sesi = cookie `goga_session` ter-sign; UI stateless; flow OAuth Google di `internal/console` | "Admin", "Google sign-in", "Allowlist", "`google_sub`" | Ya: UI/auth berubah sendiri | Ya: proxy dan apikey tetap jalan | 4/4 |

Semua boundary lolos ≥3/4; tidak ada yang perlu dicatat sebagai folder. Gateway Proxy gagal "Fails alone" karena memang satu-satunya jalur data — bukan alasan membongkar boundary. | Admin Console kini memiliki state (tabel `admins` via Access + cookie sesi); UI-nya sendiri tetap stateless.

## Context map

| Upstream | Downstream | What passes | Shape | Who may break whom |
|---|---|---|---|---|
| Client | Gateway Proxy | Request/response OpenAI-compatible + `Authorization: Bearer <apikey>` | Published language (spesifikasi OpenAI API) | Client tidak boleh memaksa perubahan Goga; Goga yang menjaga spek |
| Access | Gateway Proxy | Validasi apikey → identitas user + status expiry | Conformist (proxy memakai model Access apa adanya) | Perubahan skema apikey di Access bisa mematahkan proxy; kontrak diverifikasi test |
| Provider Registry | Gateway Proxy | Baca daftar provider + connection aktif + routing rules saat request | Conformist (baca langsung; cache di-mem, invalidate saat admin mengubah provider/model/rule) | Registry yang mengubah bentuk data mematahkan proxy |
| Gateway Proxy | Client (via `/v1/models`) | Daftar rule identifier + model terdaftar yang tersedia untuk API key | Published language (bentuk OpenAI `{"object":"list","data":[{"id",...}]}`) | Client yang mengharapkan alias di `/models` berhenti melihatnya |
| Gateway Proxy | Usage Log | Event log per request selesai (model, status, token, latency) | Published language (skema event log, satu-satunya jalur tulis log) | Proxy tidak boleh menulis tabel log lewat jalur lain; Usage Log tidak boleh memblokir proxy (async) |
| Admin Console | Access / Provider Registry / Usage Log | CRUD user, apikey, provider, connection; baca log | Conformist (panggil API internal boundary yang sama dipakai runtime) | Konsol tidak boleh punya jalur tulis istimewa di luar boundary |
| GOGA_BOOTSTRAP_ADMIN (env) | Admin Console | Email admin; seeding sekali saat startup (skip bila row ada), tanpa penerbitan apikey | Published language (env var tunggal, bukan mekanisme runtime) | Env salah/absen → admin tidak bisa dibuat; runbook menutup |
| Admin Console | Admin Console (sendiri) | Google OAuth start → callback → sesi cookie `goga_session` ter-sign HMAC (12 jam) | Anti-corruption layer (state/nonce/PKCE + verifikasi ID token milik console; model Google tidak bocor keluar) | Google down / redirect URI salah → admin tidak bisa login console; proxy /v1 tetap jalan |
| Google OAuth/OIDC | Admin Console | Authorization Code + PKCE → ID token RS256 (JWKS Google: `iss`, `aud`, `exp`, `nonce`, `email_verified`) | Anti-corruption layer (klaim Google tidak disimpan utuh; hanya `google_sub` + `email` allowlist yang menetap di `admins`) | Google down / ID token ditolak → 401 `unauthorized_admin`; email di luar allowlist → 403 `forbidden_admin` |

## Invariants

| Invariant | Enforced at | Checked by | What happens on violation |
|---|---|---|---|
| Apikey expired/nonaktif ditolak 401, meski row belum dihapus | Access (saat validasi) | Integration test dengan clock maju melewati expiry | Fail test; request tidak pernah sampai provider |
| Apikey disimpan hanya sebagai hash; plaintext tidak pernah ditulis ke mana pun | Access (satu-satunya penulis apikey) | Test scan DB + log untuk pola plaintext key | Fail test |
| Nilai apikey unik di seluruh user | Access | Unique index SQLite + test duplikat | Insert ditolak oleh DB |
| Log tidak pernah berisi material connection (pola `sk-`/key provider) | Usage Log (satu-satunya penulis log, redact saat menulis) | Test asersi pola terhadap semua log | Fail test; baris log dianggap cacat |
| Response/error ke Client tidak pernah berisi material connection | Gateway Proxy | Integration test asersi pola pada semua response body/header/error | Fail test |
| Setiap Client request yang selesai menghasilkan tepat satu log row (retry internal tidak menambah baris) | Usage Log (penulis tunggal; Proxy hanya mengirim event) | Integration test hitung baris per request | Fail test |
| Failover hanya terjadi sebelum first byte diteruskan; stream yang sudah mulai tidak di-retry | Gateway Proxy | Integration test stub 429 → 200 dan stub 429 setelah first byte | Fail test |
| Semua connection gagal → Client menerima error berformat OpenAI, bukan 5xx generik | Gateway Proxy | Integration test stub semua 429 | Fail test |
| Traffic antar connection enabled dalam satu provider dibagi proporsional terhadap `weight` (1..100, default 10); connection disabled tidak pernah menerima traffic | Gateway Proxy (weighted selection di `internal/proxy` failover) + Provider Registry (validasi weight saat tulis) | Unit test distribusi `internal/proxy` (weight 10:5 → rasio ≈ 2:1 dalam toleransi statistik) + test registry menolak weight 0/101 | Fail test; perubahan weight tidak berpengaruh |
| Context dan biaya model hanya diisi manual oleh admin; tidak ada jalur auto-detect atau panggilan `/models` provider untuk mengubah data model | Provider Registry + Admin Console (O15/O16 hanya menerima nilai dari request) | Test console: create/update model memakai nilai request apa adanya; tidak ada fungsi fetch model | Fail test; data model dianggap diekstrak tanpa izin |
| Probe hanya berjalan saat operator meminta (`POST /admin/api/providers/{id}/probe`), tidak pernah otomatis/berkala, dan tidak menulis baris `request_log` | Admin Console (O18) | Test console: jumlah baris request_log sebelum/sesudah probe sama; tidak ada ticker/prober di proxy/console | Fail test; melanggar [ADR-3](decisions/ADR-3-error-only-connection-failover.md) dan [ADR-8](decisions/ADR-8-provider-models-weight-probe.md) |
| Routing rule identifier unik global, lowercase, 1..48; satu rule tepat satu target (position 0) dan fallback berurutan (1..N); menghapus rule menghapus hop-nya; menghapus provider tidak menghapus rule | Provider Registry (O19–O23) + DB (UNIQUE/COLLATE NOCASE/CHECK/PK/FK cascade; `provider_id` tanpa FK) | data-check (negatif duplikat/uppercase/kosong/posisi, cascade hop, hop ke provider hilang diterima) + test registry/console | Fail test; aturan routing tidak bisa direproduksi |
| Client yang mengirim `model: <rule identifier>` di-resolve ke target lalu fallback berurutan; rule identifier menang atas nama model mentah; `request_log.model` menyimpan nilai dari client, `routing_rule_id`/`resolved_model` mengisi hasil resolusi | Gateway Proxy (`internal/proxy`) + Provider Registry (snapshot routing) | Test proxy dengan 2 provider stub: target 500 → fallback 200, log row berisi identifier + resolved_model + routing_rule_id; rule tanpa fallback gagal → 502 | Fail test; routing rule tidak bekerja |
| `GET /v1/models` memuat semua rule identifier dan model provider yang terdaftar, deterministik, terautentikasi API key | Gateway Proxy (O25) + Provider Registry (baca daftar) | Test proxy/console: response 200 `object:"list"` memuat identifier dan model; tanpa key → 401 `invalid_api_key` | Fail test; client tidak bisa melihat alias/model |
| Rule probe tidak menulis baris `request_log` dan tidak mengubah cooldown proxy | Admin Console/Provider Registry (O24) | Test console: jumlah baris request_log sebelum/sesudah probe rule sama; probe sukses di fallback melaporkan hop gagal + hop sukses | Fail test; melanggar ADR-3/ADR-9 |
| Log lebih tua dari retensi dihapus otomatis tanpa langkah manual | Usage Log (pekerja pembersihan internal) | Test dengan clock palsu + fitness check retention | Fail test; log menumpuk melanggar rank 4 |
| `admins` hanya berisi allowlist email + `google_sub` unik; tidak ada kolom atau nilai password/hash password | DB (skema v3) + Access (`BindGoogleSub`) | data-check (assert kolom password tidak ada; negatif duplikat email & `google_sub`) + test platform/access | Fail test; row dianggap cacat, migrasi ditolak |
| Login admin hanya diterima bila email Google terverifikasi ada di allowlist `admins` DAN `google_sub` cocok (NULL diikat sekali) | Admin Console (`GoogleAuth.Callback`) + Access (`BindGoogleSub` menolak sub milik admin lain dengan `ErrConflict`) | Test console dengan fake Google (allowlist 403, sub mismatch 403, bad state 401, bad ID token 401) | Fail test; login ditolak 403 `forbidden_admin` / 401 |
| Tidak ada endpoint yang menerbitkan kredensial tanpa sesi admin; apikey hanya terbit dari endpoint user milik admin terotentikasi | Admin Console (routing + gate sesi) | Test negatif: `bootstrap` 401; `/admin/api/*` lain 401 tanpa sesi; password route dihapus | Fail test; deployment menolak start bila gate hilang |

Setiap invariant punya tepat satu enforcing boundary dan satu check; tidak ada sel kosong di kolom check maupun shape.

## Keputusan domain

1. Validasi apikey sepenuhnya lokal di hot path; konsol admin hanya menerima direct Google OAuth/OIDC dengan allowlist email di `admins` dan sesi cookie milik Goga. Alasan: rank 1 latency untuk `/v1` + kredensial admin dikelola Google (2FA/recovery), Goga hanya menyimpan allowlist + `google_sub`. — [ADR-2](decisions/ADR-2-local-apikey-auth-auth0-admin-only.md), [ADR-7](decisions/ADR-7-google-signin-only.md)
2. User = pendataan customer tanpa identitas IdP; admin ≠ user; apikey hanya diterbitkan eksplisit oleh admin dari halaman user, tanpa jalur bootstrap. — [ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)
3. Admin = allowlist email di `admins` (seed `GOGA_BOOTSTRAP_ADMIN`), terikat `google_sub` pada login Google pertama; tidak ada password admin di mana pun. — [ADR-7](decisions/ADR-7-google-signin-only.md)
4. Log = satu baris per request selesai, bukan per percobaan retry; retry terlihat di field, bukan baris tambahan. — [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md)
5. Model tidak dikatalogkan Goga secara otomatis — diteruskan apa adanya ke Provider; daftar model per provider hanya data referensi manual (context, biaya) yang diisi admin, bukan katalog otomatis ([ADR-8](decisions/ADR-8-provider-models-weight-probe.md)). Katalog model (mapping/blokir) tetap scope baru jika pernah diminta.
6. Connection dalam satu provider dibagi traffic berdasarkan `weight` (default 10, rentang 1..100); `weight` dan daftar model manual dimiliki Provider Registry, bukan Gateway Proxy. Probe adalah aksi operator satuan, bukan health prober berkala. — [ADR-3](decisions/ADR-3-error-only-connection-failover.md), [ADR-8](decisions/ADR-8-provider-models-weight-probe.md)
7. Routing rule = alias client-facing `identifier` (unik global) yang dimiliki Provider Registry: satu target + fallback berurutan; proxy me-resolve `model` yang cocok dengan identifier ke hop berurutan, memakai connection enabled berbobot tiap provider, dengan batas total percobaan upstream tetap 3; `/v1/models` menampilkan identifier rule dan model terdaftar; rule probe meniru urutan hop tanpa menulis log. Menghapus provider tidak menghapus rule. — [ADR-9](decisions/ADR-9-routing-rules.md)

Nama boundary di file ini (Access, Provider Registry, Gateway Proxy, Usage Log, Admin Console) wajib dipakai identik di `building-blocks.md` nanti.
