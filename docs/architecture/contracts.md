# Contracts — Goga

Turunan [domain.md](domain.md) (context map) dan [building-blocks.md](building-blocks.md) (exposes). Satu bentuk error untuk seluruh sistem. Semua angka volume dari [quality-attributes.md](quality-attributes.md): puncak 50 SSE stream + 20 rps non-stream (~70 rps).

## Sesi admin (v3 — [ADR-7](decisions/ADR-7-google-signin-only.md))

- Login admin **hanya** lewat Google sign-in langsung (direct Google OAuth 2.0 / OIDC, Authorization Code + PKCE) dengan OAuth client milik Goga: `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URI` (default `<GOGA_PUBLIC_URL>/admin/api/auth/callback`). Tidak ada password admin di mana pun (tabel `admins` v3 tidak punya kolom password).
- `GET /admin/api/auth/google` (O9) memulai login; `GET /admin/api/auth/callback` (O10) menukar kode di Google, memverifikasi ID token RS256 terhadap JWKS Google, mencocokkan email ke allowlist `admins`, mengikat `google_sub` pada login pertama, lalu menerbitkan sesi.
- Admin allowlist di-seed sekali saat startup dari `GOGA_BOOTSTRAP_ADMIN` (email saja, `google_sub` NULL, skip jika row sudah ada). Google account dengan email terverifikasi yang tidak ada di `admins` ditolak 403 `forbidden_admin`.
- Console dijaga sesi cookie: `goga_session`, httpOnly, SameSite=Strict, Secure saat HTTPS; berisi token ter-sign HMAC (`GOGA_SECRET_KEY`), TTL 12 jam, kedaluwarsa = 401 `unauthorized_admin`. ID token Google tidak pernah disimpan sebagai sesi.
- Route `POST /admin/api/auth/login` dan `POST /admin/api/auth/password` dihapus; `POST /admin/api/auth/logout` tetap ada (204, hapus cookie). Auth0 dihapus total (tidak ada env `AUTH0_DOMAIN`/`AUTH0_AUDIENCE`, tidak ada adapter).
- Tidak ada route unauthenticated lain; route `bootstrap` dan env `GOGA_BOOTSTRAP_ADMIN`-mints-a-key dihapus.
- `auth0_sub` tidak ada di `users`; CRUD user murni pendataan customer ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)).

Kode error v3 (daftar tertutup):

| code | HTTP | Arti | Langkah caller |
|---|---|---|---|
| `oauth_state_invalid` | 401 | state OAuth tidak ada / tidak cocok / kedaluwarsa | ulangi login dari `/admin/` |
| `oauth_denied` | 401 | Google mengembalikan `error=access_denied` (login dibatalkan) | coba lagi |
| `forbidden_admin` | 403 | email Google tidak ada di allowlist `admins`, atau `google_sub` tidak cocok / sudah terikat ke admin lain | minta pemilik menambah email ke allowlist; jangan retry |
| `unauthorized_admin` | 401 | tanpa sesi / sesi kedaluwarsa / token exchange atau verifikasi ID token gagal | login ulang |

Kode v2 yang dihapus bersama password flow: `invalid_credentials`, `password_required`, `weak_password`.

## Konsumen

| Operasi | Caller (pemilik) | Callee | Konsumen lain | Cara tahu kalau ada yang lain |
|---|---|---|---|---|
| O1 `POST /v1/chat/completions` | Client coding eksternal (opencode, claude code, codex — tidak dikontrol Goga) | Gateway Proxy | Unknown (client publik) — belum ada produksi 2026-12-21 | `request_log` menyimpan user-agent + path; discovery = query distinct user-agent setelah deploy pertama, sebelum perubahan breaking apa pun |
| O2 `Access.ValidateAPIKey` | Gateway Proxy | Access | Tidak ada (internal, satu caller) | `arch-check.sh` R3: hanya `internal/proxy`/`internal/console` yang boleh import Access |
| O3 `Registry.Snapshot` | Gateway Proxy | Provider Registry | Admin Console (via CRUD, bukan Snapshot) | sama — R3 |
| O4 `UsageLog.Submit` | Gateway Proxy | Usage Log | Tidak ada (internal, satu caller) | sama — R3 |
| O5–O8 `/admin/api/*` | Admin Console (UI) | Access / Provider Registry / Usage Log | Tidak ada (single binary, tidak ada API publik admin) | R3 + binding hanya di `internal/console` |

