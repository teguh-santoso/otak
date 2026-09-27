package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otak/internal/brain"
	"otak/internal/format"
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

// parseArgs allows positional args before flags: `otak update <id> --body ...`.
// The stdlib flag package stops at the first non-flag argument, so leading
// positionals are split off first.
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

func wasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

// openBrainRead prefers a locked read-only snapshot, falling back to an
// unlocked read when another process owns the container.
func openBrainRead(path string) (*brain.Brain, error) {
	b, err := brain.Open(brain.Options{Path: path, ReadOnly: true, NoBlock: true})
	if err == nil {
		return b, nil
	}
	if !strings.Contains(err.Error(), store.ErrBusy.Error()) {
		return nil, err
	}
	st, err := store.OpenUnlocked(path)
	if err != nil {
		return nil, err
	}
	return brain.Wrap(st), nil
}

func cmdInit(args []string) error {
	fs := newFlagSet("init")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(*file); err == nil {
		return fmt.Errorf("%s sudah ada", *file)
	}
	s, err := store.Init(*file)
	if err != nil {
		return err
	}
	defer s.Close()
	fmt.Printf("OK membuat %s (OTAK1 v%d.%d)\n", *file, format.VersionMajor, format.VersionMinor)
	fmt.Println("langkah berikutnya: otak add --title \"...\" --body \"...\"")
	return nil
}

func cmdServe(args []string, version string) error {
	fs := newFlagSet("serve")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()

	st := b.Status()
	fmt.Fprintf(os.Stderr, "otak serve v%s\n", version)
	fmt.Fprintf(os.Stderr, "  file     : %s (%s, %d record)\n", st.Path, humanBytes(st.FileSize), st.Records)
	fmt.Fprintf(os.Stderr, "  embedder : %s\n", orNone(st.Embedder))
	for _, w := range b.Warnings() {
		fmt.Fprintf(os.Stderr, "  warning  : %s\n", w)
	}
	fmt.Fprintln(os.Stderr, "  MCP stdio aktif — siap melayani agen.")
	return mcp.Serve(context.Background(), b, version)
}

func cmdAdd(args []string) error {
	fs := newFlagSet("add")
	file := addFileFlag(fs)
	id := fs.String("id", "", "id (maks 32 char [a-z0-9_-]); kosongkan untuk otomatis")
	typ := fs.String("type", format.TypeFact, "fact|decision|preferensi|episode|skill|asset")
	scope := fs.String("scope", "shared", "namespace penulis")
	title := fs.String("title", "", "judul satu baris (maks 80 char)")
	body := fs.String("body", "", "isi memori (maks 400 char)")
	bodyFile := fs.String("body-file", "", "baca body dari file (\"-\" = stdin)")
	lang := fs.String("lang", "", "id atau en")
	source := fs.String("source", "", "asal sesi/agen")
	caption := fs.String("caption", "", "wajib untuk --type asset")
	ocr := fs.String("ocr", "", "teks OCR untuk asset")
	image := fs.String("image", "", "path file gambar (otomatis type=asset)")
	var tags stringList
	fs.Var(&tags, "tag", "tag (bisa diulang, atau dipisah koma)")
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
		if err != nil {
			return err
		}
		bodyText = string(data)
	}

	rec := &format.Record{
		ID: *id, Type: *typ, Scope: *scope, Title: *title, Body: strings.TrimSpace(bodyText),
		Tags: parseTags(tags), Lang: *lang, Source: *source, Caption: *caption, OCR: *ocr,
	}

	var (
		imgData []byte
		imgMime byte
	)
	if *image != "" {
		data, err := os.ReadFile(*image)
		if err != nil {
			return err
		}
		if len(data) > format.MaxBlobSize {
			return fmt.Errorf("gambar terlalu besar: %d>%d byte", len(data), format.MaxBlobSize)
		}
		imgData = data
		imgMime = format.GuessMIMECode(*image)
		if !wasSet(fs, "type") {
			rec.Type = format.TypeAsset
		}
		if rec.Caption == "" {
			return fmt.Errorf("asset butuh --caption (teks yang dibaca model)")
		}
		rec.MIME = format.MIMEType(imgMime)
		sum := sha256.Sum256(data)
		rec.SHA256 = hex.EncodeToString(sum[:])
	}

	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()

	res, err := b.Write(context.Background(), rec)
	if err != nil {
		return err
	}
	if imgData != nil {
		if _, err := b.PutImage(res.ID, imgMime, imgData); err != nil {
			return err
		}
	}
	printWriteResult(res)
	return nil
}

