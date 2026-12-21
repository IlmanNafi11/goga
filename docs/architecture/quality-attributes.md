# Quality attributes — Goga

Angka bertanda **[target, belum terukur]** adalah target yang akan dipegang desainnya. Dikonfirmasi pemilik repo pada 2026-12-20; belum diverifikasi dengan pengukuran (belum ada build). Skenario pertama dijadwalkan masuk `docs/architecture/reviews/` pada review pertama, atau otomatis di `scripts/arch-check.sh` bila benchmark-nya stabil di CI.

## Ranking (keputusan: urutan ini yang menang saat bertabrakan)

| Rank | Attribute | Scenario (ringkas) | Why this rank | Cost of missing it |
|---|---|---|---|---|
| 1 | Latency (overhead proxy) | p99 overhead ≤ 50 ms, streaming tidak dibuffer | Goal #1 user: endpoint stabil & cepat bagi client coding; provider yang lambat bukan salah Goga, tapi Goga lambat selalu salah Goga | Client timeout, pengalaman agent coding rusak permanen |
| 2 | Reliability (failover + visibility) | key/provider mati → retry transparan; semua gagal → error jelas + terlog | Q6: request tidak boleh hilang diam-diam | Client mengira model error padahal key habis; support load |
| 3 | Security | 0 key provider di log/response; unauth 100% ditolak | Q6: kebocoran key = kebocoran uang, tidak bisa di-rollback | Kerugian finansial langsung, key harus dirotasi semua |
| 4 | Resource efficiency | 1 binary, RSS ≤ 256 MB pada beban penuh | Brief: hemat resource tanpa mengorbankan performance; budget infra unknown | Biaya hosting naik; bertentangan dengan constraint stack |
| 5 | Maintainability | 0 langkah operasi manual rutin | Q3: 1 orang × 10 jam/minggu; Q6: chore-load tidak diterima | Gateway ditinggal mati; rotasi key manual terlewat |

## Skenario (enam bagian)

### 1. Latency — overhead proxy

| Part | Value |
|---|---|
| Source | 50 client coding concurrent via HTTPS (opencode / claude code / codex) |
| Stimulus | Campuran 50 SSE stream paralel + 20 rps completion non-stream |
| Artifact | Path proxy Goga: auth apikey → pilih key provider → forward |
| Environment | Normal, provider mock dengan latency stabil; 1 vCPU / 1 GB container |
| Response | Overhead Goga (total − provider-only) p99 ≤ 50 ms, median ≤ 10 ms **[target, belum terukur]**; byte streaming mengalir sejak first byte, tanpa buffer penuh |
| Measure | Benchmark k6/vegeta lokal sebelum rilis, diulang di CI tiap rilis; selisih dibanding panggilan provider langsung |

### 2. Reliability — failover dan visibility

| Part | Value |
|---|---|
| Source | Provider upstream via Goga |
| Stimulus | Key aktif mengembalikan 401/429/5xx atau timeout (satu-satunya pemicu rotasi connection; tanpa jadwal/kuota prober); juga crash process di tengah request |
| Artifact | Provider pool + request handler + log writer |
| Environment | Normal operation; SQLite WAL aktif |
| Response | Retry ke key/provider berikutnya transparan (maks 3 percobaan, hanya sebelum first byte diteruskan; failover ≤ 2 s tambahan p95 **[target, belum terukur]**); semua key gagal → error berformat OpenAI + baris log status; log request yang sudah selesai tidak hilang saat restart |
| Measure | Integration test dengan provider stub per kode error; test kill -9 saat load kecil memastikan log selesai tidak hilang |

### 3. Security — key dan akses

