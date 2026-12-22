package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"otak/internal/hlc"
	"otak/internal/markdown"
)

// Store wraps one pure-Go SQLite .otak vault file.
type Store struct {
	mu       sync.Mutex
	path     string
	db       *sql.DB
	clock    *hlc.Clock
	readOnly bool
}

// Init creates a brand-new .otak vault at path. Fails if path already exists.
func Init(path string) (*Store, error) {
	if _, err := os.Stat(path); err == nil {
		return nil, fmt.Errorf("%s sudah ada", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	s, err := openDB(path, false)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(schemaSQL); err != nil {
		s.db.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("gagal membuat schema: %w", err)
	}
	vaultID := newUUID()
	deviceID := hlc.NewDeviceID()
	now := time.Now().Unix()
	meta := map[string]string{
		"vault_id":       vaultID,
		"schema_version": fmt.Sprintf("%d", SchemaVersion),
		"device_id":      deviceID,
		"created_at":     fmt.Sprintf("%d", now),
		"embedding_key":  "",
		"last_hlc":       "",
	}
	for k, v := range meta {
		if _, err := s.db.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES(?, ?)`, k, v); err != nil {
			s.db.Close()
			_ = os.Remove(path)
			return nil, err
		}
	}
	s.clock = hlc.NewClock(deviceID)
	s.ensureWorkspaceSchema()
	return s, nil
}

// Open opens an existing .otak vault (or detects legacy OTAK1 and gives a clear error).
func Open(path string, readOnly bool) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("gagal membuka %s: %w", path, err)
	}
	// Detect legacy OTAK1 binary container.
	if f, err := os.Open(path); err == nil {
		buf := make([]byte, 5)
		_, _ = f.Read(buf)
		f.Close()
		if string(buf) == "OTAK1" {
			return nil, fmt.Errorf("%s masih format lama OTAK1 — jalankan `otak migrate --file %s` terlebih dahulu", path, path)
		}
	}
	s, err := openDB(path, readOnly)
	if err != nil {
		return nil, err
	}
	if !readOnly {
		if _, err := s.db.Exec(schemaSQL); err != nil {
			s.db.Close()
			return nil, err
		}
	}
	meta := s.loadMeta()
	if meta.DeviceID == "" {
		meta.DeviceID = hlc.NewDeviceID()
		if !readOnly {
			_, _ = s.db.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES('device_id', ?)`, meta.DeviceID)
		}
	}
	s.clock = hlc.NewClock(meta.DeviceID)
	s.clock.Seed(meta.LastHLC)
	s.ensureWorkspaceSchema()
	return s, nil
}

func openDB(path string, readOnly bool) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", abs)
	if readOnly {
		dsn = fmt.Sprintf("file:%s?mode=ro&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", abs)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // serializes SQLite writes cleanly in-process
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{path: abs, db: db, readOnly: readOnly}, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Path returns the absolute vault file path.
func (s *Store) Path() string { return s.path }

// DeviceID returns this vault's device identifier.
func (s *Store) DeviceID() string { return s.clock.Device() }

// Clock exposes the HLC clock for sync/testing.
func (s *Store) Clock() *hlc.Clock { return s.clock }

// Meta returns the current VaultMeta.
func (s *Store) Meta() VaultMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadMeta()
}

func (s *Store) loadMeta() VaultMeta {
	rows, err := s.db.Query(`SELECT key, value FROM vault_meta`)
	if err != nil {
		return VaultMeta{}
	}
	defer rows.Close()
	m := VaultMeta{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) != nil {
			continue
		}
		switch k {
		case "vault_id":
			m.VaultID = v
		case "schema_version":
			fmt.Sscanf(v, "%d", &m.SchemaVer)
		case "device_id":
			m.DeviceID = v
		case "created_at":
			fmt.Sscanf(v, "%d", &m.CreatedAt)
		case "embedding_key":
			m.EmbeddingKey = v
		case "last_hlc":
			m.LastHLC = v
		}
	}
	return m
}

// SetMeta updates a vault_meta key.
func (s *Store) SetMeta(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("vault dibuka read-only")
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES(?, ?)`, key, value)
	return err
}

// RotateDeviceID assigns a fresh device_id (used when restoring onto a new device).
func (s *Store) RotateDeviceID(newID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if newID == "" {
		newID = hlc.NewDeviceID()
	}
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES('device_id', ?)`, newID); err != nil {
		return err
	}
	s.clock.SetDevice(newID)
	return nil
}

// PutItem inserts or updates an item (note or atom), updates its chunks/links/
// tags/tasks/FTS5 indexes, saves a revision, and appends an HLC sync event.
func (s *Store) PutItem(it *Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putItemLocked(it, true)
}