Belum ada konsumen produksi (greenfield, repo kosong). `request_log` retensi 1 hari membatasi discovery window; untuk perubahan breaking `/v1` yang dipertanyakan, discovery dilakukan dengan query log sebelum perubahan, dan default-nya perubahan breaking ditolak — tambah operasi baru alih-alih mengubah yang lama.

## Error shape (satu untuk semua operasi)

Semua error HTTP memakai amplop OpenAI-compatible ini, plus ekstensi Goga `request_id` dan `code` (client OpenAI mengabaikan field tak dikenal):

```json
{
  "error": {
    "message": "API key tidak valid atau sudah kedaluwarsa",
    "type": "invalid_request_error",
    "code": "invalid_api_key",
    "param": null,
    "request_id": "req_01JFX3M9V7YQ2R8K4T6B1C0D2E"
  }
}
```

- `request_id` juga selalu ada di header response `X-Request-Id` dan di log (baris `request_log`), sehingga laporan bisa ditelusuri.
- `code` = bagian kontrak (machine code, stabil); `message` = untuk manusia, bebas berubah.
- Tidak pernah ada stack trace, SQL error, atau material connection di `message`/`param`/body.
- Error di tengah SSE stream (status 200 sudah terkirim): satu event `data: {"error":{...}}` dengan amplop yang sama (termasuk `request_id`), lalu `data: [DONE]`.

Kode mesin (daftar tertutup — kode baru = breaking change untuk caller yang switch ekshaustif):

| code | HTTP | Arti | Langkah caller |
|---|---|---|---|
| `invalid_api_key` | 401 | apikey tidak dikenal / format salah | perbaiki key, jangan retry |
| `api_key_expired` | 401 | apikey lewat `expires_at` atau dicabut | minta key baru, jangan retry |
| `invalid_request` | 400 | body/path tidak valid | perbaiki request, jangan retry |
| `unsupported_endpoint` | 404 | path bukan `/v1/chat/completions` | perbaiki path |
| `rate_limited` | 429 | semua connection dibatasi upstream | retry dengan backoff eksponensial |
| `provider_unavailable` | 502 | semua connection gagal 5xx/timeout/401 | retry dengan backoff; admin periksa connection |
| `no_provider_configured` | 503 | belum ada provider/connection aktif | admin konfigurasi provider; client retry setelah jeda |
| `apikey_store_unavailable` | 503 | lookup apikey gagal (SQLite) | retry dengan backoff |
| `unauthorized_admin` | 401 | sesi admin tidak ada/kedaluwarsa, atau verifikasi Google ID token gagal | login ulang ke console |
| `forbidden_admin` | 403 | akun Google tidak ada di allowlist `admins` / `google_sub` tidak cocok | jangan retry |
| `oauth_state_invalid` | 401 | state OAuth Google tidak ada, tidak cocok, atau kedaluwarsa | ulangi login dari `/admin/` |
| `oauth_denied` | 401 | Google mengembalikan `error=access_denied` | coba lagi |
| `user_not_found` / `provider_not_found` / `not_found` | 404 | resource tidak ada | jangan retry |
| `conflict` | 409 | duplikat (nama provider unik / apikey bentrok) | perbaiki input |
| `validation_failed` | 422 | field gagal validasi (`param` menunjuk field) | perbaiki input |
| `internal_error` | 500 | bug/DB error yang tak terduga | retry terbatas, laporkan `request_id` |

## Operasi

Setiap operasi: 7 field wajib + satu contoh request dan satu contoh response.

### O1 — `POST /v1/chat/completions` (Client → Gateway Proxy)

| Field | Isi |
|---|---|
| **Intent** | Meneruskan satu permintaan chat OpenAI-compatible dari Client coding ke satu connection provider, streaming atau non-streaming, dengan failover transparan sebelum first byte |
| **Input** | Header `Authorization: Bearer <goga-apikey>`, `X-Request-Id` opsional (dibuat Goga bila absen). Body OpenAI chat completions: `model` (string, wajib), `messages` (array non-kosong, wajib), `stream` (bool opsional, default false), field OpenAI lain (`temperature`, `max_tokens`, `tools`, …) diteruskan verbatim ke provider |
| **Output** | Non-stream: objek `chat.completion` OpenAI (id, object, created, model, choices[].message, usage.prompt_tokens/completion_tokens/total_tokens). Stream: `Content-Type: text/event-stream`, event `data: <chat.completion.chunk>`, diakhiri `data: [DONE]`. `X-Request-Id` selalu ada di response |
| **Failures** | `invalid_api_key`/`api_key_expired` → 401 (jangan retry); `invalid_request`/`unsupported_endpoint` → 400/404 (perbaiki); `provider_unavailable` → 502 setelah failover habis (retry backoff); `no_provider_configured` → 503 (retry setelah admin konfigurasi); `apikey_store_unavailable` → 503 (retry backoff); `internal_error` → 500; gagal setelah first byte → SSE error event + `[DONE]` (jangan retry otomatis) |
| **Idempotency** | Tidak idempoten (biaya token); tidak ada idempotency key; caller tidak boleh retry setelah first byte; retry sebelum first byte aman dilakukan Goga sendiri (maks 3 percobaan) |
| **Timeout & retry** | Client timeout milik client; Goga: connect/header timeout provider 10 s, idle stream 120 s; failover error-only pada 401/429/5xx/timeout ke connection lain maks 3 percobaan total, hanya sebelum first byte; cooldown in-mem per connection, tanpa prober |
| **Volume** | Puncak 50 SSE stream paralel + 20 rps non-stream; payload request ≥ 1 KB, response hingga beberapa MB (stream di-buffer per chunk, bukan per response) |