| Part | Value |
|---|---|
| Source | Client dengan apikey Goga; penyerang tanpa/tidak-valid apikey |
| Stimulus | Mencoba membaca key provider dari response, error, header, log; request tanpa apikey |
| Artifact | Proxy layer, logging, auth middleware |
| Environment | Normal + percobaan abuse (header palsu, path traversal) |
| Response | Key provider tidak pernah muncul di response/error/log (0 kemunculan, diuji); apikey Goga disimpan hashed; request tanpa apikey valid ditolak 100% dengan 401, p99 ≤ 20 ms **[target, belum terukur]** |
| Measure | Test asersi pola key (`sk-`, pola key provider) terhadap semua log + response; security review sebelum rilis |

### 4. Resource efficiency — hemat tanpa mengorbankan performance

| Part | Value |
|---|---|
| Source | Proses Goga pada beban skenario 1 |
| Stimulus | Beban penuh 50 stream + 20 rps, sustained 10 menit; idle 1 jam |
| Artifact | Single binary + SQLite |
| Environment | Container 1 vCPU / 1 GB, tanpa service pendamping |
| Response | RSS ≤ 256 MB pada beban penuh, ≤ 64 MB idle **[target, belum terukur]**; tidak ada pertumbuhan memori tanpa batas (streams + log buffer dibatasi) |
| Measure | Benchmark memori/CPU dari test beban yang sama dengan skenario 1; grafik RSS selama 10 menit |

### 5. Maintainability — tanpa rutinitas manual

| Part | Value |
|---|---|
| Source | Pemilik solo, 10 jam/minggu |
| Stimulus | Operasi normal berjalan berhari-hari tanpa sentuhan; log bertambah tiap request |
| Artifact | Log retention, rotasi key, deployment |
| Environment | Produksi tunggal, docker atau binary |
| Response | Pembersihan log otomatis (retensi 1 hari, keputusan pemilik 2026-12-20 **[target, belum terukur]**); key non-aktif/expired ditolak otomatis; tidak ada cron/langkah manual dalam runbook |
| Measure | Review checklist: tiap fitur baru tidak menambah langkah manual; fitness test untuk retention bila bisa diotomasi |

## Trade-off points (lean dan harganya)

| Tension | Lean ke | Cost yang diterima |
|---|---|---|
| Observability vs throughput | Log ditulis async batch (SQLite WAL), bukan per-request synchronous | Log beberapa ratus ms terakhir bisa hilang saat crash; error ke client TIDAK boleh ikut hilang (rank 2 lebih tinggi dari kelengkapan log) |
| Latency vs reliability | Retry transparan sebelum first byte | p99 latency naik saat provider tidak sehat; streaming yang sudah mulai tidak di-retry (tak mungkin tanpa buffer penuh yang dilarang rank 1) |
| Resource vs simplicity | Cache key/provider di memori, invalidate saat admin UI mengubah | Kompleksitas kecil invalidasi cache; tanpa cache tiap request tambah query SQLite |
| Security vs delivery speed | apikey Goga disimpan hashed, tidak bisa ditampilkan ulang | UX: user hanya melihat key sekali saat dibuat |
| Flexibility vs simplicity | Hanya provider OpenAI-compatible custom, tanpa sistem plugin | Provider non-OpenAI butuh rewrite — sudah dikunci constraint |

## Check angka terhadap constraint

- Overhead 50 ms ≫ network floor (single-region RTT ke provider biasanya ≥ 10 ms); 10 ms median realistis untuk proxy Go tanpa buffer.
- Tidak ada target availability % — single instance, restart = downtime detik; client coding retry sendiri. Naikkan hanya jika pemilik menuntut SLA.
- Resource efficiency diukur (RSS), bukan $ — budget infra unknown; angka $ ditulis unknown di constraints.md.
- Skala tanpa growth rate: asumsi trafik pribadi/tim kecil (≤ 100 concurrent); jika public-facing, rank dan skenario di-review ulang.

Keputusan terkait: [ADR-3](decisions/ADR-3-error-only-connection-failover.md) (failover error-only), [ADR-5](decisions/ADR-5-async-request-log-1-day-retention.md) (log async, lag ≤ 250 ms).
