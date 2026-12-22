package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"otak/internal/brain"
	"otak/internal/store"
)

func cmdWorkspace(args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	sub, rest := args[0], args[1:]
	fs := newFlagSet("workspace " + sub)
	file := addFileFlag(fs)
	name := fs.String("name", "", "nama tampilan workspace")
	desc := fs.String("desc", "", "deskripsi workspace")
	instr := fs.String("instructions", "", "instruksi/konvensi untuk Hermes")
	pos, err := parseArgs(fs, rest)
	if err != nil {
		return err
	}

	b, err := openBrain(*file, sub == "list" || sub == "info" || sub == "export", true)
	if err != nil {
		return err
	}
	defer b.Close()

	switch sub {
	case "list", "ls":
		list := b.Store().ListWorkspaces()
		if len(list) == 0 {
			fmt.Println("belum ada workspace")
			return nil
		}
		for _, ws := range list {
			fmt.Printf("%-18s %-20s %2dA %2dN %2dM  %s\n",
				ws.Slug, ws.Name, ws.Artifacts, ws.Notes, ws.Atoms, ws.Description)
		}
		return nil

	case "create", "set", "new":
		if len(pos) < 1 {
			return fmt.Errorf("pakai: otak workspace create <slug> [--name ...] [--desc ...] [--instructions ...]")
		}
		ws := &store.Workspace{
			Slug:         pos[0],
			Name:         *name,
			Description:  *desc,
			Instructions: *instr,
			Status:       "active",
		}
		if err := b.Store().PutWorkspace(ws); err != nil {
			return err
		}
		fmt.Printf("OK workspace=%s (%s)\n", ws.Slug, ws.Name)
		return nil

	case "info":
		if len(pos) < 1 {
			return fmt.Errorf("pakai: otak workspace info <slug>")
		}
		ws, ok := b.Store().GetWorkspace(pos[0])
		if !ok {
			return fmt.Errorf("workspace %q tidak ditemukan", pos[0])
		}
		fmt.Printf("slug         : %s\nname         : %s\ndescription  : %s\ninstructions : %s\nartifacts    : %d · notes: %d · atoms: %d\n",
			ws.Slug, ws.Name, ws.Description, ws.Instructions, ws.Artifacts, ws.Notes, ws.Atoms)
		return nil

	case "export":
		if len(pos) < 2 {
			return fmt.Errorf("pakai: otak workspace export <slug> <folder-tujuan>")
		}
		n, err := b.Store().ExportWorkspaceToDir(pos[0], pos[1])
		if err != nil {
			return err
		}
		fmt.Printf("OK export %d file dari workspace %s → %s\n", n, pos[0], pos[1])
		return nil

	case "import":
		if len(pos) < 2 {
			return fmt.Errorf("pakai: otak workspace import <slug> <folder-sumber>")
		}
		n, err := b.Store().ImportDirToWorkspace(pos[0], pos[1])
		if err != nil {
			return err
		}
		fmt.Printf("OK import %d file ke workspace %s dari %s\n", n, pos[0], pos[1])
		return nil

	default:
		return fmt.Errorf("subcommand workspace tidak dikenal: %q (pilih: list, create, info, export, import)", sub)
	}
}

