// Package brain ties the SQLite v2 store, hybrid search engine, context
// packer, Markdown parser, and embedding provider into one clean API shared by
// the CLI, MCP server (stdio & HTTP), Web UI, and Sync Hub.
package brain

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otak/internal/contextpack"
	"otak/internal/embed"
	"otak/internal/markdown"
	"otak/internal/search"
	"otak/internal/store"
)

// Options configures Open.
type Options struct {
	Path       string
	ReadOnly   bool
	NoEmbedder bool
	Embedder   embed.Embedder
}

// Brain wraps an open .otak vault plus its embedder.
type Brain struct {
	mu    sync.Mutex
	store *store.Store
	emb   embed.Embedder
	warn  []string
}

// Open opens an existing .otak vault.
func Open(opts Options) (*Brain, error) {
	st, err := store.Open(opts.Path, opts.ReadOnly)
	if err != nil {
		return nil, err
	}
	emb := opts.Embedder
	if emb == nil && !opts.NoEmbedder {
		emb = embed.Detect(context.Background())
	}
	b := &Brain{store: st, emb: emb}
	b.refreshWarnings()
	return b, nil
}

// Wrap wraps an already-open Store.
func Wrap(st *store.Store, emb embed.Embedder) *Brain {
	b := &Brain{store: st, emb: emb}
	b.refreshWarnings()
	return b
}

// Close closes the underlying vault.
func (b *Brain) Close() error { return b.store.Close() }

// Store exposes the underlying store.
func (b *Brain) Store() *store.Store { return b.store }

// Path returns the vault file path.
func (b *Brain) Path() string { return b.store.Path() }

// Embedder returns the active embedding provider (or nil).
func (b *Brain) Embedder() embed.Embedder { return b.emb }

// EmbedderName reports the active embedding provider name or "".
func (b *Brain) EmbedderName() string {
	if b.emb == nil {
		return ""
	}
	return b.emb.Name()
}

// Warnings returns model/user-facing health notes.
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
		w = append(w, "embedding: mode lexical FTS5+stemmer+fuzzy (set Ollama / GOOGLE_AI_API_KEY / OTAK_OPENAI_BASE / OTAK_HUB_URL untuk vektor semantik)")
	}
	st := b.store.Stats()
	if st.ConflictsOpen > 0 {
		w = append(w, fmt.Sprintf("%d konflik sync belum diselesaikan → jalankan `otak conflicts` atau buka Web UI", st.ConflictsOpen))
	}
	b.warn = w
}

// WriteResult summarizes a write operation (note or atom).
type WriteResult struct {
	ID         string
	Path       string
	VectorKey  string
	Notes      []string
	DupBlocked bool
}

// WriteAtom validates (with auto-normalize, ambiguity guardrails, and smart dedup)
// and persists an atomic AI memory.
func (b *Brain) WriteAtom(ctx context.Context, it *store.Item, force bool) (WriteResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if it.Kind == "" {
		it.Kind = store.KindFact
	}
	if !store.IsAtomKind(it.Kind) {
		return WriteResult{}, fmt.Errorf("kind %q bukan memori atomik (gunakan fact, decision, preferensi, episode, skill, asset; untuk catatan panjang gunakan note_write)", it.Kind)
	}
	contextpack.NormalizeAtom(it)
	if err := it.Validate(); err != nil {
		return WriteResult{}, err
	}

	var notes []string
	if warn := contextpack.CheckAmbiguity(it); warn != "" {
		notes = append(notes, warn)
	}
	if !force {
		dups := contextpack.FindDuplicates(b.store, it)
		for _, d := range dups {
			if d.Exact || d.Score >= 0.80 {
				return WriteResult{
					ID:         d.Existing.ID,
					DupBlocked: true,
					Notes: []string{
						fmt.Sprintf("MIRIP [%s] %s — %s. Untuk ubah pakai brain_update(id=%q), atau panggil ulang dengan force=true bila memang fakta berbeda.",
							d.Existing.ID, d.Existing.Title, oneLine(d.Existing.Body), d.Existing.ID),
					},
				}, nil
			}
			if d.Conflict {
				notes = append(notes, fmt.Sprintf("cek konflik dengan [%s] %s (%s)", d.Existing.ID, d.Existing.Title, d.Existing.Kind))
			} else {
				notes = append(notes, fmt.Sprintf("mirip dengan [%s] %s — pertimbangkan brain_update", d.Existing.ID, d.Existing.Title))
			}
		}
	}

	if err := b.store.PutItem(it); err != nil {
		return WriteResult{}, err
	}
	vecKey := b.embedItemLocked(ctx, it)
	b.refreshWarnings()
	return WriteResult{ID: it.ID, VectorKey: vecKey, Notes: notes}, nil
}

