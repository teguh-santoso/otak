# Menghubungkan `otak` ke OpenClaw

1. Pasang `otak` (lihat perintah 1 baris di [README](../../README.md#cara-pasang-1-baris-perintah)).
2. Jalankan helper setup untuk mendapatkan perintah yang pas dengan lokasi binary di komputermu:

```bash
otak setup openclaw
```

Atau langsung lewat CLI OpenClaw:

```bash
openclaw mcp add otak --command otak --arg serve
openclaw mcp list
openclaw mcp probe otak
```

Jika file data tidak di `~/.otak/data.otak`, tambahkan `env: { OTAK_FILE: "/path/ke/data.otak" }` di `~/.openclaw/openclaw.json`.

Untuk mencoba, minta agen: *"panggil brain_context lalu rangkum."*