Contoh request:

```json
{
  "model": "openai/gpt-4o-mini",
  "messages": [
    { "role": "user", "content": "halo" }
  ],
  "stream": false,
  "max_tokens": 128
}
```

Contoh response (non-stream, 200):

```json
{
  "id": "chatcmpl-9f2a1c",
  "object": "chat.completion",
  "created": 1766300000,
  "model": "openai/gpt-4o-mini",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Halo!" },
      "finish_reason": "stop"
    }
  ],
  "usage": {
    "prompt_tokens": 8,
    "completion_tokens": 2,
    "total_tokens": 10
  }
}
```

Contoh chunk stream (`data: <json>`, diakhiri `data: [DONE]`):

```json
{
  "id": "chatcmpl-9f2a1c",
  "object": "chat.completion.chunk",
  "created": 1766300000,
  "model": "openai/gpt-4o-mini",
  "choices": [
    { "index": 0, "delta": { "content": "Halo" }, "finish_reason": null }
  ]
}
```

### O2 — `Access.ValidateAPIKey(ctx, rawKey) (Principal, error)` (Gateway Proxy → Access)

| Field | Isi |
|---|---|
| **Intent** | Memvalidasi apikey Goga yang dikirim Client dan mengembalikan identitas pemiliknya, tanpa melibatkan Auth0 |
| **Input** | `ctx` (context.Context), `rawKey` (string, format `sk-goga-<base62>`, 20–128 byte); header asal sudah di-strip `Bearer ` oleh proxy |
| **Output** | `Principal{UserID int64, APIKeyID int64, ExpiresAt time.Time}` |
| **Failures** | `ErrInvalidKey` → code `invalid_api_key` 401 (jangan retry); `ErrKeyExpired`/`ErrKeyRevoked` → `api_key_expired` 401 (jangan retry); `ErrStoreUnavailable` (SQLite error) → `apikey_store_unavailable` 503 (retry backoff) |
| **Idempotency** | Aman di-retry (read-only, hash lookup) |
| **Timeout & retry** | Budget 10 ms p99 di dalam proxy; tanpa retry internal; kegagalan DB = 503 tanpa failover |
| **Volume** | ~70 rps puncak (satu lookup per Client request, hasil tidak di-cache) |

Contoh input (representasi kanonik argumen):

```json
{
  "rawKey": "sk-goga-7Qm2Xr9Tk4Lb1Nc8Vd3F"
}
```

Contoh output:

```json
{
  "userId": 7,
  "apiKeyId": 12,
  "expiresAt": "2026-12-31T00:00:00Z"
}
```

### O3 — `Registry.Snapshot() ([]Connection, uint64)` (Gateway Proxy → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Memberikan salinan read-only semua connection aktif (provider enabled, connection enabled) beserta generation cache untuk keputusan pemilihan connection di proxy |
| **Input** | Tidak ada (snapshot in-mem; generation di-bump oleh `Invalidate()` saat Admin Console mengubah provider/connection) |
| **Output** | `[]Connection{ID int64, ProviderID int64, BaseURL string, Secret string, Enabled bool}` + `generation uint64`. `Secret` hanya untuk header upstream, tidak pernah keluar ke response/log |
| **Failures** | Tidak ada error di hot path; snapshot kosong = proxy menjawab `no_provider_configured` 503; reload gagal setelah `Invalidate()` → proxy memakai snapshot terakhir dan mencatat `internal_error` di log (tidak memblokir traffic) |
| **Idempotency** | Aman di-retry (read-only, snapshot immutable) |
| **Timeout & retry** | In-mem, < 1 ms; tanpa retry; reload dari SQLite dijaga single-flight, timeout 2 s |
| **Volume** | ~70 rps puncak; ukuran snapshot kecil (puluhan connection), boleh di-cache per generation di proxy |