// UpdateAtom supersedes oldID with a modified atom while preserving lineage.
func (b *Brain) UpdateAtom(ctx context.Context, oldID string, mutate func(*store.Item)) (WriteResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	old, ok := b.store.GetItem(oldID)
	if !ok {
		return WriteResult{}, fmt.Errorf("%w: %s", store.ErrNotFound, oldID)
	}
	next := *old
	next.ID = ""
	next.CreatedAt = 0
	next.BaseHLC = ""
	if mutate != nil {
		mutate(&next)
	}
	contextpack.NormalizeAtom(&next)
	if err := next.Validate(); err != nil {
		return WriteResult{}, err
	}
	if err := b.store.SupersedeItem(oldID, &next); err != nil {
		return WriteResult{}, err
	}
	vecKey := b.embedItemLocked(ctx, &next)
	b.refreshWarnings()
	return WriteResult{
		ID:        next.ID,
		VectorKey: vecKey,
		Notes:     []string{"menggantikan record lama " + oldID + " (append-only)"},
	}, nil
}

// WriteNote creates, replaces, or appends to a long-form Markdown note in the default workspace.
func (b *Brain) WriteNote(ctx context.Context, path, title, body, kind string, appendMode bool, tags []string) (WriteResult, error) {
	return b.WriteNoteInWorkspace(ctx, "default", path, title, body, kind, appendMode, tags)
}

// WriteNoteInWorkspace creates, replaces, or appends to a Markdown note inside workspace.
func (b *Brain) WriteNoteInWorkspace(ctx context.Context, workspace, path, title, body, kind string, appendMode bool, tags []string) (WriteResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ws := store.NormalizeWorkspaceSlug(workspace)
	_ = b.store.EnsureWorkspace(ws)

	if kind == "" {
		kind = store.KindNote
	}
	if !store.IsNoteKind(kind) {
		return WriteResult{}, fmt.Errorf("kind catatan tidak valid: %q (pilih: note, daily, doc, journal)", kind)
	}
	if kind == store.KindDaily && path == "" {
		today := time.Now().Format("2006-01-02")
		path = "daily/" + today + ".md"
		if title == "" {
			title = today
		}
	}
	if path == "" && title != "" {
		path = markdown.Slugify(title) + ".md"
	}
	if path != "" && !strings.HasSuffix(strings.ToLower(path), ".md") {
		path += ".md"
	}

	var existing *store.Item
	if path != "" {
		if it, ok := b.store.GetItemByRefInWorkspace(ws, path); ok && store.IsNoteKind(it.Kind) {
			existing = it
		}
	}
	var it *store.Item
	if existing != nil {
		it = existing
		if appendMode {
			sep := "\n\n"
			if strings.TrimSpace(it.Body) == "" || strings.HasSuffix(it.Body, "\n\n") {
				sep = ""
			} else if strings.HasSuffix(it.Body, "\n") {
				sep = "\n"
			}
			it.Body = it.Body + sep + body
		} else {
			it.Body = body
		}
		if title != "" {
			it.Title = title
		}
		if len(tags) > 0 {
			it.Tags = tags
		}
	} else {
		if title == "" {
			base := strings.TrimSuffix(filepath.Base(path), ".md")
			parsed := markdown.Parse(body, base)
			title = parsed.Title
		}
		it = &store.Item{
			Kind:       kind,
			Workspace:  ws,
			Path:       path,
			Scope:      "shared",
			Title:      title,
			Body:       body,
			Tags:       tags,
			Lang:       "id",
			Importance: 1,
			Status:     "active",
		}
	}

	if err := b.store.PutItem(it); err != nil {
		return WriteResult{}, err
	}
	vecKey := b.embedItemLocked(ctx, it)
	b.refreshWarnings()
	return WriteResult{ID: it.ID, Path: it.Path, VectorKey: vecKey}, nil
}