func cmdSearch(args []string) error {
	fs := newFlagSet("search")
	file := addFileFlag(fs)
	scope := fs.String("scope", "", "filter namespace")
	typ := fs.String("type", "", "filter tipe")
	limit := fs.Int("limit", 5, "jumlah hasil")
	var tags stringList
	fs.Var(&tags, "tag", "filter tag")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(pos, " "))
	if query == "" && *scope == "" && *typ == "" {
		return fmt.Errorf("isi kata kunci, atau pakai `otak list`")
	}

	b, err := openBrainRead(*file)
	if err != nil {
		return err
	}
	defer b.Close()

	hits, notes := b.Search(context.Background(), search.Query{
		Text: query, Scope: *scope, Type: *typ, Tags: parseTags(tags), Limit: *limit,
	})
	for _, n := range notes {
		fmt.Println("note:", n)
	}
	if len(hits) == 0 {
		fmt.Println("tidak ada hasil")
		return nil
	}
	for i, h := range hits {
		r := h.Record
		fmt.Printf("%d. [%s] %s %s %s | %s :: %s\n",
			i+1, r.ID, r.Type, r.Scope,
			time.Unix(r.Created, 0).UTC().Format("2006-01-02"),
			oneLine(r.Title), oneLine(r.Body))
	}
	return nil
}

func cmdList(args []string) error {
	fs := newFlagSet("list")
	file := addFileFlag(fs)
	scope := fs.String("scope", "", "filter namespace")
	typ := fs.String("type", "", "filter tipe")
	limit := fs.Int("limit", 20, "jumlah hasil")
	if err := fs.Parse(args); err != nil {
		return err
	}

	b, err := openBrainRead(*file)
	if err != nil {
		return err
	}
	defer b.Close()

	hits, _ := b.Search(context.Background(), search.Query{
		Scope: *scope, Type: *typ, Limit: *limit,
	})
	if len(hits) == 0 {
		fmt.Println("belum ada memori")
		return nil
	}
	for i, h := range hits {
		r := h.Record
		fmt.Printf("%d. [%s] %s %s %s | %s\n",
			i+1, r.ID, r.Type, r.Scope,
			time.Unix(r.Created, 0).UTC().Format("2006-01-02"), oneLine(r.Title))
	}
	return nil
}

func cmdGet(args []string) error {
	fs := newFlagSet("get")
	file := addFileFlag(fs)
	save := fs.String("save", "", "simpan gambar asset ke direktori ini")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak get <id>")
	}
	id := pos[0]

	b, err := openBrainRead(*file)
	if err != nil {
		return err
	}
	defer b.Close()

	r, ok := b.Get(id)
	if !ok {
		return fmt.Errorf("id %q tidak ditemukan", id)
	}
	fmt.Println(brain.FormatRecord(r))

	if *save != "" && r.Type == format.TypeAsset && r.SHA256 != "" {
		data, mime, err := b.ReadImage(r.ID)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(*save, 0o755); err != nil {
			return err
		}
		name := filepath.Join(*save, fmt.Sprintf("%s%s", r.ID, extForMime(mime)))
		if err := os.WriteFile(name, data, 0o644); err != nil {
			return err
		}
		fmt.Printf("gambar disimpan: %s (%s)\n", name, humanBytes(int64(len(data))))
	}
	return nil
}