Contoh output:

```json
{
  "generation": 3,
  "connections": [
    {
      "id": 1,
      "providerId": 2,
      "baseUrl": "https://openrouter.ai/api/v1",
      "secret": "sk-or-v1-REDACTED-EXAMPLE",
      "enabled": true
    }
  ]
}
```

### O4 — `UsageLog.Submit(ev LogEvent)` (Gateway Proxy → Usage Log)

| Field | Isi |
|---|---|
| **Intent** | Mencatat tepat satu baris per Client request yang selesai (retry internal dicatat di field `attempts`, bukan baris baru), di luar jalur kritis response |
| **Input** | `LogEvent{RequestID string (wajib, unik), UserID, APIKeyID, ProviderID, ConnectionID int64, Endpoint string, Model string, Status int (HTTP ke client), ErrorCode string (kosong bila sukses; di tengah stream SSE status tetap 200 dengan ErrorCode terisi), Attempts int, PromptTokens, CompletionTokens int (NULL bila provider tidak melaporkan usage), LatencyMS int (sentinel 0 hanya untuk error di tengah stream SSE — first byte sudah terkirim), UserAgent string (NULL bila client tidak mengirim), StartedAt time.Time (UTC)}`. Tidak pernah memuat pesan chat, apikey, atau secret connection. Bentuk kolom DB: `schema.sql` |
| **Output** | `error` nil bila event masuk antrean (atau tersimpan lewat fallback sinkron); non-nil hanya bila baris tidak bisa dipastikan tersimpan |
| **Failures** | `ErrQueueFull` (buffer penuh > 10 ms) → Usage Log melakukan insert sinkron sekali; gagal juga → `ErrStoreUnavailable` → proxy mencatat `request_id` di stderr terstruktur dan tetap menyelesaikan response client (log tidak boleh menggagalkan request, rank 2) |
| **Idempotency** | Idempoten per `RequestID` (unique index; duplikat diabaikan) — aman bila proxy mengirim ulang event yang sama |
| **Timeout & retry** | Enqueue ≤ 10 ms; flush batch tiap 250 ms atau 256 baris; WAL; tanpa retry dari proxy (Usage Log yang menangani retry tulis) |
| **Volume** | ~70 event/s puncak; retensi 1 hari, purge harian per batch (bukan satu DELETE besar) |

Contoh input:

```json
{
  "requestId": "req_01JFX3M9V7YQ2R8K4T6B1C0D2E",
  "userId": 7,
  "apiKeyId": 12,
  "providerId": 2,
  "connectionId": 1,
  "endpoint": "/v1/chat/completions",
  "model": "openai/gpt-4o-mini",
  "status": 200,
  "errorCode": "",
  "attempts": 1,
  "promptTokens": 8,
  "completionTokens": 2,
  "latencyMs": 412,
  "userAgent": "opencode/1.0",
  "startedAt": "2026-12-21T10:00:00Z"
}
```

Contoh output:

```json
{
  "stored": true
}
```

### O5 — `POST /admin/api/users/{user_id}/apikeys` (Admin Console → Access)

Dipanggil dari halaman detail user (v2: admin tidak pernah mengetik user_id — UI mengambilnya dari baris user yang sedang dibuka). Key hanya terbit eksplisit di sini; tidak ada jalur bootstrap ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)).

| Field | Isi |
|---|---|
| **Intent** | Menerbitkan apikey baru untuk satu user; plaintext hanya dikembalikan sekali di response ini, selanjutnya hanya hash yang disimpan |
| **Input** | Path `user_id` (int64, wajib), sesi admin (cookie `goga_session`, wajib), body `{"expires_at": "<RFC3339 UTC>"}` (wajib, tidak boleh null — tidak ada key permanen) |
| **Output** | 201: `{"id": int64, "user_id": int64, "api_key": "sk-goga-…", "api_key_prefix": "sk-goga-7Qm2", "expires_at": "RFC3339"}`; `api_key` plaintext hanya di response ini |
| **Failures** | `unauthorized_admin` 401 (login ulang); `forbidden_admin` 403 (jangan retry); `user_not_found` 404; `validation_failed` 422 (format `expires_at` / sudah lewat); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — retry tanpa sadar menerbitkan key kedua; console harus menampilkan daftar key untuk memeriksa sebelum retry manual |
| **Timeout & retry** | Target p95 ≤ 100 ms; tanpa retry otomatis di console |
| **Volume** | Rendah, ≤ 1 rps (hanya interaksi admin) |

