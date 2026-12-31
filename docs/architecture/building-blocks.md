# Building blocks — Goga

Turunan langsung dari [domain.md](domain.md). Aturan dependensi + check yang gagal bila dilanggar (`scripts/arch-check.sh`).

## Layer order (dependensi selalu ke bawah)

1. `cmd/goga` — composition root; wiring semua module (framework boleh).
2. Edge adapters: `internal/proxy`, `internal/console` — pemilik route HTTP (framework Fiber boleh di sini saja selain cmd).
3. Core boundaries: `internal/access`, `internal/registry`, `internal/usagelog` — model domain + invariants + storage miliknya sendiri; **tanpa import framework**.
4. Foundation: `internal/platform` — buka SQLite, migrasi, WAL/busy_timeout; tanpa import module mana pun.
5. Published language: `pkg/openaiapi` — tipe wire OpenAI + bentuk error; tanpa import internal mana pun.

## Allowed edges (yang tidak tercantum = terlarang)

```mermaid
flowchart TD
  cmd["cmd/goga"] --> proxy["Gateway Proxy<br/>internal/proxy"] & console["Admin Console<br/>internal/console"] & access["Access<br/>internal/access"] & registry["Provider Registry<br/>internal/registry"] & usagelog["Usage Log<br/>internal/usagelog"] & platform["internal/platform"]
  console --> access & registry & usagelog
  proxy --> access & registry & usagelog
  access --> platform
  registry --> platform
  usagelog --> platform
  proxy -.->|"tipe wire"| oa["pkg/openaiapi"]
  console -.->|"pemetaan error"| oa
```

## Dependency table

