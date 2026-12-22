package cli

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"otak/internal/brain"
)

// Run dispatches otak v2 subcommands.
func Run(args []string, version string) error {
	if len(args) == 0 {
		fmt.Print(usage(version))
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "--help", "-h":
		fmt.Print(usage(version))
		return nil
	case "version", "--version":
		fmt.Println("otak", version)
		return nil
	// Quick setup & integration
	case "setup":
		return cmdSetup(rest)
	// Core & AI memory
	case "init":
		return cmdInit(rest)
	case "serve":
		return cmdServe(rest, version)
	case "add":
		return cmdAdd(rest)
	case "search":
		return cmdSearch(rest)
	case "list":
		return cmdList(rest)
	case "get":
		return cmdGet(rest)
	case "update":
		return cmdUpdate(rest)
	case "forget":
		return cmdForget(rest)
	case "briefing":
		return cmdBriefing(rest)
	case "context":
		return cmdContext(rest)
	case "handoff":
		return cmdHandoff(rest)
	case "reembed":
		return cmdReembed(rest)
	// Hermes Workspace & Artifacts
	case "workspace", "ws":
		return cmdWorkspace(rest)
	case "artifact", "artifacts", "art":
		return cmdArtifact(rest)
	// Obsidian replacement
	case "ui":
		return cmdUI(rest, version)
	case "note":
		return cmdNote(rest)
	case "daily":
		return cmdDaily(rest)
	case "task", "tasks":
		return cmdTask(rest)
	// Multi-device sync & hub
	case "hub":
		return cmdHub(rest, version)
	case "sync":
		return cmdSync(rest)
	case "pair":
		return cmdPair(rest)
	case "join":
		return cmdJoin(rest)
	case "conflicts":
		return cmdConflicts(rest)
	// Backup & migration
	case "backup":
		return cmdBackup(rest)
	case "verify":
		return cmdVerify(rest)
	case "restore":
		return cmdRestore(rest)
	case "export":
		return cmdExport(rest)
	case "import":
		return cmdImport(rest)
	case "import-obsidian":
		return cmdImportObsidian(rest)
	case "export-obsidian":
		return cmdExportObsidian(rest)
	case "migrate":
		return cmdMigrate(rest)
	case "compact":
		return cmdCompact(rest)
	// Health
	case "stats", "status":
		return cmdStats(rest)
	case "doctor":
		return cmdDoctor(rest)
	default:
		return fmt.Errorf("perintah tidak dikenal: %q (jalankan `otak help`)", cmd)
	}
}

func usage(version string) string {
	return `otak — catatan pribadi, workspace, dan memori permanen untuk AI (v` + version + `)

File default: ~/.otak/data.otak  (ubah dengan --file atau env OTAK_FILE)

Mulai Cepat (Paling Mudah):
  setup [hermes|claude|cursor|picoclaw|openclaw|zeroclaw]   siapkan & hubungkan ke AI otomatis
  ui                                                        buka aplikasi catatan di browser

Workspace Hermes & Artifak:
  workspace list|create|info|export|import   kelola ruang kerja proyek Hermes
  artifact  list|save|get|versions|restore   simpan/baca artifak berversi (teks/kode/HTML/biner)

Obsidian & Catatan:
  ui                       buka Web UI / PWA (editor Markdown, artifak, backlinks, graph, AI inspector)
  note new|read|append     kelola catatan Markdown panjang
  daily                    buka / buat catatan harian hari ini
  tasks                    daftar checklist lintas catatan

Agen AI & MCP:
  serve                    jalankan server MCP (stdio) untuk Hermes & agen lain
  context <task...>        paket konteks L0-L3 berbudget token untuk model kecil
  briefing                 ringkasan memori inti & handoff terbaru
  handoff                  simpan / baca checkpoint sesi antar perangkat
  add / update / forget    kelola memori atomik (fact, decision, preferensi, skill, ...)
  search <kata...>         cari hybrid (FTS5 + stemmer ID/EN + fuzzy + vektor)
  list / get <ref>         daftar / baca item (dukung --section outline|<heading>)
  reembed                  buat ulang vektor int8 dengan provider saat ini

Multi-Device Sync & Hub:
  hub                      jalankan server pusat (Sync API + MCP HTTP + Web UI + embedder)
  sync                     sinkronisasi delta (--dir folder/Syncthing atau --hub URL)
  pair                     buat kode pairing sekali pakai di hub
  join <url> <code>        sambungkan perangkat baru ke hub

Backup & Migrasi:
  backup [dest]            snapshot online (.otakbak, opsi --encrypt / --auto)
  verify <file>            uji integritas vault atau backup
  restore <file>           pulihkan backup (opsi --as-new-device)
  export / import          ekspor / gabung JSONL portabel
  import-obsidian <dir>    impor vault Obsidian lengkap (folder, wikilinks, lampiran)
  export-obsidian <dir>    ekspor kembali ke folder Markdown Obsidian
  migrate <otak1_file>     migrasi container lama OTAK1 ke format v2

Utilitas:
  init / stats / doctor / compact / version
`
}

func defaultPath() string {
	if p := os.Getenv("OTAK_FILE"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", "data.otak")
	}
	return filepath.Join(home, ".otak", "data.otak")
}

func addFileFlag(fs *flag.FlagSet) *string {
	return fs.String("file", defaultPath(), "path file data.otak")
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

func openBrain(path string, readOnly, noEmbedder bool) (*brain.Brain, error) {
	return brain.Open(brain.Options{
		Path: path, ReadOnly: readOnly, NoEmbedder: noEmbedder,
	})
}

func parseTags(values []string) []string {
	var out []string
	for _, v := range values {
		for _, t := range strings.Split(v, ",") {
			t = strings.TrimSpace(t)
			if t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func passphraseFlag(fs *flag.FlagSet) *string {
	return fs.String("passphrase", os.Getenv("OTAK_PASSPHRASE"), "passphrase enkripsi E2EE (atau env OTAK_PASSPHRASE)")
}