Contoh request:

```json
{
  "expires_at": "2026-12-31T00:00:00Z"
}
```

Contoh response (201):

```json
{
  "id": 12,
  "user_id": 7,
  "api_key": "sk-goga-7Qm2Xr9Tk4Lb1Nc8Vd3F",
  "api_key_prefix": "sk-goga-7Qm2",
  "expires_at": "2026-12-31T00:00:00Z"
}
```

### O6 — `DELETE /admin/api/apikeys/{id}` (Admin Console → Access)

| Field | Isi |
|---|---|
| **Intent** | Mencabut apikey agar langsung ditolak di validasi, tanpa menghapus baris (status revoked, jejak log tetap valid) |
| **Input** | Path `id` (int64, wajib), sesi admin (`goga_session` cookie) |
| **Output** | 204 tanpa body |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `not_found` 404 (id tak ada); `internal_error` 500 |
| **Idempotency** | Idempoten — mencabut key yang sudah revoked tetap 204 |
| **Timeout & retry** | p95 ≤ 100 ms; aman retry |
| **Volume** | ≤ 1 rps |

Contoh request (path, tanpa body):

```json
{
  "id": 12
}
```

Contoh response (204, body kosong):

```json
{
  "revoked": true
}
```

### O7 — `PUT /admin/api/providers/{id}` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membuat (id=0) atau memperbarui provider beserta seluruh connection-nya, lalu `Invalidate()` cache proxy; secret connection tidak pernah dikembalikan di response |
| **Input** | Path `id` (int64 ≥ 0), sesi admin (`goga_session` cookie); body `{"name": string unik, "base_url": "https://…/v1", "enabled": bool opsional (default true), "connections": [{"id": int64 opsional, "api_key": string opsional — wajib untuk connection baru, kosong = tidak berubah untuk id lama, "enabled": bool}]}` — `connections` boleh kosong (create provider dulu, key ditambah kemudian; v3 additive) |
| **Output** | 200: `{"id", "name", "base_url", "enabled", "connections": [{"id", "api_key_prefix", "enabled"}]}` — hanya prefix, tidak pernah secret penuh; `connections` selalu array (`[]` bila kosong) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `conflict` 409 (nama duplikat); `provider_not_found` 404 (id tidak ada); `validation_failed` 422 (`base_url` bukan http(s), connection tanpa key untuk id baru); `internal_error` 500 |
| **Idempotency** | Idempoten per isi body (PUT penuh; mengirim body sama menghasilkan state sama; id connection baru beda hanya bila id tidak dikirim) |
| **Timeout & retry** | p95 ≤ 150 ms; aman retry |
| **Volume** | ≤ 1 rps; payload ≤ 100 KB |

Contoh request:

```json
{
  "name": "openrouter",
  "base_url": "https://openrouter.ai/api/v1",
  "connections": [
    { "api_key": "sk-or-v1-REDACTED-EXAMPLE", "enabled": true },
    { "id": 1, "enabled": true }
  ]
}
```

Contoh response (200):

```json
{
  "id": 2,
  "name": "openrouter",
  "base_url": "https://openrouter.ai/api/v1",
  "connections": [
    { "id": 1, "api_key_prefix": "sk-or-v1-RED", "enabled": true },
    { "id": 2, "api_key_prefix": "sk-or-v1-RED", "enabled": true }
  ]
}
```

### O8 — `GET /admin/api/logs` (Admin Console → Usage Log)

| Field | Isi |
|---|---|
| **Intent** | Membaca log request dengan filter dan pagination cursor untuk konsol admin |
| **Input** | Query opsional: `user_id` (int64), `model` (string), `status` (int), `status_group` (`success` = status 200 dan `error_code` kosong; `error` = sisanya termasuk 200 mid-stream; nilai lain 422), `error_code` (string), `from`/`to` (RFC3339), `cursor` (opaque, dari response sebelumnya), `limit` (1–200, default 50) |
| **Output** | 200: `{"rows": [LogEvent…], "next_cursor": string|null}`; baris punya field sama dengan input O4, urut `started_at` menurun |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (filter tak valid, limit di luar 1–200); `internal_error` 500 |
| **Idempotency** | Aman di-retry (read-only) |
| **Timeout & retry** | p95 ≤ 200 ms; aman retry |
| **Volume** | ≤ 1 rps; respons ≤ 200 baris (≤ 200 KB) |

