# Menghubungkan `otak` ke Hermes

Paling mudah cukup **2 langkah**:

## 1. Pasang `otak` (jika belum)

- **Linux / macOS / Termux:**
  ```bash
  curl -fsSL https://raw.githubusercontent.com/teguh-santoso/otak/main/install.sh | sh
  ```
- **Windows (PowerShell):**
  ```powershell
  irm https://raw.githubusercontent.com/teguh-santoso/otak/main/install.ps1 | iex
  ```

## 2. Jalankan setup otomatis

```bash
otak setup hermes
```

Perintah ini akan:
1. Membuat file data `~/.otak/data.otak` (jika belum ada).
2. Mem-backup `~/.hermes/config.yaml` lama ke `~/.hermes/config.yaml.bak`.
3. Menambahkan konfigurasi `mcp_servers.otak` dengan aman tanpa mengubah pengaturan lain.

Setelah itu, di chat Hermes ketik:

```text
/reload-mcp
```

Untuk mencoba, kirim pesan ke Hermes: *"panggil brain_context lalu jelaskan apa yang kamu ingat."*

---

## Opsi Lain: Memakai Satu Server untuk Banyak Perangkat (Central Hub)

Jika kamu punya VPS/komputer rumah dan ingin Hermes di HP/laptop lain terhubung tanpa memasang binary lokal:

1. Di server jalankan: `otak hub --addr :7777`
2. Buat kode akses: `otak pair`
3. Klaim token di perangkat lain atau arahkan Hermes ke endpoint HTTP:
   - URL: `http://<alamat-server>:7777/mcp`
   - Header: `Authorization: Bearer <TOKEN>`

---

## Alur Singkat agar Model Kecil Lebih Pintar

1. **Awal sesi:** panggil `brain_context(task="...", workspace="<proyek>")`.
2. **Simpan hasil kerja:** panggil `artifact_save(workspace="...", path="...", content="...", caption="...")`.
3. **Baca sebagian file/catatan panjang:** panggil `artifact_read(ref, start_line=1, end_line=80)` atau `brain_read(ref, section="outline")`.
4. **Selesai / mau pindah perangkat:** panggil `brain_handoff(workspace="...", goal=..., done=..., next_step=...)`.
