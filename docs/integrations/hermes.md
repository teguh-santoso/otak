# Hermes (Multi-Device)

`otak` v2 mendukung dua cara integrasi dengan Hermes sehingga seluruh perangkat berbagi **satu memori persisten**.

## Opsi A: Local-First (MCP stdio + sync)

Cocok jika ingin tetap cepat & jalan offline di tiap perangkat.

```bash
otak init                       # atau: otak join <HUB_URL> <CODE>
```

Tambahkan ke `~/.hermes/config.yaml`:

```yaml
mcp_servers:
  otak:
    command: /usr/local/bin/otak
    args: ["serve"]
    enabled: true
    timeout: 60
    env:
      OTAK_FILE: /path/ke/data.otak
```

Sinkronisasi antar perangkat lewat `otak sync --dir <folder-syncthing>` atau `otak sync --hub <HUB_URL>`.

## Opsi B: Central Hub (MCP Streamable HTTP)

Cocok untuk perangkat tipis (HP/Termux/laptop) tanpa perlu binary lokal.

1. Di server/homelab jalankan `otak hub --addr :7777`.
2. Buat kode pairing (`otak pair`) dan klaim token untuk Hermes.
3. Arahkan Hermes ke endpoint MCP Streamable HTTP:
   - URL: `http://<host>:7777/mcp`
   - Header: `Authorization: Bearer <OTAK_HUB_TOKEN>`

## Rekomendasi Alur untuk Model Kecil

1. Awal sesi: panggil `brain_context(task="...", workspace="<proyek>")` (otomatis membawa aturan inti *pinned*, instruksi workspace, `handoff` terakhir, memori relevan, pointer artifak, dan outline catatan).
2. Bila butuh membuat/mengelola ruang kerja proyek: panggil `workspace_manage(action="list"|"create", workspace="...")`.
3. Untuk menyimpan output/deliverable (kode, HTML/SVG, CSV, laporan, gambar/PDF base64): panggil `artifact_save(workspace="...", path="...", content="...", caption="...")`. Setiap pembaruan otomatis menjadi revisi baru.
4. Bila butuh membaca isi artifak atau catatan panjang: panggil `artifact_read(ref, start_line=1, end_line=80)` atau `brain_read(ref, section="outline")`.
5. Akhir sesi / pindah perangkat: panggil `brain_handoff(workspace="...", goal=..., done=..., next_step=...)`.