| Module (boundary domain.md) | Go package | May depend on | Must not depend on | Owns | Exposes |
|---|---|---|---|---|---|
| Access | `internal/access` | platform | fiber, proxy, console, registry, usagelog, openaiapi | tabel user + apikey (hashed) + virtual-key grants (`api_key_provider_models`, `api_key_routing_rules`) + `api_keys` extended columns (v6: `name`, nullable `expires_at`, 3 rate limits + periods, `allowed_ips_json`), kebijakan hash & expiry/scope) + cache policy in-mem (`VirtualKeyPolicy`) yang di-invalidate saat tulis ([ADR-10](decisions/ADR-10-virtual-keys.md)) | `ValidateAPIKey(ctx, key) (Principal, error)`, `VirtualKeyPolicy(ctx, apiKeyID) (VirtualKeyPolicy, error)`, `InvalidatePolicies()`, CRUD virtual key untuk console, tipe `Principal`, `VirtualKeyView`, `VirtualKeyPolicy` |
| Provider Registry | `internal/registry` | platform | fiber, access, proxy, console, usagelog, openaiapi | tabel provider + connection + provider_models + `routing_rules` + `routing_rule_hops`, `connections.weight`, cache in-mem + invalidate saat admin mengubah provider/model/rule, probe upstream OpenAI-compatible + `DiscoverModels` ([ADR-12](decisions/ADR-12-provider-model-discovery.md)) ([ADR-8](decisions/ADR-8-provider-models-weight-probe.md), [ADR-9](decisions/ADR-9-routing-rules.md)) | `Snapshot() []Connection` (termasuk `Weight`), `RoutingSnapshot() []RoutingRule` (identifier + hop berurutan), `Invalidate()`, CRUD provider/connection/model/rule + `ProbeModel` + `ProbeRule` + `DiscoverModels` untuk console, `ListAvailableModels()` untuk `/v1/models`, tipe `Connection`, `ProviderView`, `ModelView`, `RoutingRule`, `RoutingRuleView` |
| Gateway Proxy | `internal/proxy` | access, registry, usagelog, openaiapi, fiber | platform (tidak boleh sentuh DB), console, admin API lain | state in-flight (connection terpilih, timer, IP peer, waktu byte pertama, user agent), resolusi `model` → routing rule → hop berurutan, failover error-only lintas connection/hop, cooldown map in-mem, penegakan virtual key policy (allowed IP → rate limit in-mem per key → scope grant), endpoint `GET /v1/models` ter-scope per key ([ADR-9](decisions/ADR-9-routing-rules.md), [ADR-10](decisions/ADR-10-virtual-keys.md), [ADR-11](decisions/ADR-11-log-enrichment-dashboard-logs.md)) | `Handler() fiber.Handler` (dipasang cmd), `ModelsHandler() fiber.Handler`, tipe konfigurasi internal |
| Usage Log | `internal/usagelog` | platform | fiber, access, registry, proxy, console, openaiapi | tabel request_log (termasuk `client_ip`, `ttft_ms` v7), redact material connection, purge retensi 1 hari (batch) | `Submit(ev LogEvent)`, `Query` (O8), `SummaryWindow` (O12), `Count` (O32) untuk console, tipe `LogEvent`, `LogRow`, `Summary` |
| Admin Console | `internal/console` | access, registry, usagelog, openaiapi, fiber, Google OAuth/OIDC (HTTPS keluar ke `accounts.google.com`, `oauth2.googleapis.com`, `www.googleapis.com`) | platform (tidak ada jalur DB langsung), proxy | seeding admin allowlist (via platform/Access), direct Google OAuth start/callback (PKCE, state cookie ter-sign, verifikasi ID token RS256 via JWKS), bind `google_sub`, cookie sesi `goga_session` ter-sign HMAC, CRUD routing rules O19–O24, CRUD virtual keys O26–O30, identitas sesi O33 `GET /admin/api/me` (validasi grant scope lintas Access + Registry sebelum menulis), resolusi nama tampilan log saat baca (O8/O12/O32, [ADR-11](decisions/ADR-11-log-enrichment-dashboard-logs.md)), handler UI React multi-page ([ADR-7](decisions/ADR-7-google-signin-only.md), [ADR-9](decisions/ADR-9-routing-rules.md), [ADR-10](decisions/ADR-10-virtual-keys.md)) | `Mount() fiber.Handler` (sub-router `/admin/api` + `/admin` UI) |
| (foundation, bukan boundary) | `internal/platform` | driver SQLite, config | semua package internal lain, fiber | koneksi DB, migrasi skema, WAL + busy_timeout, helper SQL bersama | `Open(cfg) (*DB, error)`, `InClause` / `InClauseRows` (daftar `IN (...)`, v13 E11) |
| (helper tes, bukan boundary) | `internal/platform/platformtest` | platform | semua package internal lain, fiber | fixture tes | `OpenDB(t)` (pengganti `platform.OpenTestDB`; hanya di-import file `_test.go`, v13 E13) |
| (published language, bukan boundary) | `pkg/openaiapi` | — | semua package internal, fiber | tipe wire OpenAI-compatible + bentuk error | tipe request/response/error publik, `MarshalEnvelope` (R12-2) |
| (helper bersama, bukan boundary) | `pkg/weighted` | — | semua package internal | smooth weighted round-robin tunggal (R12-3); state/mutex tetap milik caller | `PickIndex` |
| (helper bersama, bukan boundary) | `pkg/paging` | — | semua package internal | validasi page/page_size + offset (R12-10) | `Normalize`, `Offset` |
| (sumber tunggal, bukan boundary) | `pkg/periods` | — | semua package internal | daftar 9 reset-period (R12-11); TS + CHECK schema diturunkan darinya via `cmd/gen-reset-periods` | `All`, `Duration` |
| (composition root, bukan boundary) | `cmd/goga` | semua | — | wiring: buka DB → susun boundary → pasang handler | `main()` |

Trace ke domain.md: 5 module pertama = 5 boundary di domain.md (nama identik). `platform` = infrastruktur wajib constraint "SQLite + single binary" (bukan folder opinion: satu file, satu tugas, punya aturan sendiri di tabel). `openaiapi` = published language baris "Client → Gateway Proxy" di context map domain.md. `cmd` = composition root.

## Coupling level per edge (level 4–5 = defect)

| Edge | Level | Bentuk |
|---|---|---|
| Gateway Proxy → Access | 2 | shared type `Principal` + `VirtualKeyPolicy` (read policy ber-scope/limit/allowed-IP dari cache Access yang di-invalidate saat admin menulis key) |
| Gateway Proxy → Provider Registry | 2 | shared type `Connection` (snapshot read-only, termasuk `Weight`) + `RoutingRule` (snapshot read-only daftar rule + hop berurutan); `ListAvailableModels` untuk O25 |
| Gateway Proxy → Usage Log | 1 | message: `Submit(LogEvent)` async, tanpa menunggu |
| Admin Console → Access | 1 | function call CRUD |
| Admin Console → Provider Registry | 1 | function call CRUD (provider, connection, provider model, routing rule) + `Invalidate()` + `ProbeModel` + `ProbeRule` + `DiscoverModels` |
| Admin Console → Usage Log | 1 | query read API |
| Admin Console → Google OAuth/OIDC | 2 | shared type (OAuth client id/secret + ID token claims, hanya di `internal/console/auth.go`) |
| Admin Console → Provider upstream (probe) | 1 | HTTP call OpenAI-compatible non-stream minimal dari `internal/registry` (timeout 30 s, tanpa menyentuh `request_log` atau cooldown proxy) |
| Access / Provider Registry / Usage Log → platform | 3 | shared state: satu file SQLite (lihat catatan) |
| cmd/goga → semua | — | wiring, bukan edge antar-boundary |

