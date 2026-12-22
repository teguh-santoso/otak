package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otak/internal/backup"
	"otak/internal/hub"
	"otak/internal/obsidian"
	"otak/internal/store"
	syncpkg "otak/internal/sync"
	"otak/internal/webui"
)

func cmdUI(args []string, version string) error {
	fs := newFlagSet("ui")
	file := addFileFlag(fs)
	addr := fs.String("addr", "127.0.0.1:7777", "alamat listen HTTP")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(*file); os.IsNotExist(err) {
		s, err := store.Init(*file)
		if err != nil {
			return err
		}
		s.Close()
		fmt.Printf("Membuat vault baru: %s\n", *file)
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()
	fmt.Printf("otak ui v%s berjalan di http://%s\n  vault: %s\n  Tekan Ctrl+C untuk berhenti.\n", version, *addr, b.Path())
	return http.ListenAndServe(*addr, webui.Handler(b, version))
}

func cmdHub(args []string, version string) error {
	fs := newFlagSet("hub")
	file := addFileFlag(fs)
	addr := fs.String("addr", ":7777", "alamat listen server hub")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(*file); os.IsNotExist(err) {
		s, err := store.Init(*file)
		if err != nil {
			return err
		}
		s.Close()
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()
	cfg, err := hub.LoadConfig(b.Path())
	if err != nil {
		return err
	}
	fmt.Printf("otak hub v%s aktif di http://%s\n  UI      : /\n  MCP HTTP: /mcp\n  Sync API: /v1/sync/*\n  Embed   : /v1/embed\n  Vault   : %s (vault_id=%s)\n",
		version, *addr, b.Path(), b.Store().Meta().VaultID)
	return http.ListenAndServe(*addr, hub.Server(b, cfg, version))
}

func cmdPair(args []string) error {
	fs := newFlagSet("pair")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := hub.LoadConfig(*file)
	if err != nil {
		return err
	}
	code, err := cfg.NewPairCode()
	if err != nil {
		return err
	}
	fmt.Printf("Kode pairing (berlaku 10 menit): %s\n", code)
	fmt.Printf("Di perangkat baru jalankan: otak join <HUB_URL> %s\n", code)
	return nil
}

func cmdJoin(args []string) error {
	fs := newFlagSet("join")
	file := addFileFlag(fs)
	device := fs.String("device", hostname(), "nama perangkat ini")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return fmt.Errorf("pakai: otak join <HUB_URL> <PAIR_CODE>")
	}
	hubURL := strings.TrimRight(pos[0], "/")
	code := pos[1]

	body, _ := json.Marshal(map[string]string{"code": code, "device": *device})
	res, err := http.Post(hubURL+"/v1/pair/claim", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("pairing ditolak (HTTP %d)", res.StatusCode)
	}
	var out struct {
		Token   string `json:"token"`
		VaultID string `json:"vault_id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return err
	}
	if _, err := os.Stat(*file); os.IsNotExist(err) {
		s, err := store.Init(*file)
		if err != nil {
			return err
		}
		_ = s.SetMeta("vault_id", out.VaultID)
		_ = s.RotateDeviceID(*device)
		s.Close()
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()
	stats, err := syncpkg.SyncHTTP(context.Background(), b.Store(), hubURL, out.Token, "")
	if err != nil {
		return err
	}
	fmt.Printf("OK terhubung ke %s (pulled=%d, pushed=%d)\n", hubURL, stats.Pulled, stats.Pushed)
	fmt.Printf("Simpan env berikut untuk sync/embed:\n  export OTAK_HUB_URL=%s\n  export OTAK_HUB_TOKEN=%s\n", hubURL, out.Token)
	return nil
}

func cmdSync(args []string) error {
	fs := newFlagSet("sync")
	file := addFileFlag(fs)
	dir := fs.String("dir", "", "direktori sync bersama (Syncthing/Drive/NAS/lokal)")
	hubURL := fs.String("hub", os.Getenv("OTAK_HUB_URL"), "URL server otak hub")
	token := fs.String("token", os.Getenv("OTAK_HUB_TOKEN"), "token autentikasi hub")
	pass := passphraseFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" && *hubURL == "" {
		return fmt.Errorf("tentukan --dir <folder> atau --hub <url>")
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()

	var (
		stats syncpkg.Stats
	)
	if *dir != "" {
		stats, err = syncpkg.SyncFolder(b.Store(), *dir, *pass)
	} else {
		stats, err = syncpkg.SyncHTTP(context.Background(), b.Store(), *hubURL, *token, *pass)
	}
	if err != nil {
		return err
	}
	fmt.Printf("OK sync: pushed=%d pulled=%d skipped=%d conflicts=%d blobs_up=%d blobs_down=%d\n",
		stats.Pushed, stats.Pulled, stats.Skipped, stats.Conflicts, stats.BlobsUp, stats.BlobsDown)
	return nil
}

func cmdConflicts(args []string) error {
	fs := newFlagSet("conflicts")
	file := addFileFlag(fs)
	resolve := fs.String("resolve", "", "id konflik yang diselesaikan")
	choice := fs.String("choice", "", "local | remote | keep")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, *resolve == "", true)
	if err != nil {
		return err
	}
	defer b.Close()
	if *resolve != "" {
		if err := b.Store().ResolveConflict(*resolve, *choice); err != nil {
			return err
		}
		fmt.Println("OK konflik diselesaikan:", *resolve)
		return nil
	}
	list := b.Store().ListConflicts(false)
	if len(list) == 0 {
		fmt.Println("tidak ada konflik terbuka.")
		return nil
	}
	for _, c := range list {
		fmt.Printf("[%s] %s (%s) @%s — %s\n", c.ID, c.Title, c.Kind, c.RemoteDevice, c.Note)
	}
	return nil
}

func cmdNote(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("pakai: otak note new|read|append ...")
	}
	sub, rest := args[0], args[1:]
	fs := newFlagSet("note " + sub)
	file := addFileFlag(fs)
	path := fs.String("path", "", "path virtual catatan")
	title := fs.String("title", "", "judul catatan")
	body := fs.String("body", "", "isi Markdown")
	bodyFile := fs.String("body-file", "", "baca isi dari file")
	section := fs.String("section", "full", "outline | full | <heading>")
	pos, err := parseArgs(fs, rest)
	if err != nil {
		return err
	}
	b, err := openBrain(*file, sub == "read", false)
	if err != nil {
		return err
	}
	defer b.Close()

	switch sub {
	case "read":
		if len(pos) < 1 {
			return fmt.Errorf("pakai: otak note read <id|path|judul>")
		}
		out, _, err := b.ReadSection(pos[0], *section)
		if err != nil {
			return err
		}
		fmt.Println(out)
		return nil
	case "new", "append":
		text := *body
		if *bodyFile != "" {
			text, err = readBodySource(*bodyFile)
			if err != nil {
				return err
			}
		}
		p := *path
		if p == "" && len(pos) > 0 {
			p = pos[0]
		}
		res, err := b.WriteNote(context.Background(), p, *title, text, store.KindNote, sub == "append", nil)
		if err != nil {
			return err
		}
		printWriteResult(res)
		return nil
	default:
		return fmt.Errorf("subcommand note tidak dikenal: %q", sub)
	}
}

func cmdDaily(args []string) error {
	fs := newFlagSet("daily")
	file := addFileFlag(fs)
	date := fs.String("date", "", "YYYY-MM-DD (default hari ini)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()
	it, err := b.GetOrCreateDaily(context.Background(), *date)
	if err != nil {
		return err
	}
	fmt.Printf("[%s] %s\n\n%s\n", it.ID, it.Path, it.Body)
	return nil
}

func cmdTask(args []string) error {
	fs := newFlagSet("tasks")
	file := addFileFlag(fs)
	all := fs.Bool("all", false, "tampilkan juga tugas selesai")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, true, true)
	if err != nil {
		return err
	}
	defer b.Close()
	tasks := b.Store().ListTasks(!*all, 200)
	if len(tasks) == 0 {
		fmt.Println("tidak ada tugas.")
		return nil
	}
	for _, t := range tasks {
		mark := "[ ]"
		if t.Done {
			mark = "[x]"
		}
		fmt.Printf("%s %s  (%s:%d)\n", mark, t.Text, t.ItemPath, t.Line)
	}
	return nil
}

func cmdBackup(args []string) error {
	fs := newFlagSet("backup")
	file := addFileFlag(fs)
	auto := fs.Bool("auto", false, "simpan ke ~/.otak/backups dengan rotasi")
	keep := fs.Int("keep", 7, "jumlah auto-backup disimpan")
	pass := passphraseFlag(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	b, err := openBrain(*file, true, true)
	if err != nil {
		return err
	}
	defer b.Close()
	if *auto {
		dest, err := backup.AutoBackup(b.Store(), *keep)
		if err != nil {
			return err
		}
		fmt.Println("OK auto-backup:", dest)
		return nil
	}
	dest := ""
	if len(pos) > 0 {
		dest = pos[0]
	} else {
		dest = fmt.Sprintf("otak-%s.otakbak", time.Now().UTC().Format("20060102-150405"))
	}
	m, err := backup.Create(b.Store(), dest, *pass)
	if err != nil {
		return err
	}
	encLabel := ""
	if *pass != "" {
		encLabel = " (terenkripsi E2EE)"
	}
	fmt.Printf("OK backup%s: %s\n  notes=%d atoms=%d blobs=%d sha256=%s\n",
		encLabel, dest, m.Notes, m.Atoms, m.Blobs, m.DBSHA256[:16]+"…")
	return nil
}

func cmdVerify(args []string) error {
	fs := newFlagSet("verify")
	pass := passphraseFlag(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak verify <file.otakbak|data.otak>")
	}
	m, err := backup.Verify(pos[0], *pass)
	if err != nil {
		return err
	}
	fmt.Printf("OK valid (%s): vault_id=%s notes=%d atoms=%d blobs=%d events=%d size=%s\n",
		m.Format, m.VaultID, m.Notes, m.Atoms, m.Blobs, m.Events, humanBytes(m.DBSize))
	return nil
}

func cmdRestore(args []string) error {
	fs := newFlagSet("restore")
	file := addFileFlag(fs)
	pass := passphraseFlag(fs)
	asNew := fs.Bool("as-new-device", false, "buat device_id baru (wajib saat pindah ke mesin baru)")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak restore <file.otakbak> [--file target.otak] [--as-new-device]")
	}
	m, err := backup.Restore(pos[0], *file, *pass, *asNew)
	if err != nil {
		return err
	}
	fmt.Printf("OK restored → %s (device_id=%s, notes=%d, atoms=%d)\n", *file, m.DeviceID, m.Notes, m.Atoms)
	return nil
}

func cmdExport(args []string) error {
	fs := newFlagSet("export")
	file := addFileFlag(fs)
	out := fs.String("out", "otak-export.jsonl", "file output JSONL")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, true, true)
	if err != nil {
		return err
	}
	defer b.Close()
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := backup.ExportJSONL(b.Store(), f)
	if err != nil {
		return err
	}
	fmt.Printf("OK export %d item → %s\n", n, *out)
	return nil
}

func cmdImport(args []string) error {
	fs := newFlagSet("import")
	file := addFileFlag(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak import <file.jsonl>")
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()
	f, err := os.Open(pos[0])
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := backup.ImportJSONL(b.Store(), f)
	if err != nil {
		return err
	}
	fmt.Printf("OK import %d item dari %s\n", n, pos[0])
	return nil
}

func cmdImportObsidian(args []string) error {
	fs := newFlagSet("import-obsidian")
	file := addFileFlag(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak import-obsidian <path-vault-obsidian>")
	}
	if _, err := os.Stat(*file); os.IsNotExist(err) {
		s, err := store.Init(*file)
		if err != nil {
			return err
		}
		s.Close()
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()
	st, err := obsidian.ImportVault(b.Store(), pos[0])
	if err != nil {
		return err
	}
	fmt.Printf("OK import Obsidian: %d catatan (%d daily), %d lampiran, %d dilewati\n",
		st.Notes, st.Daily, st.Blobs, st.Skip)
	return nil
}

func cmdExportObsidian(args []string) error {
	fs := newFlagSet("export-obsidian")
	file := addFileFlag(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak export-obsidian <folder-tujuan>")
	}
	b, err := openBrain(*file, true, true)
	if err != nil {
		return err
	}
	defer b.Close()
	st, err := obsidian.ExportVault(b.Store(), pos[0])
	if err != nil {
		return err
	}
	fmt.Printf("OK export Obsidian → %s: %d catatan, %d memori AI, %d lampiran\n",
		pos[0], st.Notes, st.Atoms, st.Blobs)
	return nil
}

func cmdMigrate(args []string) error {
	fs := newFlagSet("migrate")
	file := addFileFlag(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	src := *file
	dst := *file
	if len(pos) >= 1 {
		src = pos[0]
	}
	if src == dst {
		bak := src + ".otak1.bak"
		if err := os.Rename(src, bak); err != nil {
			return err
		}
		src = bak
		fmt.Printf("Backup file lama disimpan: %s\n", bak)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	s, err := store.Init(dst)
	if err != nil {
		return err
	}
	defer s.Close()
	st, err := s.MigrateFromOTAK1(src)
	if err != nil {
		return err
	}
	fmt.Printf("OK migrasi OTAK1 → v2 (%s): %d record, %d vektor, %d blob\n", dst, st.Records, st.Vectors, st.Blobs)
	return nil
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "device"
	}
	return strings.ToLower(strings.ReplaceAll(h, " ", "-"))
}
