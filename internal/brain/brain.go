// Package brain ties the container store, the search index and the embedder
// together into the single object used by the CLI and the MCP server.
package brain

import (
	"context"
	"crypto/rand"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"otak/internal/embed"
	"otak/internal/format"
	"otak/internal/search"
	"otak/internal/store"
)

// Options configures Open.
type Options struct {
	Path     string
	ReadOnly bool
	// NoEmbedder disables provider detection (tests, hermetic runs).
	NoEmbedder bool
	// NoBlock returns store.ErrBusy instead of waiting for the file lock.
	NoBlock bool
	// Embedder overrides provider detection (tests).
	Embedder embed.Embedder
}

// Brain is one open data.otak container plus its in-memory index.
type Brain struct {
	mu     sync.Mutex
	store  *store.Store
	engine *search.Engine
	emb    embed.Embedder
	warn   []string
}

// Open loads the container and builds the index.
func Open(opts Options) (*Brain, error) {
	openFn := store.Open
	if opts.NoBlock {
		openFn = store.OpenTry
	}
	st, err := openFn(opts.Path, opts.ReadOnly)
	if err != nil {
		return nil, err
	}
	emb := opts.Embedder
	if emb == nil && !opts.NoEmbedder {
		emb = embed.Detect(context.Background())
	}
	b := newBrain(st, emb)
	b.refreshWarnings()
	return b, nil
}

// Wrap builds a Brain around an already-open store (lock fallback paths).
func Wrap(st *store.Store) *Brain {
	b := newBrain(st, embed.Detect(context.Background()))
	b.refreshWarnings()
	return b
}

func newBrain(st *store.Store, emb embed.Embedder) *Brain {
	b := &Brain{store: st, engine: search.New(), emb: emb}
	for _, rec := range st.List() {
		b.engine.Index(rec)
		for key, vec := range st.Vectors(rec.ID) {
			b.engine.SetVector(rec.ID, key, vec)
		}
	}
	return b
}

// Close releases the container lock.
func (b *Brain) Close() error { return b.store.Close() }

// Store exposes the underlying container (CLI maintenance commands).
func (b *Brain) Store() *store.Store { return b.store }

// Path returns the container path.
func (b *Brain) Path() string { return b.store.Path() }

// EmbedderName reports the active embedding provider, or "" when lexical only.
func (b *Brain) EmbedderName() string {
	if b.emb == nil {
		return ""
	}
	return b.emb.Name()
}

// Warnings are human/model-readable notes about degraded modes.
func (b *Brain) Warnings() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.warn))
	copy(out, b.warn)
	return out
}

func (b *Brain) refreshWarnings() {
	var w []string
	if b.emb == nil {
		w = append(w, "embedding: tidak ada provider (Ollama tidak terdeteksi) → pencarian kata saja")
	}
	meta := b.store.Meta()
	if meta.EmbeddingKey != "" && b.emb != nil && b.emb.Key() != "" && b.emb.Key() != meta.EmbeddingKey {
		w = append(w, fmt.Sprintf("embedding_key berbeda: file=%s mesin=%s → jalankan `otak reembed`", meta.EmbeddingKey, b.emb.Key()))
	}
	b.warn = w
}

// Get returns one live record.
func (b *Brain) Get(id string) (*format.Record, bool) { return b.store.Get(id) }

// List returns live records, newest first.
func (b *Brain) List() []*format.Record { return b.store.List() }

// WriteResult reports what happened when a record was written.
type WriteResult struct {
	ID        string
	VectorKey string
	Notes     []string
}

// Write validates, stores, indexes and (when possible) embeds a record.
func (b *Brain) Write(ctx context.Context, rec *format.Record) (WriteResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if rec.ID == "" {
		rec.ID = b.newID()
	}
	if rec.Created == 0 {
		rec.Created = time.Now().Unix()
	}
	if rec.Updated == 0 {
		rec.Updated = rec.Created
	}
	if rec.Lang == "" {
		rec.Lang = "id"
	}
	if err := rec.Validate(); err != nil {
		return WriteResult{}, err
	}
	if err := b.store.Add(rec); err != nil {
		return WriteResult{}, err
	}
	b.engine.Index(rec)

	res := WriteResult{ID: rec.ID}
	res.Notes = append(res.Notes, b.similarLocked(rec)...)
	key := b.embedRecordLocked(ctx, rec)
	res.VectorKey = key
	b.refreshWarnings()
	return res, nil
}

