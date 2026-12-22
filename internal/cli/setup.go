package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"otak/internal/store"
)

func cmdSetup(args []string) error {
	fs := newFlagSet("setup")
	file := addFileFlag(fs)
	dryRun := fs.Bool("dry-run", false, "tampilkan perubahan tanpa menulis file config")
	printOnly := fs.Bool("print", false, "tampilkan contoh konfigurasi saja")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}

	vaultPath, err := filepath.Abs(*file)
	if err != nil {
		vaultPath = *file
	}
	binPath := selfBinaryPath()

	// Auto-create vault so beginners never hit "file not found".
	if !*dryRun && !*printOnly {
		if _, err := os.Stat(vaultPath); os.IsNotExist(err) {
			s, err := store.Init(vaultPath)
			if err != nil {
				return err
			}
			meta := s.Meta()
			s.Close()
			fmt.Printf("[ok] Vault baru dibuat: %s (device=%s)\n", vaultPath, meta.DeviceID)
		} else {
			fmt.Printf("[ok] Vault sudah siap: %s\n", vaultPath)
		}
	}

	target := ""
	if len(pos) > 0 {
		target = strings.ToLower(strings.TrimSpace(pos[0]))
	}
	if target == "" {
		return showSetupOverview(binPath, vaultPath)
	}

	switch target {
	case "hermes":
		return setupHermes(binPath, vaultPath, *dryRun || *printOnly)
	case "picoclaw":
		return setupJSONServer(
			"PicoClaw",
			filepath.Join(homeDir(), ".picoclaw", "config.json"),
			[]string{"tools", "mcp", "servers"},
			map[string]any{
				"enabled": true,
				"type":    "stdio",
				"command": binPath,
				"args":    []string{"serve"},
				"env":     map[string]string{"OTAK_FILE": vaultPath},
			},
			*dryRun || *printOnly,
		)
	case "claude", "claude-desktop":
		return setupJSONServer(
			"Claude Desktop",
			claudeConfigPath(),
			[]string{"mcpServers"},
			map[string]any{
				"command": binPath,
				"args":    []string{"serve"},
				"env":     map[string]string{"OTAK_FILE": vaultPath},
			},
			*dryRun || *printOnly,
		)
	case "cursor":
		return setupJSONServer(
			"Cursor",
			filepath.Join(homeDir(), ".cursor", "mcp.json"),
			[]string{"mcpServers"},
			map[string]any{
				"command": binPath,
				"args":    []string{"serve"},
				"env":     map[string]string{"OTAK_FILE": vaultPath},
			},
			*dryRun || *printOnly,
		)
	case "openclaw":
		fmt.Println("Jalankan perintah ini untuk menghubungkan OpenClaw:")
		fmt.Printf("\n  openclaw mcp add otak --command %q --arg serve\n", binPath)
		fmt.Printf("\nAtau tambahkan ke ~/.openclaw/openclaw.json:\n")
		fmt.Printf("  otak: { command: %q, args: [\"serve\"], enabled: true, env: { OTAK_FILE: %q } }\n", binPath, vaultPath)
		return nil
	case "zeroclaw":
		fmt.Println("Tambahkan blok ini ke config TOML ZeroClaw Anda:")
		fmt.Printf(`
[[mcp.servers]]
name = "otak"
transport = "stdio"
command = %q
args = ["serve"]

[mcp_bundles.memory]
servers = ["otak"]

[agents.<nama_agen>]
mcp_bundles = ["memory"]
`, binPath)
		return nil
	default:
		return fmt.Errorf("klien tidak dikenal: %q (pilih: hermes, claude, cursor, picoclaw, openclaw, zeroclaw)", target)
	}
}

func showSetupOverview(binPath, vaultPath string) error {
	fmt.Println("")
	fmt.Println("Pilih asisten AI yang ingin dihubungkan:")
	fmt.Println("  otak setup hermes          otomatis isi ~/.hermes/config.yaml")
	fmt.Println("  otak setup claude          otomatis isi config Claude Desktop")
	fmt.Println("  otak setup cursor          otomatis isi ~/.cursor/mcp.json")
	fmt.Println("  otak setup picoclaw        otomatis isi ~/.picoclaw/config.json")
	fmt.Println("  otak setup openclaw        tampilkan perintah setup OpenClaw")
	fmt.Println("  otak setup zeroclaw        tampilkan blok TOML ZeroClaw")
	fmt.Println("")
	fmt.Printf("Binary : %s\n", binPath)
	fmt.Printf("Vault  : %s\n", vaultPath)
	fmt.Println("Aplikasi catatan browser: otak ui")
	return nil
}

func setupHermes(binPath, vaultPath string, dryRun bool) error {
	cfgPath := filepath.Join(homeDir(), ".hermes", "config.yaml")
	return SetupHermesConfig(cfgPath, binPath, vaultPath, dryRun)
}