func (s *Store) putItemLocked(it *Item, emitEvent bool) error {
	if s.readOnly {
		return fmt.Errorf("vault dibuka read-only")
	}
	now := time.Now().Unix()
	if it.ID == "" {
		it.ID = hlc.NewID()
	}
	if it.CreatedAt == 0 {
		it.CreatedAt = now
	}
	it.UpdatedAt = now
	if it.DeviceID == "" {
		it.DeviceID = s.clock.Device()
	}
	if it.Status == "" {
		it.Status = "active"
	}
	if it.Scope == "" {
		it.Scope = "shared"
	}
	if it.Lang == "" {
		it.Lang = "id"
	}
	if it.Importance <= 0 {
		it.Importance = 1
	}
	it.Workspace = NormalizeWorkspaceSlug(it.Workspace)

	// Parse Markdown features for notes and text artifacts.
	var parsed markdown.Parsed
	if IsNoteKind(it.Kind) {
		if it.Path == "" {
			it.Path = markdown.Slugify(it.Title) + ".md"
		}
		it.Path = normalizePath(it.Path)
		parsed = markdown.Parse(it.Body, it.Title)
		if it.Title == "" {
			it.Title = parsed.Title
		}
		if len(it.Tags) == 0 && len(parsed.Tags) > 0 {
			it.Tags = parsed.Tags
		} else if len(parsed.Tags) > 0 {
			it.Tags = mergeUnique(it.Tags, parsed.Tags)
		}
		if len(parsed.Properties) > 0 {
			if it.Properties == nil {
				it.Properties = map[string]any{}
			}
			for k, v := range parsed.Properties {
				if _, exists := it.Properties[k]; !exists {
					it.Properties[k] = v
				}
			}
		}
		if it.Summary == "" {
			it.Summary = parsed.Summary
		}
	} else if IsArtifactKind(it.Kind) {
		if it.Path == "" {
			it.Path = markdown.Slugify(it.Title) + ".txt"
		}
		it.Path = normalizePath(it.Path)
		if it.MIME == "" {
			it.MIME = DetectMIME(it.Path, []byte(it.Body))
		}
		if it.Summary == "" {
			if it.Caption != "" {
				it.Summary = it.Caption
			} else if it.Body != "" {
				it.Summary = markdown.AutoSummary(it.Body, "")
			}
		}
	}

	if err := it.Validate(); err != nil {
		return err
	}

	// Capture base_hlc if updating an existing row.
	if emitEvent {
		var prevHLC string
		_ = s.db.QueryRow(`SELECT hlc FROM items WHERE id = ?`, it.ID).Scan(&prevHLC)
		if prevHLC != "" && it.BaseHLC == "" {
			it.BaseHLC = prevHLC
		}
		it.HLC = s.clock.Next().String()
	} else if it.HLC == "" {
		it.HLC = s.clock.Next().String()
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := s.writeItemTx(tx, it, parsed, emitEvent); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) writeItemTx(tx *sql.Tx, it *Item, parsed markdown.Parsed, emitEvent bool) error {
	if it.Workspace == "" {
		it.Workspace = "default"
	}
	propsJSON, _ := json.Marshal(it.Properties)
	if len(propsJSON) == 0 || string(propsJSON) == "null" {
		propsJSON = []byte("{}")
	}
	tagsJSON, _ := json.Marshal(it.Tags)
	if len(tagsJSON) == 0 || string(tagsJSON) == "null" {
		tagsJSON = []byte("[]")
	}
	linksJSON, _ := json.Marshal(it.Links)
	if len(linksJSON) == 0 || string(linksJSON) == "null" {
		linksJSON = []byte("[]")
	}
	pinned := 0
	if it.Pinned {
		pinned = 1
	}

	_, err := tx.Exec(`
		INSERT INTO items(
			id, kind, workspace, path, scope, entity, title, body, summary, properties_json,
			tags_json, links_json, lang, importance, pinned, status, source, source_ref,
			supersedes, caption, ocr, mime, sha256, device_id, created_at, updated_at,
			hlc, base_hlc, deleted_at, expires_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			kind=excluded.kind, workspace=excluded.workspace, path=excluded.path, scope=excluded.scope, entity=excluded.entity,
			title=excluded.title, body=excluded.body, summary=excluded.summary,
			properties_json=excluded.properties_json, tags_json=excluded.tags_json,
			links_json=excluded.links_json, lang=excluded.lang, importance=excluded.importance,
			pinned=excluded.pinned, status=excluded.status, source=excluded.source,
			source_ref=excluded.source_ref, supersedes=excluded.supersedes, caption=excluded.caption,
			ocr=excluded.ocr, mime=excluded.mime, sha256=excluded.sha256, device_id=excluded.device_id,
			updated_at=excluded.updated_at, hlc=excluded.hlc, base_hlc=excluded.base_hlc,
			deleted_at=excluded.deleted_at, expires_at=excluded.expires_at
	`, it.ID, it.Kind, it.Workspace, it.Path, it.Scope, it.Entity, it.Title, it.Body, it.Summary,
		string(propsJSON), string(tagsJSON), string(linksJSON), it.Lang, it.Importance,
		pinned, it.Status, it.Source, it.SourceRef, it.Supersedes, it.Caption, it.OCR,
		it.MIME, it.SHA256, it.DeviceID, it.CreatedAt, it.UpdatedAt, it.HLC, it.BaseHLC,
		it.DeletedAt, it.ExpiresAt)
	if err != nil {
		return err
	}

	// Ensure referenced workspace exists when syncing or writing.
	_, _ = tx.Exec(`
		INSERT OR IGNORE INTO workspaces(slug, name, description, status, device_id, created_at, updated_at, hlc)
		VALUES(?, ?, '', 'active', ?, ?, ?, '')`,
		it.Workspace, it.Workspace, it.DeviceID, it.CreatedAt, it.UpdatedAt)

	// Link blob if artifact/asset references one.
	if it.SHA256 != "" {
		_, _ = tx.Exec(`INSERT OR IGNORE INTO item_blobs(item_id, sha256) VALUES(?, ?)`, it.ID, it.SHA256)
	}

	// Rebuild secondary indexes for this item.
	if _, err := tx.Exec(`DELETE FROM items_fts WHERE item_id = ?`, it.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chunks_fts WHERE item_id = ?`, it.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chunks WHERE item_id = ?`, it.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tags WHERE item_id = ?`, it.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM links WHERE src_id = ?`, it.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tasks WHERE item_id = ?`, it.ID); err != nil {
		return err
	}

	if it.Status != "deleted" && it.DeletedAt == 0 {
		if _, err := tx.Exec(`
			INSERT INTO items_fts(item_id, title, body, tags, entity, caption, ocr, path)
			VALUES(?,?,?,?,?,?,?,?)`,
			it.ID, it.Title, it.Body, strings.Join(it.Tags, " "), it.Entity, it.Caption, it.OCR, it.Path,
		); err != nil {
			return err
		}
		for _, t := range it.Tags {
			_, _ = tx.Exec(`INSERT OR IGNORE INTO tags(item_id, tag) VALUES(?, ?)`, it.ID, strings.ToLower(t))
		}
		if IsNoteKind(it.Kind) {
			if len(parsed.Chunks) == 0 && strings.TrimSpace(it.Body) != "" {
				parsed = markdown.Parse(it.Body, it.Title)
			}
			for _, ch := range parsed.Chunks {
				res, err := tx.Exec(`
					INSERT INTO chunks(item_id, ord, anchor, heading_path, text, token_est)
					VALUES(?,?,?,?,?,?)`,
					it.ID, ch.Ord, ch.Anchor, ch.HeadingPath, ch.Text, ch.TokenEst)
				if err != nil {
					return err
				}
				cid, _ := res.LastInsertId()
				_, _ = tx.Exec(`INSERT INTO chunks_fts(chunk_id, item_id, heading_path, text) VALUES(?,?,?,?)`,
					cid, it.ID, ch.HeadingPath, ch.Text)
			}
			for _, tk := range parsed.Tasks {
				done := 0
				if tk.Done {
					done = 1
				}
				_, _ = tx.Exec(`INSERT INTO tasks(item_id, line, done, text) VALUES(?,?,?,?)`,
					it.ID, tk.Line, done, tk.Text)
			}
			for _, lk := range parsed.Links {
				kind := "wikilink"
				if lk.Embed {
					kind = "embed"
				}
				dst := resolveTargetTx(tx, lk.Target)
				_, _ = tx.Exec(`INSERT INTO links(src_id, dst_id, target_text, heading, kind, context) VALUES(?,?,?,?,?,?)`,
					it.ID, dst, lk.Target, lk.Heading, kind, lk.Context)
			}
		} else if IsArtifactKind(it.Kind) && strings.Contains(strings.ToLower(it.MIME), "markdown") && strings.TrimSpace(it.Body) != "" {
			parsed = markdown.Parse(it.Body, it.Title)
			for _, ch := range parsed.Chunks {
				res, err := tx.Exec(`
					INSERT INTO chunks(item_id, ord, anchor, heading_path, text, token_est)
					VALUES(?,?,?,?,?,?)`,
					it.ID, ch.Ord, ch.Anchor, ch.HeadingPath, ch.Text, ch.TokenEst)
				if err != nil {
					return err
				}
				cid, _ := res.LastInsertId()
				_, _ = tx.Exec(`INSERT INTO chunks_fts(chunk_id, item_id, heading_path, text) VALUES(?,?,?,?)`,
					cid, it.ID, ch.HeadingPath, ch.Text)
			}
		}
		// Atom links & source_ref.
		for _, targetID := range it.Links {
			if targetID != "" {
				dst := resolveTargetTx(tx, targetID)
				if dst == "" {
					dst = targetID
				}
				_, _ = tx.Exec(`INSERT INTO links(src_id, dst_id, target_text, heading, kind, context) VALUES(?,?,?,?,?,?)`,
					it.ID, dst, targetID, "", "atom_link", "")
			}
		}
		if it.SourceRef != "" {
			dst := resolveTargetTx(tx, it.SourceRef)
			_, _ = tx.Exec(`INSERT INTO links(src_id, dst_id, target_text, heading, kind, context) VALUES(?,?,?,?,?,?)`,
				it.ID, dst, it.SourceRef, "", "source_ref", "")
		}
		// Resolve previously dangling links pointing to this item's title/path.
		baseName := strings.TrimSuffix(filepath.Base(it.Path), ".md")
		_, _ = tx.Exec(`
			UPDATE links SET dst_id = ?
			WHERE dst_id = '' AND (
				lower(target_text) = lower(?) OR
				lower(target_text) = lower(?) OR
				lower(target_text) = lower(?) OR
				lower(target_text) = lower(?)
			)`, it.ID, it.Title, it.Path, strings.TrimSuffix(it.Path, ".md"), baseName)
	}

	// Revision snapshot for history and 3-way merge.
	_, _ = tx.Exec(`INSERT INTO revisions(item_id, hlc, device_id, title, body, created_at) VALUES(?,?,?,?,?,?)`,
		it.ID, it.HLC, it.DeviceID, it.Title, it.Body, it.UpdatedAt)

	if emitEvent {
		payload, err := json.Marshal(it)
		if err != nil {
			return err
		}
		eventID := it.HLC + ":" + OpItemUpsert + ":" + it.ID
		_, err = tx.Exec(`
			INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at)
			VALUES(?,?,?,?,?,?,?,?)`,
			eventID, it.HLC, it.DeviceID, OpItemUpsert, it.ID, it.BaseHLC, payload, it.UpdatedAt)
		if err != nil {
			return err
		}
		_, _ = tx.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES('last_hlc', ?)`, it.HLC)
	}
	return nil
}