Level 3 itu diberi owner dan alasan tertulis: **owner = platform** (pembuka koneksi + migrasi); alasan = stack terkunci single SQLite; mitigasi = WAL, busy_timeout, dan **satu tabel dimiliki tepat satu boundary** — tidak ada dua boundary menulis tabel yang sama, jadi level 3 hanya pada resource file, bukan pada data.

## Escape hatches

| Break | Where | Why | Removed by |
|---|---|---|---|
| platform mengekspos tipe `*sql.DB` ke boundary (bukan interface sempit per boundary) | `internal/platform.Open` | pragmatisme awal: wrapper per boundary menunda implementasi inti tanpa manfaat sebelum bentuk query stabil | saat ada boundary yang meng-query tabel milik boundary lain ATAU kebutuhan driver kedua muncul — ganti `*DB` dengan interface per boundary (pemicu "tabel > 5" dicabut 2026-12-21 di data.md: 6 tabel v1 tetap satu tabel satu owner, jadi jumlah tabel bukan sinyal pelanggaran) |
| Registry menyimpan secret terenkripsi (AES-256-GCM, kunci env `GOGA_SECRET_KEY` / file key 0600) dengan mekanisme enkripsi di dalam registry sendiri | `internal/registry` | modul kripto terpisah menunda implementasi inti; satu kolom rahasia, satu arah (encrypt saat tulis, decrypt saat forward) | saat KMS/rotasi kunci dibutuhkan ATAU kolom rahasia kedua muncul — ekstrak modul kripto kecil |

## Check: `scripts/arch-check.sh`

Satu asersi per aturan:

- R0 — tidak ada package junk-drawer (`utils`, `common`, `helpers`, `misc`, `lib`, `shared`).
- R1 — import Fiber hanya boleh di `cmd/`, `internal/proxy`, `internal/console`.
- R2 — `internal/platform`, `database/sql`, dan driver SQLite hanya boleh di-import oleh `internal/access`, `internal/registry`, `internal/usagelog`, `cmd` (dan platform sendiri). Virtual-key grants/tables stay inside `internal/access`; `internal/registry` never imports `access` and vice versa (R3) — scope validation across Access + Registry happens only in `internal/console`.
- R3 — ban peer-import: `access`/`registry`/`usagelog` tidak boleh saling import; `proxy` dan `console` tidak boleh di-import siapa pun kecuali `cmd`.
- R4 — `pkg/openaiapi` tidak boleh meng-import package internal atau fiber.
- R5 — cek siklus via `go list ./...` (aktif otomatis saat `go.mod` sudah ada).

Uji negatif tercatat (2026-12-21): menyisipkan sementara `internal/access/bad.go` (import fiber) + `internal/proxy/bad.go` (import platform) membuat script exit non-zero; setelah file dihapus script kembali exit 0 dan `git status` tidak meninggalkan sisa.

Keputusan terkait: [ADR-1](decisions/ADR-1-sqlite-single-binary.md) (SQLite tunggal di dalam binary; platform sebagai satu-satunya pembuka koneksi), [ADR-2](decisions/ADR-2-local-apikey-auth-auth0-admin-only.md) (validasi apikey lokal di hot path), [ADR-7](decisions/ADR-7-google-signin-only.md) (admin sign-in hanya direct Google OAuth/OIDC, adapter OAuth hanya di `internal/console/auth.go`).

Catatan v3: adapter Google OAuth (authorize redirect, token exchange, JWKS, verifikasi ID token, state cookie) seluruhnya tinggal di `internal/console/auth.go`; tidak ada package lain yang mengetahui detail Google (sama seperti aturan Auth0 sebelumnya).
