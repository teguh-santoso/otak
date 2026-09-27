package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"otak/internal/brain"
	"otak/internal/store"
)

// Run dispatches otak subcommands.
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
	case "stats", "status":
		return cmdStats(rest)
	case "doctor":
		return cmdDoctor(rest)
	case "compact":
		return cmdCompact(rest)
	case "reembed":
		return cmdReembed(rest)
	default:
		return fmt.Errorf("perintah tidak dikenal: %q (jalankan `otak help`)", cmd)
	}
}

func usage(version string) string {
	return `otak — portable single-file memory for AI agents (v` + version + `)

File default: ~/.otak/data.otak  (ubah dengan --file atau env OTAK_FILE)

Perintah:
  init                 buat file otak baru
  serve                jalankan server MCP (stdio) untuk agen AI
  add                  simpan memori baru
  search <kata...>     cari memori (hybrid BM25 + vektor)
  list                 daftar memori terbaru
  get <id>             baca satu memori utuh
  update <id>          ganti isi memori (append-only)
  forget <id>          hapus memori (tombstone)
  briefing             ringkasan konteks untuk model
  stats                statistik file
  doctor               cek kesehatan file + embedding
  compact              kompaksi file (buang event mati)
  reembed              buat ulang vektor dengan model saat ini
  version              versi binary

Contoh:
  otak init
  otak add --type preferensi --title "Suka jawaban singkat" --body "User ingin respons padat."
  otak search "jawaban singkat"
  otak serve --file ~/.otak/data.otak
`
}

// defaultPath resolves the container path: --file > OTAK_FILE > ~/.otak/data.otak.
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

// openBrain opens the container, translating a busy lock into a friendly error.
func openBrain(path string, readOnly, noEmbedder bool) (*brain.Brain, error) {
	b, err := brain.Open(brain.Options{
		Path: path, ReadOnly: readOnly, NoEmbedder: noEmbedder, NoBlock: true,
	})
	if err != nil {
		if errors.Is(err, store.ErrBusy) {
			return nil, fmt.Errorf("file %s sedang dipakai proses lain (mis. `otak serve`); tutup dulu", path)
		}
		return nil, err
	}
	return b, nil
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