Contoh request (query string):

```json
{
  "user_id": 7,
  "model": "openai/gpt-4o-mini",
  "limit": 50
}
```

Contoh response (200):

```json
{
  "rows": [
    {
      "request_id": "req_01JFX3M9V7YQ2R8K4T6B1C0D2E",
      "user_id": 7,
      "api_key_id": 12,
      "provider_id": 2,
      "connection_id": 1,
      "endpoint": "/v1/chat/completions",
      "model": "openai/gpt-4o-mini",
      "status": 200,
      "error_code": "",
      "attempts": 1,
      "prompt_tokens": 8,
      "completion_tokens": 2,
      "latency_ms": 412,
      "user_agent": "opencode/1.0",
      "started_at": "2026-12-21T10:00:00Z"
    }
  ],
  "next_cursor": null
}
```

### O9 — `GET /admin/api/auth/google` (Admin Console → Google OAuth)

| Field | Isi |
|---|---|
| **Intent** | Memulai Google sign-in langsung: membuat state + nonce + PKCE code verifier, menyimpannya di cookie ter-sign 10 menit, dan mengarahkan admin ke halaman otorisasi Google |
| **Input** | Tanpa sesi (route publik). Query opsional `return_to` (path lokal `/...`, default `/admin/`) |
| **Output** | 302 `Location: https://accounts.google.com/o/oauth2/v2/auth?client_id=<GOOGLE_CLIENT_ID>&redirect_uri=<GOOGLE_REDIRECT_URI>&response_type=code&scope=openid+email+profile&state=…&nonce=…&code_challenge=…&code_challenge_method=S256&prompt=select_account` + `Set-Cookie: goga_oauth_state=<state ter-sign>; HttpOnly; SameSite=Lax; Path=/; Max-Age=600` |
| **Failures** | `internal_error` 503 (`GOOGLE_CLIENT_ID`/`GOOGLE_CLIENT_SECRET`/`GOOGLE_REDIRECT_URI` belum dikonfigurasi); `internal_error` 500 (gagal membuat token acak); `internal_error` 500 |
| **Idempotency** | Idempoten — setiap panggilan membuat state baru dan menimpa cookie state; callback hanya cocok dengan state terakhir |
| **Timeout & retry** | p95 ≤ 10 ms; tanpa panggilan jaringan |
| **Volume** | Sangat rendah, hanya interaksi admin |

Contoh request (query):
```json
{
  "return_to": "/admin/providers"
}
```

Contoh response (302):
```json
{
  "status": 302,
  "location": "https://accounts.google.com/o/oauth2/v2/auth?client_id=...&redirect_uri=http%3A%2F%2F127.0.0.1%3A8080%2Fadmin%2Fapi%2Fauth%2Fcallback&response_type=code&scope=openid+email+profile&state=...&nonce=...&code_challenge=...&code_challenge_method=S256&prompt=select_account",
  "set_cookie": "goga_oauth_state=...; Path=/; Max-Age=600; HttpOnly; SameSite=Lax"
}
```

### O10 — `GET /admin/api/auth/callback` (Admin Console → Google OAuth / Access)

| Field | Isi |
|---|---|
| **Intent** | Menyelesaikan Google sign-in: validasi state, tukar `code` menjadi ID token, verifikasi ID token, cek allowlist `admins`, ikat `google_sub`, terbitkan `goga_session`, redirect ke `/admin/` |
| **Input** | Query dari Google: `code` (wajib), `state` (wajib, harus cocok dengan `state` di cookie), `error` (bila admin membatalkan). Cookie `goga_oauth_state` dari O9 |
| **Output** | 302 `Location: /admin/` (atau `return_to` dari O9) + `Set-Cookie: goga_session=<token HMAC>; HttpOnly; SameSite=Strict; Path=/; Max-Age=43200`; cookie state dihapus (`Max-Age=0`) di setiap response |
| **Failures** | `oauth_denied` 401 (`error=access_denied` dari Google); `oauth_state_invalid` 401 (cookie state tidak ada / signature salah / kedaluwarsa > 10 menit / `state` tidak cocok); `invalid_request` 400 (`code` kosong); `unauthorized_admin` 401 (token exchange gagal, ID token gagal verifikasi: signature/iss/aud/exp/nonce/`email_verified=false`/klaim email+sub kosong); `forbidden_admin` 403 (email tidak ada di `admins`, `google_sub` sudah terikat ke sub lain, atau sub sudah terikat ke admin lain); `internal_error` 500/503 |
| **Idempotency** | Tidak idempoten — cookie state sekali pakai (dihapus); setiap login perlu O9 lagi. `BindGoogleSub` idempoten untuk sub yang sama |
| **Timeout & retry** | p95 ≤ 1500 ms (satu token exchange ke `oauth2.googleapis.com` + JWKS fetch pertama; JWKS di-cache 1 menit); admin mengulang dari `/admin/` bila gagal |
| **Volume** | Sangat rendah, hanya interaksi admin |

