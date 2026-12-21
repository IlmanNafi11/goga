# Constraints — Goga

Sumber: interview pemilik repo, 2026-12-20 (jawaban Q1–Q6) + brief proyek.

## Goal

Ada satu endpoint OpenAI-compatible yang stabil untuk client coding (opencode, claude code, codex); perubahan provider LLM di belakangnya tidak sampai ke client.

## Constraints

| Constraint | Kind | Source | What it forbids |
|---|---|---|---|
| Permukaan API untuk client harus OpenAI-compatible apa adanya | technical / external contract | Brief + interview Q2 | Mengubah client; path atau bentuk response non-OpenAI; protokol custom |
| Stack terkunci: Go + Fiber, SQLite, single binary + docker | technical | Interview Q2 | Menambah service infra baru (Redis, Postgres, message queue) untuk saat ini; arsitektur yang butuh proses/daemon terpisah |
| Auth admin memakai Auth0 plan free tier | budget / technical | Interview Q2 | Fitur Auth0 berbayar; pindah ke identity provider berbayar lain |
| Semua dependency harus open-source dan gratis | budget | Interview Q2 | Library berlisensi komersial atau layanan berbayar tambahan |
| Provider hanya yang OpenAI-compatible custom | technical | Brief + interview Q2 | Adaptor provider native non-OpenAI (Anthropic native, Gemini native) |
| Satu maintainer, 10 jam/minggu | organizational | Interview Q3 | Desain yang butuh tim ops, on-call, atau pemeliharaan rutin manual (bertabrakan dengan Q6 "chore-load") |

## Requirements (untuk dijadikan quality scenarios)

Belum angka — wajib diukur di `arch-define-quality-attributes` sebelum desain dipilih.

- Key provider asli tidak boleh terlihat oleh client maupun tertulis di log (Q6).
- Tidak ada akses tanpa apikey Goga yang valid (Q6).
- Request yang gagal harus memberi error jelas ke client dan tercatat; tidak boleh hilang diam-diam (Q6).
- Rotasi key, pembersihan log, dan pemeliharaan lain berjalan terotomasi tanpa langkah manual (Q6).
- "Handal, performa tinggi, hemat resource" (brief) — angka ada di `quality-attributes.md`.
- Rotasi connection hanya dipicu error per request (401/429/5xx/timeout), tanpa jadwal/kuota prober (keputusan pemilik 2026-12-20).

## Assumptions

| Assumption | If false, what changes | How to confirm |
|---|---|---|
| Pemilik repo satu-satunya decider; tidak ada reviewer yang bisa menolak | Butuh gate review tambahan; desain harus disetujui pihak lain | Tanya pemilik saat interview lanjutan (Q4 dijawab "solo") |
| Volume trafik dan log cukup untuk satu file SQLite tanpa tuning eksternal (retensi 1 hari membatasi ukuran log) | SQLite jadi bottleneck; butuh Postgres/Redis yang saat ini dilarang — desain storage berubah total | Ukur RPS puncak di deployment pertama; penghapusan harian harus dibatch agar WAL tidak membengkak |
| Request client bisa dilayani paralel dengan banyak streaming SSE sekaligus di satu proses | Perlu pembatasan concurrency atau arsitektur proses lain | Benchmark 1 binary dengan streaming bersamaan setelah slice pertama jalan |
| ~~Provider di belakang dapat dirotasi hanya berdasar error per request (401/429/5xx) tanpa health-check berkala~~ **Dikonfirmasi 2026-12-20**: error-only, tanpa prober/health-check berkala | — (sudah dikonfirmasi pemilik, bukan asumsi lagi) | — |

## Open questions

| Question | Who can answer | Blocks which unit |
|---|---|---|
| ~~Berapa target overhead latency gateway (mis. p99 tambahan ms) dan RPS/concurrent-stream yang harus ditangani?~~ **Terjawab 2026-12-20**: lihat `quality-attributes.md` (p99 ≤ 50 ms, median ≤ 10 ms, 50 stream + 20 rps, skala ≤ 100 concurrent) | Pemilik repo | Tidak memblokir — sudah dikonfirmasi |
| ~~Berapa bulan log disimpan dan perkiraan ukuran data log?~~ **Terjawab 2026-12-20**: retensi log 1 hari (keputusan pemilik) | Pemilik repo | Tidak memblokir — angka sudah ada untuk `arch-design-data` |
| ~~Rotasi key provider dipicu otomatis oleh error (401/429/5xx) saja atau juga jadwal/kuota?~~ **Terjawab 2026-12-20**: error-only (401/429/5xx/timeout), tanpa jadwal/kuota | Pemilik repo | Tidak memblokir — angka sudah ada untuk `arch-design-interfaces` |
| Berapa budget infra US$/bulan (unknown)? | Pemilik repo | Desain deployment/sizing |
| ~~Limit Auth0 free tier (MAU) cukup untuk jumlah admin yang direncanakan?~~ **Terjawab 2026-12-20**: jumlah admin menyesuaikan kuota free tier Auth0 (MAU free tier), tidak melebihi itu | Pemilik repo | Tidak memblokir — constraint auth mengikuti free tier; jumlah admin dibatasi MAU |

## Deciders

| Name or role | What they can approve or refuse |
|---|---|
| Pemilik repo (solo) | Seluruh desain, scope, dan perubahan constraint |

Keputusan terkait: [ADR-1](decisions/ADR-1-sqlite-single-binary.md), [ADR-2](decisions/ADR-2-local-apikey-auth-auth0-admin-only.md), [ADR-3](decisions/ADR-3-error-only-connection-failover.md), [ADR-4](decisions/ADR-4-additive-contract-evolution.md), [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md).