func resolveTargetTx(tx *sql.Tx, target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	clean := normalizePath(target)
	noExt := strings.TrimSuffix(clean, ".md")
	var id string
	err := tx.QueryRow(`
		SELECT id FROM items
		WHERE status != 'deleted' AND deleted_at = 0 AND (
			id = ? OR
			lower(path) = lower(?) OR
			lower(path) = lower(?) OR
			lower(title) = lower(?) OR
			lower(replace(path, '.md', '')) = lower(?)
		) LIMIT 1`,
		target, clean, noExt+".md", target, noExt).Scan(&id)
	if err != nil {
		return ""
	}
	return id
}

// GetItem fetches a single item by ID (returns ErrNotFound if missing or deleted).
func (s *Store) GetItem(id string) (*Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getItemLocked(id, false)
}

func (s *Store) getItemLocked(id string, includeDeleted bool) (*Item, bool) {
	q := `SELECT id, kind, workspace, path, scope, entity, title, body, summary, properties_json,
		tags_json, links_json, lang, importance, pinned, status, source, source_ref,
		supersedes, caption, ocr, mime, sha256, device_id, created_at, updated_at,
		hlc, base_hlc, deleted_at, expires_at, hit_count, last_hit_at
		FROM items WHERE id = ?`
	if !includeDeleted {
		q += ` AND status != 'deleted' AND deleted_at = 0`
	}
	row := s.db.QueryRow(q, id)
	it, err := scanItem(row)
	if err != nil {
		return nil, false
	}
	return it, true
}

