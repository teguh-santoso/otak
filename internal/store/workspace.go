package store

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"otak/internal/markdown"
)

// ensureWorkspaceSchema runs idempotent column migrations for existing v2 vaults
// and ensures the "default" workspace row exists.
func (s *Store) ensureWorkspaceSchema() {
	if s.readOnly {
		return
	}
	s.ensureColumn("items", "workspace", "TEXT NOT NULL DEFAULT 'default'")
	s.ensureColumn("handoffs", "workspace", "TEXT NOT NULL DEFAULT 'default'")
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_items_workspace ON items(workspace, kind, status)`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_handoffs_workspace ON handoffs(workspace, hlc DESC)`)
	now := time.Now().Unix()
	dev := "local"
	if s.clock != nil {
		dev = s.clock.Device()
	}
	_, _ = s.db.Exec(`
		INSERT OR IGNORE INTO workspaces(slug, name, description, status, device_id, created_at, updated_at, hlc)
		VALUES('default', 'Default', 'Workspace umum & memori lintas proyek', 'active', ?, ?, ?, '')`,
		dev, now, now)
}

func (s *Store) ensureColumn(table, col, def string) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return
	}
	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt any
		var pk int
		if rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk) == nil && name == col {
			found = true
			break
		}
	}
	rows.Close()
	if !found {
		_, _ = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def)
	}
}

// NormalizeWorkspaceSlug converts a free-form workspace label into a safe slug.
func NormalizeWorkspaceSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "default"
	}
	return markdown.Slugify(s)
}

// PutWorkspace creates or updates a workspace and emits a sync event.
func (s *Store) PutWorkspace(ws *Workspace) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putWorkspaceLocked(ws, true)
}

func (s *Store) putWorkspaceLocked(ws *Workspace, emitEvent bool) error {
	if s.readOnly {
		return fmt.Errorf("vault dibuka read-only")
	}
	ws.Slug = NormalizeWorkspaceSlug(ws.Slug)
	if ws.Name == "" {
		ws.Name = ws.Slug
	}
	if ws.Status == "" {
		ws.Status = "active"
	}
	now := time.Now().Unix()
	if ws.CreatedAt == 0 {
		ws.CreatedAt = now
	}
	ws.UpdatedAt = now
	if ws.DeviceID == "" {
		ws.DeviceID = s.clock.Device()
	}
	if emitEvent {
		ws.HLC = s.clock.Next().String()
	} else if ws.HLC == "" {
		ws.HLC = s.clock.Next().String()
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT INTO workspaces(slug, name, description, instructions, status, device_id, created_at, updated_at, hlc)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(slug) DO UPDATE SET
			name=excluded.name,
			description=excluded.description,
			instructions=excluded.instructions,
			status=excluded.status,
			device_id=excluded.device_id,
			updated_at=excluded.updated_at,
			hlc=excluded.hlc`,
		ws.Slug, ws.Name, ws.Description, ws.Instructions, ws.Status,
		ws.DeviceID, ws.CreatedAt, ws.UpdatedAt, ws.HLC)
	if err != nil {
		return err
	}
	if emitEvent {
		payload, _ := json.Marshal(ws)
		evID := ws.HLC + ":" + OpWorkspaceUpsert + ":" + ws.Slug
		_, _ = tx.Exec(`
			INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at)
			VALUES(?,?,?,?,?,?,?,?)`,
			evID, ws.HLC, ws.DeviceID, OpWorkspaceUpsert, ws.Slug, "", payload, ws.UpdatedAt)
		_, _ = tx.Exec(`INSERT OR REPLACE INTO vault_meta(key, value) VALUES('last_hlc', ?)`, ws.HLC)
	}
	return tx.Commit()
}

// EnsureWorkspace creates a minimal workspace row if slug does not exist yet.
func (s *Store) EnsureWorkspace(slug string) error {
	slug = NormalizeWorkspaceSlug(slug)
	if slug == "default" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return nil
	}
	var existing string
	if err := s.db.QueryRow(`SELECT slug FROM workspaces WHERE slug = ?`, slug).Scan(&existing); err == nil {
		return nil
	}
	return s.putWorkspaceLocked(&Workspace{Slug: slug, Name: slug, Status: "active"}, true)
}

// GetWorkspace fetches one workspace with live item counts.
func (s *Store) GetWorkspace(slug string) (*Workspace, bool) {
	slug = NormalizeWorkspaceSlug(slug)
	s.mu.Lock()
	defer s.mu.Unlock()
	var ws Workspace
	err := s.db.QueryRow(`
		SELECT slug, name, description, instructions, status, device_id, created_at, updated_at, hlc
		FROM workspaces WHERE slug = ?`, slug).
		Scan(&ws.Slug, &ws.Name, &ws.Description, &ws.Instructions, &ws.Status, &ws.DeviceID, &ws.CreatedAt, &ws.UpdatedAt, &ws.HLC)
	if err != nil {
		return nil, false
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE workspace = ? AND status != 'deleted' AND deleted_at = 0 AND kind IN ('note','daily','doc','journal')`, slug).Scan(&ws.Notes)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE workspace = ? AND status != 'deleted' AND deleted_at = 0 AND kind = 'artifact'`, slug).Scan(&ws.Artifacts)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE workspace = ? AND status != 'deleted' AND deleted_at = 0 AND kind IN ('fact','decision','preferensi','episode','skill','asset')`, slug).Scan(&ws.Atoms)
	return &ws, true
}

