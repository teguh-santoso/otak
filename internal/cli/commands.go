package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"otak/internal/brain"
	"otak/internal/contextpack"
	"otak/internal/mcp"
	"otak/internal/search"
	"otak/internal/store"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	i := 0
	for i < len(args) && !strings.HasPrefix(args[i], "-") {
		pos = append(pos, args[i])
		i++
	}
	if err := fs.Parse(args[i:]); err != nil {
		return nil, err
	}
	return append(pos, fs.Args()...), nil
}

func cmdInit(args []string) error {
	fs := newFlagSet("init")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	s, err := store.Init(*file)
	if err != nil {
		return err
	}
	meta := s.Meta()
	s.Close()
	fmt.Printf("OK membuat %s\n  vault_id : %s\n  device_id: %s\n", *file, meta.VaultID, meta.DeviceID)
	fmt.Println("langkah berikutnya: `otak ui` atau `otak import-obsidian <dir>` atau `otak add --title ...`")
	return nil
}

func cmdServe(args []string, version string) error {
	fs := newFlagSet("serve")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(*file); os.IsNotExist(err) {
		s, err := store.Init(*file)
		if err != nil {
			return err
		}
		s.Close()
		fmt.Fprintf(os.Stderr, "otak: vault baru otomatis dibuat di %s\n", *file)
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()

	st := b.Status()
	fmt.Fprintf(os.Stderr, "otak serve v%s\n", version)
	fmt.Fprintf(os.Stderr, "  file     : %s (%d notes, %d artifacts, %d atoms)\n", st.Path, st.Notes, st.Artifacts, st.Atoms)
	fmt.Fprintf(os.Stderr, "  device   : %s\n", st.Meta.DeviceID)
	fmt.Fprintf(os.Stderr, "  embedder : %s\n", orNone(st.Embedder))
	for _, w := range b.Warnings() {
		fmt.Fprintf(os.Stderr, "  warning  : %s\n", w)
	}
	fmt.Fprintln(os.Stderr, "  MCP stdio aktif (12 tool + resources + prompts).")
	return mcp.Serve(context.Background(), b, version)
}

func cmdAdd(args []string) error {
	fs := newFlagSet("add")
	file := addFileFlag(fs)
	kind := fs.String("type", store.KindFact, "fact|decision|preferensi|episode|skill|asset")
	scope := fs.String("scope", "shared", "namespace penulis")
	entity := fs.String("entity", "", "entitas terkait mis. proyek:otak")
	title := fs.String("title", "", "judul satu baris")
	body := fs.String("body", "", "isi memori ringkas")
	bodyFile := fs.String("body-file", "", "baca body dari file (\"-\" = stdin)")
	lang := fs.String("lang", "id", "id atau en")
	source := fs.String("source", "cli", "asal sesi/agen")
	sourceRef := fs.String("source-ref", "", "id/path catatan sumber")
	importance := fs.Int("importance", 1, "1=biasa, 2=penting, 3=inti")
	pinned := fs.Bool("pin", false, "selalu muncul di briefing")
	force := fs.Bool("force", false, "lewati pencegahan duplikat")
	caption := fs.String("caption", "", "wajib untuk --type asset")
	ocr := fs.String("ocr", "", "teks OCR untuk asset")
	image := fs.String("image", "", "path file gambar/lampiran")
	var tags stringList
	fs.Var(&tags, "tag", "tag (bisa diulang atau dipisah koma)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	bodyText := *body
	if *bodyFile != "" {
		data, err := readBodySource(*bodyFile)
		if err != nil {
			return err
		}
		bodyText = data
	}
	if strings.TrimSpace(bodyText) == "" && stdinPiped() {
		data, err := io.ReadAll(os.Stdin)
		if err == nil {
			bodyText = string(data)
		}
	}

	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()

	it := &store.Item{
		Kind: *kind, Scope: *scope, Entity: *entity, Title: *title,
		Body: strings.TrimSpace(bodyText), Tags: parseTags(tags),
		Lang: *lang, Source: *source, SourceRef: *sourceRef,
		Importance: *importance, Pinned: *pinned, Caption: *caption, OCR: *ocr,
	}
	if *image != "" {
		data, err := os.ReadFile(*image)
		if err != nil {
			return err
		}
		m := mime.TypeByExtension(strings.ToLower(filepath.Ext(*image)))
		if m == "" {
			m = "application/octet-stream"
		}
		if it.Caption == "" {
			it.Caption = filepath.Base(*image)
		}
		it.Kind = store.KindAsset
		sha, err := b.Store().PutBlob("", filepath.Base(*image), m, it.Caption, data)
		if err != nil {
			return err
		}
		it.MIME = m
		it.SHA256 = sha
	}

	res, err := b.WriteAtom(context.Background(), it, *force)
	if err != nil {
		return err
	}
	if res.DupBlocked {
		fmt.Println(strings.Join(res.Notes, "\n"))
		return nil
	}
	printWriteResult(res)
	return nil
}

func cmdSearch(args []string) error {
	fs := newFlagSet("search")
	file := addFileFlag(fs)
	scope := fs.String("scope", "", "filter scope")
	kind := fs.String("type", "", "filter kind")
	only := fs.String("only", "", "atoms | notes")
	entity := fs.String("entity", "", "filter entity")
	limit := fs.Int("limit", 10, "jumlah hasil")
	var tags stringList
	fs.Var(&tags, "tag", "filter tag")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(pos, " "))

	b, err := openBrain(*file, true, false)
	if err != nil {
		return err
	}
	defer b.Close()

	res := b.Search(context.Background(), search.Query{
		Text: query, Scope: *scope, Kind: *kind,
		OnlyAtoms: *only == "atoms", OnlyNotes: *only == "notes",
		Entity: *entity, Tags: parseTags(tags), Limit: *limit,
	})
	for _, n := range res.Notes {
		fmt.Println("note:", n)
	}
	if len(res.Hits) == 0 {
		fmt.Println("tidak ada hasil")
		return nil
	}
	for i, h := range res.Hits {
		it := h.Item
		label := it.Kind
		if it.Path != "" {
			label += ":" + it.Path
		}
		fmt.Printf("%d. [%s] %s | %s :: %s\n", i+1, it.ID, label, oneLine(it.Title), oneLine(h.Snippet))
	}
	return nil
}

func cmdList(args []string) error {
	fs := newFlagSet("list")
	file := addFileFlag(fs)
	scope := fs.String("scope", "", "filter scope")
	only := fs.String("only", "", "atoms | notes")
	limit := fs.Int("limit", 30, "jumlah hasil")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, true, true)
	if err != nil {
		return err
	}
	defer b.Close()
	items := b.Store().ListItems(store.ListFilter{
		Scope: *scope, OnlyAtoms: *only == "atoms", OnlyNotes: *only == "notes", Limit: *limit,
	})
	if len(items) == 0 {
		fmt.Println("belum ada item")
		return nil
	}
	for i, it := range items {
		pin := ""
		if it.Pinned {
			pin = "★ "
		}
		label := it.Kind
		if it.Path != "" {
			label = it.Path
		}
		fmt.Printf("%d. [%s] %s%s | %s\n", i+1, it.ID, pin, label, oneLine(it.Title))
	}
	return nil
}

