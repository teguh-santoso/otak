# Menghubungkan `otak` ke ZeroClaw

1. Pasang `otak` (lihat perintah 1 baris di [README](../../README.md#cara-pasang-1-baris-perintah)).
2. Cetak blok konfigurasi TOML yang sesuai dengan lokasi binary di komputermu:

```bash
otak setup zeroclaw
```

Salin blok tersebut ke konfigurasi ZeroClaw Anda (ganti `<nama_agen>` dengan alias agen yang dipakai), lalu restart sesi ZeroClaw agar tool `otak__*` aktif.

Untuk mencoba, minta agen: *"panggil otak__brain_context lalu rangkum."*
