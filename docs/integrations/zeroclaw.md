# ZeroClaw

`otak` didaftarkan di config TOML ZeroClaw (`[[mcp.servers]]`) dan harus
**diberikan** ke agen lewat `mcp_bundles` — tanpa bundle, agen tidak melihat
tool MCP sama sekali (secure by default).

## 1. Siapkan binary & file

```bash
sudo install -m 755 dist/otak-linux-amd64 /usr/local/bin/otak
otak init                      # membuat ~/.otak/data.otak
```

## 2. Daftarkan server + bundle

```toml
[[mcp.servers]]
name = "otak"
transport = "stdio"
command = "/usr/local/bin/otak"
args = ["serve"]

[mcp_bundles.memory]
servers = ["otak"]

[agents.<alias>]
mcp_bundles = ["memory"]
```

Ganti `<alias>` dengan alias agen Anda (mis. `agents.zeroclaw`). Atau lewat
CLI:

```bash
zeroclaw config set mcp.servers.otak.command /usr/local/bin/otak
zeroclaw config set 'mcp.servers.otak.args' '["serve"]'
```

(lalu daftarkan `mcp_bundles` dan `agents.<alias>.mcp_bundles` sesuai
referensi config Anda).

## 3. Verifikasi & restart

Perubahan bundle hanya berlaku setelah **sesi diakhiri dan dijalankan ulang** —
resolver MCP saat konstruksi sesi, bukan saat edit config.

Setelah restart, tool muncul ternamaspace:

```
otak__brain_briefing
otak__brain_search
otak__brain_get
otak__brain_write
otak__brain_update
otak__brain_forget
otak__brain_status
```

Minta agen: *"panggil otak__brain_briefing lalu rangkum"*.
