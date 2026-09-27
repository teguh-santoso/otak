# otak

`data.otak` — satu file container biner untuk memori agen AI.
Manusia tidak perlu membaca isinya; model AI membacanya lewat MCP.

- **Satu file, satu otak.** Seluruh record, indeks, dan vektor berada di satu file
  `.otak` yang mudah dipindahkan antar mesin.
- **Dibuat untuk model kecil.** Validasi ketat saat menulis, ringkasan ber-template
  saat membaca — konteks tetap ramping walau modelnya lemah.
- **Satu binary Go.** `otak` membaca, menulis, menghapus, dan menyajikan file
  tersebut lewat MCP (stdio) untuk OpenClaw, Hermes, PicoClaw, ZeroClaw, dan klien
  MCP lainnya.

## Build & test

```bash
make          # vet + test + build → bin/otak
make bench    # benchmark retrieval (recall@5, MRR) pada korpus emas
make dist     # binary lintas platform → dist/
make fuzz     # fuzz codec container 20 detik
```

## Quickstart CLI

```bash
otak init                                   # buat ~/.otak/data.otak
otak add --type preferensi --title "Suka jawaban singkat" \
         --body "Respons padat tanpa basa-basi." --tag gaya
otak search "jawaban singkat"
otak briefing                               # ringkasan ≤8KB untuk konteks model
otak stats ; otak doctor ; otak compact
```

Lokasi file: `~/.otak/data.otak`, override lewat `--file` atau env `OTAK_FILE`.

## MCP

```bash
otak serve        # MCP stdio (7 tool brain_*)
```

| Tool | Fungsi |
|---|---|
| `brain_briefing` | ringkasan memori inti ≤8000 byte, panggil di awal sesi |
| `brain_search` | cari (BM25 + vektor lokal, digabung RRF) |
| `brain_get` | baca record utuh / ekstrak gambar |
| `brain_write` | tulis record baru (validasi ketat untuk model lemah) |
| `brain_update` | ubah record (supersede append-only) |
| `brain_forget` | hapus logis (tombstone) |
| `brain_status` | statistik file, embedding, peringatan |

Panduan per agen: [OpenClaw](docs/integrations/openclaw.md) ·
[Hermes](docs/integrations/hermes.md) ·
[PicoClaw](docs/integrations/picoclaw.md) ·
[ZeroClaw](docs/integrations/zeroclaw.md).

## Embedding (opsional)

`OTAK_EMBED_PROVIDER` memilih penyedia: `googleai` (API Google AI),
`ollama` (server lokal), atau `auto` (default: Google bila
`GOOGLE_AI_API_KEY`/`GEMINI_API_KEY` ada, kalau tidak Ollama).

- **Google AI**: `GOOGLE_AI_API_KEY=... otak search ...`
  (model default `gemini-embedding-001`, override via `OTAK_EMBED_MODEL`).
- **Ollama**: jika berjalan di `127.0.0.1:11434`, `otak` memakai model
  `nomic-embed-text` untuk pencarian semantik.

Tanpa keduanya, pencarian tetap jalan dengan BM25. Ganti provider:
`otak reembed` (menulis ulang semua vektor + kunci embedding file).

## Format

Spesifikasi lengkap container OTAK1: [`docs/format.md`](docs/format.md).

## Status

Semua milestone MVP selesai:

- [x] M0 — scaffolding + spesifikasi format
- [x] M1 — codec container (frame, CRC32C, append-only, fuzz)
- [x] M2 — store (CRUD, tombstone, supersede, blob, compaction, file lock)
- [x] M3 — index & search (BM25 + vektor + RRF, embedder Ollama)
- [x] M4 — MCP server (7 tool) + CLI lengkap
- [x] M5 — integrasi agen, distribusi lintas platform, benchmark