// GetItemByRef resolves an item by ID, virtual path, path without .md, or title.
func (s *Store) GetItemByRef(ref string) (*Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, false
	}
	if it, ok := s.getItemLocked(ref, false); ok {
		return it, true
	}
	clean := normalizePath(ref)
	noExt := strings.TrimSuffix(clean, ".md")
	row := s.db.QueryRow(`
		SELECT id, kind, workspace, path, scope, entity, title, body, summary, properties_json,
			tags_json, links_json, lang, importance, pinned, status, source, source_ref,
			supersedes, caption, ocr, mime, sha256, device_id, created_at, updated_at,
			hlc, base_hlc, deleted_at, expires_at, hit_count, last_hit_at
		FROM items
		WHERE status != 'deleted' AND deleted_at = 0 AND (
			lower(path) = lower(?) OR
			lower(path) = lower(?) OR
			lower(title) = lower(?) OR
			lower(replace(path, '.md', '')) = lower(?)
		) ORDER BY updated_at DESC LIMIT 1`,
		clean, noExt+".md", ref, noExt)
	it, err := scanItem(row)
	if err != nil {
		return nil, false
	}
	return it, true
}

// ListItems queries active items matching filter.
func (s *Store) ListItems(f ListFilter) []*Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	var conds []string
	var args []any
	conds = append(conds, "status != 'deleted'", "deleted_at = 0")
	if f.OnlyAtoms {
		conds = append(conds, "kind IN ('fact','decision','preferensi','episode','skill','asset')")
	}
	if f.OnlyNotes {
		conds = append(conds, "kind IN ('note','daily','doc','journal')")
	}
	if f.OnlyArtifacts {
		conds = append(conds, "kind = 'artifact'")
	}
	if f.Workspace != "" {
		conds = append(conds, "workspace = ?")
		args = append(args, NormalizeWorkspaceSlug(f.Workspace))
	}
	if len(f.Kinds) > 0 {
		ph := make([]string, len(f.Kinds))
		for i, k := range f.Kinds {
			ph[i] = "?"
			args = append(args, k)
		}
		conds = append(conds, "kind IN ("+strings.Join(ph, ",")+")")
	}
	if f.Scope != "" {
		conds = append(conds, "scope = ?")
		args = append(args, f.Scope)
	}
	if f.Entity != "" {
		conds = append(conds, "lower(entity) = lower(?)")
		args = append(args, f.Entity)
	}
	if f.PathPrefix != "" {
		conds = append(conds, "path LIKE ?")
		args = append(args, normalizePath(f.PathPrefix)+"%")
	}
	if f.Tag != "" {
		conds = append(conds, "id IN (SELECT item_id FROM tags WHERE tag = lower(?))")
		args = append(args, f.Tag)
	}
	if f.PinnedOnly {
		conds = append(conds, "pinned = 1")
	}
	order := "updated_at DESC, id ASC"
	switch f.OrderBy {
	case "created":
		order = "created_at DESC, id ASC"
	case "title":
		order = "lower(title) ASC"
	case "importance":
		order = "pinned DESC, importance DESC, updated_at DESC"
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 500
	}
	q := `SELECT id, kind, workspace, path, scope, entity, title, body, summary, properties_json,
		tags_json, links_json, lang, importance, pinned, status, source, source_ref,
		supersedes, caption, ocr, mime, sha256, device_id, created_at, updated_at,
		hlc, base_hlc, deleted_at, expires_at, hit_count, last_hit_at
		FROM items WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY ` + order + ` LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		if it, err := scanItem(rows); err == nil {
			out = append(out, it)
		}
	}
	return out
}

// DeleteItem logically deletes an item (tombstone retained for multi-device sync).
func (s *Store) DeleteItem(id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("vault dibuka read-only")
	}
	var prevHLC string
	if err := s.db.QueryRow(`SELECT hlc FROM items WHERE id = ? AND status != 'deleted' AND deleted_at = 0`, id).Scan(&prevHLC); err != nil {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	now := time.Now().Unix()
	evHLC := s.clock.Next().String()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE items SET status='deleted', deleted_at=?, updated_at=?, hlc=?, base_hlc=? WHERE id=?`,
		now, now, evHLC, prevHLC, id); err != nil {
		return err
	}
	_, _ = tx.Exec(`DELETE FROM items_fts WHERE item_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM chunks_fts WHERE item_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM chunks WHERE item_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM tags WHERE item_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM tasks WHERE item_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM links WHERE src_id = ?`, id)
	_, _ = tx.Exec(`UPDATE links SET dst_id = '' WHERE dst_id = ?`, id)

	payload, _ := json.Marshal(map[string]any{"id": id, "reason": reason, "at": now, "hlc": evHLC, "device_id": s.clock.Device()})
	eventID := evHLC + ":" + OpItemDelete + ":" + id
	if _, err := tx.Exec(`INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		eventID, evHLC, s.clock.Device(), OpItemDelete, id, prevHLC, payload, now); err != nil {
		return err
	}
	_, _ = tx.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES('last_hlc', ?)`, evHLC)
	return tx.Commit()
}