// GetOrCreateDaily returns today's daily note (creating it if missing).
func (b *Brain) GetOrCreateDaily(ctx context.Context, dateStr string) (*store.Item, error) {
	if dateStr == "" {
		dateStr = time.Now().Format("2006-01-02")
	}
	path := "daily/" + dateStr + ".md"
	if it, ok := b.store.GetItemByRef(path); ok && store.IsNoteKind(it.Kind) {
		return it, nil
	}
	tmpl := fmt.Sprintf("# %s\n\n## Fokus Hari Ini\n- [ ] \n\n## Catatan\n\n## Keputusan / Pelajaran\n", dateStr)
	res, err := b.WriteNote(ctx, path, dateStr, tmpl, store.KindDaily, false, []string{"daily"})
	if err != nil {
		return nil, err
	}
	it, _ := b.store.GetItem(res.ID)
	return it, nil
}

// Forget tombstones an item (atom or note).
func (b *Brain) Forget(id, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.store.DeleteItem(id, reason); err != nil {
		return err
	}
	b.refreshWarnings()
	return nil
}

// ReadSection returns either an atom, a full note, a note's outline, or a
// specific heading section (L3 progressive disclosure for small models).
func (b *Brain) ReadSection(ref, section string) (string, *store.Item, error) {
	it, ok := b.store.GetItemByRef(ref)
	if !ok {
		return "", nil, fmt.Errorf("%w: %q", store.ErrNotFound, ref)
	}
	b.store.RecordUsage([]string{it.ID})
	if store.IsAtomKind(it.Kind) {
		return FormatItem(it), it, nil
	}
	chunks := b.store.Chunks(it.ID)
	if section == "outline" {
		parsed := markdown.Parse(it.Body, it.Title)
		var sb strings.Builder
		fmt.Fprintf(&sb, "id: %s\npath: %s\ntitle: %s\nsummary: %s\noutline:\n", it.ID, it.Path, it.Title, it.Summary)
		for _, h := range parsed.Outline {
			fmt.Fprintf(&sb, "%s- %s (#%s)\n", strings.Repeat("  ", h.Level-1), h.Text, h.Anchor)
		}
		bls := b.store.Backlinks(it.ID)
		if len(bls) > 0 {
			sb.WriteString("backlinks:\n")
			for _, bl := range bls {
				fmt.Fprintf(&sb, "- [%s] %s (%s)\n", bl.SrcID, bl.SrcTitle, bl.SrcPath)
			}
		}
		return strings.TrimRight(sb.String(), "\n"), it, nil
	}
	if section != "" && section != "full" {
		secLow := strings.ToLower(strings.TrimPrefix(section, "#"))
		var matched []string
		for _, c := range chunks {
			if strings.Contains(strings.ToLower(c.HeadingPath), secLow) || strings.Contains(strings.ToLower(c.Anchor), secLow) {
				matched = append(matched, c.Text)
			}
		}
		if len(matched) == 0 {
			return fmt.Sprintf("section %q tidak ditemukan di %s. Pakai section='outline' untuk melihat daftar heading.", section, it.Path), it, nil
		}
		return fmt.Sprintf("[%s] %s · section: %s\n\n%s", it.ID, it.Path, section, strings.Join(matched, "\n\n")), it, nil
	}
	return FormatItem(it), it, nil
}

// Search executes hybrid search across atoms and notes.
func (b *Brain) Search(ctx context.Context, q search.Query) search.Result {
	b.mu.Lock()
	emb := b.emb
	q.DeviceID = b.store.DeviceID()
	b.mu.Unlock()

	if emb != nil && strings.TrimSpace(q.Text) != "" {
		if vec, err := emb.Embed(ctx, q.Text); err == nil {
			q.Vector = vec
			q.VectorKey = emb.Key()
		}
	}
	res := search.Search(b.store, q)
	var ids []string
	for _, h := range res.Hits {
		ids = append(ids, h.Item.ID)
	}
	b.store.RecordUsage(ids)
	return res
}

// Briefing renders L0/L1 core context bounded by budget_tokens.
func (b *Brain) Briefing(opts contextpack.PackOpts) string {
	opts.DeviceID = b.store.DeviceID()
	opts.EmbName = b.EmbedderName()
	opts.Conflicts = b.store.Stats().ConflictsOpen
	return contextpack.PackBriefing(b.store, opts)
}