func cmdGet(args []string) error {
	fs := newFlagSet("get")
	file := addFileFlag(fs)
	section := fs.String("section", "full", "full | outline | <heading>")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak get <id|path|judul>")
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()
	out, _, err := b.ReadSection(pos[0], *section)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

func cmdUpdate(args []string) error {
	fs := newFlagSet("update")
	file := addFileFlag(fs)
	kind := fs.String("type", "", "ganti kind")
	scope := fs.String("scope", "", "ganti scope")
	entity := fs.String("entity", "", "ganti entity")
	title := fs.String("title", "", "judul baru")
	body := fs.String("body", "", "isi baru")
	importance := fs.Int("importance", 0, "1-3")
	var tags stringList
	fs.Var(&tags, "tag", "ganti tag")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak update <id> --title ... --body ...")
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()
	res, err := b.UpdateAtom(context.Background(), pos[0], func(it *store.Item) {
		if *kind != "" {
			it.Kind = *kind
		}
		if *scope != "" {
			it.Scope = *scope
		}
		if *entity != "" {
			it.Entity = *entity
		}
		if *title != "" {
			it.Title = *title
		}
		if *body != "" {
			it.Body = *body
		}
		if *importance > 0 {
			it.Importance = *importance
		}
		if len(tags) > 0 {
			it.Tags = parseTags(tags)
		}
	})
	if err != nil {
		return err
	}
	printWriteResult(res)
	return nil
}

func cmdForget(args []string) error {
	fs := newFlagSet("forget")
	file := addFileFlag(fs)
	reason := fs.String("reason", "", "alasan singkat")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak forget <id>")
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()
	if err := b.Forget(pos[0], *reason); err != nil {
		return err
	}
	fmt.Println("OK dihapus:", pos[0])
	return nil
}

func cmdBriefing(args []string) error {
	fs := newFlagSet("briefing")
	file := addFileFlag(fs)
	scope := fs.String("scope", "", "filter scope")
	budget := fs.Int("budget", contextpack.BudgetSmall, "batas estimasi token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, true, false)
	if err != nil {
		return err
	}
	defer b.Close()
	fmt.Println(b.Briefing(contextpack.PackOpts{Scope: *scope, BudgetTokens: *budget}))
	return nil
}

func cmdContext(args []string) error {
	fs := newFlagSet("context")
	file := addFileFlag(fs)
	scope := fs.String("scope", "", "filter scope")
	budget := fs.Int("budget", contextpack.BudgetSmall, "batas estimasi token")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()
	fmt.Println(b.Context(context.Background(), contextpack.PackOpts{
		Task: strings.Join(pos, " "), Scope: *scope, BudgetTokens: *budget,
	}))
	return nil
}

func cmdHandoff(args []string) error {
	fs := newFlagSet("handoff")
	file := addFileFlag(fs)
	scope := fs.String("scope", "shared", "scope")
	goal := fs.String("goal", "", "tujuan aktif (kosong = tampilkan handoff terakhir)")
	done := fs.String("done", "", "apa yang sudah selesai")
	next := fs.String("next", "", "langkah berikutnya")
	blockers := fs.String("blockers", "", "kendala")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, *goal == "", true)
	if err != nil {
		return err
	}
	defer b.Close()
	if *goal == "" {
		ho, ok := b.Store().LatestHandoff("")
		if !ok {
			fmt.Println("belum ada handoff")
			return nil
		}
		fmt.Printf("[%s @%s]\ngoal    : %s\ndone    : %s\nnext    : %s\nblockers: %s\n",
			ho.ID, ho.DeviceID, ho.Goal, ho.Done, ho.NextStep, ho.Blockers)
		return nil
	}
	ho := &store.Handoff{Scope: *scope, Goal: *goal, Done: *done, NextStep: *next, Blockers: *blockers}
	if err := b.Store().PutHandoff(ho); err != nil {
		return err
	}
	fmt.Printf("OK handoff id=%s @%s\n", ho.ID, ho.DeviceID)
	return nil
}

func cmdStats(args []string) error {
	fs := newFlagSet("stats")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, true, false)
	if err != nil {
		return err
	}
	defer b.Close()
	st := b.Status()
	fmt.Printf("file         : %s (%s)\n", st.Path, humanBytes(st.FileSize))
	fmt.Printf("vault_id     : %s\n", st.Meta.VaultID)
	fmt.Printf("device_id    : %s\n", st.Meta.DeviceID)
	fmt.Printf("notes        : %d · chunks: %d · links: %d · tasks_open: %d\n", st.Notes, st.Chunks, st.Links, st.TasksOpen)
	fmt.Printf("atoms        : %d · deleted: %d · tags: %d\n", st.Atoms, st.Deleted, st.Tags)
	fmt.Printf("blobs        : %d (%s) · vectors: %d · events: %d · conflicts: %d\n",
		st.Blobs, humanBytes(st.BlobBytes), st.Vectors, st.Events, st.ConflictsOpen)
	fmt.Printf("embedding    : %s\n", orNone(st.Embedder))
	for _, w := range st.Warnings {
		fmt.Printf("warning      : %s\n", w)
	}
	return nil
}