// Update supersedes oldID with a modified copy of it (append-only lineage).
func (b *Brain) Update(ctx context.Context, oldID string, mutate func(*format.Record)) (WriteResult, error) {
	b.mu.Lock()
	old, ok := b.store.Get(oldID)
	b.mu.Unlock()
	if !ok {
		return WriteResult{}, fmt.Errorf("%w: %s", store.ErrNotFound, oldID)
	}
	if mutate != nil {
		mutate(old)
	}
	old.ID = ""
	old.Supersedes = ""
	old.Created = 0
	old.Updated = 0

	b.mu.Lock()
	defer b.mu.Unlock()
	if old.ID == "" {
		old.ID = b.newID()
	}
	old.Created = time.Now().Unix()
	old.Updated = old.Created
	if old.Lang == "" {
		old.Lang = "id"
	}
	if err := old.Validate(); err != nil {
		return WriteResult{}, err
	}
	if err := b.store.Supersede(oldID, old); err != nil {
		return WriteResult{}, err
	}
	b.engine.Remove(oldID)
	b.engine.Index(old)

	res := WriteResult{ID: old.ID}
	res.Notes = append(res.Notes, "record lama "+oldID+" digantikan (append-only)")
	res.VectorKey = b.embedRecordLocked(ctx, old)
	b.refreshWarnings()
	return res, nil
}

// Forget tombstones a record.
func (b *Brain) Forget(id, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.store.Tombstone(id, reason); err != nil {
		return err
	}
	b.engine.Remove(id)
	return nil
}

// Search runs hybrid retrieval. The query is embedded when the provider is
// compatible with the file's embedding_key.
func (b *Brain) Search(ctx context.Context, q search.Query) ([]search.Hit, []string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	var notes []string
	if b.emb != nil && q.Text != "" {
		vec, err := b.emb.Embed(ctx, q.Text)
		if err == nil {
			key := b.emb.Key()
			fileKey := b.store.Meta().EmbeddingKey
			switch {
			case fileKey == "":
				q.Vector, q.VectorKey = vec, key
			case fileKey == key:
				q.Vector, q.VectorKey = vec, key
			default:
				notes = append(notes, fmt.Sprintf("vektor diabaikan: file=%s mesin=%s", fileKey, key))
			}
		} else {
			notes = append(notes, "embedding gagal: "+err.Error())
		}
	}
	hits := b.engine.Search(q)
	b.refreshWarnings()
	return hits, notes
}

// Briefing renders the deterministic context packet (docs: lemah-ramah).
func (b *Brain) Briefing(opts BriefingOpts) string {
	b.mu.Lock()
	recs := b.store.List()
	meta := b.store.Meta()
	b.mu.Unlock()
	return renderBriefing(recs, meta, opts, b.EmbedderName())
}

// Status is the health report behind brain_status / `otak stats`.
type Status struct {
	store.Stats
	Embedder  string   `json:"embedder"`
	IndexSize int      `json:"index_size"`
	Warnings  []string `json:"warnings,omitempty"`
}

// Status snapshots container + index health.
func (b *Brain) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.store.Stats()
	st.Meta = b.store.Meta()
	return Status{
		Stats:     st,
		Embedder:  b.EmbedderName(),
		IndexSize: b.engine.Len(),
		Warnings:  b.warn,
	}
}

