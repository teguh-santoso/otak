# otak

**Buku catatan pribadi + memori permanen + ruang kerja untuk asisten AI — semua tersimpan dalam 1 file.**

---

## Apa itu `otak`?

Saat kamu ngobrol dengan asisten AI (seperti Hermes, Claude, atau Cursor), biasanya AI **cepat lupa** begitu kamu ganti sesi, ganti perangkat, atau memakai AI yang ukurannya lebih kecil. Di sisi lain, catatan pribadimu mungkin tercecer di banyak tempat.

**`otak` menyelesaikan masalah itu dengan cara sederhana:**

Bayangkan `otak` seperti **lemari arsip pribadi dalam satu file (`data.otak`)** yang bisa dibuka oleh:
1. **Kamu** — lewat browser (seperti aplikasi catatan Obsidian).
2. **Asisten AI kamu** — di laptop, PC, VPS, maupun HP.

### Apa saja yang bisa kamu lakukan?

- **Menulis catatan & daftar tugas** (bisa menggantikan Obsidian) — lengkap dengan catatan harian, tautan antar catatan, tag, pencarian cepat, dan grafik hubungan catatan.
- **Memberi AI "ingatan jangka panjang"** — cukup bilang *"ingat bahwa saya suka jawaban singkat"*, dan AI akan mengingatnya terus di sesi-sesi berikutnya tanpa membuang banyak ruang ingatan.
- **Menjadi ruang kerja (*workspace*) AI** — AI bisa menyimpan hasil kerjanya (laporan HTML, skrip, kode, data CSV, gambar, PDF) langsung di dalam `otak`, lengkap dengan riwayat versi kalau ingin kembali ke versi lama.
- **Backup & pindah perangkat semudah menyalin 1 file** — bahkan bisa dikunci dengan kata sandi agar aman disimpan di cloud.
- **Sinkronisasi antar perangkat** — catatan dan ingatan AI di laptop bisa ikut terbawa ke PC/server/HP.

---

## Tampilan Aplikasi (`otak ui`)

| Editor catatan (tulis & pratinjau berdampingan) | Ruang kerja & hasil kerja AI (artifak) |
|---|---|
| ![Editor Markdown Split otak v2](docs/screenshots/ui-editor.png) | ![Workspace Hermes & Artifak HTML preview](docs/screenshots/ui-artifacts.png) |

| Daftar ingatan AI & catatan lanjut kerja (handoff) | Peta hubungan antar catatan & ingatan |
|---|---|
| ![Inspector Memori AI dan Handoff](docs/screenshots/ui-memory.png) | ![Graph View otak v2](docs/screenshots/ui-graph.png) |

---

## Cara Pasang (1 Baris Perintah)

### Linux, macOS, dan Termux (Android)

```bash
curl -fsSL https://raw.githubusercontent.com/teguh-santoso/otak/main/install.sh | sh
```

### Windows (PowerShell)

```powershell
irm https://raw.githubusercontent.com/teguh-santoso/otak/main/install.ps1 | iex
```

