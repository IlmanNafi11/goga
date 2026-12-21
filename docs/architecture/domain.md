# Domain — Goga

Sumber istilah: brief proyek + interview pemilik 2026-12-20 (Q1–Q6) + quality-attributes.md. Repo masih kosong — tidak ada istilah yang diambil dari nama class/tabel.

## Terms (satu definisi per istilah)

| Term | Definisi |
|---|---|
| Client | Aplikasi coding milik pengguna (opencode, claude code, codex) yang mengirim request OpenAI-compatible ke base URL Goga |
| Goga API key (apikey) | Credential yang Goga terbitkan untuk satu User; identitas pemanggil; disimpan hashed; punya masa expired |
| User | Customer yang didata admin di Goga dan bisa diberi apikey; tidak punya akses console dan tidak punya identitas IdP ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)) |
| Admin | Operator console; di-seed sekali saat deployment (email via env), menyetel password sendiri saat login pertama; identitas login = password lokal, Auth0 opsional sebagai login sekunder ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)) |
| First login | Kondisi admin seed yang belum menyetel password: sesinya hanya boleh memanggil `auth/password` sampai password diset |
| Provider | Layanan LLM upstream OpenAI-compatible custom yang didaftarkan admin |
| Connection | Satu entri API key milik satu Provider; satu Provider bisa punya banyak connection (mis. OpenRouter × 3) |
| Failover | Pindah ke connection/provider berikutnya saat error 401/429/5xx/timeout, hanya sebelum first byte diteruskan |
| Request log (log) | Satu baris per Client request yang selesai (sukses atau gagal final): model, status, token, latency; retry internal tidak membuat baris baru |
| Token usage | Jumlah token prompt/completion yang dilaporkan provider, dicatat di log |
| Expiry | Waktu habis masa berlaku apikey; lewat expiry → ditolak, tanpa perlu dihapus |
| Base URL | Endpoint OpenAI-compatible yang Goga expose ke Client |
| Model | Nama model yang diminta Client; diteruskan apa adanya ke Provider (Goga tidak punya katalog model) |

Term dengan dua makna dipisah: "apikey" selalu berarti kunci Goga milik User; kunci milik Provider selalu disebut "connection". Kata "key" sendiri tidak dipakai tanpa awalan.

## Boundaries (empat test per boundary)

| Boundary | Owns state | Owns a term | Changes alone | Fails alone | Tests passed |
|---|---|---|---|---|---|
| Access | Ya: tabel user + apikey (hashed) | "apikey", "User", "Expiry" | Ya: kebijakan expiry/hash berubah sendiri | Tidak: proxy tak bisa auth siapa pun | 3/4 |
| Provider Registry | Ya: tabel provider + connection | "Provider", "Connection" | Ya: tambah field provider tanpa sentuh proxy | Ya: cache in-mem tetap melayani forward | 4/4 |
| Gateway Proxy | Ya: state request in-flight (pilihan connection, timer); tidak menulis tabel lain | "Failover", "Base URL" | Ya: strategi failover berubah sendiri | Tidak: ini data plane, mati = semua mati | 3/4 |
| Usage Log | Ya: tabel request log; satu-satunya penulis log | "Request log", "Token usage", "retensi" | Ya: skema log/retensi berubah sendiri | Ya: proxy tetap melayani (log async; gagal tulis log tidak gagalkan request, rank 2 > kelengkapan log) | 4/4 |
| Admin Console | Ya: tabel `admins` (seed + hash password) lewat Access; sesi = cookie ter-sign; UI stateless | "Admin", "First login" | Ya: UI/auth berubah sendiri | Ya: proxy dan apikey tetap jalan | 4/4 |

Semua boundary lolos ≥3/4; tidak ada yang perlu dicatat sebagai folder. Gateway Proxy gagal "Fails alone" karena memang satu-satunya jalur data — bukan alasan membongkar boundary. | Admin Console kini memiliki state (tabel `admins` via Access + cookie sesi); UI-nya sendiri tetap stateless.

## Context map

