package brain

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"otak/internal/markdown"
	"otak/internal/store"
)

// ArtifactInput describes a workspace artifact to save or update.
type ArtifactInput struct {
	ID        string
	Workspace string
	Path      string
	Title     string
	Content   string
	Data      []byte // optional binary payload
	MIME      string
	Caption   string
	Tags      []string
	Source    string
	Append    bool
}

// SaveArtifact persists a versioned text or binary artifact inside a Hermes
// workspace, auto-creating the workspace if needed and recording a revision.
func (b *Brain) SaveArtifact(ctx context.Context, in ArtifactInput) (WriteResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ws := store.NormalizeWorkspaceSlug(in.Workspace)
	if err := b.store.EnsureWorkspace(ws); err != nil {
		return WriteResult{}, err
	}

	p := strings.TrimSpace(in.Path)
	if p == "" && in.Title != "" {
		p = markdown.Slugify(in.Title) + ".txt"
	}
	if p == "" {
		return WriteResult{}, fmt.Errorf("path atau title artifak wajib diisi")
	}
	p = strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "/")

	var it *store.Item
	if in.ID != "" {
		if ex, ok := b.store.GetItem(in.ID); ok && store.IsArtifactKind(ex.Kind) {
			it = ex
		}
	}
	if it == nil {
		if ex, ok := b.store.GetItemByRefInWorkspace(ws, p); ok && store.IsArtifactKind(ex.Kind) {
			it = ex
		}
	}
	if it == nil {
		it = &store.Item{
			Kind:       store.KindArtifact,
			Workspace:  ws,
			Path:       p,
			Scope:      "shared",
			Lang:       "id",
			Importance: 1,
			Status:     "active",
		}
	}
	it.Workspace = ws
	it.Path = p
	if in.Title != "" {
		it.Title = in.Title
	} else if it.Title == "" {
		it.Title = filepath.Base(p)
	}
	if in.Caption != "" {
		it.Caption = in.Caption
	}
	if len(in.Tags) > 0 {
		it.Tags = in.Tags
	}
	if in.Source != "" {
		it.Source = in.Source
	}

	if len(in.Data) > 0 {
		m := in.MIME
		if m == "" {
			m = store.DetectMIME(p, in.Data)
		}
		it.MIME = m
		if store.IsTextMIME(m, in.Data) && in.Content == "" {
			it.Body = string(in.Data)
			it.SHA256 = ""
		} else {
			sha, err := b.store.PutBlob("", p, m, it.Caption, in.Data)
			if err != nil {
				return WriteResult{}, err
			}
			it.SHA256 = sha
			if it.Caption == "" {
				it.Caption = fmt.Sprintf("Artifak biner %s (%s, %d byte)", p, m, len(in.Data))
			}
		}
	} else {
		if in.Append && it.Body != "" {
			sep := "\n"
			if strings.HasSuffix(it.Body, "\n") {
				sep = ""
			}
			it.Body = it.Body + sep + in.Content
		} else {
			it.Body = in.Content
		}
		if in.MIME != "" {
			it.MIME = in.MIME
		} else {
			it.MIME = store.DetectMIME(p, []byte(it.Body))
		}
		it.SHA256 = ""
	}

	if err := b.store.PutItem(it); err != nil {
		return WriteResult{}, err
	}
	vecKey := b.embedItemLocked(ctx, it)
	b.refreshWarnings()
	return WriteResult{ID: it.ID, Path: it.Path, VectorKey: vecKey}, nil
}

// ReadArtifact fetches an artifact and optionally slices line ranges so small
// models can inspect code/logs/data without blowing their context window.
func (b *Brain) ReadArtifact(ws, ref string, startLine, endLine int) (string, *store.Item, error) {
	it, ok := b.store.GetItemByRefInWorkspace(ws, ref)
	if !ok {
		return "", nil, fmt.Errorf("%w: %q (workspace=%s)", store.ErrNotFound, ref, ws)
	}
	b.store.RecordUsage([]string{it.ID})
	if it.SHA256 != "" && it.Body == "" {
		return fmt.Sprintf("id: %s\nworkspace: %s\npath: %s\nmime: %s\nsha256: %s\ncaption: %s\n(file biner; gunakan mode='binary' atau download lewat Web UI / `otak artifact get --out ...`)",
			it.ID, it.Workspace, it.Path, it.MIME, it.SHA256, it.Caption), it, nil
	}
	lines := strings.Split(it.Body, "\n")
	if startLine > 0 || endLine > 0 {
		s := startLine
		if s < 1 {
			s = 1
		}
		e := endLine
		if e <= 0 || e > len(lines) {
			e = len(lines)
		}
		if s > len(lines) {
			return fmt.Sprintf("[%s] %s (total %d baris; rentang kosong)", it.ID, it.Path, len(lines)), it, nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "[%s] ws=%s path=%s mime=%s lines=%d-%d/%d\n", it.ID, it.Workspace, it.Path, it.MIME, s, e, len(lines))
		for i := s; i <= e; i++ {
			fmt.Fprintf(&sb, "%d: %s\n", i, lines[i-1])
		}
		return strings.TrimRight(sb.String(), "\n"), it, nil
	}
	return fmt.Sprintf("[%s] ws=%s path=%s mime=%s lines=%d\n\n%s", it.ID, it.Workspace, it.Path, it.MIME, len(lines), it.Body), it, nil
}