func cmdDoctor(args []string) error {
	fs := newFlagSet("doctor")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, true, false)
	if err != nil {
		return err
	}
	defer b.Close()
	issues := 0
	say := func(ok bool, format string, a ...any) {
		mark := "[ok] "
		if !ok {
			mark = "[!!] "
			issues++
		}
		fmt.Printf(mark+format+"\n", a...)
	}
	if err := b.Store().Verify(); err != nil {
		say(false, "SQLite integrity_check gagal: %v", err)
	} else {
		say(true, "SQLite integrity_check ok")
	}
	st := b.Status()
	say(st.Meta.VaultID != "", "vault_id=%s device_id=%s", st.Meta.VaultID, st.Meta.DeviceID)
	say(true, "isi: %d catatan, %d memori atomik, %d blob (%s)", st.Notes, st.Atoms, st.Blobs, humanBytes(st.BlobBytes))
	say(st.ConflictsOpen == 0, "konflik sync terbuka: %d", st.ConflictsOpen)
	if st.Embedder == "" {
		fmt.Println("[..] embedding: mode lexical (FTS5+stemmer+fuzzy)")
	} else {
		say(true, "embedding aktif: %s", st.Embedder)
	}
	if issues == 0 {
		fmt.Println("\nsehat. tidak ada masalah.")
	}
	return nil
}

func cmdCompact(args []string) error {
	fs := newFlagSet("compact")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, false, true)
	if err != nil {
		return err
	}
	defer b.Close()
	before := b.Status().FileSize
	if err := b.Store().Compact(); err != nil {
		return err
	}
	after := b.Status().FileSize
	fmt.Printf("OK compact: %s → %s\n", humanBytes(before), humanBytes(after))
	return nil
}

func cmdReembed(args []string) error {
	fs := newFlagSet("reembed")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()
	n, err := b.Reembed(context.Background())
	if err != nil {
		return err
	}
	fmt.Printf("OK %d item di-embed (int8) dengan %s\n", n, b.EmbedderName())
	return nil
}

func printWriteResult(res brain.WriteResult) {
	fmt.Printf("OK id=%s", res.ID)
	if res.Path != "" {
		fmt.Printf(" path=%s", res.Path)
	}
	if res.VectorKey != "" {
		fmt.Printf(" vector=%s", res.VectorKey)
	}
	fmt.Println()
	for _, n := range res.Notes {
		fmt.Println("note:", n)
	}
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func orNone(s string) string {
	if s == "" {
		return "lexical (tanpa provider vektor)"
	}
	return s
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}

func readBodySource(src string) (string, error) {
	if src == "-" {
		d, err := io.ReadAll(os.Stdin)
		return string(d), err
	}
	d, err := os.ReadFile(src)
	return string(d), err
}

func stdinPiped() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice == 0
}