Contoh request (query dari redirect Google):
```json
{
  "code": "4/0A...",
  "state": "SxL3...",
  "cookie": {
    "goga_oauth_state": "<exp>.<state>.<nonce>.<verifier>.<return_to>.<hmac>"
  }
}
```

Contoh response (302):
```json
{
  "status": 302,
  "location": "/admin/",
  "set_cookie": "goga_session=1.1798330521.<hmac>; Path=/; Max-Age=43200; HttpOnly; SameSite=Strict"
}
```

### O11 — `POST /admin/api/users` (Admin Console → Access) — dimodifikasi v2

| Field | Isi |
|---|---|
| **Intent** | Mendaftarkan user/customer baru (pendataan saja; user tidak punya akses console dan tidak punya identitas IdP) |
| **Input** | Sesi admin (`goga_session` cookie); body `{"email": string, "name": string opsional}` — tanpa `auth0_sub` ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)) |
| **Output** | 201: `{"id": int64, "email": string, "name": string|null, "is_active": bool, "created_at": RFC3339, "updated_at": RFC3339}` |
| **Failures** | `unauthorized_admin` 401; `conflict` 409 (email sudah terdaftar); `validation_failed` 422 (email kosong/bukan email); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — email sama ditolak 409, tidak membuat duplikat |
| **Timeout & retry** | p95 ≤ 100 ms; jangan retry tanpa cek 409 |
| **Volume** | Rendah, ≤ 1 rps |

Contoh request:

```json
{
  "email": "dev@example.com",
  "name": "Dev Intern"
}
```

Contoh response (201):

```json
{
  "id": 8,
  "email": "dev@example.com",
  "name": "Dev Intern",
  "is_active": true,
  "created_at": "2026-12-21T10:00:00Z",
  "updated_at": "2026-12-21T10:00:00Z"
}
```

### O12 — `GET /admin/api/dashboard` (Admin Console → Usage Log)

| Field | Isi |
|---|---|
| **Intent** | Memberikan agregat 24 jam untuk stat card Dashboard (Total requests, Success rate, Avg latency, Total tokens) beserta 10 request terbaru |
| **Input** | Sesi admin (`goga_session` cookie); tanpa query |
| **Output** | 200: `{"total_requests": int64, "success_requests": int64, "avg_latency_ms": int64, "total_tokens": int64, "recent": [LogRow…]}` — `success_requests` = baris dengan `status = 200 AND error_code = ''`; `avg_latency_ms` dibulatkan ke integer terdekat, 0 bila tidak ada baris; `total_tokens` = jumlah `prompt_tokens + completion_tokens` (NULL = 0); `recent` = 10 baris `request_log` terbaru bentuk O8 |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `internal_error` 500 |
| **Idempotency** | Aman di-retry (read-only) |
| **Timeout & retry** | p95 ≤ 200 ms; aman retry |
| **Volume** | ≤ 1 rps; respons ≤ 10 baris + 4 angka |

Contoh request:

```json
{
  "session": "goga_session cookie"
}
```

Contoh response (200):

```json
{
  "total_requests": 3,
  "success_requests": 3,
  "avg_latency_ms": 1,
  "total_tokens": 30,
  "recent": []
}
```

### O13 — `DELETE /admin/api/providers/{id}` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Menghapus provider beserta seluruh connection-nya (ON DELETE CASCADE) dan meng-invalidate snapshot proxy |
| **Input** | Path `id` (int64, wajib), sesi admin (`goga_session` cookie) |
| **Output** | 204 tanpa body |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id bukan angka); `provider_not_found` 404 (id tidak ada); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — panggilan kedua 404 `provider_not_found` |
| **Timeout & retry** | p95 ≤ 150 ms; jangan retry tanpa cek 404 |
| **Volume** | ≤ 1 rps |

Contoh request (path, tanpa body):

```json
{
  "id": 2
}
```

Contoh response (204, body kosong):

```json
{
  "deleted": true
}
```

## Aturan perubahan (breaking change)

