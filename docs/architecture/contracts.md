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
| O5–O24, O26–O34 `/admin/api/*` | Admin Console (UI) | Access / Provider Registry / Usage Log | Tidak ada (single binary, tidak ada API publik admin) | R3 + binding hanya di `internal/console` |
| O25 `GET /v1/models` | Client coding eksternal (opencode, claude code, codex) | Gateway Proxy | Unknown (client publik) — sama dengan O1 | `request_log` menyimpan user-agent; discovery = query distinct user-agent sebelum perubahan breaking apa pun |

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
| `rate_limited` | 429 | semua connection dibatasi upstream, atau rate limit virtual key (max tokens / max requests / max IPs) terlampaui | retry dengan backoff eksponensial |
| `model_not_allowed` | 403 | model atau rule identifier tidak ada di scope virtual key | minta admin menambah model/rule ke scope key; jangan retry (ADR-10) |
| `ip_not_allowed` | 403 | IP client di luar Allowed IPs virtual key | sambung dari IP yang diizinkan; jangan retry (ADR-10) |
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
| **Intent** | Meneruskan satu permintaan chat OpenAI-compatible dari Client coding ke satu connection provider, streaming atau non-streaming, dengan failover transparan sebelum first byte. Bila `model` cocok dengan `routing_rules.identifier` (ADR-9), proxy me-resolve rule ke hop berurutan (target lalu fallback 1..N) dan mengirim model konkret tiap hop ke provider. Untuk virtual key ber-scope (ADR-10), proxy lebih dulu menegakkan Allowed IPs, tiga rate limit, dan scope model/rule sebelum percobaan upstream |
| **Input** | Header `Authorization: Bearer <goga-apikey>`, `X-Request-Id` opsional (dibuat Goga bila absen). Body OpenAI chat completions: `model` (string, wajib; bisa berupa model biasa atau rule identifier), `messages` (array non-kosong, wajib), `stream` (bool opsional, default false), field OpenAI lain (`temperature`, `max_tokens`, `tools`, …) diteruskan verbatim ke provider. IP peer = IP socket client (X-Forwarded-For diabaikan) |
| **Output** | Non-stream: objek `chat.completion` OpenAI (id, object, created, model, choices[].message, usage.prompt_tokens/completion_tokens/total_tokens). Stream: `Content-Type: text/event-stream`, event `data: <chat.completion.chunk>`, diakhiri `data: [DONE]`. `X-Request-Id` selalu ada di response |
| **Failures** | `invalid_api_key`/`api_key_expired` → 401 (jangan retry); `invalid_request`/`unsupported_endpoint` → 400/404 (perbaiki); `ip_not_allowed` → 403 (IP di luar Allowed IPs key; jangan retry, ADR-10); `model_not_allowed` → 403 (model/rule tidak di-grant scope key; jangan retry, ADR-10); `rate_limited` → 429 (rate limit virtual key max tokens/requests/IPs terlampaui, atau semua connection dibatasi upstream; retry backoff); `provider_unavailable` → 502 setelah failover habis (termasuk semua hop rule gagal) (retry backoff); `no_provider_configured` → 503 (retry setelah admin konfigurasi); `apikey_store_unavailable` → 503 (retry backoff); `internal_error` → 500; gagal setelah first byte → SSE error event + `[DONE]` (jangan retry otomatis) |
| **Idempotency** | Tidak idempoten (biaya token); tidak ada idempotency key; caller tidak boleh retry setelah first byte; retry sebelum first byte aman dilakukan Goga sendiri (maks 3 percobaan) |
| **Timeout & retry** | Client timeout milik client; Goga: connect/header timeout provider 10 s, idle stream 120 s, dan idle read 120 s untuk non-stream (tidak ada byte body selama itu → percobaan dibatalkan, failover, lalu 502 bila semua habis; plan v16 K1, [ADR-13](decisions/ADR-13-boundary-hardening-v16.md)); failover error-only pada 401/429/5xx/timeout ke connection/hop lain maks 3 percobaan total, hanya sebelum first byte; cooldown in-mem per connection, tanpa prober; untuk routing rule, hop dicoba target lalu fallback 1..N, hop yang provider/modelnya tidak ada/disabled dianggap gagal tanpa memakai percobaan upstream. Penegakan virtual key (allowed IP → rate limit → scope) berjalan sebelum snapshot/failover, < 1 ms (map lookup), tanpa retry; rate limit in-memory fixed-window per key (hilang saat restart, ADR-10) |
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
| **Output** | `Principal{UserID int64, APIKeyID int64, ExpiresAt time.Time}` (`ExpiresAt` zero bila key `Never` — ADR-10, `expires_at` NULL) + `VirtualKeyPolicy` dibaca terpisah lewat `Access.VirtualKeyPolicy(ctx, apiKeyID)` (cache in-mem Access, invalidate saat key ditulis): `{Scope{Restricted bool, ProviderModels []ModelPair{ProviderID, Model}, RuleIDs []int64}, Limits{MaxTokens/MaxRequests/MaxIPs *int64 + period enum}, AllowedIPs []netip.Prefix}` |
| **Failures** | `ErrInvalidKey` → code `invalid_api_key` 401 (jangan retry); `ErrKeyExpired`/`ErrKeyRevoked` → `api_key_expired` 401 (jangan retry); `ErrStoreUnavailable` (SQLite error) → `apikey_store_unavailable` 503 (retry backoff) |
| **Idempotency** | Aman di-retry (read-only, hash lookup) |
| **Timeout & retry** | Budget 10 ms p99 di dalam proxy; tanpa retry internal; kegagalan DB = 503 tanpa failover |
| **Volume** | ~70 rps puncak; principal tervalidasi di-cache per sha-256 raw key selama 30 s (invalidate oleh setiap write key, LRU 1024 entri; plan v14 G5, v15 H8) |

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
| **Intent** | Memberikan salinan read-only semua connection aktif (provider enabled, connection enabled) beserta generation cache untuk keputusan pemilihan connection di proxy; `Weight` dipakai proxy untuk membagi traffic antar key milik provider yang sama. Sejak ADR-9, Provider Registry juga menyediakan `RoutingSnapshot() ([]RoutingRule, uint64)` (semua rule + hop berurutan) yang di-invalidate oleh perubahan provider, model, maupun rule |
| **Input** | Tidak ada (snapshot in-mem; generation di-bump oleh `Invalidate()` saat Admin Console mengubah provider/connection/model/rule) |
| **Output** | `[]Connection{ID int64, ProviderID int64, BaseURL string, Secret string, Enabled bool, Weight int}` + `generation uint64`. Slice yang dikembalikan dipakai bersama dan **read-only**: pemanggil tidak boleh memutasi elemennya (copy-on-write, sisa temuan audit 3.6); reload membangun slice baru lalu menukar pointer di bawah lock, sehingga slice generasi lama tetap berisi nilai lama. Hal yang sama berlaku untuk `RoutingSnapshot()` (rule dan slice `Hops` ikut dipakai bersama). `Secret` hanya untuk header upstream, tidak pernah keluar ke response/log. `Weight` = integer 1..100 (default 10, `connections.weight`, ADR-8); selection memilih connection enabled secara proporsional terhadap weight. `RoutingSnapshot()` mengembalikan `[]RoutingRule{ID int64, Identifier string, Hops []RouteHop{Position int, ProviderID int64, Model string}}` urut `position` ascending |
| **Failures** | Tidak ada error di hot path; snapshot kosong = proxy menjawab `no_provider_configured` 503; reload gagal setelah `Invalidate()` → proxy memakai snapshot terakhir dan mencatat `internal_error` di log (tidak memblokir traffic); kegagalan load tidak di-cache, request berikutnya mencoba lagi (plan v15 H1) |
| **Idempotency** | Aman di-retry (read-only, snapshot immutable) |
| **Timeout & retry** | In-mem, < 1 ms; tanpa retry; reload dari SQLite dijaga single-flight, timeout 2 s dan query memakai context tersebut (plan v15 H2) |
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
      "enabled": true,
      "weight": 10
    }
  ]
}
```

### O4 — `UsageLog.Submit(ev LogEvent)` (Gateway Proxy → Usage Log)

| Field | Isi |
|---|---|
| **Intent** | Mencatat tepat satu baris per Client request yang selesai (retry internal dicatat di field `attempts`, bukan baris baru), di luar jalur kritis response |
| **Input** | `LogEvent{RequestID string (wajib, unik), UserID, APIKeyID, ProviderID, ConnectionID int64, Endpoint string, Model string, Status int (HTTP ke client), ErrorCode string (kosong bila sukses; di tengah stream SSE status tetap 200 dengan ErrorCode terisi), Attempts int, PromptTokens, CompletionTokens int (NULL bila provider tidak melaporkan usage), LatencyMS int (sentinel 0 hanya untuk error di tengah stream SSE — first byte sudah terkirim), UserAgent string (NULL bila client tidak mengirim), StartedAt time.Time (UTC), RoutingRuleID int64 (0 = NULL: tanpa routing rule), ResolvedModel string ("" = NULL: tidak ada hop yang menjawab; selain itu model provider konkret yang menjawab), ClientIP string ("" = NULL; IP peer socket `c.IP()`, X-Forwarded-For tidak pernah dipercaya), TTFTMS int (-1 = NULL: tidak ada jawaban / gagal sebelum first byte; selain itu ms dari awal request ke byte pertama dari provider — ADR-11)}`. Tidak pernah memuat pesan chat, apikey, atau secret connection. Bentuk kolom DB: `schema.sql` |
| **Output** | `error` nil bila event masuk antrean (atau tersimpan lewat fallback sinkron); non-nil hanya bila baris tidak bisa dipastikan tersimpan |
| **Failures** | Antrean penuh (buffer `QueueSize`) → Usage Log melakukan satu insert sinkron (fallback, tanpa error terpisah); gagal juga → `ErrStoreUnavailable` → proxy mencatat `request_id` di stderr terstruktur dan tetap menyelesaikan response client (log tidak boleh menggagalkan request, rank 2) |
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
  "startedAt": "2026-12-21T10:00:00Z",
  "clientIp": "203.0.113.24",
  "ttftMs": 120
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
| **Input** | Path `id` (int64 ≥ 0), sesi admin (`goga_session` cookie); body `{"name": string unik, "base_url": "https://…/v1", "enabled": bool opsional (default true), "connections": [{"id": int64 opsional, "api_key": string opsional — wajib untuk connection baru, kosong = tidak berubah untuk id lama, "enabled": bool, "weight": int opsional 1..100 default 10}]}` — `connections` boleh kosong (create provider dulu, key ditambah kemudian; v3 additive); `weight` additive v4 (ADR-8) |
| **Output** | 200: `{"id", "name", "base_url", "enabled", "connections": [{"id", "api_key_prefix", "enabled", "weight"}]}` — hanya prefix, tidak pernah secret penuh; `connections` selalu array (`[]` bila kosong); `weight` selalu 1..100 (default 10) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `conflict` 409 (nama duplikat); `provider_not_found` 404 (id tidak ada); `validation_failed` 422 (`base_url` bukan http(s), connection tanpa key untuk id baru, `weight` di luar 1..100 atau bukan bilangan bulat); `internal_error` 500 |
| **Idempotency** | Idempoten per isi body (PUT penuh; mengirim body sama menghasilkan state sama; id connection baru beda hanya bila id tidak dikirim) |
| **Timeout & retry** | p95 ≤ 150 ms; aman retry |
| **Volume** | ≤ 1 rps; payload ≤ 100 KB |

Contoh request:

```json
{
  "name": "openrouter",
  "base_url": "https://openrouter.ai/api/v1",
  "connections": [
    { "api_key": "sk-or-v1-REDACTED-EXAMPLE", "enabled": true, "weight": 10 },
    { "id": 1, "enabled": true, "weight": 5 }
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
    { "id": 1, "api_key_prefix": "sk-or-v1-RED", "enabled": true, "weight": 10 },
    { "id": 2, "api_key_prefix": "sk-or-v1-RED", "enabled": true, "weight": 5 }
  ]
}
```

### O8 — `GET /admin/api/logs` (Admin Console → Usage Log)

| Field | Isi |
|---|---|
| **Intent** | Membaca log request dengan filter dan pagination cursor untuk konsol admin |
| **Input** | Query opsional: `user_id` (int64), `model` (string), `status` (int), `status_group` (`success` = status 200 dan `error_code` kosong; `error` = sisanya termasuk 200 mid-stream; nilai lain 422), `error_code` (string), `from`/`to` (RFC3339), `cursor` (opaque, dari response sebelumnya), `limit` (1–200, default 50) |
| **Output** | 200: `{"rows": [LogEvent…], "next_cursor": string|null}`; baris punya field sama dengan input O4 (termasuk field additive `routing_rule_id` dan `resolved_model`, keduanya nullable, ADR-9; `client_ip` dan `ttft_ms` nullable, ADR-11) ditambah nama tampilan yang di-resolve saat baca: `provider_name` (dari `providers.name`, `""` bila provider sudah dihapus), `virtual_key_name` (dari `api_keys.name`, `""` bila key tidak ada), `rule_identifier` (dari `routing_rules.identifier`, `""` bila tanpa rule / rule sudah dihapus), urut `started_at` menurun |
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
      "started_at": "2026-12-21T10:00:00Z",
      "routing_rule_id": 3,
      "resolved_model": "gpt-4o",
      "client_ip": "203.0.113.24",
      "ttft_ms": 120,
      "provider_name": "openai-prod",
      "virtual_key_name": "Claude Code — laptop",
      "rule_identifier": "fast-chat"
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
| **Intent** | Memberikan agregat 24 jam untuk stat card Dashboard (Total requests, Success rate, Avg latency, Total tokens, plus konteks real: error count, p95 latency, split input/output token, dan perbandingan dengan 24 jam sebelumnya) beserta 10 request terbaru yang sudah diperkaya nama tampilan (ADR-11) |
| **Input** | Sesi admin (`goga_session` cookie); tanpa query |
| **Output** | 200: `{"total_requests": int64, "success_requests": int64, "errors": int64, "avg_latency_ms": int64, "p95_latency_ms": int64, "total_tokens": int64, "prompt_tokens": int64, "completion_tokens": int64, "previous_total_requests": int64, "previous_success_requests": int64, "previous_avg_latency_ms": int64, "previous_total_tokens": int64, "recent": [LogRow…]}` — semua agregat dihitung atas jendela `[now-24h, now)`; `success_requests` = baris dengan `status = 200 AND error_code = ''`; `errors` = `total_requests - success_requests`; `avg_latency_ms` dibulatkan ke integer terdekat, 0 bila tidak ada baris; `p95_latency_ms` = nearest-rank p95 dari `latency_ms`, 0 bila tidak ada baris; `total_tokens` = jumlah `prompt_tokens + completion_tokens` (NULL = 0); `prompt_tokens`/`completion_tokens` = jumlah masing-masing (NULL = 0); `previous_*` = agregat yang sama atas jendela `[now-48h, now-24h)`; `recent` = 10 baris `request_log` terbaru bentuk O8 (termasuk nama tampilan) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `internal_error` 500 |
| **Idempotency** | Aman di-retry (read-only) |
| **Timeout & retry** | p95 ≤ 200 ms; aman retry |
| **Volume** | ≤ 1 rps; respons ≤ 10 baris + 12 angka |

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
  "errors": 0,
  "avg_latency_ms": 1,
  "p95_latency_ms": 2,
  "total_tokens": 30,
  "prompt_tokens": 24,
  "completion_tokens": 6,
  "previous_total_requests": 5,
  "previous_success_requests": 4,
  "previous_avg_latency_ms": 2,
  "previous_total_tokens": 40,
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

### O14 — `GET /admin/api/providers/{id}/models` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membaca daftar model milik satu provider dengan pagination halaman (server-side) untuk tabel Models di halaman Providers dan dropdown model di dialog Routing rules |
| **Input** | Path `id` (int64 provider, wajib), sesi admin (`goga_session` cookie); query `page` (int ≥ 1, default 1), `page_size` (int 1–100, default 10) |
| **Output** | 200: `{"models": [{"id": int64, "provider_id": int64, "model": string, "context_tokens": int \| null, "input_cost": number \| null, "output_cost": number \| null, "cache_read_cost": number \| null, "cache_write_cost": number \| null, "created_at": string, "updated_at": string}], "total": int, "page": int, "page_size": int}`. Urutan `ORDER BY id` ascending, deterministik. `null` = `-` di UI; `0` adalah nilai nyata (gratis). Cost dalam USD per 1M token, desimal maksimal 6 angka di belakang titik (disimpan sebagai integer micro-USD di DB, ADR-8) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id bukan angka, `page` < 1, `page_size` di luar 1–100); `provider_not_found` 404 (provider id tidak ada); `internal_error` 500 |
| **Idempotency** | Read-only — aman di-retry |
| **Timeout & retry** | p95 ≤ 50 ms; aman retry |
| **Volume** | ≤ 5 rps; payload ≤ 100 KB |

Contoh request (parameter):

```json
{
  "provider_id": 2,
  "page": 1,
  "page_size": 10
}
```

Contoh response (200):

```json
{
  "models": [
    {
      "id": 7,
      "provider_id": 2,
      "model": "gpt-4o",
      "context_tokens": 128000,
      "input_cost": 2.5,
      "output_cost": 10.0,
      "cache_read_cost": 1.25,
      "cache_write_cost": null,
      "created_at": "2026-12-26T10:00:00Z",
      "updated_at": "2026-12-26T10:00:00Z"
    }
  ],
  "total": 42,
  "page": 1,
  "page_size": 10
}
```

### O15 — `POST /admin/api/providers/{id}/models` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Menambah satu baris model manual pada provider (context dan biaya diisi manual, tidak ada auto-detect) |
| **Input** | Path `id` (int64 provider), sesi admin; body `{"model": string (wajib, 1–200 karakter, unik per provider case-insensitive), "context_tokens": int \| null (opsional, > 0), "input_cost": number \| null (opsional, ≥ 0, USD per 1M token, maks 6 desimal → disimpan micro-USD integer), "output_cost": number \| null, "cache_read_cost": number \| null, "cache_write_cost": number \| null}` |
| **Output** | 201: model view `{"id", "provider_id", "model", "context_tokens", "input_cost", "output_cost", "cache_read_cost", "cache_write_cost", "created_at", "updated_at"}` |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400 (body bukan JSON); `validation_failed` 422 (model kosong/> 200, context ≤ 0, cost negatif/> 6 desimal); `provider_not_found` 404; `conflict` 409 (model sudah ada pada provider ini, case-insensitive); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — POST kedua untuk model sama → 409 `conflict` |
| **Timeout & retry** | p95 ≤ 100 ms; aman retry hanya setelah cek 409 |
| **Volume** | ≤ 1 rps; payload ≤ 8 KB |

Contoh request:

```json
{
  "model": "gpt-4o",
  "context_tokens": 128000,
  "input_cost": 2.5,
  "output_cost": 10.0,
  "cache_read_cost": 1.25,
  "cache_write_cost": null
}
```

Contoh response (201):

```json
{
  "id": 7,
  "provider_id": 2,
  "model": "gpt-4o",
  "context_tokens": 128000,
  "input_cost": 2.5,
  "output_cost": 10.0,
  "cache_read_cost": 1.25,
  "cache_write_cost": null,
  "created_at": "2026-12-26T10:00:00Z",
  "updated_at": "2026-12-26T10:00:00Z"
}
```

### O16 — `PUT /admin/api/providers/{id}/models/{model_id}` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Mengubah satu baris model milik provider: id model dan seluruh nilai manual (context + empat biaya) diganti penuh; model id boleh diganti nama selama tetap unik per provider |
| **Input** | Path `id` (int64 provider), `model_id` (int64), sesi admin; body sama dengan O15: `{"model": string, "context_tokens": int \| null, "input_cost": number \| null, "output_cost": number \| null, "cache_read_cost": number \| null, "cache_write_cost": number \| null}` — field yang tidak dikirim = null (`-`), jadi UI selalu mengirim semua field |
| **Output** | 200: model view yang sama dengan O15 |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400; `validation_failed` 422 (aturan sama dengan O15); `provider_not_found` 404; `not_found` 404 (model_id tidak ada di bawah provider itu); `conflict` 409 (model id baru sudah ada pada provider sama); `internal_error` 500 |
| **Idempotency** | Idempoten per isi body (PUT penuh) |
| **Timeout & retry** | p95 ≤ 100 ms; aman retry |
| **Volume** | ≤ 1 rps; payload ≤ 8 KB |

Contoh request:

```json
{
  "model": "gpt-4o",
  "context_tokens": 128000,
  "input_cost": 2.5,
  "output_cost": 10.0,
  "cache_read_cost": 1.25,
  "cache_write_cost": 0
}
```

Contoh response (200):

```json
{
  "id": 7,
  "provider_id": 2,
  "model": "gpt-4o",
  "context_tokens": 128000,
  "input_cost": 2.5,
  "output_cost": 10.0,
  "cache_read_cost": 1.25,
  "cache_write_cost": 0,
  "created_at": "2026-12-26T10:00:00Z",
  "updated_at": "2026-12-26T10:05:00Z"
}
```

### O17 — `DELETE /admin/api/providers/{id}/models/{model_id}` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Menghapus satu baris model dari provider; routing rule yang menargetkan model itu (nanti) gagal over ke fallback-nya; tidak menyentuh connection/secret |
| **Input** | Path `id` (int64 provider), `model_id` (int64), sesi admin |
| **Output** | 204 tanpa body |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id/model_id bukan angka); `provider_not_found` 404 (provider tidak ada); `not_found` 404 (model_id tidak ada di bawah provider itu); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — panggilan kedua 404 `not_found` (sama dengan O6/O13) |
| **Timeout & retry** | p95 ≤ 100 ms; jangan retry tanpa cek 404 |
| **Volume** | ≤ 1 rps |

Contoh request (parameter):

```json
{
  "provider_id": 2,
  "model_id": 7
}
```

Contoh response (204, body kosong):

```json
{
  "deleted": true
}
```

### O18 — `POST /admin/api/providers/{id}/probe` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Operator menekan Probe pada satu model: Goga mengirim satu chat completion non-stream minimal ke provider lewat satu connection enabled, mengukur TTFT dan latency, dan mengembalikan hasil sukses/gagal untuk ditampilkan sebagai toast. Bukan health-check berkala (ADR-3, ADR-8) |
| **Input** | Path `id` (int64 provider), sesi admin; body `{"model": string}` (wajib; harus ada di `provider_models` provider itu) |
| **Output** | 200 dengan body `{"ok": bool, "model": string, "ttft_ms": int, "latency_ms": int, "http_status": int, "error_code": string, "message": string}`. `ok:true` → `http_status` 200, `error_code` `""`, `message` `"OK"`. `ok:false` → `http_status` = status upstream (0 bila timeout/connect error/tanpa connection enabled), `error_code` salah satu kode tertutup (`invalid_api_key` 401, `not_found` 404, `rate_limited` 429, `provider_unavailable` 5xx/timeout/connect, `no_provider_configured` tanpa connection enabled), `message` ringkas tanpa secret dan tanpa body mentah upstream. `ttft_ms` = waktu sampai byte pertama response provider (0 bila gagal sebelum byte pertama); `latency_ms` = total sampai response selesai. Pemilihan connection = satu attempt dengan weighted selection yang sama dengan proxy; tidak ada failover di dalam probe |
| **Failures** | Amplop biasa untuk request yang tidak valid: `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400; `validation_failed` 422 (model kosong/> 200); `provider_not_found` 404 (provider tidak ada); `not_found` 404 (model tidak ada di `provider_models` provider itu); `internal_error` 500. Kegagalan operasional upstream (401/404/429/5xx/timeout/tanpa connection) dijawab 200 `ok:false` agar UI menampilkan toast |
| **Idempotency** | Tidak idempoten — tiap panggilan mengonsumsi token provider; tanpa retry otomatis |
| **Timeout & retry** | Timeout server 30 s untuk request ke provider; UI membatalkan setelah 30 s; tanpa retry otomatis; p95 ≤ 30 s |
| **Volume** | ≤ 1 rps; satu probe per baris model dari UI; payload ≤ 4 KB |