| Upstream | Downstream | What passes | Shape | Who may break whom |
|---|---|---|---|---|
| Client | Gateway Proxy | Request/response OpenAI-compatible + `Authorization: Bearer <apikey>` | Published language (spesifikasi OpenAI API) | Client tidak boleh memaksa perubahan Goga; Goga yang menjaga spek |
| Access | Gateway Proxy | Validasi apikey → identitas user + status expiry | Conformist (proxy memakai model Access apa adanya) | Perubahan skema apikey di Access bisa mematahkan proxy; kontrak diverifikasi test |
| Provider Registry | Gateway Proxy | Baca daftar provider + connection aktif saat request | Conformist (baca langsung; cache di-mem, invalidate saat admin mengubah) | Registry yang mengubah bentuk data mematahkan proxy |
| Gateway Proxy | Usage Log | Event log per request selesai (model, status, token, latency) | Published language (skema event log, satu-satunya jalur tulis log) | Proxy tidak boleh menulis tabel log lewat jalur lain; Usage Log tidak boleh memblokir proxy (async) |
| Admin Console | Access / Provider Registry / Usage Log | CRUD user, apikey, provider, connection; baca log | Conformist (panggil API internal boundary yang sama dipakai runtime) | Konsol tidak boleh punya jalur tulis istimewa di luar boundary |
| GOGA_BOOTSTRAP_ADMIN (env) | Admin Console | Email admin; seeding sekali saat startup (skip bila row ada), tanpa penerbitan apikey | Published language (env var tunggal, bukan mekanisme runtime) | Env salah/absen → admin tidak bisa dibuat; runbook menutup |
| Admin Console | Admin Console (sendiri) | Login password + first-login set-password, cookie sesi ter-sign HMAC | Anti-corruption layer (password & flag `must_change_password` milik Access; sesi milik console) | Password hilang → reset manual via SQLite (runbook); proxy tetap jalan |
| Auth0 | Admin Console | Login sekunder Bearer JWT (opsional, bila AUTH0_DOMAIN ter-set) | Anti-corruption layer (`auth0_sub` dipetakan ke row `admins`, bukan ke `users`; model Auth0 tidak bocor keluar) | Auth0 down → login password lokal tetap jalan, proxy tetap jalan |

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
| Log lebih tua dari retensi dihapus otomatis tanpa langkah manual | Usage Log (pekerja pembersihan internal) | Test dengan clock palsu + fitness check retention | Fail test; log menumpuk melanggar rank 4 |
| Password admin hanya tersimpan sebagai bcrypt hash; plaintext tidak pernah ditulis ke DB/log/response; tanpa password, sesi first-login tidak bisa memanggil endpoint lain | Access (tabel `admins`; CHECK `$2%`) + Console (gate `must_change_password`) | data-check negatif insert plaintext + test gate first-login | Fail test; row dianggap cacat, login ditolak |
| Tidak ada endpoint yang menerbitkan kredensial tanpa sesi admin; apikey hanya terbit dari endpoint user milik admin terotentikasi | Admin Console (routing + gate sesi) | Test negatif: `bootstrap` 404; `/admin/api/*` lain 401 tanpa sesi | Fail test; deployment menolak start bila gate hilang |

Setiap invariant punya tepat satu enforcing boundary dan satu check; tidak ada sel kosong di kolom check maupun shape.

## Keputusan domain

1. Validasi apikey sepenuhnya lokal di hot path; konsol admin memakai password lokal (Auth0 opsional sekunder). Alasan: rank 1 latency + proxy dan console tetap jalan saat Auth0 down. — [ADR-2](decisions/ADR-2-local-apikey-auth-auth0-admin-only.md), [ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)
2. User = pendataan customer tanpa identitas IdP; admin ≠ user; apikey hanya diterbitkan eksplisit oleh admin dari halaman user, tanpa jalur bootstrap. — [ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)
3. Log = satu baris per request selesai, bukan per percobaan retry; retry terlihat di field, bukan baris tambahan. — [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md)
4. Model tidak dikatalogkan Goga — diteruskan apa adanya; katalog model (mapping/blokir) adalah scope baru jika pernah diminta.

Nama boundary di file ini (Access, Provider Registry, Gateway Proxy, Usage Log, Admin Console) wajib dipakai identik di `building-blocks.md` nanti.