- **Additive only, tanpa nomor versi** untuk `/v1` dan `/admin/api`: producer menambah field hanya sebagai opsional; consumer JSON mengabaikan field tak dikenal (Go: jangan pakai `DisallowUnknownFields`); producer tidak pernah memakai ulang nama field dengan makna baru.
- **Breaking** = caller yang benar berhenti bekerja: rename/hapus field response, field opsional jadi wajib, mempersempit tipe/bound, menambah kode error baru untuk caller yang switch ekshaustif, mengubah makna nilai, mengubah urutan/default. Untuk operasi internal Go: menambah method pada interface atau mengubah signature/arti sentinel error = breaking.
- **Deprecation path**: karena single binary, internal Go tidak butuh versi (kedua sisi deploy bersamaan); external `/v1` tidak pernah menghapus field — bila perlu perubahan besar, buka path `/v2` dan `/v1` tetap hidup minimal 90 hari sejak diumumkan, dengan sinyal pemakaian dari `request_log` (distinct user-agent; retensi 1 hari, jadi query dijalankan sebelum keputusan pencabutan).
- **Perubahan yang sudah terjadi (diklasifikasikan dengan aturan ini, 2026-12-21, sebelum rilis — belum ada consumer produksi)**:
  - Menambah `error.request_id` dan header `X-Request-Id` ke draft amplop error → **non-breaking** (field tambahan; consumer mengabaikan unknown field).
  - Menghapus `error.stack` dari draft amplop error → secara aturan **breaking** (field response dihapus), tetapi belum pernah dikonsumsi caller mana pun (repo kosong, belum ada rilis) sehingga tidak ada caller yang berhenti bekerja; diizinkan sebelum rilis pertama.
  - Mengganti arti `request_log.status` dari "status upstream" menjadi "status HTTP ke Client" (diputuskan di domain.md) → **breaking** secara makna; ditolak setelah rilis, diizinkan sekarang karena belum ada producer.
  - Menghapus route `POST /admin/api/bootstrap` dan perilaku `GOGA_BOOTSTRAP_ADMIN`-mints-a-key ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)) → **breaking** (endpoint dihapus); hanya konsumennya adalah operator deployment pertama — diganti seeding admin otomatis + first-login password, dan route lama pernah menjadi lubang keamanan (mint kredensial tanpa sesi saat DB fresh), jadi dihapus tanpa periode deprecation.
  - Menghapus field `auth0_sub` dari `POST /admin/api/users` dan dari row `users` → **breaking** (field request wajib hilang); belum ada consumer produksi, dan keberadaannya sendiri adalah cacat konsep (user = pendataan customer).
  - Menambah O9 `auth/login`, O10 `auth/password`, cookie sesi `goga_session`, kode `invalid_credentials`/`password_required`/`weak_password` → **non-breaking** (operasi/field baru; caller lama mengabaikan). (Kemudian dihapus oleh ADR-7 di bawah.)
  - **ADR-7 (2026-12-26)**: mengganti O9 `POST /admin/api/auth/login` dan O10 `POST /admin/api/auth/password` dengan O9 `GET /admin/api/auth/google` dan O10 `GET /admin/api/auth/callback`; menghapus kode `invalid_credentials`, `password_required`, `weak_password`; menambah `oauth_state_invalid`, `oauth_denied`; menghapus Auth0 Bearer. Klasifikasi: **breaking** untuk O9/O10 dan daftar kode error (endpoint/token dihapus) — diizinkan karena belum ada consumer produksi (single binary, rilis v0.1.0 pra-publik, admin operator hanya UI bawaan) sesuai [ADR-7](decisions/ADR-7-google-signin-only.md). `goga_session` cookie tetap nama dan bentuknya (token HMAC berubah ke 3 field `<id>.<exp>.<sig>`).

## Check

`scripts/contract-check.sh` (deterministik, jq): memvalidasi semua blok JSON di file ini, memastikan tiap operasi punya 7 field, amplop error punya `code`/`type`/`message`/`request_id` tanpa `stack`, response `chat.completion` punya `usage.prompt_tokens`/`completion_tokens`, chunk stream ber-`object` `chat.completion.chunk`, baris log punya field wajib tanpa secret, dan response provider hanya memuat `api_key_prefix` (bukan `api_key` penuh). Uji negatif: rename `prompt_tokens` → `input_tokens` di salinan file membuat script exit non-zero.

Keputusan terkait: [ADR-4](decisions/ADR-4-additive-contract-evolution.md) (evolusi additive-only tanpa header versi), [ADR-3](decisions/ADR-3-error-only-connection-failover.md) (failover error-only pre-first-byte), [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md) (satu baris log per request, async).