// SupersedeItem replaces oldID atomically with a new atom linked via supersedes.
func (s *Store) SupersedeItem(oldID string, next *Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("vault dibuka read-only")
	}
	if _, ok := s.getItemLocked(oldID, false); !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, oldID)
	}
	if next.ID == "" {
		next.ID = hlc.NewID()
	}
	next.Supersedes = oldID
	if err := s.putItemLocked(next, true); err != nil {
		return err
	}
	// Tombstone the old record directly (no extra noise if superseded).
	now := time.Now().Unix()
	delHLC := s.clock.Next().String()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`UPDATE items SET status='deleted', deleted_at=?, updated_at=?, hlc=? WHERE id=?`, now, now, delHLC, oldID)
	_, _ = tx.Exec(`DELETE FROM items_fts WHERE item_id = ?`, oldID)
	_, _ = tx.Exec(`DELETE FROM tags WHERE item_id = ?`, oldID)
	payload, _ := json.Marshal(map[string]any{"id": oldID, "reason": "superseded by " + next.ID, "at": now, "hlc": delHLC, "device_id": s.clock.Device()})
	eventID := delHLC + ":" + OpItemDelete + ":" + oldID
	_, _ = tx.Exec(`INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		eventID, delHLC, s.clock.Device(), OpItemDelete, oldID, "", payload, now)
	return tx.Commit()
}

// Chunks returns all indexed sections of a note in order.
func (s *Store) Chunks(itemID string) []Chunk {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, item_id, ord, anchor, heading_path, text, token_est FROM chunks WHERE item_id = ? ORDER BY ord ASC`, itemID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Chunk
	for rows.Next() {
		var c Chunk
		if rows.Scan(&c.ID, &c.ItemID, &c.Ord, &c.Anchor, &c.HeadingPath, &c.Text, &c.TokenEst) == nil {
			out = append(out, c)
		}
	}
	return out
}

// Backlinks returns items linking to itemID (or matching its title/path).
func (s *Store) Backlinks(itemID string) []LinkRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT l.src_id, i.title, i.path, l.dst_id, l.target_text, l.heading, l.kind, l.context
		FROM links l JOIN items i ON i.id = l.src_id
		WHERE l.dst_id = ? AND i.status != 'deleted' AND i.deleted_at = 0
		ORDER BY i.updated_at DESC`, itemID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LinkRow
	for rows.Next() {
		var lr LinkRow
		if rows.Scan(&lr.SrcID, &lr.SrcTitle, &lr.SrcPath, &lr.DstID, &lr.TargetText, &lr.Heading, &lr.Kind, &lr.Context) == nil {
			out = append(out, lr)
		}
	}
	return out
}

// Outlinks returns outgoing links from itemID.
func (s *Store) Outlinks(itemID string) []LinkRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT src_id, dst_id, target_text, heading, kind, context
		FROM links WHERE src_id = ? ORDER BY id ASC`, itemID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LinkRow
	for rows.Next() {
		var lr LinkRow
		if rows.Scan(&lr.SrcID, &lr.DstID, &lr.TargetText, &lr.Heading, &lr.Kind, &lr.Context) == nil {
			out = append(out, lr)
		}
	}
	return out
}