// SetupHermesConfig safely inserts or updates the mcp_servers.otak block inside
// a Hermes config.yaml file, creating a .bak copy before modifying existing data.
func SetupHermesConfig(cfgPath, binPath, vaultPath string, dryRun bool) error {
	entry := fmt.Sprintf("  otak:\n    command: %q\n    args: [\"serve\"]\n    enabled: true\n    timeout: 60\n    env:\n      OTAK_FILE: %q\n", binPath, vaultPath)

	existingBytes, err := os.ReadFile(cfgPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := strings.ReplaceAll(string(existingBytes), "\r\n", "\n")
	updated := upsertHermesYAML(content, entry)

	if dryRun {
		fmt.Printf("--- %s (preview) ---\n%s", cfgPath, updated)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return err
	}
	if len(existingBytes) > 0 {
		bak := cfgPath + ".bak"
		_ = os.WriteFile(bak, existingBytes, 0o600)
		fmt.Printf("[ok] Backup config lama disimpan: %s\n", bak)
	}
	if err := os.WriteFile(cfgPath, []byte(updated), 0o600); err != nil {
		return err
	}
	fmt.Printf("[ok] otak berhasil didaftarkan di %s\n", cfgPath)
	fmt.Println("Langkah terakhir: di chat Hermes ketik `/reload-mcp` (atau restart Hermes).")
	fmt.Println("Coba tanya Hermes: \"panggil brain_context lalu kenali siapa saya\"")
	return nil
}

// upsertHermesYAML inserts or replaces the mcp_servers.otak section while
// preserving all other keys and comments verbatim.
func upsertHermesYAML(content, otakEntry string) string {
	if strings.TrimSpace(content) == "" {
		return "mcp_servers:\n" + otakEntry
	}
	lines := strings.Split(content, "\n")
	mcpIdx := -1
	mcpEnd := len(lines)
	for i, line := range lines {
		if strings.HasPrefix(line, "mcp_servers:") {
			mcpIdx = i
			for j := i + 1; j < len(lines); j++ {
				t := strings.TrimSpace(lines[j])
				if t == "" || strings.HasPrefix(t, "#") {
					continue
				}
				if !strings.HasPrefix(lines[j], " ") && !strings.HasPrefix(lines[j], "\t") {
					mcpEnd = j
					break
				}
			}
			break
		}
	}
	if mcpIdx < 0 {
		sep := "\n"
		if strings.HasSuffix(content, "\n") {
			sep = ""
		}
		return content + sep + "\nmcp_servers:\n" + otakEntry
	}

	// Find existing `  otak:` block within mcp_servers.
	otakStart, otakEnd := -1, -1
	for i := mcpIdx + 1; i < mcpEnd; i++ {
		trimmed := strings.TrimSpace(lines[i])
		indent := len(lines[i]) - len(strings.TrimLeft(lines[i], " "))
		if trimmed == "otak:" && indent >= 1 && indent <= 4 {
			otakStart = i
			otakEnd = mcpEnd
			for j := i + 1; j < mcpEnd; j++ {
				tj := strings.TrimSpace(lines[j])
				if tj == "" || strings.HasPrefix(tj, "#") {
					continue
				}
				indJ := len(lines[j]) - len(strings.TrimLeft(lines[j], " "))
				if indJ <= indent {
					otakEnd = j
					break
				}
			}
			break
		}
	}

	entryLines := strings.Split(strings.TrimRight(otakEntry, "\n"), "\n")
	var out []string
	if otakStart >= 0 {
		out = append(out, lines[:otakStart]...)
		out = append(out, entryLines...)
		out = append(out, lines[otakEnd:]...)
	} else {
		out = append(out, lines[:mcpIdx+1]...)
		out = append(out, entryLines...)
		out = append(out, lines[mcpIdx+1:]...)
	}
	res := strings.Join(out, "\n")
	if !strings.HasSuffix(res, "\n") {
		res += "\n"
	}
	return res
}

func setupJSONServer(label, cfgPath string, keyPath []string, serverObj map[string]any, dryRun bool) error {
	root := map[string]any{}
	existing, err := os.ReadFile(cfgPath)
	if err == nil && len(strings.TrimSpace(string(existing))) > 0 {
		if err := json.Unmarshal(existing, &root); err != nil {
			return fmt.Errorf("gagal membaca %s (bukan JSON valid): %w", cfgPath, err)
		}
	}
	cur := root
	for _, k := range keyPath {
		next, ok := cur[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[k] = next
		}
		cur = next
	}
	cur["otak"] = serverObj
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if dryRun {
		fmt.Printf("--- %s (preview) ---\n%s", cfgPath, string(out))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return err
	}
	if len(existing) > 0 {
		_ = os.WriteFile(cfgPath+".bak", existing, 0o600)
	}
	if err := os.WriteFile(cfgPath, out, 0o600); err != nil {
		return err
	}
	fmt.Printf("[ok] otak berhasil didaftarkan untuk %s di %s\n", label, cfgPath)
	fmt.Printf("Restart %s agar tool otak langsung muncul.\n", label)
	return nil
}

func selfBinaryPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "otak"
	}
	if abs, err := filepath.Abs(exe); err == nil {
		return abs
	}
	return exe
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func claudeConfigPath() string {
	h := homeDir()
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(h, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	case "windows":
		if app := os.Getenv("APPDATA"); app != "" {
			return filepath.Join(app, "Claude", "claude_desktop_config.json")
		}
		return filepath.Join(h, "AppData", "Roaming", "Claude", "claude_desktop_config.json")
	default:
		return filepath.Join(h, ".config", "Claude", "claude_desktop_config.json")
	}
}
