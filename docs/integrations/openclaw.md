# OpenClaw

`otak` terdaftar sebagai MCP server stdio di `~/.openclaw/openclaw.json`
(format JSON5).

## 1. Siapkan binary & file

```bash
sudo install -m 755 dist/otak-linux-amd64 /usr/local/bin/otak
otak init                      # membuat ~/.otak/data.otak
```

## 2. Daftarkan server

Cara CLI (disarankan):

```bash
openclaw mcp add otak \
  --command /usr/local/bin/otak \
  --arg serve
openclaw mcp doctor otak --probe
```

Cara manual — tambahkan ke `~/.openclaw/openclaw.json`:

```json5
{
  mcp: {
    servers: {
      otak: {
        command: "/usr/local/bin/otak",
        args: ["serve"],
        enabled: true,
      },
    },
  },
}
```

Jika file data tidak di `~/.otak/data.otak`, tambahkan environment:

```json5
otak: {
  command: "/usr/local/bin/otak",
  args: ["serve"],
  env: { OTAK_FILE: "/path/ke/data.otak" },
}
```

OpenClaw me-reload config otomatis; jika perlu: `openclaw mcp reload`.

## 3. Verifikasi

```bash
openclaw mcp list        # entri otak ada dan enabled
openclaw mcp probe otak   # koneksi hidup, 7 tool terdaftar
```

Dari sesi agen, minta: *"panggil brain_briefing lalu rangkum"*. Tool tersedia
sebagai `brain_briefing`, `brain_search`, `brain_get`, `brain_write`,
`brain_update`, `brain_forget`, `brain_status`.