// ListWorkspaces returns all workspaces with computed item counts.
func (s *Store) ListWorkspaces() []Workspace {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT slug, name, description, instructions, status, device_id, created_at, updated_at, hlc
		FROM workspaces ORDER BY CASE WHEN slug='default' THEN 0 ELSE 1 END, updated_at DESC`)
	if err != nil {
		return nil
	}
	var out []Workspace
	for rows.Next() {
		var ws Workspace
		if rows.Scan(&ws.Slug, &ws.Name, &ws.Description, &ws.Instructions, &ws.Status, &ws.DeviceID, &ws.CreatedAt, &ws.UpdatedAt, &ws.HLC) == nil {
			out = append(out, ws)
		}
	}
	rows.Close()
	for i := range out {
		slug := out[i].Slug
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE workspace = ? AND status != 'deleted' AND deleted_at = 0 AND kind IN ('note','daily','doc','journal')`, slug).Scan(&out[i].Notes)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE workspace = ? AND status != 'deleted' AND deleted_at = 0 AND kind = 'artifact'`, slug).Scan(&out[i].Artifacts)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE workspace = ? AND status != 'deleted' AND deleted_at = 0 AND kind IN ('fact','decision','preferensi','episode','skill','asset')`, slug).Scan(&out[i].Atoms)
	}
	return out
}

// GetRevisionByID returns a single historical revision.
func (s *Store) GetRevisionByID(revID int64) (*Revision, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var r Revision
	err := s.db.QueryRow(`SELECT id, item_id, hlc, device_id, title, body, created_at FROM revisions WHERE id = ?`, revID).
		Scan(&r.ID, &r.ItemID, &r.HLC, &r.DeviceID, &r.Title, &r.Body, &r.CreatedAt)
	if err != nil {
		return nil, false
	}
	return &r, true
}

// RestoreRevision rolls an item back to a historical revision (creating a new revision/event).
func (s *Store) RestoreRevision(itemID string, revID int64) (*Item, error) {
	rev, ok := s.GetRevisionByID(revID)
	if !ok || rev.ItemID != itemID {
		return nil, fmt.Errorf("%w: revisi %d untuk %s", ErrNotFound, revID, itemID)
	}
	it, ok := s.GetItem(itemID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, itemID)
	}
	it.Title = rev.Title
	it.Body = rev.Body
	if err := s.PutItem(it); err != nil {
		return nil, err
	}
	return it, nil
}

// ExportWorkspaceToDir materializes all active artifacts and notes of a workspace onto disk.
func (s *Store) ExportWorkspaceToDir(slug, destDir string) (int, error) {
	slug = NormalizeWorkspaceSlug(slug)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return 0, err
	}
	items := s.ListItems(ListFilter{Workspace: slug, Limit: 50000})
	count := 0
	for _, it := range items {
		if !IsArtifactKind(it.Kind) && !IsNoteKind(it.Kind) {
			continue
		}
		rel := normalizePath(it.Path)
		if rel == "" {
			rel = markdown.Slugify(it.Title) + ".md"
		}
		dest := filepath.Join(destDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return count, err
		}
		if it.SHA256 != "" {
			data, _, err := s.ReadBlob(it.SHA256)
			if err != nil {
				return count, err
			}
			if err := os.WriteFile(dest, data, 0o644); err != nil {
				return count, err
			}
		} else {
			if err := os.WriteFile(dest, []byte(it.Body), 0o644); err != nil {
				return count, err
			}
		}
		count++
	}
	return count, nil
}