> **Catatan:** Jika versi rilis siap pakai belum tersedia untuk perangkatmu, installer akan otomatis membangun `otak` dari source (memerlukan [Go](https://go.dev/dl/) dan `git`).

---

## Cara Pakai dalam 3 Langkah

### Langkah 1 — Buka aplikasi catatanmu

```bash
otak ui
```

Buka alamat yang muncul di browser (biasanya `http://127.0.0.1:7777`). Dari sini kamu sudah bisa membuat catatan, catatan harian, tugas, atau memindahkan catatan lama dari Obsidian.

### Langkah 2 — Hubungkan ke asisten AI (cukup 1 perintah!)

Pilih asisten AI yang kamu pakai:

```bash
otak setup hermes      # otomatis mengisi config Hermes (backup config lama dibuat otomatis)
otak setup claude      # otomatis mengisi config Claude Desktop
otak setup cursor      # otomatis mengisi config Cursor
otak setup picoclaw    # otomatis mengisi config PicoClaw
otak setup openclaw    # menampilkan perintah cepat untuk OpenClaw
otak setup zeroclaw    # menampilkan blok konfigurasi untuk ZeroClaw
```

Setelah itu, muat ulang/restart asisten AI kamu (di Hermes ketik `/reload-mcp`). **Selesai!** File data `~/.otak/data.otak` dibuat otomatis jika belum ada.

### Langkah 3 — Mulai ngobrol seperti biasa

Coba kirim kalimat ini ke asisten AI kamu:

- *"Ingat bahwa saya lebih suka penjelasan singkat dalam bahasa Indonesia."*
- *"Simpan laporan ini ke workspace proyek-a dengan nama laporan.html."*
- *"Saya mau ganti ke laptop lain, catat progres kita sampai di sini."*
- *"Lanjutkan pekerjaan kita kemarin di proyek-a."*

AI akan otomatis membaca, mencari, dan menyimpan ke `otak`.

---

## Contoh Pemakaian Sehari-hari

### 1. Pindah dari Obsidian ke `otak`
Kalau kamu sudah punya folder catatan Obsidian:
```bash
otak import-obsidian ~/Documents/FolderObsidian
```
Semua catatan, folder, tautan `[[...]]`, tag, dan lampiran ikut masuk. Ingin kembali ke folder Markdown biasa kapan saja?
```bash
otak export-obsidian ~/Documents/BackupMarkdown
```

### 2. Membuat backup & pindah ke komputer baru
Simpan semua catatan, ingatan AI, dan file dalam 1 file backup:
```bash
otak backup ~/otak-backup.otakbak
```
Ingin dikunci dengan kata sandi?
```bash
otak backup ~/otak-backup.otakbak --passphrase "kata-sandi-rahasia"
```
Di komputer baru, pulihkan dengan:
```bash
otak restore ~/otak-backup.otakbak --as-new-device
```

### 3. Menyambungkan banyak perangkat (laptop, PC, server)
Ada dua cara mudah:

- **Tanpa server (paling simpel)** — arahkan ke folder bersama seperti Syncthing atau Google Drive:
  ```bash
  otak sync --dir ~/Syncthing/otak-sync
  ```
- **Pakai server sendiri** — jalankan di VPS/komputer rumah:
  ```bash
  otak hub --addr :7777
  otak pair                        # mendapatkan kode pairing 10 menit
  # Di perangkat baru:
  otak join http://ALAMAT_SERVER:7777 KODE_PAIRING
  ```

---

## Kamus Singkat (Versi Awam)

| Istilah | Artinya dengan bahasa sederhana |
|---|---|
| **Vault (`data.otak`)** | Satu file utama tempat seluruh catatan, file, dan ingatan AI disimpan. |
| **Catatan** | Dokumen bebas yang kamu tulis (seperti di Obsidian atau Google Docs versi sederhana). |
| **Memori** | Fakta pendek yang sengaja diingat AI agar tidak lupa (misalnya preferensi, keputusan, atau aturan penting). |
| **Workspace** | Folder/ruang proyek terpisah (contoh: `kerja`, `belajar`, `riset`) agar tidak tercampur. |
| **Artifak** | Hasil kerja yang disimpan di dalam workspace — bisa kode, halaman HTML, gambar, PDF, CSV, atau laporan. |
| **Handoff** | "Catatan estafet" saat berhenti bekerja, supaya AI di perangkat lain tahu harus lanjut dari mana. |
| **Backup (`.otakbak`)** | Salinan aman seluruh isi `otak` dalam 1 file untuk berjaga-jaga atau pindah laptop. |

---

## Panduan per Asisten AI

- [Hermes](docs/integrations/hermes.md)
- [OpenClaw](docs/integrations/openclaw.md)
- [PicoClaw](docs/integrations/picoclaw.md)
- [ZeroClaw](docs/integrations/zeroclaw.md)

---

<details>
<summary><strong>Untuk Pengguna Teknis (Daftar Perintah CLI, MCP Tools, Embedding, Build)</strong></summary>

### Daftar Tool MCP (12 tool flat + Resources & Prompts)

Server MCP aktif via `otak serve` (stdio) atau `/mcp` (Streamable HTTP di `otak hub`).

| Tool | Fungsi |
|---|---|
| `brain_context` | Paket konteks L0–L3 sesuai `task`, `workspace`, dan `budget_tokens` (hemat token untuk model kecil) |
| `brain_search` | Pencarian hybrid di memori, catatan, dan artifak (FTS5 + stemmer ID/EN + fuzzy + vektor `int8`) |
| `brain_read` | Baca memori atomik, outline catatan, section tertentu, atau lampiran |
| `brain_write` | Simpan memori atomik (auto-normalize, smart dedup & conflict check) |
| `brain_update` | Perbarui memori atomik (append-only lineage) |
| `brain_forget` | Hapus logis (tombstone aman sinkronisasi multi-device) |
| `brain_handoff` | Simpan/baca checkpoint sesi kerja per workspace |
| `note_write` | Buat/ganti/append catatan Markdown panjang dalam workspace |
| `workspace_manage` | Kelola workspace proyek (`list`, `create`, `info`, instruksi per proyek) |
| `artifact_save` | Simpan/perbarui artifak berversi (teks/kode/HTML/SVG/JSON/CSV atau biner base64) |
| `artifact_read` | Baca artifak dengan slice baris (`start_line`/`end_line`) |
| `brain_status` | Kesehatan vault, jumlah item, konflik sync, `device_id`, dan provider embedding |

Resources: `otak://workspaces`, `otak://briefing`, `otak://daily/today`, `otak://status`.
Prompts: `session_start`, `distill_note_to_memory`.

### Perintah CLI Lengkap

- **Setup & UI:** `setup`, `ui`, `init`, `stats`, `doctor`
- **Workspace & Artifak:** `workspace list|create|info|export|import`, `artifact list|save|get|versions|restore|rm`
- **Catatan:** `note new|read|append`, `daily`, `tasks`
- **Memori AI:** `serve`, `context`, `briefing`, `handoff`, `add`, `search`, `list`, `get`, `update`, `forget`, `reembed`
- **Sinkronisasi & Hub:** `hub`, `sync --dir|--hub`, `pair`, `join`, `conflicts`
- **Backup & Migrasi:** `backup`, `verify`, `restore`, `export`, `import`, `import-obsidian`, `export-obsidian`, `migrate`, `compact`

### Embedding Semantik (Opsional)

Tanpa pengaturan tambahan, pencarian sudah berjalan baik dengan SQLite FTS5 + stemmer ID/EN + fuzzy matching. Jika ingin pencarian berbasis makna (semantik), atur `OTAK_EMBED_PROVIDER` (`hub`, `openai`, `googleai`, `ollama`, atau `auto`):

- **Ollama lokal:** otomatis terdeteksi di `127.0.0.1:11434`.
- **Google AI:** set `GOOGLE_AI_API_KEY` atau `GEMINI_API_KEY`.
- **OpenAI-compatible (LM Studio, llama.cpp, vLLM, dll.):** set `OTAK_OPENAI_BASE`, `OTAK_OPENAI_API_KEY`, `OTAK_EMBED_MODEL`.
- **Remote `otak hub`:** set `OTAK_HUB_URL` dan `OTAK_HUB_TOKEN`.

### Build dari Source

```bash
make          # vet + test + build → bin/otak
make bench    # benchmark retrieval (recall@5, MRR, token budget)
make dist     # build lintas platform → dist/
```

</details>