func cmdUpdate(args []string) error {
	fs := newFlagSet("update")
	file := addFileFlag(fs)
	typ := fs.String("type", "", "ganti tipe")
	scope := fs.String("scope", "", "ganti namespace")
	title := fs.String("title", "", "judul baru")
	body := fs.String("body", "", "isi baru")
	bodyFile := fs.String("body-file", "", "baca body baru dari file")
	caption := fs.String("caption", "", "caption baru untuk asset")
	var tags stringList
	fs.Var(&tags, "tag", "ganti tag")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("pakai: otak update <id> --title ... --body ...")
	}
	id := pos[0]

	bodyText := *body
	if *bodyFile != "" {
		data, err := readBodySource(*bodyFile)
		if err != nil {
			return err
		}
		bodyText = data
	}

	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()

	res, err := b.Update(context.Background(), id, func(r *format.Record) {
		if *typ != "" {
			r.Type = *typ
		}
		if *scope != "" {
			r.Scope = *scope
		}
		if *title != "" {
			r.Title = *title
		}
		if bodyText != "" {
			r.Body = strings.TrimSpace(bodyText)
		}
		if *caption != "" {
			r.Caption = *caption
		}
		if len(tags) > 0 {
			r.Tags = parseTags(tags)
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
	b, err := openBrain(*file, false, false)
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
	scope := fs.String("scope", "", "filter namespace")
	limit := fs.Int("limit", 40, "jumlah memori maksimal")
	budget := fs.Int("budget", 8000, "batas byte output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrainRead(*file)
	if err != nil {
		return err
	}
	defer b.Close()
	fmt.Println(b.Briefing(brain.BriefingOpts{
		MaxItems: *limit, MaxBytes: *budget, Scope: *scope,
	}))
	return nil
}

func cmdStats(args []string) error {
	fs := newFlagSet("stats")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrainRead(*file)
	if err != nil {
		return err
	}
	defer b.Close()
	printStatus(b.Status())
	return nil
}

func cmdDoctor(args []string) error {
	fs := newFlagSet("doctor")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	issues := 0
	say := func(ok bool, format string, a ...any) {
		mark := "[ok] "
		if !ok {
			mark = "[!!] "
			issues++
		}
		fmt.Printf(mark+format+"\n", a...)
	}

	// Lock availability: is another process writing right now?
	if s, err := store.OpenTry(*file, true); err == nil {
		say(true, "file terbuka, tidak dikunci proses lain")
		s.Close()
	} else if strings.Contains(err.Error(), store.ErrBusy.Error()) {
		say(true, "file sedang dipegang proses lain (server aktif — ini normal)")
	} else {
		return err
	}

	b, err := openBrainRead(*file)
	if err != nil {
		return err
	}
	defer b.Close()
	st := b.Status()

	say(st.Header.VersionMajor == format.VersionMajor,
		"format OTAK1 v%d.%d", st.Header.VersionMajor, st.Header.VersionMinor)
	say(st.Records > 0 || st.FileSize > 0,
		"container: %s · %s · %d record", st.Path, humanBytes(st.FileSize), st.Records)
	say(st.TrailingBytes == 0, "tail file bersih (%d byte korup terdeteksi)", st.TrailingBytes)
	say(st.UnknownFrames == 0, "frame tak dikenal: %d (abaikan bila versi format lebih baru)", st.UnknownFrames)

	if st.Embedder == "" {
		fmt.Println("[..] embedding: tidak ada provider → pencarian kata saja (Ollama + model embed untuk vektor)")
	} else {
		keyOK := st.Meta.EmbeddingKey == "" || strings.HasPrefix(st.Meta.EmbeddingKey, st.Embedder)
		say(keyOK, "embedding: mesin=%s file=%s", st.Embedder, orNone(st.Meta.EmbeddingKey))
	}
	for _, w := range st.Warnings {
		if strings.Contains(w, "tidak ada provider") {
			continue // sudah dicetak di atas
		}
		fmt.Println("[..]", w)
	}

	if issues == 0 {
		fmt.Println("\nsehat. tidak ada tindakan yang diperlukan.")
	} else {
		fmt.Printf("\n%d masalah ditemukan.\n", issues)
	}
	return nil
}

func cmdCompact(args []string) error {
	fs := newFlagSet("compact")
	file := addFileFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := openBrain(*file, false, false)
	if err != nil {
		return err
	}
	defer b.Close()
	before := b.Status().FileSize
	if err := b.Compact(); err != nil {
		return err
	}
	after := b.Status().FileSize
	fmt.Printf("OK kompaksi: %s → %s (hemat %s)\n",
		humanBytes(before), humanBytes(after), humanBytes(before-after))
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
	if b.EmbedderName() == "" {
		return fmt.Errorf("tidak ada provider embedding (jalankan Ollama, atau set OTAK_EMBED_MODEL)")
	}
	ctx := context.Background()
	n, err := b.Reembed(ctx)
	if err != nil {
		return fmt.Errorf("berhenti setelah %d record: %w", n, err)
	}
	st := b.Status()
	fmt.Printf("OK %d record di-embed ulang dengan %s\n", n, st.Meta.EmbeddingKey)
	return nil
}

// helpers

func printWriteResult(res brain.WriteResult) {
	fmt.Printf("OK id=%s", res.ID)
	if res.VectorKey != "" {
		fmt.Printf(" vector=%s", res.VectorKey)
	}
	fmt.Println()
	for _, n := range res.Notes {
		fmt.Println("note:", n)
	}
}

func printStatus(st brain.Status) {
	fmt.Printf("file         : %s\n", st.Path)
	fmt.Printf("format       : OTAK1 v%d.%d · %s\n", st.Header.VersionMajor, st.Header.VersionMinor, humanBytes(st.FileSize))
	fmt.Printf("record       : %d live · %d tombstone · %d supersede\n", st.Records, st.Tombstones, st.Supersedes)
	fmt.Printf("index        : %d dokumen · %d vektor · %d blob (%s)\n", st.IndexSize, st.Vectors, st.Blobs, humanBytes(st.BlobBytes))
	fmt.Printf("embedding    : %s\n", orNone(st.Embedder))
	if st.Meta.EmbeddingKey != "" {
		fmt.Printf("key file     : %s\n", st.Meta.EmbeddingKey)
	}
	for _, w := range st.Warnings {
		fmt.Printf("warning      : %s\n", w)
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
		return "tanpa provider"
	}
	return s
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}

func readBodySource(src string) (string, error) {
	if src == "-" {
		data, err := io.ReadAll(os.Stdin)
		return string(data), err
	}
	data, err := os.ReadFile(src)
	return string(data), err
}

func stdinPiped() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice == 0
}

func extForMime(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".bin"
	}
}