// Reembed rewrites every vector with the current provider and updates META.
func (b *Brain) Reembed(ctx context.Context) (int, error) {
	if b.emb == nil {
		return 0, fmt.Errorf("tidak ada provider embedding (jalankan Ollama atau set OTAK_EMBED_MODEL)")
	}
	b.mu.Lock()
	recs := b.store.List()
	b.mu.Unlock()

	done := 0
	for _, rec := range recs {
		vec, err := b.emb.Embed(ctx, embedText(rec))
		if err != nil {
			return done, err
		}
		b.mu.Lock()
		err = b.store.PutVector(rec.ID, b.emb.Key(), vec)
		if err == nil {
			b.engine.SetVector(rec.ID, b.emb.Key(), vec)
			done++
		}
		b.mu.Unlock()
		if err != nil {
			return done, err
		}
	}
	b.mu.Lock()
	err := b.store.SetMeta(format.Meta{EmbeddingKey: b.emb.Key(), Schema: 1})
	if err == nil {
		b.refreshWarnings()
	}
	b.mu.Unlock()
	return done, err
}

// Compact rewrites the container, dropping dead events.
func (b *Brain) Compact() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.store.Compact()
}

// ReadImage returns the blob referenced by an asset record.
func (b *Brain) ReadImage(id string) ([]byte, string, error) {
	rec, ok := b.store.Get(id)
	if !ok {
		return nil, "", fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	if rec.Type != format.TypeAsset || rec.SHA256 == "" {
		return nil, "", fmt.Errorf("record %s bukan asset dengan blob", id)
	}
	sha, err := format.ParseSHA256(rec.SHA256)
	if err != nil {
		return nil, "", err
	}
	data, mime, err := b.store.ReadBlob(sha)
	if err != nil {
		return nil, "", err
	}
	return data, format.MIMEType(mime), nil
}

// PutImage stores binary data against an asset record.
func (b *Brain) PutImage(id string, mime byte, data []byte) (string, error) {
	sum, err := b.store.PutBlob(id, mime, data)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sum), nil
}

// embedRecordLocked embeds a record's text and stores the vector.
// Caller must hold b.mu.
func (b *Brain) embedRecordLocked(ctx context.Context, rec *format.Record) string {
	if b.emb == nil {
		return ""
	}
	vec, err := b.emb.Embed(ctx, embedText(rec))
	if err != nil {
		return ""
	}
	key := b.emb.Key()
	if fileKey := b.store.Meta().EmbeddingKey; fileKey != "" && fileKey != key {
		return "" // provider differs from the file: stay lexical
	}
	if err := b.store.PutVector(rec.ID, key, vec); err != nil {
		return ""
	}
	b.engine.SetVector(rec.ID, key, vec)
	if b.store.Meta().EmbeddingKey != key {
		_ = b.store.SetMeta(format.Meta{EmbeddingKey: key, Schema: 1})
	}
	return key
}

// similarLocked advises about near-duplicate titles in the same scope.
func (b *Brain) similarLocked(rec *format.Record) []string {
	hits := b.engine.Search(search.Query{
		Text:  rec.Title,
		Scope: rec.Scope,
		Limit: 3,
	})
	var notes []string
	for _, h := range hits {
		if h.Record.ID == rec.ID {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(h.Record.Title), strings.TrimSpace(rec.Title)) {
			notes = append(notes, fmt.Sprintf("mirip dengan [%s] %s — pertimbangkan update", h.Record.ID, h.Record.Title))
			break
		}
	}
	return notes
}

// newID mints a unique 6-character id (Crockford-ish base32, lowercase).
func (b *Brain) newID() string {
	const alpha = "0123456789abcdefghjkmnpqrstvwxyz"
	for attempt := 0; attempt < 32; attempt++ {
		var buf [6]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
		}
		id := make([]byte, 6)
		for i, c := range buf {
			id[i] = alpha[int(c)%len(alpha)]
		}
		if _, ok := b.store.Get(string(id)); !ok {
			return string(id)
		}
	}
	return fmt.Sprintf("r%d", time.Now().UnixNano()%100000000)
}

func embedText(rec *format.Record) string {
	var sb strings.Builder
	sb.WriteString(rec.Title)
	sb.WriteString(". ")
	sb.WriteString(rec.Body)
	if rec.Caption != "" {
		sb.WriteString(". ")
		sb.WriteString(rec.Caption)
	}
	if len(rec.Tags) > 0 {
		sb.WriteString(". tags: ")
		sb.WriteString(strings.Join(rec.Tags, ", "))
	}
	return sb.String()
}

