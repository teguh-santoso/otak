// Package store provides the single-file pure-Go SQLite vault (.otak) backing
// both human Markdown notes (Obsidian replacement) and atomic AI memories, with
// FTS5 search, multi-provider vectors, revisions, backlinks, and an HLC event
// log for multi-device sync.
package store

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// SchemaVersion is the current SQLite schema version inside data.otak.
const SchemaVersion = 2

// Item kinds: Notes (human long-form) and Atoms (strict AI memories).
const (
	// Atom kinds (strict, small-model friendly).
	KindFact       = "fact"
	KindDecision   = "decision"
	KindPreferensi = "preferensi"
	KindEpisode    = "episode"
	KindSkill      = "skill"
	KindAsset      = "asset"

	// Note kinds (Obsidian-replacing Markdown documents).
	KindNote    = "note"
	KindDaily   = "daily"
	KindDoc     = "doc"
	KindJournal = "journal"

	// Workspace deliverable kind (code, HTML/SVG, JSON/CSV, reports, binary files).
	KindArtifact = "artifact"
)

// Limits for atomic memories (keep AI context crisp and clean).
const (
	MaxAtomTitleLen   = 100
	MaxAtomBodyLen    = 500
	MaxEpisodeBodyLen = 1500
	MaxAtomTags       = 8
	MaxTagLen         = 40
	MaxLinks          = 8
	MaxBlobSize       = 25 << 20 // 25 MiB per attachment
)

// Event operations in the append-only HLC sync log.
const (
	OpItemUpsert      = "item_upsert"
	OpItemDelete      = "item_delete"
	OpHandoff         = "handoff"
	OpMetaSet         = "meta_set"
	OpWorkspaceUpsert = "workspace_upsert"
)

// Common store errors.
var (
	ErrNotFound = errors.New("item tidak ditemukan")
	ErrExists   = errors.New("item sudah ada")
)

var reSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_\-:]{0,63}$`)

// IsAtomKind reports whether k is a strict atomic AI memory kind.
func IsAtomKind(k string) bool {
	switch k {
	case KindFact, KindDecision, KindPreferensi, KindEpisode, KindSkill, KindAsset:
		return true
	default:
		return false
	}
}

// IsNoteKind reports whether k is a long-form Markdown note kind.
func IsNoteKind(k string) bool {
	switch k {
	case KindNote, KindDaily, KindDoc, KindJournal:
		return true
	default:
		return false
	}
}

// IsArtifactKind reports whether k is a workspace artifact deliverable.
func IsArtifactKind(k string) bool { return k == KindArtifact }

// IsValidKind reports whether k is recognized.
func IsValidKind(k string) bool { return IsAtomKind(k) || IsNoteKind(k) || IsArtifactKind(k) }

// Workspace represents a named project workspace for Hermes (grouping notes,
// versioned artifacts, memories, tasks, and session handoffs).
type Workspace struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Status       string `json:"status"` // active | archived
	DeviceID     string `json:"device_id"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
	HLC          string `json:"hlc"`
	// Computed counts for UI/CLI listing
	Notes     int `json:"notes,omitempty"`
	Artifacts int `json:"artifacts,omitempty"`
	Atoms     int `json:"atoms,omitempty"`
}

// VaultMeta holds vault-level identity and sync metadata (never secrets!).
type VaultMeta struct {
	VaultID      string `json:"vault_id"`
	SchemaVer    int    `json:"schema_version"`
	DeviceID     string `json:"device_id"`
	CreatedAt    int64  `json:"created_at"`
	EmbeddingKey string `json:"embedding_key,omitempty"`
	LastHLC      string `json:"last_hlc,omitempty"`
}

