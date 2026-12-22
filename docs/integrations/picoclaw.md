# Menghubungkan `otak` ke PicoClaw

1. Pasang `otak` (lihat perintah 1 baris di [README](../../README.md#cara-pasang-1-baris-perintah)).
2. Daftarkan otomatis ke `~/.picoclaw/config.json`:

```bash
otak setup picoclaw
```

(Atau lewat CLI PicoClaw: `picoclaw mcp add otak -- otak serve`.)

Restart PicoClaw, lalu coba minta agen: *"panggil brain_context lalu rangkum."*
