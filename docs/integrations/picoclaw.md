# PicoClaw

`otak` terdaftar sebagai MCP server stdio di `~/.picoclaw/config.json`
pada blok `tools.mcp.servers`.

## 1. Siapkan binary & file

```bash
sudo install -m 755 dist/otak-linux-amd64 /usr/local/bin/otak
otak init                      # membuat ~/.otak/data.otak
```

## 2. Daftarkan server

Cara CLI (disarankan, menulis config secara atomik):

```bash
picoclaw mcp add otak -- /usr/local/bin/otak serve
picoclaw mcp test otak
```

Dengan lokasi file khusus:

```bash
picoclaw mcp add otak --env OTAK_FILE=/path/ke/data.otak -- /usr/local/bin/otak serve
```

Cara manual — `picoclaw mcp edit` lalu tambahkan:

```json
{
  "tools": {
    "mcp": {
      "enabled": true,
      "servers": {
        "otak": {
          "enabled": true,
          "type": "stdio",
          "command": "/usr/local/bin/otak",
          "args": ["serve"]
        }
      }
    }
  }
}
```

## 3. Verifikasi

```bash
picoclaw mcp list          # otak muncul, status ok
picoclaw mcp show otak     # daftar 7 tool brain_*
```

Catatan: teks hasil tool dipangkas ke `tools.mcp.max_inline_text_chars`
(karakter Unicode, default 16384). Output briefing `otak` jauh di bawah batas
itu (cap 8000 byte), jadi tidak akan dipindah ke artifact file.