// FormatRecord renders one record as plain, model-friendly text.
func FormatRecord(r *format.Record) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "id: %s\ntype: %s\nscope: %s\nlang: %s\ncreated: %s\n",
		r.ID, r.Type, r.Scope, r.Lang,
		time.Unix(r.Created, 0).UTC().Format("2006-01-02 15:04"))
	if r.Updated != r.Created {
		fmt.Fprintf(&sb, "updated: %s\n", time.Unix(r.Updated, 0).UTC().Format("2006-01-02 15:04"))
	}
	if len(r.Tags) > 0 {
		fmt.Fprintf(&sb, "tags: %s\n", strings.Join(r.Tags, ", "))
	}
	if r.Supersedes != "" {
		fmt.Fprintf(&sb, "supersedes: %s\n", r.Supersedes)
	}
	if r.Source != "" {
		fmt.Fprintf(&sb, "source: %s\n", r.Source)
	}
	if r.Type == format.TypeAsset {
		fmt.Fprintf(&sb, "caption: %s\n", r.Caption)
		if r.OCR != "" {
			fmt.Fprintf(&sb, "ocr: %s\n", r.OCR)
		}
		if r.SHA256 != "" {
			fmt.Fprintf(&sb, "sha256: %s\n", r.SHA256)
		}
	}
	fmt.Fprintf(&sb, "title: %s\nbody:\n%s", oneLine(r.Title), r.Body)
	return sb.String()
}

// BriefingOpts bounds the context packet.
type BriefingOpts struct {
	MaxBytes int // default 8000
	MaxItems int // default 40
	Scope    string
}

// briefingPriority fixes the reading order for small models: decisions first,
// running context last.
var briefingPriority = []string{
	format.TypeDecision, format.TypePreferensi, format.TypeSkill,
	format.TypeFact, format.TypeAsset, format.TypeEpisode,
}

func renderBriefing(recs []*format.Record, meta format.Meta, opts BriefingOpts, embName string) string {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 8000
	}
	if opts.MaxItems <= 0 {
		opts.MaxItems = 40
	}
	byType := map[string][]*format.Record{}
	for _, r := range recs {
		if opts.Scope != "" && r.Scope != opts.Scope {
			continue
		}
		byType[r.Type] = append(byType[r.Type], r)
	}
	for _, list := range byType {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Created != list[j].Created {
				return list[i].Created > list[j].Created
			}
			return list[i].ID < list[j].ID
		})
	}

	// Reserve room for the header so the hard byte budget covers the whole packet.
	budget := opts.MaxBytes - 160
	if budget < 0 {
		budget = 0
	}
	var lines []string
	used := 0
	n := 0
loop:
	for _, t := range briefingPriority {
		for _, r := range byType[t] {
			if n >= opts.MaxItems {
				break loop
			}
			line := renderLine(r, n+1)
			if used+len(line)+1 > budget {
				break loop
			}
			lines = append(lines, line)
			used += len(line) + 1
			n++
		}
	}

	head := fmt.Sprintf("OTAK briefing · %d/%d record · %.1fKB", n, len(recs), float64(used)/1024)
	if embName != "" {
		head += " · " + embName
	} else {
		head += " · lexical"
	}
	head += "\ncommands: brain_search(q) · brain_get(id) · brain_write · brain_forget"
	if len(lines) == 0 {
		return head + "\n(belum ada memori)"
	}
	return head + "\n" + strings.Join(lines, "\n")
}

func renderLine(r *format.Record, idx int) string {
	scope := ""
	if r.Scope != "" && r.Scope != "shared" {
		scope = "@" + r.Scope
	}
	date := time.Unix(r.Created, 0).UTC().Format("2006-01-02")
	return fmt.Sprintf("%d. [%s] %s%s %s | %s :: %s",
		idx, r.ID, r.Type, scope, date, oneLine(r.Title), oneLine(r.Body))
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	return s
}