func cmdArtifact(args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	sub, rest := args[0], args[1:]
	fs := newFlagSet("artifact " + sub)
	file := addFileFlag(fs)
	ws := fs.String("ws", "default", "slug workspace")
	wsLong := fs.String("workspace", "", "alias untuk --ws")
	title := fs.String("title", "", "judul artifak")
	content := fs.String("content", "", "isi teks artifak")
	from := fs.String("from", "", "baca isi dari file lokal (\"-\" = stdin)")
	caption := fs.String("caption", "", "ringkasan 1 baris untuk model kecil")
	mimeType := fs.String("mime", "", "MIME type opsional")
	outPath := fs.String("out", "", "tulis isi artifak ke file lokal")
	lines := fs.String("lines", "", "rentang baris START:END (mis. 1:50)")
	appendMode := fs.Bool("append", false, "tambahkan ke akhir artifak")
	var tags stringList
	fs.Var(&tags, "tag", "tag")
	pos, err := parseArgs(fs, rest)
	if err != nil {
		return err
	}
	workspace := *ws
	if *wsLong != "" {
		workspace = *wsLong
	}

	readOnly := sub == "list" || sub == "ls" || sub == "get" || sub == "versions"
	b, err := openBrain(*file, readOnly, readOnly)
	if err != nil {
		return err
	}
	defer b.Close()

	switch sub {
	case "list", "ls":
		wsFilter := workspace
		if workspace == "default" && *wsLong == "" {
			wsFilter = ""
		}
		items := b.Store().ListItems(store.ListFilter{
			OnlyArtifacts: true,
			Workspace:     wsFilter,
			Limit:         200,
			OrderBy:       "updated",
		})
		if len(items) == 0 {
			fmt.Println("belum ada artifak")
			return nil
		}
		for i, it := range items {
			kind := it.MIME
			if it.SHA256 != "" {
				kind += " [bin]"
			}
			fmt.Printf("%d. [%s] @%s %s (%s)\n", i+1, it.ID, it.Workspace, it.Path, kind)
		}
		return nil

	case "save", "put", "add":
		var p string
		if len(pos) > 0 {
			p = pos[0]
		}
		in := brain.ArtifactInput{
			Workspace: workspace,
			Path:      p,
			Title:     *title,
			Content:   *content,
			MIME:      *mimeType,
			Caption:   *caption,
			Tags:      parseTags(tags),
			Source:    "cli",
			Append:    *appendMode,
		}
		if *from == "-" {
			d, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			in.Data = d
		} else if *from != "" {
			d, err := os.ReadFile(*from)
			if err != nil {
				return err
			}
			in.Data = d
			if in.Path == "" {
				in.Path = filepath.Base(*from)
			}
		} else if in.Content == "" && stdinPiped() {
			d, err := io.ReadAll(os.Stdin)
			if err == nil {
				in.Data = d
			}
		}
		res, err := b.SaveArtifact(context.Background(), in)
		if err != nil {
			return err
		}
		fmt.Printf("OK artifact id=%s ws=%s path=%s\n", res.ID, store.NormalizeWorkspaceSlug(workspace), res.Path)
		return nil

	case "get", "read":
		if len(pos) < 1 {
			return fmt.Errorf("pakai: otak artifact get <id|path> [--ws ...] [--out file] [--lines 1:50]")
		}
		wsScope := ""
		if *wsLong != "" || *ws != "default" {
			wsScope = workspace
		}
		it, ok := b.Store().GetItemByRefInWorkspace(wsScope, pos[0])
		if !ok {
			return fmt.Errorf("artifak %q tidak ditemukan", pos[0])
		}
		if *outPath != "" {
			if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
				return err
			}
			if it.SHA256 != "" {
				data, _, err := b.Store().ReadBlob(it.SHA256)
				if err != nil {
					return err
				}
				if err := os.WriteFile(*outPath, data, 0o644); err != nil {
					return err
				}
			} else if err := os.WriteFile(*outPath, []byte(it.Body), 0o644); err != nil {
				return err
			}
			fmt.Println("OK ditulis ke:", *outPath)
			return nil
		}
		start, end := 0, 0
		if *lines != "" {
			parts := strings.SplitN(*lines, ":", 2)
			start, _ = strconv.Atoi(parts[0])
			if len(parts) == 2 {
				end, _ = strconv.Atoi(parts[1])
			}
		}
		txt, _, err := b.ReadArtifact(wsScope, pos[0], start, end)
		if err != nil {
			return err
		}
		fmt.Println(txt)
		return nil

	case "versions", "revs":
		if len(pos) < 1 {
			return fmt.Errorf("pakai: otak artifact versions <id|path>")
		}
		it, ok := b.Store().GetItemByRef(pos[0])
		if !ok {
			return fmt.Errorf("artifak %q tidak ditemukan", pos[0])
		}
		revs := b.Store().ListRevisions(it.ID, 30)
		for _, r := range revs {
			fmt.Printf("rev=%d  %s  @%s  %dB\n",
				r.ID, time.Unix(r.CreatedAt, 0).UTC().Format("2006-01-02 15:04:05"), r.DeviceID, len(r.Body))
		}
		return nil

	case "restore":
		if len(pos) < 2 {
			return fmt.Errorf("pakai: otak artifact restore <id|path> <rev_id>")
		}
		it, ok := b.Store().GetItemByRef(pos[0])
		if !ok {
			return fmt.Errorf("artifak %q tidak ditemukan", pos[0])
		}
		revID, err := strconv.ParseInt(pos[1], 10, 64)
		if err != nil {
			return err
		}
		restored, err := b.Store().RestoreRevision(it.ID, revID)
		if err != nil {
			return err
		}
		fmt.Printf("OK restored %s ke revisi %d\n", restored.Path, revID)
		return nil

	case "rm", "delete":
		if len(pos) < 1 {
			return fmt.Errorf("pakai: otak artifact rm <id|path>")
		}
		it, ok := b.Store().GetItemByRef(pos[0])
		if !ok {
			return fmt.Errorf("artifak %q tidak ditemukan", pos[0])
		}
		if err := b.Forget(it.ID, "deleted via cli"); err != nil {
			return err
		}
		fmt.Println("OK dihapus:", it.ID)
		return nil

	default:
		return fmt.Errorf("subcommand artifact tidak dikenal: %q (pilih: list, save, get, versions, restore, rm)", sub)
	}
}
