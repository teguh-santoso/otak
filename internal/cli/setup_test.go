package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupHermesConfigPreservesOtherEntries(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	orig := `model: gemini-2.5-flash
mcp_servers:
  other:
    command: /usr/bin/other
    args: ["run"]
theme: dark
`
	if err := os.WriteFile(cfg, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetupHermesConfig(cfg, "/usr/local/bin/otak", "/home/u/.otak/data.otak", false); err != nil {
		t.Fatalf("SetupHermesConfig: %v", err)
	}
	gotBytes, _ := os.ReadFile(cfg)
	got := string(gotBytes)
	for _, want := range []string{"model: gemini-2.5-flash", "other:", "otak:", `command: "/usr/local/bin/otak"`, "theme: dark", `OTAK_FILE: "/home/u/.otak/data.otak"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in config:\n%s", want, got)
		}
	}
	if _, err := os.Stat(cfg + ".bak"); err != nil {
		t.Fatalf("expected backup file: %v", err)
	}

	// Re-running should update in place instead of duplicating.
	if err := SetupHermesConfig(cfg, "/opt/bin/otak", "/data/otak.otak", false); err != nil {
		t.Fatalf("second SetupHermesConfig: %v", err)
	}
	got2, _ := os.ReadFile(cfg)
	if strings.Count(string(got2), "  otak:") != 1 {
		t.Fatalf("expected single otak block, got:\n%s", string(got2))
	}
	if !strings.Contains(string(got2), "/opt/bin/otak") {
		t.Fatalf("expected updated binary path:\n%s", string(got2))
	}
}