// ExportWorkspaceZip writes all active artifacts and notes in a workspace into a zip stream.
func (s *Store) ExportWorkspaceZip(slug string, w io.Writer) error {
	slug = NormalizeWorkspaceSlug(slug)
	zw := zip.NewWriter(w)
	items := s.ListItems(ListFilter{Workspace: slug, Limit: 50000})
	for _, it := range items {
		if !IsArtifactKind(it.Kind) && !IsNoteKind(it.Kind) {
			continue
		}
		rel := normalizePath(it.Path)
		if rel == "" {
			rel = markdown.Slugify(it.Title) + ".md"
		}
		fw, err := zw.Create(rel)
		if err != nil {
			return err
		}
		if it.SHA256 != "" {
			data, _, err := s.ReadBlob(it.SHA256)
			if err == nil {
				_, _ = fw.Write(data)
			}
		} else {
			_, _ = fw.Write([]byte(it.Body))
		}
	}
	return zw.Close()
}

// ImportDirToWorkspace imports files from srcDir into a workspace as versioned artifacts.
func (s *Store) ImportDirToWorkspace(slug, srcDir string) (int, error) {
	slug = NormalizeWorkspaceSlug(slug)
	if err := s.EnsureWorkspace(slug); err != nil {
		return 0, err
	}
	count := 0
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) > MaxBlobSize {
			return nil
		}
		rel, _ := filepath.Rel(srcDir, path)
		relSlash := filepath.ToSlash(rel)
		m := DetectMIME(relSlash, data)
		it := &Item{
			Kind:      KindArtifact,
			Workspace: slug,
			Path:      relSlash,
			Title:     filepath.Base(relSlash),
			MIME:      m,
			Status:    "active",
			Source:    "workspace-import",
		}
		if existing, ok := s.GetItemByRefInWorkspace(slug, relSlash); ok {
			it.ID = existing.ID
		}
		if IsTextMIME(m, data) {
			it.Body = string(data)
		} else {
			sha, err := s.PutBlob("", relSlash, m, name, data)
			if err != nil {
				return err
			}
			it.SHA256 = sha
			it.Caption = fmt.Sprintf("File biner %s (%s, %d byte)", relSlash, m, len(data))
		}
		if err := s.PutItem(it); err != nil {
			return err
		}
		count++
		return nil
	})
	return count, err
}

// DetectMIME determines a sensible MIME type from filename and content bytes.
func DetectMIME(path string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".md", ".markdown":
		return "text/markdown"
	case ".txt", ".log":
		return "text/plain"
	case ".html", ".htm":
		return "text/html"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv"
	case ".yaml", ".yml":
		return "text/yaml"
	case ".toml":
		return "text/toml"
	case ".go", ".py", ".js", ".ts", ".jsx", ".tsx", ".rs", ".sh", ".sql", ".css", ".xml", ".c", ".cpp", ".h", ".java":
		return "text/plain; charset=utf-8"
	}
	if m := mime.TypeByExtension(ext); m != "" {
		return m
	}
	if len(data) > 0 && IsTextMIME("", data) {
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

// IsTextMIME reports whether data/mime should be stored inline as searchable UTF-8 text.
func IsTextMIME(m string, data []byte) bool {
	m = strings.ToLower(m)
	if strings.HasPrefix(m, "text/") || strings.Contains(m, "json") || strings.Contains(m, "xml") || strings.Contains(m, "svg") || strings.Contains(m, "yaml") || strings.Contains(m, "javascript") {
		return true
	}
	if len(data) == 0 {
		return true
	}
	if len(data) > 512*1024 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	for _, b := range sample {
		if b == 0 {
			return false
		}
	}
	return utf8.Valid(sample)
}

// GetItemByRefInWorkspace resolves an item scoped inside a workspace (or globally if ws=="").
func (s *Store) GetItemByRefInWorkspace(ws, ref string) (*Item, bool) {
	if ws == "" {
		return s.GetItemByRef(ref)
	}
	ws = NormalizeWorkspaceSlug(ws)
	s.mu.Lock()
	defer s.mu.Unlock()
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, false
	}
	if it, ok := s.getItemLocked(ref, false); ok && it.Workspace == ws {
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
		WHERE workspace = ? AND status != 'deleted' AND deleted_at = 0 AND (
			lower(path) = lower(?) OR
			lower(path) = lower(?) OR
			lower(title) = lower(?) OR
			lower(replace(path, '.md', '')) = lower(?)
		) ORDER BY updated_at DESC LIMIT 1`,
		ws, clean, noExt+".md", ref, noExt)
	it, err := scanItem(row)
	if err != nil {
		return nil, false
	}
	return it, true
}