// Context packs L0-L3 task-relevant context bounded by budget_tokens.
func (b *Brain) Context(ctx context.Context, opts contextpack.PackOpts) string {
	opts.DeviceID = b.store.DeviceID()
	opts.EmbName = b.EmbedderName()
	opts.Conflicts = b.store.Stats().ConflictsOpen
	if b.emb != nil && strings.TrimSpace(opts.Task) != "" {
		if vec, err := b.emb.Embed(ctx, opts.Task); err == nil {
			opts.QueryVec = vec
			opts.QueryVecKey = b.emb.Key()
		}
	}
	return contextpack.PackContext(b.store, opts)
}

// Status returns vault stats plus active embedder and warnings.
type Status struct {
	store.Stats
	Embedder string   `json:"embedder"`
	Warnings []string `json:"warnings,omitempty"`
}

// Status snapshots vault health.
func (b *Brain) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Status{
		Stats:    b.store.Stats(),
		Embedder: b.EmbedderName(),
		Warnings: append([]string(nil), b.warn...),
	}
}

// Reembed recomputes int8-quantized embeddings for all active items.
func (b *Brain) Reembed(ctx context.Context) (int, error) {
	if b.emb == nil {
		return 0, fmt.Errorf("tidak ada provider embedding (Ollama / GOOGLE_AI_API_KEY / OTAK_OPENAI_BASE / OTAK_HUB_URL)")
	}
	items := b.store.ListItems(store.ListFilter{Limit: 100000})
	done := 0
	for _, it := range items {
		txt := embedText(it)
		vec, err := b.emb.Embed(ctx, txt)
		if err != nil {
			return done, err
		}
		if err := b.store.PutVector(it.ID, "item", b.emb.Key(), vec); err != nil {
			return done, err
		}
		done++
	}
	if b.emb.Key() != "" {
		_ = b.store.SetMeta("embedding_key", b.emb.Key())
	}
	return done, nil
}

func (b *Brain) embedItemLocked(ctx context.Context, it *store.Item) string {
	if b.emb == nil {
		return ""
	}
	vec, err := b.emb.Embed(ctx, embedText(it))
	if err != nil {
		return ""
	}
	key := b.emb.Key()
	if err := b.store.PutVector(it.ID, "item", key, vec); err != nil {
		return ""
	}
	if b.store.Meta().EmbeddingKey == "" {
		_ = b.store.SetMeta("embedding_key", key)
	}
	return key
}

func embedText(it *store.Item) string {
	var sb strings.Builder
	sb.WriteString(it.Title)
	if it.Summary != "" && store.IsNoteKind(it.Kind) {
		sb.WriteString(". ")
		sb.WriteString(it.Summary)
	} else {
		sb.WriteString(". ")
		body := it.Body
		if len(body) > 1200 {
			body = body[:1200]
		}
		sb.WriteString(body)
	}
	if len(it.Tags) > 0 {
		sb.WriteString(". tags: ")
		sb.WriteString(strings.Join(it.Tags, ", "))
	}
	return sb.String()
}

// FormatItem renders an atom or note cleanly for CLI/MCP display.
func FormatItem(it *store.Item) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "id: %s\nkind: %s\nscope: %s\n", it.ID, it.Kind, it.Scope)
	if it.Path != "" {
		fmt.Fprintf(&sb, "path: %s\n", it.Path)
	}
	if it.Entity != "" {
		fmt.Fprintf(&sb, "entity: %s\n", it.Entity)
	}
	if it.Pinned {
		sb.WriteString("pinned: true\n")
	}
	if it.Importance > 1 {
		fmt.Fprintf(&sb, "importance: %d\n", it.Importance)
	}
	if len(it.Tags) > 0 {
		fmt.Fprintf(&sb, "tags: %s\n", strings.Join(it.Tags, ", "))
	}
	if it.SourceRef != "" {
		fmt.Fprintf(&sb, "source_ref: %s\n", it.SourceRef)
	}
	if it.Caption != "" {
		fmt.Fprintf(&sb, "caption: %s\n", it.Caption)
	}
	if it.SHA256 != "" {
		fmt.Fprintf(&sb, "sha256: %s\n", it.SHA256)
	}
	fmt.Fprintf(&sb, "device: %s\nupdated: %s\ntitle: %s\nbody:\n%s",
		it.DeviceID, time.Unix(it.UpdatedAt, 0).UTC().Format("2006-01-02 15:04"), it.Title, it.Body)
	return sb.String()
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}