// Graph returns nodes and resolved edges for the Web UI graph view.
func (s *Store) Graph(includeAtoms bool) GraphData {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := `SELECT id, title, path, kind FROM items WHERE status != 'deleted' AND deleted_at = 0`
	if !includeAtoms {
		q += ` AND kind IN ('note','daily','doc','journal')`
	}
	rows, err := s.db.Query(q)
	if err != nil {
		return GraphData{}
	}
	nodeMap := map[string]int{}
	var nodes []GraphNode
	for rows.Next() {
		var n GraphNode
		if rows.Scan(&n.ID, &n.Title, &n.Path, &n.Kind) == nil {
			n.IsAtom = IsAtomKind(n.Kind)
			nodeMap[n.ID] = len(nodes)
			nodes = append(nodes, n)
		}
	}
	rows.Close()

	erows, err := s.db.Query(`SELECT src_id, dst_id, kind FROM links WHERE dst_id != ''`)
	if err != nil {
		return GraphData{Nodes: nodes}
	}
	defer erows.Close()
	seen := map[string]bool{}
	var edges []GraphEdge
	for erows.Next() {
		var e GraphEdge
		if erows.Scan(&e.Source, &e.Target, &e.Kind) != nil {
			continue
		}
		si, sok := nodeMap[e.Source]
		ti, tok := nodeMap[e.Target]
		if !sok || !tok || e.Source == e.Target {
			continue
		}
		key := e.Source + "->" + e.Target
		if seen[key] {
			continue
		}
		seen[key] = true
		nodes[si].Links++
		nodes[ti].Links++
		edges = append(edges, e)
	}
	return GraphData{Nodes: nodes, Edges: edges}
}

// ListTags returns all tags with active item counts.
func (s *Store) ListTags() []TagCount {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT t.tag, COUNT(*) as c FROM tags t
		JOIN items i ON i.id = t.item_id
		WHERE i.status != 'deleted' AND i.deleted_at = 0
		GROUP BY t.tag ORDER BY c DESC, t.tag ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []TagCount
	for rows.Next() {
		var tc TagCount
		if rows.Scan(&tc.Tag, &tc.Count) == nil {
			out = append(out, tc)
		}
	}
	return out
}

// ListTasks returns Markdown checklist items across notes.
func (s *Store) ListTasks(onlyOpen bool, limit int) []TaskRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 200
	}
	q := `SELECT t.id, t.item_id, i.title, i.path, t.line, t.done, t.text
		FROM tasks t JOIN items i ON i.id = t.item_id
		WHERE i.status != 'deleted' AND i.deleted_at = 0`
	if onlyOpen {
		q += ` AND t.done = 0`
	}
	q += ` ORDER BY t.done ASC, i.updated_at DESC, t.line ASC LIMIT ?`
	rows, err := s.db.Query(q, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []TaskRow
	for rows.Next() {
		var tr TaskRow
		var done int
		if rows.Scan(&tr.ID, &tr.ItemID, &tr.ItemTitle, &tr.ItemPath, &tr.Line, &done, &tr.Text) == nil {
			tr.Done = done != 0
			out = append(out, tr)
		}
	}
	return out
}

// ToggleTask toggles a task checkbox inside its parent note and re-indexes.
func (s *Store) ToggleTask(itemID string, line int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.getItemLocked(itemID, false)
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, itemID)
	}
	updated, changed := markdown.ToggleTaskLine(it.Body, line)
	if !changed {
		return fmt.Errorf("checkbox tidak ditemukan di baris %d", line)
	}
	it.Body = updated
	return s.putItemLocked(it, true)
}

// PutBlob stores a content-addressed attachment (deduplicated by SHA-256).
func (s *Store) PutBlob(itemID, name, mime, caption string, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return "", fmt.Errorf("vault dibuka read-only")
	}
	if len(data) > MaxBlobSize {
		return "", fmt.Errorf("lampiran terlalu besar: %d>%d byte", len(data), MaxBlobSize)
	}
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	now := time.Now().Unix()
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO blobs(sha256, mime, size, name, caption, data, created_at)
		VALUES(?,?,?,?,?,?,?)`,
		hexSum, mime, len(data), name, caption, data, now)
	if err != nil {
		return "", err
	}
	if itemID != "" {
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO item_blobs(item_id, sha256) VALUES(?, ?)`, itemID, hexSum)
	}
	return hexSum, nil
}

// ReadBlob retrieves a stored attachment by SHA-256 hex digest.
func (s *Store) ReadBlob(shaHex string) ([]byte, BlobInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var info BlobInfo
	var data []byte
	err := s.db.QueryRow(`SELECT sha256, mime, size, name, caption, created_at, data FROM blobs WHERE sha256 = ?`, shaHex).
		Scan(&info.SHA256, &info.MIME, &info.Size, &info.Name, &info.Caption, &info.CreatedAt, &data)
	if err != nil {
		return nil, BlobInfo{}, fmt.Errorf("%w: blob %s", ErrNotFound, shaHex)
	}
	return data, info, nil
}

// ListBlobs lists metadata for all stored blobs (without binary payloads).
func (s *Store) ListBlobs() []BlobInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT sha256, mime, size, name, caption, created_at FROM blobs ORDER BY created_at DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BlobInfo
	for rows.Next() {
		var b BlobInfo
		if rows.Scan(&b.SHA256, &b.MIME, &b.Size, &b.Name, &b.Caption, &b.CreatedAt) == nil {
			out = append(out, b)
		}
	}
	return out
}