Contoh request:

```json
{
  "model": "gpt-4o"
}
```

Contoh response (200, sukses):

```json
{
  "ok": true,
  "model": "gpt-4o",
  "ttft_ms": 420,
  "latency_ms": 1240,
  "http_status": 200,
  "error_code": "",
  "message": "OK"
}
```

Contoh response (200, upstream error):

```json
{
  "ok": false,
  "model": "gpt-4o",
  "ttft_ms": 0,
  "latency_ms": 870,
  "http_status": 502,
  "error_code": "provider_unavailable",
  "message": "Upstream returned 502."
}
```

Pemetaan alasan error yang ditampilkan UI (spec `specs/providers.md` Probe behaviour):

| Hasil probe | `http_status` | `error_code` | Alasan toast |
|---|---|---|---|
| Key ditolak | 401 | `invalid_api_key` | `API key rejected` |
| Model tidak ada | 404 | `not_found` | `Model not found at this provider` |
| Kena rate limit | 429 | `rate_limited` | `Rate limited by provider` |
| Upstream 5xx | 5xx | `provider_unavailable` | `Upstream error <code>` |
| Timeout | 0 | `provider_unavailable` | `No response within 30s` |
| Tanpa connection enabled | 0 | `no_provider_configured` | `No enabled connection on this provider` |