// Item is the unified storage record for both long-form Markdown notes and
// atomic AI memories.
type Item struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Workspace  string         `json:"workspace"`            // project workspace slug (default "default")
	Path       string         `json:"path,omitempty"`       // virtual folder path for notes/artifacts
	Scope      string         `json:"scope"`                // shared, hermes, device:<name>, ...
	Entity     string         `json:"entity,omitempty"`     // e.g. proyek:otak, user
	Title      string         `json:"title"`
	Body       string         `json:"body"`                 // full Markdown/text content or concise body
	Summary    string         `json:"summary,omitempty"`    // TL;DR for L2 progressive disclosure
	Properties map[string]any `json:"properties,omitempty"` // YAML frontmatter / extra fields
	Tags       []string       `json:"tags,omitempty"`
	Links      []string       `json:"links,omitempty"`      // explicit atom links (ids)
	Lang       string         `json:"lang,omitempty"`
	Importance int            `json:"importance"`           // 1 (normal), 2 (important), 3 (core)
	Pinned     bool           `json:"pinned"`
	Status     string         `json:"status"`               // active | conflict | archived | deleted
	Source     string         `json:"source,omitempty"`     // session/agent origin
	SourceRef  string         `json:"source_ref,omitempty"` // source note id/path
	Supersedes string         `json:"supersedes,omitempty"`
	// Asset / Artifact fields
	Caption string `json:"caption,omitempty"`
	OCR     string `json:"ocr,omitempty"`
	MIME    string `json:"mime,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	// Multi-device metadata
	DeviceID   string `json:"device_id"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
	HLC        string `json:"hlc"`
	BaseHLC    string `json:"base_hlc,omitempty"` // parent HLC for 3-way merge
	DeletedAt  int64  `json:"deleted_at,omitempty"`
	ExpiresAt  int64  `json:"expires_at,omitempty"`
	HitCount   int64  `json:"hit_count,omitempty"`
	LastHitAt  int64  `json:"last_hit_at,omitempty"`
}

// Validate checks item integrity. For atoms, enforces strict small-model rules
// with short actionable error messages.
func (it *Item) Validate() error {
	if !IsValidKind(it.Kind) {
		return fmt.Errorf("kind tidak dikenal %q (atom: fact, decision, preferensi, episode, skill, asset; note: note, daily, doc, journal; artifact)", it.Kind)
	}
	if strings.TrimSpace(it.Workspace) == "" {
		it.Workspace = "default"
	}
	if strings.TrimSpace(it.Title) == "" {
		return fmt.Errorf("title wajib diisi")
	}
	if strings.ContainsAny(it.Title, "\n\r") {
		return fmt.Errorf("title harus satu baris")
	}
	if it.Scope == "" {
		it.Scope = "shared"
	}
	if !reSlug.MatchString(it.Scope) {
		return fmt.Errorf("scope tidak valid %q (gunakan huruf kecil, angka, _, -, :)", it.Scope)
	}
	if it.Importance <= 0 {
		it.Importance = 1
	}
	if it.Importance > 3 {
		it.Importance = 3
	}
	if it.Status == "" {
		it.Status = "active"
	}
	if it.Lang == "" {
		it.Lang = "id"
	}

	if IsAtomKind(it.Kind) {
		if n := utf8.RuneCountInString(it.Title); n > MaxAtomTitleLen {
			return fmt.Errorf("title terlalu panjang: %d>%d karakter. Pendekkan.", n, MaxAtomTitleLen)
		}
		if strings.TrimSpace(it.Body) == "" {
			return fmt.Errorf("body wajib diisi (1-3 kalimat ringkas)")
		}
		limit := MaxAtomBodyLen
		if it.Kind == KindEpisode {
			limit = MaxEpisodeBodyLen
		}
		if n := utf8.RuneCountInString(it.Body); n > limit {
			return fmt.Errorf("body terlalu panjang: %d>%d karakter. Untuk catatan panjang gunakan note_write.", n, limit)
		}
		if len(it.Tags) > MaxAtomTags {
			return fmt.Errorf("tags terlalu banyak: %d>%d. Kurangi.", len(it.Tags), MaxAtomTags)
		}
		for _, t := range it.Tags {
			if n := utf8.RuneCountInString(t); n == 0 || n > MaxTagLen {
				return fmt.Errorf("tag %q tidak valid (panjang 1-%d)", t, MaxTagLen)
			}
		}
		if len(it.Links) > MaxLinks {
			return fmt.Errorf("links terlalu banyak: %d>%d", len(it.Links), MaxLinks)
		}
		if it.Kind == KindAsset && strings.TrimSpace(it.Caption) == "" {
			return fmt.Errorf("asset butuh caption (deskripsi teks untuk model)")
		}
	}
	return nil
}

// Chunk is one heading-scoped section of a note stored for fast retrieval.
type Chunk struct {
	ID          int64  `json:"id"`
	ItemID      string `json:"item_id"`
	Ord         int    `json:"ord"`
	Anchor      string `json:"anchor"`
	HeadingPath string `json:"heading_path"`
	Text        string `json:"text"`
	TokenEst    int    `json:"token_est"`
}

// LinkRow represents an indexed edge (wikilink, embed, or atom link).
type LinkRow struct {
	SrcID      string `json:"src_id"`
	SrcTitle   string `json:"src_title,omitempty"`
	SrcPath    string `json:"src_path,omitempty"`
	DstID      string `json:"dst_id,omitempty"`
	TargetText string `json:"target_text"`
	Heading    string `json:"heading,omitempty"`
	Kind       string `json:"kind"` // wikilink | embed | atom_link | source_ref
	Context    string `json:"context,omitempty"`
}