// PutVector stores an int8-quantized embedding for an item or chunk.
func (s *Store) PutVector(ownerID, ownerKind, key string, vec []float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("vault dibuka read-only")
	}
	if ownerKind == "" {
		ownerKind = "item"
	}
	qdata, scale := QuantizeInt8(vec)
	_, err := s.db.Exec(`
		INSERT OR REPLACE INTO vectors(owner_id, owner_kind, embed_key, dim, quant, scale, data, updated_at)
		VALUES(?,?,?,?,?,?,?,?)`,
		ownerID, ownerKind, key, len(vec), "int8", scale, qdata, time.Now().Unix())
	return err
}

// StoredVector holds a decoded embedding plus owner metadata.
type StoredVector struct {
	OwnerID   string
	OwnerKind string
	Key       string
	Vec       []float32
}

// AllVectors loads vectors for a given embedding key (or all keys when key=="").
func (s *Store) AllVectors(key string) []StoredVector {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := `SELECT owner_id, owner_kind, embed_key, quant, scale, data FROM vectors`
	var args []any
	if key != "" {
		q += ` WHERE embed_key = ?`
		args = append(args, key)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []StoredVector
	for rows.Next() {
		var sv StoredVector
		var quant string
		var scale float64
		var raw []byte
		if rows.Scan(&sv.OwnerID, &sv.OwnerKind, &sv.Key, &quant, &scale, &raw) != nil {
			continue
		}
		if quant == "int8" {
			sv.Vec = DequantizeInt8(raw, scale)
		} else {
			sv.Vec = DecodeFloat32(raw)
		}
		out = append(out, sv)
	}
	return out
}

// PutHandoff records a session checkpoint and logs a sync event.
func (s *Store) PutHandoff(h *Handoff) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putHandoffLocked(h, true)
}

func (s *Store) putHandoffLocked(h *Handoff, emitEvent bool) error {
	if h.ID == "" {
		h.ID = hlc.NewID()
	}
	h.Workspace = NormalizeWorkspaceSlug(h.Workspace)
	if h.Scope == "" {
		h.Scope = "shared"
	}
	if h.DeviceID == "" {
		h.DeviceID = s.clock.Device()
	}
	if h.CreatedAt == 0 {
		h.CreatedAt = time.Now().Unix()
	}
	if emitEvent {
		h.HLC = s.clock.Next().String()
	} else if h.HLC == "" {
		h.HLC = s.clock.Next().String()
	}
	refsJSON, _ := json.Marshal(h.Refs)
	if len(refsJSON) == 0 || string(refsJSON) == "null" {
		refsJSON = []byte("[]")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		INSERT OR REPLACE INTO handoffs(id, workspace, scope, device_id, goal, done, next_step, blockers, refs_json, created_at, hlc)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		h.ID, h.Workspace, h.Scope, h.DeviceID, h.Goal, h.Done, h.NextStep, h.Blockers, string(refsJSON), h.CreatedAt, h.HLC); err != nil {
		return err
	}
	if emitEvent {
		payload, _ := json.Marshal(h)
		evID := h.HLC + ":" + OpHandoff + ":" + h.ID
		_, _ = tx.Exec(`INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at) VALUES(?,?,?,?,?,?,?,?)`,
			evID, h.HLC, h.DeviceID, OpHandoff, h.ID, "", payload, h.CreatedAt)
		_, _ = tx.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES('last_hlc', ?)`, h.HLC)
	}
	return tx.Commit()
}

// LatestHandoff returns the most recent handoff (optionally filtered by scope).
func (s *Store) LatestHandoff(scope string) (*Handoff, bool) {
	return s.LatestHandoffInWorkspace("", scope)
}

// LatestHandoffInWorkspace returns the most recent handoff optionally filtered by workspace and scope.
func (s *Store) LatestHandoffInWorkspace(workspace, scope string) (*Handoff, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := `SELECT id, workspace, scope, device_id, goal, done, next_step, blockers, refs_json, created_at, hlc FROM handoffs`
	var conds []string
	var args []any
	if workspace != "" {
		conds = append(conds, "workspace = ?")
		args = append(args, NormalizeWorkspaceSlug(workspace))
	}
	if scope != "" {
		conds = append(conds, "scope = ?")
		args = append(args, scope)
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += ` ORDER BY hlc DESC LIMIT 1`
	var h Handoff
	var refsJSON string
	if err := s.db.QueryRow(q, args...).Scan(&h.ID, &h.Workspace, &h.Scope, &h.DeviceID, &h.Goal, &h.Done, &h.NextStep, &h.Blockers, &refsJSON, &h.CreatedAt, &h.HLC); err != nil {
		return nil, false
	}
	_ = json.Unmarshal([]byte(refsJSON), &h.Refs)
	return &h, true
}

// ListRevisions returns revision history for an item (newest first).
func (s *Store) ListRevisions(itemID string, limit int) []Revision {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id, item_id, hlc, device_id, title, body, created_at FROM revisions WHERE item_id = ? ORDER BY hlc DESC LIMIT ?`, itemID, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Revision
	for rows.Next() {
		var r Revision
		if rows.Scan(&r.ID, &r.ItemID, &r.HLC, &r.DeviceID, &r.Title, &r.Body, &r.CreatedAt) == nil {
			out = append(out, r)
		}
	}
	return out
}

// SearchItemsFTS runs SQLite FTS5 BM25 search on items_fts.
func (s *Store) SearchItemsFTS(ftsQuery string, limit int) []FTSHit {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ftsQuery == "" {
		return nil
	}
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.db.Query(`
		SELECT item_id, bm25(items_fts, 0.0, 5.0, 1.5, 3.0, 3.0, 2.5, 1.0, 2.0) AS rank
		FROM items_fts
		WHERE items_fts MATCH ?
		ORDER BY rank ASC
		LIMIT ?`, ftsQuery, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []FTSHit
	for rows.Next() {
		var h FTSHit
		if rows.Scan(&h.ItemID, &h.Rank) == nil {
			out = append(out, h)
		}
	}
	return out
}

// SearchChunksFTS runs SQLite FTS5 BM25 search over note heading chunks.
func (s *Store) SearchChunksFTS(ftsQuery string, limit int) []FTSHit {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ftsQuery == "" {
		return nil
	}
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.db.Query(`
		SELECT chunk_id, item_id, heading_path, snippet(chunks_fts, 3, '', '', '…', 20),
			bm25(chunks_fts, 0.0, 0.0, 2.5, 1.5) AS rank
		FROM chunks_fts
		WHERE chunks_fts MATCH ?
		ORDER BY rank ASC
		LIMIT ?`, ftsQuery, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []FTSHit
	for rows.Next() {
		var h FTSHit
		if rows.Scan(&h.ChunkID, &h.ItemID, &h.HeadingPath, &h.Snippet, &h.Rank) == nil {
			out = append(out, h)
		}
	}
	return out
}

// RecordUsage increments hit_count for retrieved items so frequently helpful
// memories rise naturally.
func (s *Store) RecordUsage(ids []string) {
	if len(ids) == 0 || s.readOnly {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	for _, id := range ids {
		_, _ = s.db.Exec(`UPDATE items SET hit_count = hit_count + 1, last_hit_at = ? WHERE id = ?`, now, id)
	}
}

// Stats computes vault health and counts.
func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{Path: s.path, Meta: s.loadMeta()}
	if fi, err := os.Stat(s.path); err == nil {
		st.FileSize = fi.Size()
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM workspaces`).Scan(&st.Workspaces)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE status != 'deleted' AND deleted_at = 0 AND kind IN ('note','daily','doc','journal')`).Scan(&st.Notes)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE status != 'deleted' AND deleted_at = 0 AND kind = 'artifact'`).Scan(&st.Artifacts)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE status != 'deleted' AND deleted_at = 0 AND kind IN ('fact','decision','preferensi','episode','skill','asset')`).Scan(&st.Atoms)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE status = 'deleted' OR deleted_at > 0`).Scan(&st.Deleted)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM chunks`).Scan(&st.Chunks)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&st.Links)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE done = 0`).Scan(&st.TasksOpen)
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT tag) FROM tags`).Scan(&st.Tags)
	_ = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM blobs`).Scan(&st.Blobs, &st.BlobBytes)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM vectors`).Scan(&st.Vectors)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&st.Events)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM conflicts WHERE resolved = 0`).Scan(&st.ConflictsOpen)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM revisions`).Scan(&st.Revisions)
	return st
}