### O34 — `POST /admin/api/providers/{id}/models/refresh` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Operator menyelaraskan model list provider dengan `/models` upstream: id baru ditambahkan, id yang tidak lagi dikembalikan dihapus, baris yang tetap ada tidak diubah (context/biaya manual dipertahankan). Satu ADR-12; bukan auto-detect, bukan background prober |
| **Input** | Path `id` (int64 provider), sesi admin; tanpa body. Satu connection enabled dipilih berbobot memakai state terpisah dari proxy |
| **Output** | 200 `{"ok": bool, "provider_id": int64, "fetched": int, "added": int, "removed": int, "existing": int, "skipped": int, "total": int, "error_code": string, "message": string}`. `fetched` = jumlah id unik valid dari provider; `added` = id baru; `removed` = baris provider yang id-nya tidak lagi dikembalikan; `existing` = baris yang ada di kedua sisi (nilainya tidak diubah); `skipped` = id kosong/ > 200 karakter yang diabaikan; `total` = jumlah baris `provider_models` provider setelah sinkronisasi (atau jumlah sebelum saat gagal). Sukses: `ok:true`, `error_code:""`, `message:"OK"` |
| **Failures** | Amplop biasa untuk request tidak valid: `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400; `validation_failed` 422 (id provider bukan angka); `provider_not_found` 404; `internal_error` 500. Kegagalan operasional upstream (401/404/429/5xx/timeout/JSON invalid/tanpa connection) → HTTP 200 `ok:false` dengan `error_code` tertutup: `invalid_api_key`, `not_found`, `rate_limited`, `provider_unavailable`, `no_provider_configured`; `message` ringkas, tanpa secret/body mentah, DB tidak berubah |
| **Idempotency** | Sinkronisasi penuh bersifat idempoten untuk isi: refresh kedua menghasilkan `added:0`, `removed:0`, `existing = fetched`. Setiap panggilan tetap satu GET upstream; tanpa retry otomatis, tanpa `request_log` |
| **Timeout & retry** | Timeout server 10 s, body upstream dibatasi 2 MiB, maks 1000 id unik; tanpa retry; UI membatalkan request setelah 30 s |
| **Volume** | ≤ 1 rps per provider, satu klik operator; payload respons ≤ 4 KB |

Contoh request:

```json
{"provider_id": 1}
```

Contoh response (200, sukses):

```json
{
  "ok": true,
  "provider_id": 1,
  "fetched": 42,
  "added": 2,
  "removed": 1,
  "existing": 40,
  "skipped": 0,
  "total": 42,
  "error_code": "",
  "message": "OK"
}
```

Contoh response (200, upstream menolak key):

```json
{
  "ok": false,
  "provider_id": 1,
  "fetched": 0,
  "added": 0,
  "removed": 0,
  "existing": 0,
  "skipped": 0,
  "total": 41,
  "error_code": "invalid_api_key",
  "message": "API key rejected."
}
```

### O19 — `GET /admin/api/routing-rules` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membaca daftar routing rule dengan pagination halaman (server-side) untuk tabel Routing rules di console |
| **Input** | Sesi admin (`goga_session` cookie); query `page` (int ≥ 1, default 1), `page_size` (int 1–100, default 10) |
| **Output** | 200: `{"rules": [RuleView…], "total": int, "page": int, "page_size": int}` urut `id ASC` deterministik. `RuleView = {"id": int64, "identifier": string, "target": RuleHopView, "fallbacks": [RuleHopView…], "created_at": string, "updated_at": string}`; `RuleHopView = {"provider_id": int64, "provider_name": string, "provider_missing": bool, "model": string}`. `provider_name` di-resolve via LEFT JOIN ke `providers`; provider yang sudah dihapus → `provider_name: ""`, `provider_missing: true` (hop tetap ditampilkan, ADR-9). `fallbacks` selalu array (bukan null), urut posisi 1..N |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (`page` < 1, `page_size` di luar 1–100); `internal_error` 500 |
| **Idempotency** | Read-only — aman di-retry |
| **Timeout & retry** | p95 ≤ 50 ms; aman retry |
| **Volume** | ≤ 5 rps; payload ≤ 200 KB |

Contoh request (parameter):

```json
{
  "page": 1,
  "page_size": 10
}
```

Contoh response (200):

```json
{
  "rules": [
    {
      "id": 3,
      "identifier": "fast-chat",
      "target": { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" },
      "fallbacks": [
        { "provider_id": 4, "provider_name": "azure-east", "provider_missing": false, "model": "gpt-4o-mini" },
        { "provider_id": 5, "provider_name": "groq-cloud", "provider_missing": false, "model": "llama-3.3-70b" }
      ],
      "created_at": "2026-12-26T10:00:00Z",
      "updated_at": "2026-12-26T10:00:00Z"
    }
  ],
  "total": 6,
  "page": 1,
  "page_size": 10
}
```

### O20 — `POST /admin/api/routing-rules` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membuat routing rule baru: alias `identifier` dengan satu target dan fallback berurutan; menambah entry ke snapshot proxy |
| **Input** | Sesi admin; body `{"identifier": string (wajib, `^[a-z0-9][a-z0-9.-]{0,47}$`, unik global case-insensitive), "target": {"provider_id": int64, "model": string} (wajib; provider ada dan model ada di `provider_models` provider itu), "fallbacks": [{"provider_id": int64, "model": string}] (opsional, default []; maks 9 baris; tiap baris harus lengkap dan valid; duplikat pair diizinkan)}` |
| **Output** | 201: `RuleView` (bentuk sama dengan elemen `rules` O19) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400 (body bukan JSON); `validation_failed` 422 (identifier format salah/kosong, model kosong, model tidak ada di `provider_models` provider itu, `provider_id` ≤ 0, fallback > 9, fallback tidak lengkap); `provider_not_found` 404 (provider_id tidak ada); `conflict` 409 (identifier sudah dipakai, case-insensitive); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — POST kedua dengan identifier sama → 409 `conflict` |
| **Timeout & retry** | p95 ≤ 100 ms; aman retry hanya setelah cek 409 |
| **Volume** | ≤ 1 rps; payload ≤ 16 KB |

Contoh request:

```json
{
  "identifier": "fast-chat",
  "target": { "provider_id": 2, "model": "gpt-4o" },
  "fallbacks": [
    { "provider_id": 4, "model": "gpt-4o-mini" },
    { "provider_id": 5, "model": "llama-3.3-70b" }
  ]
}
```

Contoh response (201):

```json
{
  "id": 3,
  "identifier": "fast-chat",
  "target": { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" },
  "fallbacks": [
    { "provider_id": 4, "provider_name": "azure-east", "provider_missing": false, "model": "gpt-4o-mini" },
    { "provider_id": 5, "provider_name": "groq-cloud", "provider_missing": false, "model": "llama-3.3-70b" }
  ],
  "created_at": "2026-12-26T10:00:00Z",
  "updated_at": "2026-12-26T10:00:00Z"
}
```

### O21 — `GET /admin/api/routing-rules/{id}` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membaca satu routing rule lengkap (target + fallback) untuk dialog Edit |
| **Input** | Path `id` (int64, wajib), sesi admin |
| **Output** | 200: `RuleView` sama dengan O19 |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id bukan angka); `not_found` 404 (id tidak ada); `internal_error` 500 |
| **Idempotency** | Read-only — aman di-retry |
| **Timeout & retry** | p95 ≤ 50 ms; aman retry |
| **Volume** | ≤ 5 rps |

Contoh request (parameter):

```json
{
  "id": 3
}
```

Contoh response (200):

```json
{
  "id": 3,
  "identifier": "fast-chat",
  "target": { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" },
  "fallbacks": [
    { "provider_id": 4, "provider_name": "azure-east", "provider_missing": false, "model": "gpt-4o-mini" }
  ],
  "created_at": "2026-12-26T10:00:00Z",
  "updated_at": "2026-12-26T10:00:00Z"
}
```

### O22 — `PUT /admin/api/routing-rules/{id}` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Mengganti penuh satu routing rule: identifier, target, dan seluruh daftar fallback (urutan = urutan array); menambah entry ke snapshot proxy |
| **Input** | Path `id` (int64), sesi admin; body sama dengan O20 `{"identifier", "target", "fallbacks"}` — field yang tidak dikirim dianggap kosong (full replace) |
| **Output** | 200: `RuleView` hasil akhir |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400; `validation_failed` 422 (aturan sama dengan O20); `provider_not_found` 404 (provider_id hop tidak ada); `not_found` 404 (rule id tidak ada); `conflict` 409 (identifier baru sudah dipakai rule lain, case-insensitive); `internal_error` 500 |
| **Idempotency** | Idempoten per isi body (PUT penuh) |
| **Timeout & retry** | p95 ≤ 100 ms; aman retry |
| **Volume** | ≤ 1 rps; payload ≤ 16 KB |

Contoh request:

```json
{
  "identifier": "fast-chat",
  "target": { "provider_id": 2, "model": "gpt-4o" },
  "fallbacks": [
    { "provider_id": 5, "model": "llama-3.3-70b" },
    { "provider_id": 4, "model": "gpt-4o-mini" }
  ]
}
```

Contoh response (200):

```json
{
  "id": 3,
  "identifier": "fast-chat",
  "target": { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" },
  "fallbacks": [
    { "provider_id": 5, "provider_name": "groq-cloud", "provider_missing": false, "model": "llama-3.3-70b" },
    { "provider_id": 4, "provider_name": "azure-east", "provider_missing": false, "model": "gpt-4o-mini" }
  ],
  "created_at": "2026-12-26T10:00:00Z",
  "updated_at": "2026-12-26T10:05:00Z"
}
```

### O23 — `DELETE /admin/api/routing-rules/{id}` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Menghapus satu routing rule beserta seluruh hop-nya (ON DELETE CASCADE) dan meng-invalidate snapshot proxy |
| **Input** | Path `id` (int64), sesi admin |
| **Output** | 204 tanpa body |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id bukan angka); `not_found` 404 (id tidak ada); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — panggilan kedua 404 `not_found` (sama dengan O13/O17) |
| **Timeout & retry** | p95 ≤ 100 ms; jangan retry tanpa cek 404 |
| **Volume** | ≤ 1 rps |

Contoh request (parameter):

```json
{
  "id": 3
}
```

Contoh response (204, body kosong):

```json
{
  "deleted": true
}
```

### O24 — `POST /admin/api/routing-rules/{id}/probe` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Operator menekan Probe pada baris rule: Goga mencoba hop berurutan (target lalu fallback 1..N) dengan satu chat completion non-stream minimal per hop sampai satu hop menjawab HTTP 200, mengukur TTFT + latency tiap hop, dan melaporkan hasil per hop. Tidak menulis `request_log`, tidak menyentuh cooldown proxy, bukan health-check berkala (ADR-3, ADR-9) |
| **Input** | Path `id` (int64 rule), sesi admin; tanpa body |
| **Output** | 200: `{"ok": bool, "rule_id": int64, "identifier": string, "answered": {"hop": int, "role": "target"\|"fallback", "provider_id": int64, "provider_name": string, "model": string} \| null, "hops": [{"hop": int, "role": "target"\|"fallback", "provider_id": int64, "provider_name": string, "model": string, "ok": bool, "ttft_ms": int, "latency_ms": int, "http_status": int, "error_code": string, "message": string}]}`. `hop` = posisi di rule (0 = target, 1..N = fallback); `hops` urut hop sampai hop yang menjawab (atau semua bila tidak ada yang menjawab). Hop yang provider/modelnya tidak ada, disabled, atau tanpa enabled connection → `ok:false` dengan `error_code` `not_found`/`provider_not_found`/`no_provider_configured`, `http_status` 0, tanpa panggilan upstream. `ok:true` bila ada hop yang menjawab 200 (`answered` = hop tersebut); `ok:false` + `answered:null` bila semua gagal. `error_code` per hop memakai daftar tertutup O18 (`invalid_api_key`, `not_found`, `rate_limited`, `provider_unavailable`, `no_provider_configured`). `message` ringkas tanpa secret dan tanpa body mentah upstream |
| **Failures** | Amplop biasa untuk request tidak valid: `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id bukan angka); `not_found` 404 (rule tidak ada); `internal_error` 500. Kegagalan operasional upstream per hop dijawab 200 dengan hasil hop |
| **Idempotency** | Tidak idempoten — tiap hop yang bisa menghubungi provider mengonsumsi token provider; tanpa retry otomatis |
| **Timeout & retry** | Timeout server 30 s per hop; UI memakai timeout per call = 30 s × (1 + jumlah fallback) (maks 10 hop = 300 s); tanpa retry otomatis; p95 per hop ≤ 30 s |
| **Volume** | ≤ 1 rps; satu probe rule dari UI; payload ≤ 8 KB |

Contoh request (parameter):

```json
{
  "id": 3
}
```

Contoh response (200, sukses via fallback):

```json
{
  "ok": true,
  "rule_id": 3,
  "identifier": "fast-chat",
  "answered": {
    "hop": 1,
    "role": "fallback",
    "provider_id": 4,
    "provider_name": "azure-east",
    "model": "gpt-4o-mini"
  },
  "hops": [
    {
      "hop": 0,
      "role": "target",
      "provider_id": 2,
      "provider_name": "openai-prod",
      "model": "gpt-4o",
      "ok": false,
      "ttft_ms": 0,
      "latency_ms": 870,
      "http_status": 502,
      "error_code": "provider_unavailable",
      "message": "Upstream returned 502."
    },
    {
      "hop": 1,
      "role": "fallback",
      "provider_id": 4,
      "provider_name": "azure-east",
      "model": "gpt-4o-mini",
      "ok": true,
      "ttft_ms": 420,
      "latency_ms": 1240,
      "http_status": 200,
      "error_code": "",
      "message": "OK"
    }
  ]
}
```

Contoh response (200, semua hop gagal):

```json
{
  "ok": false,
  "rule_id": 3,
  "identifier": "fast-chat",
  "answered": null,
  "hops": [
    {
      "hop": 0,
      "role": "target",
      "provider_id": 2,
      "provider_name": "openai-prod",
      "model": "gpt-4o",
      "ok": false,
      "ttft_ms": 0,
      "latency_ms": 0,
      "http_status": 0,
      "error_code": "no_provider_configured",
      "message": "No enabled connection on this provider."
    }
  ]
}
```

### O25 — `GET /v1/models` (Client → Gateway Proxy)

| Field | Isi |
|---|---|
| **Intent** | Memberikan daftar model yang bisa dipanggil Client lewat API key: rule identifier (alias routing rule) dan model terdaftar di `provider_models`, dalam bentuk list OpenAI-compatible, **terfilter oleh scope virtual key** (ADR-10). Key tanpa grant (legacy) mendapat semua rule + semua model; key ber-scope hanya mendapat rule identifier yang di-grant dan model provider yang `(provider_id, model)`-nya di-grant — item yang tidak diizinkan tidak muncul |
| **Input** | Header `Authorization: Bearer <goga-apikey>`; opsional `X-Request-Id` (sama dengan O1) |
| **Output** | 200 `Content-Type: application/json`: `{"object": "list", "data": [{"id": string, "object": "model", "created": int64, "owned_by": "goga"}]}`. `id` = rule identifier yang diizinkan (urut ascending) diikuti `provider_models.model` yang diizinkan (urut ascending), deduplikasi (identifier yang sama dengan model id muncul sekali). Key tanpa grant = semua rule identifier + semua model (perilaku lama). Key ber-scope = hanya rule identifier yang `api_key_routing_rules`-nya ada dan model yang pasangan `(provider_id, model)`-nya di-grant (`api_key_provider_models` → `provider_models`); grant yatim (provider/model/rule sudah dihapus) tidak muncul. `created` = unix timestamp saat response dibuat. `X-Request-Id` selalu ada di response |
| **Failures** | `invalid_api_key` 401 / `api_key_expired` 401 (sama dengan O1, jangan retry); `apikey_store_unavailable` 503 (retry backoff; termasuk kegagalan memuat refs snapshot — bukan 403 `model_not_allowed`, plan v16 K2, [ADR-13](decisions/ADR-13-boundary-hardening-v16.md)); `internal_error` 500; method selain GET → 405 dengan amplop `invalid_request` (konsisten dengan O1) |
| **Idempotency** | Read-only — aman di-retry; tidak menulis `request_log` (bukan traffic model) |
| **Timeout & retry** | Goga: auth p99 ≤ 20 ms + baca daftar dari Registry (single query, < 10 ms); tanpa retry internal |
| **Volume** | Puncak 20 rps; payload ≤ 100 KB (ratusan model + rule) |
| **Rate limit & allowed IP** | O25 **tidak melewati checkVirtualKey**: allowed IP dan tiga rate limit virtual key (request / distinct IP / token) tidak ditegakkan di endpoint ini. Kontrak O25 tidak menyebut rate limit, dan client coding (opencode, claude code, codex) memanggilnya saat start tanpa memperlakukan 429 sebagai hal yang diharapkan. Endpoint tetap wajib auth API key dan scope-filter; hanya gerbang rate-limit/IP yang dikecualikan (keputusan plan v14 G12) |

Contoh request:

```json
{
  "authorization": "Bearer sk-goga-7Qm2Xr9Tk4Lb1Nc8Vd3F"
}
```

Contoh response (200):

```json
{
  "object": "list",
  "data": [
    { "id": "fast-chat", "object": "model", "created": 1766300000, "owned_by": "goga" },
    { "id": "smart-code", "object": "model", "created": 1766300000, "owned_by": "goga" },
    { "id": "gpt-4o", "object": "model", "created": 1766300000, "owned_by": "goga" },
    { "id": "gpt-4o-mini", "object": "model", "created": 1766300000, "owned_by": "goga" }
  ]
}
```

### O26 — `GET /admin/api/virtual-keys` (Admin Console → Access + Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membaca daftar virtual key ber-pagination (server-side) untuk tabel Virtual keys di console, lengkap dengan ringkasan scope (provider+model ter-grant, routing rule ter-grant), rate limit, allowed IPs dan expiry |
| **Input** | Sesi admin (`goga_session` cookie); query `page` (int ≥ 1, default 1), `page_size` (int 1–100, default 10) |
| **Output** | 200: `{"virtual_keys": [VirtualKeyView…], "total": int, "page": int, "page_size": int}` urut `id ASC` deterministik. `VirtualKeyView = {"id": int64, "user_id": int64, "name": string, "api_key_prefix": string, "status": "active"\|"revoked", "expires_at": string\|null, "revoked_at": string\|null, "scope": {"providers": [{"provider_id": int64, "provider_name": string, "provider_missing": bool, "models": [string…]}], "models": [{"provider_id": int64, "provider_name": string, "provider_missing": bool, "model": string}], "routing_rules": [{"id": int64, "identifier": string}]}, "limits": {"max_tokens": int\|null, "max_tokens_period": string\|null, "max_requests": int\|null, "max_requests_period": string\|null, "max_ips": int\|null, "max_ips_period": string\|null}, "allowed_ips": [string…], "created_at": string, "updated_at": string}`. `expires_at` null = `Never`; `limits.*` null = unlimited; `allowed_ips` `[]` = semua IP. Plaintext `api_key` tidak pernah ada di output. `scope.providers` adalah tampilan terkelompok dari grant `(provider_id, model)` (nama provider di-resolve Registry; provider yang sudah dihapus → `provider_missing: true`, `provider_name: ""`); `scope.models` daftar datar; `scope.routing_rules` di-join ke `routing_rules` (rule terhapus tidak muncul) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (`page` < 1, `page_size` di luar 1–100); `internal_error` 500 |
| **Idempotency** | Read-only — aman di-retry |
| **Timeout & retry** | p95 ≤ 100 ms (satu query keys + 2 query grant per halaman, resolve provider/rule in-mem); aman retry |
| **Volume** | ≤ 5 rps; payload ≤ 200 KB |

Contoh request (parameter):

```json
{
  "page": 1,
  "page_size": 10
}
```

Contoh response (200):

```json
{
  "virtual_keys": [
    {
      "id": 12,
      "user_id": 7,
      "name": "Claude Code — laptop",
      "api_key_prefix": "sk-goga-7Qm2",
      "status": "active",
      "expires_at": null,
      "revoked_at": null,
      "scope": {
        "providers": [
          { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "models": ["gpt-4o", "gpt-4o-mini"] }
        ],
        "models": [
          { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" },
          { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o-mini" }
        ],
        "routing_rules": [ { "id": 3, "identifier": "fast-chat" } ]
      },
      "limits": {
        "max_tokens": 1000000,
        "max_tokens_period": "1m",
        "max_requests": 120,
        "max_requests_period": "1m",
        "max_ips": 5,
        "max_ips_period": "1h"
      },
      "allowed_ips": ["203.0.113.24", "198.51.100.0/24"],
      "created_at": "2026-12-27T10:00:00Z",
      "updated_at": "2026-12-27T10:00:00Z"
    }
  ],
  "total": 5,
  "page": 1,
  "page_size": 10
}
```

### O27 — `POST /admin/api/virtual-keys` (Admin Console → Access + Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membuat virtual key baru: nama, expiry opsional (`null` = Never), scope grant (provider models + routing rules, minimal satu), tiga rate limit opsional + reset period, allowed IPs; menerbitkan secret `sk-goga-…` sekali di response ini |
| **Input** | Sesi admin; body `{"name": string (1–64, wajib), "expires_at": string\|null (RFC3339 UTC di masa depan; null = Never), "user_id": int64 opsional (pemilik key; bila kosong console membuat internal user `virtual-key+<uuid>@goga.local`), "scope": {"provider_models": [{"provider_id": int64, "model": string}], "routing_rules": [int64…]} (total entri ≥ 1; tiap `provider_id` ada dan `model` terdaftar di `provider_models` provider itu; tiap rule id ada), "limits": {"max_tokens": int\|null, "max_tokens_period": "1m"\|"5m"\|"15m"\|"30m"\|"1h"\|"6h"\|"1d"\|"7d"\|"30d"\|null, … max_requests…, max_ips…} (limit > 0; period wajib bila limit diisi; semua null = unlimited), "allowed_ips": [string…] (opsional, default []; tiap item IPv4/IPv6 atau CIDR, maks 256; kosong = semua IP)}` |
| **Output** | 201: `{"id": int64, "user_id": int64, "name": string, "api_key": "sk-goga-…", "api_key_prefix": string, "expires_at": string\|null, "scope": ScopeView, "limits": LimitsView, "allowed_ips": [string…], "created_at": string}` — `api_key` plaintext hanya di response ini; hash tersimpan; format scope/limits sama dengan O26 |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400 (body bukan JSON); `validation_failed` 422 (name kosong/>64, `expires_at` bukan RFC3339 atau sudah lewat, scope kosong, model tidak terdaftar di provider, limit ≤ 0, period tak dikenal atau period tanpa limit, limit tanpa period, IP/CIDR tidak valid); `provider_not_found` 404 (`provider_id` tidak ada); `not_found` 404 (rule id tidak ada); `user_not_found` 404 (`user_id` eksplisit tidak ada); `internal_error` 500 |
| **Idempotency** | Tidak idempoten — POST kedua membuat key baru dengan secret baru |
| **Timeout & retry** | p95 ≤ 150 ms; jangan retry otomatis (membuat key kedua); UI meminta konfirmasi bila ragu |
| **Volume** | ≤ 1 rps; payload ≤ 32 KB |

Contoh request:

```json
{
  "name": "Claude Code — laptop",
  "expires_at": null,
  "scope": {
    "provider_models": [
      { "provider_id": 2, "model": "gpt-4o" },
      { "provider_id": 2, "model": "gpt-4o-mini" }
    ],
    "routing_rules": [3]
  },
  "limits": {
    "max_tokens": 1000000,
    "max_tokens_period": "1m",
    "max_requests": 120,
    "max_requests_period": "1m",
    "max_ips": 5,
    "max_ips_period": "1h"
  },
  "allowed_ips": ["203.0.113.24", "198.51.100.0/24"]
}
```

Contoh response (201):

```json
{
  "id": 12,
  "user_id": 7,
  "name": "Claude Code — laptop",
  "api_key": "sk-goga-7Qm2Xr9Tk4Lb1Nc8Vd3F",
  "api_key_prefix": "sk-goga-7Qm2",
  "expires_at": null,
  "scope": {
    "providers": [
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "models": ["gpt-4o", "gpt-4o-mini"] }
    ],
    "models": [
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" },
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o-mini" }
    ],
    "routing_rules": [ { "id": 3, "identifier": "fast-chat" } ]
  },
  "limits": {
    "max_tokens": 1000000,
    "max_tokens_period": "1m",
    "max_requests": 120,
    "max_requests_period": "1m",
    "max_ips": 5,
    "max_ips_period": "1h"
  },
  "allowed_ips": ["203.0.113.24", "198.51.100.0/24"],
  "created_at": "2026-12-27T10:00:00Z"
}
```

### O28 — `GET /admin/api/virtual-keys/{id}` (Admin Console → Access + Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membaca satu virtual key lengkap (scope/limit/allowed IPs) untuk dialog Edit |
| **Input** | Path `id` (int64, wajib), sesi admin |
| **Output** | 200: `VirtualKeyView` sama dengan elemen `virtual_keys` O26 (tanpa plaintext `api_key`) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id bukan angka); `not_found` 404 (id tidak ada); `internal_error` 500 |
| **Idempotency** | Read-only — aman di-retry |
| **Timeout & retry** | p95 ≤ 50 ms; aman retry |
| **Volume** | ≤ 5 rps |

Contoh request (parameter):

```json
{
  "id": 12
}
```

Contoh response (200):

```json
{
  "id": 12,
  "user_id": 7,
  "name": "Claude Code — laptop",
  "api_key_prefix": "sk-goga-7Qm2",
  "status": "active",
  "expires_at": null,
  "revoked_at": null,
  "scope": {
    "providers": [
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "models": ["gpt-4o", "gpt-4o-mini"] }
    ],
    "models": [
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" },
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o-mini" }
    ],
    "routing_rules": [ { "id": 3, "identifier": "fast-chat" } ]
  },
  "limits": {
    "max_tokens": 1000000,
    "max_tokens_period": "1m",
    "max_requests": 120,
    "max_requests_period": "1m",
    "max_ips": 5,
    "max_ips_period": "1h"
  },
  "allowed_ips": ["203.0.113.24", "198.51.100.0/24"],
  "created_at": "2026-12-27T10:00:00Z",
  "updated_at": "2026-12-27T10:00:00Z"
}
```

### O29 — `PUT /admin/api/virtual-keys/{id}` (Admin Console → Access + Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Mengubah penuh virtual key (nama, expiry, scope grant, rate limit, allowed IPs); secret tidak berubah dan tidak pernah dikembalikan; invalidasi cache policy di proxy |
| **Input** | Path `id` (int64), sesi admin; body sama dengan O27 tanpa `user_id`: `{"name", "expires_at", "scope", "limits", "allowed_ips"}` — validasi sama dengan O27 |
| **Output** | 200: `VirtualKeyView` (bentuk O26/O28) |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `invalid_request` 400; `validation_failed` 422 (aturan sama dengan O27, plus key yang sudah revoked tidak bisa diubah: `Revoked keys cannot be changed.`); `provider_not_found` 404; `not_found` 404 (key id atau rule id tidak ada); `internal_error` 500 |
| **Idempotency** | Idempoten per isi body (PUT penuh; grant diganti penuh dalam satu transaksi) |
| **Timeout & retry** | p95 ≤ 150 ms; aman retry |
| **Volume** | ≤ 1 rps; payload ≤ 32 KB |

Contoh request:

```json
{
  "name": "Claude Code — desktop",
  "expires_at": "2027-03-27T00:00:00Z",
  "scope": {
    "provider_models": [ { "provider_id": 2, "model": "gpt-4o" } ],
    "routing_rules": [3, 4]
  },
  "limits": {
    "max_tokens": 500000,
    "max_tokens_period": "1d",
    "max_requests": null,
    "max_requests_period": null,
    "max_ips": null,
    "max_ips_period": null
  },
  "allowed_ips": []
}
```

Contoh response (200):

```json
{
  "id": 12,
  "user_id": 7,
  "name": "Claude Code — desktop",
  "api_key_prefix": "sk-goga-7Qm2",
  "status": "active",
  "expires_at": "2027-03-27T00:00:00Z",
  "revoked_at": null,
  "scope": {
    "providers": [
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "models": ["gpt-4o"] }
    ],
    "models": [
      { "provider_id": 2, "provider_name": "openai-prod", "provider_missing": false, "model": "gpt-4o" }
    ],
    "routing_rules": [
      { "id": 3, "identifier": "fast-chat" },
      { "id": 4, "identifier": "smart-code" }
    ]
  },
  "limits": {
    "max_tokens": 500000,
    "max_tokens_period": "1d",
    "max_requests": null,
    "max_requests_period": null,
    "max_ips": null,
    "max_ips_period": null
  },
  "allowed_ips": [],
  "created_at": "2026-12-27T10:00:00Z",
  "updated_at": "2026-12-27T10:05:00Z"
}
```

### O30 — `DELETE /admin/api/virtual-keys/{id}` (Admin Console → Access)

| Field | Isi |
|---|---|
| **Intent** | Mencabut virtual key agar langsung ditolak di validasi proxy, tanpa menghapus baris (status revoked, jejak log tetap valid) dan tanpa menghapus grant (riwayat) |
| **Input** | Path `id` (int64, wajib), sesi admin |
| **Output** | 204 tanpa body |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (id bukan angka); `not_found` 404 (id tidak ada); `internal_error` 500 |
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

### O31 — `POST /admin/api/users/{user_id}/apikeys` (Admin Console → Access) — legacy path

| Field | Isi |
|---|---|
| **Intent** | Menerbitkan apikey user tanpa scope/limit (perilaku lama O5); tetap ada untuk jalur user-scoped key; key tanpa grant berperilaku legacy tak terbatas di proxy |
| **Input** | Path `user_id` (int64, wajib), sesi admin; body `{"expires_at": "<RFC3339 UTC>"}` (wajib; key `Never` hanya lewat O27) |
| **Output** | 201: `{"id", "user_id", "api_key", "api_key_prefix", "expires_at"}` (sama dengan O5); `name` diisi dari `key_prefix` |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `user_not_found` 404; `validation_failed` 422; `internal_error` 500 |
| **Idempotency** | Tidak idempoten — retry tanpa sadar menerbitkan key kedua |
| **Timeout & retry** | p95 ≤ 100 ms; tanpa retry otomatis |
| **Volume** | Rendah, ≤ 1 rps |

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

### O32 — `GET /admin/api/logs/summary` (Admin Console → Usage Log)

| Field | Isi |
|---|---|
| **Intent** | Memberikan jumlah baris `request_log` pada satu jendela waktu untuk caption header Logs (`N requests · last 24 hours`) dan total halaman pagination (ADR-11) |
| **Input** | Sesi admin (`goga_session` cookie); query opsional `from` dan `to` (RFC3339 UTC); keduanya kosong = 24 jam terakhir (`from = now-24h`, `to = now`) |
| **Output** | 200: `{"total_requests": int64, "from": string, "to": string}` — `total_requests` = jumlah baris dengan `from <= started_at < to`; `from`/`to` dikembalikan sebagai RFC3339 UTC |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (`from`/`to` bukan RFC3339, atau `from` setelah `to`); `internal_error` 500 |
| **Idempotency** | Aman di-retry (read-only) |
| **Timeout & retry** | p95 ≤ 100 ms (satu `COUNT` memakai `idx_rl_started`); aman retry |
| **Volume** | ≤ 5 rps; respons < 1 KB |

Contoh request (query string):

```json
{
  "from": "2026-12-26T10:00:00Z",
  "to": "2026-12-27T10:00:00Z"
}
```

Contoh response (200):

```json
{
  "total_requests": 2431,
  "from": "2026-12-26T10:00:00Z",
  "to": "2026-12-27T10:00:00Z"
}
```

### O33 — `GET /admin/api/me` (Admin Console → Access)

| Field | Isi |
|---|---|
| **Intent** | Memberi tahu UI identitas admin yang sedang login (id + email) untuk menu akun, menggantikan cache `sessionStorage` yang tidak pernah terisi (audit 1.5) |
| **Input** | Sesi admin (`goga_session` cookie); tanpa body |
| **Output** | 200: `{"id": int64, "email": string}` — admin yang cocok dengan cookie sesi |
| **Failures** | `unauthorized_admin` 401 tanpa sesi / sesi kedaluwarsa; `forbidden_admin` 403 bila sesi tidak berhak |
| **Idempotency** | Aman di-retry (read-only) |
| **Timeout & retry** | p95 ≤ 20 ms (satu lookup `admins` dari sesi); aman retry |
| **Volume** | ≤ 2 rps; respons < 1 KB |

Contoh response (200):

```json
{
  "id": 1,
  "email": "admin@example.com"
}
```

### O36 — `GET /admin/api/models` (Admin Console → Provider Registry)

| Field | Isi |
|---|---|
| **Intent** | Membaca daftar model untuk beberapa provider sekaligus dalam satu request, agar dialog virtual key/routing rule dan halaman Providers tidak memanggil O14 sekali per provider (N+1 request UI, plan v16 K6) |
| **Input** | Sesi admin (`goga_session` cookie); query `provider_ids` = daftar id provider dipisahkan koma (opsional; kosong = daftar kosong) |
| **Output** | 200: `{"models": [{"id": int64, "provider_id": int64, "model": string, "context_tokens": int \| null, "input_cost": number \| null, "output_cost": number \| null, "cache_read_cost": number \| null, "cache_write_cost": number \| null, "created_at": string, "updated_at": string}]}`. Urutan `provider_id` lalu `id` ascending. Id provider yang tidak ada diabaikan (bukan error), sehingga UI tetap bisa merender provider yang masih ada |
| **Failures** | `unauthorized_admin` 401; `forbidden_admin` 403; `validation_failed` 422 (`provider_ids` bukan daftar id positif); `internal_error` 500 |
| **Idempotency** | Read-only — aman di-retry |
| **Timeout & retry** | p95 ≤ 50 ms; satu query `IN (…)`; aman retry |
| **Volume** | ≤ 5 rps; payload ≤ 200 KB (dibatasi jumlah model per provider) |

Contoh response (200):

```json
{
  "models": [
    {
      "id": 7,
      "provider_id": 1,
      "model": "gpt-4o",
      "context_tokens": 128000,
      "input_cost": 2.5,
      "output_cost": 10,
      "cache_read_cost": null,
      "cache_write_cost": null,
      "created_at": "2026-12-26T10:00:00Z",
      "updated_at": "2026-12-26T10:00:00Z"
    }
  ]
}
```

## Aturan perubahan (breaking change)

- **Additive only, tanpa nomor versi** untuk `/v1` dan `/admin/api`: producer menambah field hanya sebagai opsional; consumer JSON mengabaikan field tak dikenal (Go: jangan pakai `DisallowUnknownFields`); producer tidak pernah memakai ulang nama field dengan makna baru.
- **Daftar kode error tetap tertutup**: ADR-8 tidak menambah kode baru; probe memakai kode yang sudah ada (`invalid_api_key`, `not_found`, `rate_limited`, `provider_unavailable`, `no_provider_configured`) di dalam body 200 `ok:false`, dan kegagalan request memakai amplop biasa.
- **Breaking** = caller yang benar berhenti bekerja: rename/hapus field response, field opsional jadi wajib, mempersempit tipe/bound, menambah kode error baru untuk caller yang switch ekshaustif, mengubah makna nilai, mengubah urutan/default. Untuk operasi internal Go: menambah method pada interface atau mengubah signature/arti sentinel error = breaking.
  - **Remediasi audit v8 (2026-12-27)**: menambah operasi baru O33 `GET /admin/api/me` (`{"id", "email"}`) untuk menu akun; pesan `error.message` console dibersihkan dari prefix sentinel internal (`access: validation failed: ` dst) tanpa mengubah kode/status/bentuk amplop. Klasifikasi: **non-breaking** (operasi baru, tanpa kode error baru; pesan error hanya lebih jelas).
  - **ADR-11 (2026-12-27)**: menambah dua kolom nullable di `request_log` (`client_ip`, `ttft_ms`, schema v7), menambah field additive pada baris O8/O12 (`client_ip`, `ttft_ms`, `provider_name`, `virtual_key_name`, `rule_identifier`), menambah field additive pada O12 (`errors`, `p95_latency_ms`, `prompt_tokens`, `completion_tokens`, `previous_total_requests`, `previous_success_requests`, `previous_avg_latency_ms`, `previous_total_tokens`) dan menambah operasi baru O32 `GET /admin/api/logs/summary`. Klasifikasi: **non-breaking** (field tambahan nullable/opsional; bentuk dan makna field lama tidak berubah; tanpa kode error baru — O32 memakai `validation_failed`/`unauthorized_admin` yang sudah ada). Tidak ada consumer yang berhenti bekerja — sesuai [ADR-4](decisions/ADR-4-additive-contract-evolution.md).
- **Deprecation path**: karena single binary, internal Go tidak butuh versi (kedua sisi deploy bersamaan); external `/v1` tidak pernah menghapus field — bila perlu perubahan besar, buka path `/v2` dan `/v1` tetap hidup minimal 90 hari sejak diumumkan, dengan sinyal pemakaian dari `request_log` (distinct user-agent; retensi 1 hari, jadi query dijalankan sebelum keputusan pencabutan).
- **Perubahan yang sudah terjadi (diklasifikasikan dengan aturan ini, 2026-12-21, sebelum rilis — belum ada consumer produksi)**:
  - Menambah `error.request_id` dan header `X-Request-Id` ke draft amplop error → **non-breaking** (field tambahan; consumer mengabaikan unknown field).
  - Menghapus `error.stack` dari draft amplop error → secara aturan **breaking** (field response dihapus), tetapi belum pernah dikonsumsi caller mana pun (repo kosong, belum ada rilis) sehingga tidak ada caller yang berhenti bekerja; diizinkan sebelum rilis pertama.
  - Mengganti arti `request_log.status` dari "status upstream" menjadi "status HTTP ke Client" (diputuskan di domain.md) → **breaking** secara makna; ditolak setelah rilis, diizinkan sekarang karena belum ada producer.
  - Menghapus route `POST /admin/api/bootstrap` dan perilaku `GOGA_BOOTSTRAP_ADMIN`-mints-a-key ([ADR-6](decisions/ADR-6-admin-local-auth-no-bootstrap.md)) → **breaking** (endpoint dihapus); hanya konsumennya adalah operator deployment pertama — diganti seeding admin otomatis + first-login password, dan route lama pernah menjadi lubang keamanan (mint kredensial tanpa sesi saat DB fresh), jadi dihapus tanpa periode deprecation.
  - Menghapus field `auth0_sub` dari `POST /admin/api/users` dan dari row `users` → **breaking** (field request wajib hilang); belum ada consumer produksi, dan keberadaannya sendiri adalah cacat konsep (user = pendataan customer).
  - Menambah O9 `auth/login`, O10 `auth/password`, cookie sesi `goga_session`, kode `invalid_credentials`/`password_required`/`weak_password` → **non-breaking** (operasi/field baru; caller lama mengabaikan). (Kemudian dihapus oleh ADR-7 di bawah.)
  - **ADR-7 (2026-12-26)**: mengganti O9 `POST /admin/api/auth/login` dan O10 `POST /admin/api/auth/password` dengan O9 `GET /admin/api/auth/google` dan O10 `GET /admin/api/auth/callback`; menghapus kode `invalid_credentials`, `password_required`, `weak_password`; menambah `oauth_state_invalid`, `oauth_denied`; menghapus Auth0 Bearer. Klasifikasi: **breaking** untuk O9/O10 dan daftar kode error (endpoint/token dihapus) — diizinkan karena belum ada consumer produksi (single binary, rilis v0.1.0 pra-publik, admin operator hanya UI bawaan) sesuai [ADR-7](decisions/ADR-7-google-signin-only.md). `goga_session` cookie tetap nama dan bentuknya (token HMAC berubah ke 3 field `<id>.<exp>.<sig>`).
  - **ADR-8 (2026-12-26)**: menambah field opsional `weight` (1..100, default 10) pada connection di O7 dan pada output `ConnectionView`, menambah `Weight` pada O3 snapshot, dan menambah ops baru O14–O18 (`GET/POST /admin/api/providers/{id}/models`, `PUT/DELETE /admin/api/providers/{id}/models/{model_id}`, `POST /admin/api/providers/{id}/probe`). Klasifikasi: **non-breaking** (field opsional tambahan; caller lama mengabaikan `weight`; tanpa kode error baru; tanpa mengubah urutan/default field lama). Tidak ada consumer yang berhenti bekerja — sesuai [ADR-4](decisions/ADR-4-additive-contract-evolution.md).
  - **ADR-9 (2026-12-27)**: menambah ops baru O19–O24 (`GET/POST /admin/api/routing-rules`, `GET/PUT/DELETE /admin/api/routing-rules/{id}`, `POST /admin/api/routing-rules/{id}/probe`), menambah O25 `GET /v1/models`, menambah field nullable `routing_rule_id` + `resolved_model` pada baris O8/O12 (additive), dan memperluas O1 agar `model` yang cocok dengan rule identifier di-resolve ke hop rule. Klasifikasi: **non-breaking** untuk O1/O8/O12 (field tambahan nullable, perilaku model mentah tidak berubah; `/v1/models` sebelumnya 404 `unsupported_endpoint`, sekarang operasi baru tanpa mengubah bentuk error). Tidak ada kode error baru (memakai `conflict`, `not_found`, `provider_not_found`, `validation_failed`, `invalid_request`, `unauthorized_admin`, `forbidden_admin`).
  - **ADR-10 (2026-12-27)**: menambah ops baru O26–O30 (`GET/POST /admin/api/virtual-keys`, `GET/PUT/DELETE /admin/api/virtual-keys/{id}`) dan memperbarui O1 (penegakan allowed IP, rate limit, scope virtual key; `X-Forwarded-For` diabaikan), O2 (`VirtualKeyPolicy`), O25 (`/v1/models` terfilter scope per key), dan O5 (tetap, `expires_at` wajib, key tanpa scope = legacy unrestricted — dokumentasi sebagai O31). Kode error baru: `model_not_allowed` (403), `ip_not_allowed` (403); `rate_limited` dipakai ulang. Klasifikasi: **breaking** untuk daftar kode error (dua kode baru; caller yang switch ekshaustif melihat branch baru) dan untuk O25/O1 pada key ber-scope (key tanpa grant tetap melihat semua seperti sebelumnya — perilaku legacy dipertahankan), diizinkan karena belum ada consumer produksi (`/v1` hanya client OpenAI-compatible yang tidak switch kode Goga; admin API hanya UI bawaan) — sesuai [ADR-4](decisions/ADR-4-additive-contract-evolution.md) dan [ADR-10](decisions/ADR-10-virtual-keys.md). O26–O30 sendiri additive (operasi baru).

  - **ADR-12 (2026-12-28)**: menambah operasi baru O34 `POST /admin/api/providers/{id}/models/refresh` — sinkronisasi penuh id model (`added`, `removed`, `existing` tanpa menimpa context/biaya manual), satu connection enabled berbobot, timeout 10 s, body ≤ 2 MiB, ≤ 1000 id, kegagalan upstream 200 `ok:false` memakai kode tertutup O18. Klasifikasi: **non-breaking** (operasi baru, tanpa kode error baru, tanpa perubahan skema; caller lama mengabaikan operasi ini) — sesuai [ADR-4](decisions/ADR-4-additive-contract-evolution.md).
  - **ADR-13 (2027-01-01)**: memperketat batas O1 (idle read 120 s untuk non-stream: tidak ada byte body selama itu → failover, lalu 502), memperbaiki pemetaan kode error route (404/405/413 ke `not_found`/`invalid_request` dengan `request_id`), dan memastikan kegagalan muat refs menjawab `503 apikey_store_unavailable` alih-alih `403 model_not_allowed`. Menambah operasi O36 `GET /admin/api/models?provider_ids=…` (satu request untuk beberapa provider). Klasifikasi: **non-breaking** (field/kode error yang sama, hanya pemetaan yang benar; O36 operasi baru; tanpa perubahan skema) — sesuai [ADR-4](decisions/ADR-4-additive-contract-evolution.md).

## Check

`scripts/contract-check.sh` (deterministik, jq): memvalidasi semua blok JSON di file ini, memastikan tiap operasi punya 7 field, amplop error punya `code`/`type`/`message`/`request_id` tanpa `stack`, response `chat.completion` punya `usage.prompt_tokens`/`completion_tokens`, chunk stream ber-`object` `chat.completion.chunk`, baris log punya field wajib tanpa secret, dan response provider hanya memuat `api_key_prefix` (bukan `api_key` penuh). Uji negatif: rename `prompt_tokens` → `input_tokens` di salinan file membuat script exit non-zero.

Keputusan terkait: [ADR-4](decisions/ADR-4-additive-contract-evolution.md) (evolusi additive-only tanpa header versi), [ADR-3](decisions/ADR-3-error-only-connection-failover.md) (failover error-only pre-first-byte), [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md) (satu baris log per request, async).
