# otak v2

**Pengganti Obsidian & memori persisten AI lintas perangkat — dalam satu binary Go dan satu file `data.otak`.**

- **Workspace Hermes & Artifak (`otak workspace` / `otak artifact`).** Ruang kerja proyek terpisah yang menyimpan artifak berversi (kode, HTML/SVG dengan *sandboxed preview*, JSON/CSV, laporan, maupun file biner dedup SHA-256), lengkap dengan riwayat revisi, slice baris hemat token untuk model kecil, serta ekspor folder/ZIP.
- **Pengganti Obsidian (`otak ui`).** Catatan Markdown panjang, folder virtual, `[[wikilinks]]`, backlinks, daily notes, task checklist, lampiran (dedup SHA-256), Graph View, Quick Switcher (`Ctrl+K`), dan Web UI / PWA yang di-embed langsung ke binary Go (tanpa Electron).
- **Satu Memori Persisten Lintas Device.** Hermes (atau agen MCP lain) di laptop, PC, VPS, dan HP bisa berbagi satu memori & artifak yang sama lewat **segmen delta E2EE** (`otak sync --dir` untuk Syncthing/Drive/NAS) atau **server pusat** (`otak hub` + `otak pair`/`join` + sinkronisasi blob biner + MCP Streamable HTTP).
- **Backup & Migrasi Sangat Mudah.** Satu file `data.otak` (pure-Go SQLite, nol CGO), snapshot online `.otakbak` terverifikasi & terenkripsi opsional (Argon2id + XChaCha20-Poly1305), serta `otak import-obsidian` / `otak export-obsidian` tanpa *lock-in*.
- **Dibuat untuk Model Konteks / Parameter Kecil.** Piramida pengetahuan L0–L3 (`brain_context` berbudget token, outline/section reader `brain_read`, pointer artifak + line-slice `artifact_read`, smart dedup & conflict check, auto-normalize write, stemming ID/EN + fuzzy typo fallback, `brain_handoff`, MCP Resources & Prompts).

## Tangkapan Layar (`otak ui`)

### Editor Markdown Split, Backlinks & Riwayat Revisi
Catatan Markdown penuh dengan `[[wikilinks]]`, `#tags`, checklist, Outline, Backlinks, riwayat revisi (`Pulih`), dan panel *Ekstrak ke Memori AI*.

![Editor Markdown Split otak v2](docs/screenshots/ui-editor.png)

### Workspace Hermes & Artifak Berversi
Simpan dan pratinjau artifak per workspace (kode, laporan HTML/SVG *sandboxed*, JSON/CSV, dan file biner), lengkap dengan download mentah & ekspor `ZIP`.

![Workspace Hermes & Artifak HTML preview](docs/screenshots/ui-artifacts.png)

### Inspector Memori AI & Handoff
Pantau `HANDOFF` sesi lintas perangkat dan memori atomik *pinned* yang diprioritaskan ke konteks model kecil.

![Inspector Memori AI dan Handoff](docs/screenshots/ui-memory.png)

### Graph View
Visualisasi relasi antar catatan (ungu), artifak (oranye), dan memori AI (hijau).

![Graph View otak v2](docs/screenshots/ui-graph.png)

## Build & test

```bash
make          # vet + test + build → bin/otak
make bench    # benchmark retrieval (recall@5, MRR, token budget)
make dist     # binary lintas platform → dist/
```

## Quickstart

