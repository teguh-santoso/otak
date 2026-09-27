# Hermes

`otak` terdaftar sebagai MCP server stdio di `~/.hermes/config.yaml`
(YAML) pada blok `mcp_servers`.

## 1. Siapkan binary & file

```bash
sudo install -m 755 dist/otak-linux-amd64 /usr/local/bin/otak
otak init                      # membuat ~/.otak/data.otak
```

## 2. Daftarkan server

Tambahkan ke `~/.hermes/config.yaml`:

```yaml
mcp_servers:
  otak:
    command: /usr/local/bin/otak
    args: ["serve"]
    enabled: true
    timeout: 60
```

Jika file data tidak di `~/.otak/data.otak`:

```yaml
    env:
      OTAK_FILE: /path/ke/data.otak
```

Nilai env mendukung referensi `${VAR}` / `${env:VAR}`.

Muat ulang server MCP dari sesi chat: `/reload-mcp`.

## 3. Verifikasi

Hermes mem-probe server saat pertama terhubung dan menampilkan checklist tool
— pastikan ketujuh tool `brain_*` tercentang. Alternatif dari CLI:

```bash
hermes config get mcp_servers.otak
```

Dari sesi chat: *"panggil brain_briefing lalu rangkum"*.