// BackupTo writes a consistent online snapshot using SQLite VACUUM INTO.
func (s *Store) BackupTo(destPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = os.Remove(destPath)
	escaped := strings.ReplaceAll(destPath, "'", "''")
	_, err := s.db.Exec(`VACUUM INTO '` + escaped + `'`)
	return err
}

// Verify runs SQLite integrity_check and basic schema sanity checks.
func (s *Store) Verify() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var res string
	if err := s.db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("integrity_check gagal: %s", res)
	}
	var vid string
	if err := s.db.QueryRow(`SELECT value FROM vault_meta WHERE key = 'vault_id'`).Scan(&vid); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// Compact reclaims unused pages via VACUUM.
func (s *Store) Compact() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("vault dibuka read-only")
	}
	_, err := s.db.Exec(`VACUUM`)
	return err
}

func scanItem(sc interface{ Scan(...any) error }) (*Item, error) {
	var it Item
	var propsJSON, tagsJSON, linksJSON string
	var pinned int
	err := sc.Scan(
		&it.ID, &it.Kind, &it.Workspace, &it.Path, &it.Scope, &it.Entity, &it.Title, &it.Body, &it.Summary,
		&propsJSON, &tagsJSON, &linksJSON, &it.Lang, &it.Importance, &pinned, &it.Status,
		&it.Source, &it.SourceRef, &it.Supersedes, &it.Caption, &it.OCR, &it.MIME, &it.SHA256,
		&it.DeviceID, &it.CreatedAt, &it.UpdatedAt, &it.HLC, &it.BaseHLC, &it.DeletedAt,
		&it.ExpiresAt, &it.HitCount, &it.LastHitAt,
	)
	if err != nil {
		return nil, err
	}
	it.Pinned = pinned != 0
	_ = json.Unmarshal([]byte(propsJSON), &it.Properties)
	_ = json.Unmarshal([]byte(tagsJSON), &it.Tags)
	_ = json.Unmarshal([]byte(linksJSON), &it.Links)
	return &it, nil
}

func normalizePath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	return p
}

func mergeUnique(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range a {
		k := strings.ToLower(strings.TrimSpace(s))
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, s := range b {
		k := strings.ToLower(strings.TrimSpace(s))
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