```bash
# 1. Buat vault baru (atau impor vault Obsidian yang sudah ada!)
otak init
otak import-obsidian ~/Documents/MyObsidian

# 2. Buat workspace proyek & simpan artifak berversi untuk Hermes
otak workspace create hermes-app --name "Hermes App" --instructions "Simpan laporan & skrip di sini"
otak artifact save src/report.html --ws hermes-app --from ./report.html --caption "Laporan evaluasi"
otak artifact get src/report.html --ws hermes-app --lines 1:40
otak workspace export hermes-app ./output

# 3. Buka Web UI / PWA pengganti Obsidian + Workspace Artifak
otak ui                              # http://127.0.0.1:7777

# 4. Simpan memori atomik & ambil konteks hemat token
otak add --type preferensi --pin --entity user \
         --title "Suka jawaban singkat" --body "Respons padat tanpa basa-basi."
otak context "bagaimana arsitektur otak" --ws hermes-app --budget 1200
otak daily                           # buka/buat catatan harian hari ini
otak tasks                           # checklist lintas catatan

# 5. Backup & migrasi perangkat
otak backup ~/otak-backup.otakbak --passphrase "..."
otak verify ~/otak-backup.otakbak --passphrase "..."
otak restore ~/otak-backup.otakbak --as-new-device --passphrase "..."
otak export-obsidian ~/otak-markdown # ekspor balik ke folder Obsidian kapan saja
otak migrate ~/.otak/old-otak1.otak  # migrasi dari format v1 OTAK1

# 6. Sinkronisasi multi-device
# Opsi A — Tanpa server (Syncthing / Google Drive / folder bersama)
otak sync --dir ~/Syncthing/otak-sync --passphrase "..."

# Opsi B — Server pusat (VPS / homelab / Tailscale)
otak hub --addr :7777                # Sync API + blob sync + MCP HTTP + Web UI + remote embedder
otak pair                            # cetak kode pairing 10 menit
otak join http://host:7777 <CODE>    # di perangkat baru
```

Lokasi file default: `~/.otak/data.otak` (override lewat `--file` atau env `OTAK_FILE`).

## MCP v2 (`otak serve` stdio atau `/mcp` HTTP di `otak hub`)

12 tool flat yang ramah model kecil + Resources (`otak://workspaces`, `otak://briefing`, `otak://daily/today`, `otak://status`) + Prompts (`session_start`, `distill_note_to_memory`):

| Tool | Fungsi |
|---|---|
| `brain_context` | Paket konteks L0–L3 siap pakai sesuai `task`, `workspace`, & `budget_tokens` |
| `brain_search` | Cari hybrid di memori, catatan, dan artifak (FTS5 + stemmer ID/EN + fuzzy + vektor int8) |
| `brain_read` | Baca atom, outline catatan, section heading tertentu, atau lampiran |
| `brain_write` | Simpan memori atomik (auto-normalize, smart dedup & conflict check) |
| `brain_update` | Perbarui memori atomik (append-only lineage) |
| `brain_forget` | Hapus logis (tombstone aman multi-device) |
| `brain_handoff` | Simpan/baca checkpoint sesi kerja per workspace lintas perangkat |
| `note_write` | Buat/ganti/append catatan Markdown panjang dalam workspace (termasuk daily note) |
| `workspace_manage` | Kelola workspace proyek Hermes (`list`, `create`, `info`, instruksi per proyek) |
| `artifact_save` | Simpan/perbarui artifak berversi (teks/kode/HTML/SVG/JSON/CSV atau biner base64) |
| `artifact_read` | Baca artifak dengan slice baris (`start_line`/`end_line`) agar hemat token |
| `brain_status` | Kesehatan vault, jumlah workspace/artifak, konflik sync, `device_id`, dan provider embedding |

Panduan agen: [Hermes](docs/integrations/hermes.md) ·
[OpenClaw](docs/integrations/openclaw.md) ·
[PicoClaw](docs/integrations/picoclaw.md) ·
[ZeroClaw](docs/integrations/zeroclaw.md).

## Embedding (Opsional)

`OTAK_EMBED_PROVIDER`: `hub`, `openai`, `googleai`, `ollama`, atau `auto` (default).
- **Hub remote:** `OTAK_HUB_URL` + `OTAK_HUB_TOKEN` (cocok untuk device tipis/HP)
- **OpenAI-compatible:** `OTAK_OPENAI_BASE` + `OTAK_OPENAI_API_KEY` + `OTAK_EMBED_MODEL` (LM Studio, llama.cpp, vLLM, OpenAI, dll.)
- **Google AI:** `GOOGLE_AI_API_KEY` / `GEMINI_API_KEY`
- **Ollama lokal:** otomatis terdeteksi di `127.0.0.1:11434`

Vektor disimpan dalam format terkuantisasi **`int8`** (4× lebih hemat ukuran file). Tanpa provider vektor, pencarian tetap kuat menggunakan **SQLite FTS5 + stemmer Bahasa Indonesia/Inggris + fuzzy typo fallback**.