// TaskRow represents an indexed Markdown checklist item.
type TaskRow struct {
	ID        int64  `json:"id"`
	ItemID    string `json:"item_id"`
	ItemTitle string `json:"item_title"`
	ItemPath  string `json:"item_path"`
	Line      int    `json:"line"`
	Done      bool   `json:"done"`
	Text      string `json:"text"`
}

// TagCount is a tag and how many active items use it.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// BlobInfo describes a stored content-addressed attachment without loading bytes.
type BlobInfo struct {
	SHA256    string `json:"sha256"`
	MIME      string `json:"mime"`
	Size      int64  `json:"size"`
	Name      string `json:"name,omitempty"`
	Caption   string `json:"caption,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// Handoff captures session state so Hermes on another device can continue seamlessly.
type Handoff struct {
	ID        string   `json:"id"`
	Workspace string   `json:"workspace,omitempty"`
	Scope     string   `json:"scope"`
	DeviceID  string   `json:"device_id"`
	Goal      string   `json:"goal"`
	Done      string   `json:"done"`
	NextStep  string   `json:"next_step"`
	Blockers  string   `json:"blockers,omitempty"`
	Refs      []string `json:"refs,omitempty"`
	CreatedAt int64    `json:"created_at"`
	HLC       string   `json:"hlc"`
}

// Revision is one historical snapshot of an item (used for undo and 3-way merge).
type Revision struct {
	ID        int64  `json:"id"`
	ItemID    string `json:"item_id"`
	HLC       string `json:"hlc"`
	DeviceID  string `json:"device_id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

// Event is an immutable append-only sync event ordered by HLC.
type Event struct {
	EventID   string `json:"event_id"`
	HLC       string `json:"hlc"`
	DeviceID  string `json:"device_id"`
	Op        string `json:"op"`
	EntityID  string `json:"entity_id"`
	ParentHLC string `json:"parent_hlc,omitempty"`
	Payload   []byte `json:"payload"`
	CreatedAt int64  `json:"created_at"`
}

// Conflict records a concurrent multi-device divergence awaiting review.
type Conflict struct {
	ID           string `json:"id"`
	ItemID       string `json:"item_id"`
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	LocalHLC     string `json:"local_hlc"`
	RemoteHLC    string `json:"remote_hlc"`
	RemoteDevice string `json:"remote_device"`
	LocalBody    string `json:"local_body"`
	RemoteBody   string `json:"remote_body"`
	Note         string `json:"note,omitempty"`
	Resolved     bool   `json:"resolved"`
	CreatedAt    int64  `json:"created_at"`
}

// GraphNode and GraphEdge power the Web UI interactive graph view.
type GraphNode struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Path   string `json:"path,omitempty"`
	Kind   string `json:"kind"`
	IsAtom bool   `json:"is_atom"`
	Links  int    `json:"links"`
}

type GraphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
}

type GraphData struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// Stats summarizes vault health and counts.
type Stats struct {
	Path          string    `json:"path"`
	FileSize      int64     `json:"file_size"`
	Meta          VaultMeta `json:"meta"`
	Workspaces    int       `json:"workspaces"`
	Notes         int       `json:"notes"`
	Artifacts     int       `json:"artifacts"`
	Atoms         int       `json:"atoms"`
	Deleted       int       `json:"deleted"`
	Chunks        int       `json:"chunks"`
	Links         int       `json:"links"`
	TasksOpen     int       `json:"tasks_open"`
	Tags          int       `json:"tags"`
	Blobs         int       `json:"blobs"`
	BlobBytes     int64     `json:"blob_bytes"`
	Vectors       int       `json:"vectors"`
	Events        int       `json:"events"`
	ConflictsOpen int       `json:"conflicts_open"`
	Revisions     int       `json:"revisions"`
}

// ListFilter filters items in ListItems.
type ListFilter struct {
	Kinds         []string // empty = all active
	OnlyAtoms     bool
	OnlyNotes     bool
	OnlyArtifacts bool
	Workspace     string
	Scope         string
	Entity        string
	PathPrefix    string
	Tag           string
	PinnedOnly    bool
	Limit         int
	OrderBy       string // updated | created | title | importance
}

// FTSHit is a raw full-text search hit from SQLite FTS5.
type FTSHit struct {
	ItemID      string
	ChunkID     int64
	Anchor      string
	HeadingPath string
	Snippet     string
	Rank        float64 // lower BM25 value in SQLite = better match
}
