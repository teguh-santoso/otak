// Package obsidian imports and exports standard Obsidian Markdown vaults so
// users can migrate cleanly into otak and export back anytime with zero lock-in.
package obsidian

import (
	"fmt"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"otak/internal/markdown"
	"otak/internal/store"
)

var reDailyName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ImportStats summarizes an Obsidian vault import.
type ImportStats struct {
	Notes int
	Daily int
	Blobs int
	Skip  int
}

// ImportVault walks srcDir and imports all .md notes (preserving folder paths,
// frontmatter, tags, wikilinks, tasks) and attachment files deduplicated by SHA-256.
func ImportVault(s *store.Store, srcDir string) (ImportStats, error) {
	var stats ImportStats
	info, err := os.Stat(srcDir)
	if err != nil || !info.IsDir() {
		return stats, fmt.Errorf("direktori vault tidak valid: %s", srcDir)
	}

	// Pass 1: import attachments so embeds can resolve cleanly.
	err = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".obsidian" || name == ".git" || name == ".trash" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext == ".md" || ext == ".markdown" || strings.HasPrefix(name, ".") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) > store.MaxBlobSize {
			stats.Skip++
			return nil
		}
		m := mime.TypeByExtension(ext)
		if m == "" {
			m = "application/octet-stream"
		}
		rel, _ := filepath.Rel(srcDir, path)
		if _, err := s.PutBlob("", filepath.ToSlash(rel), m, name, data); err == nil {
			stats.Blobs++
		}
		return nil
	})
	if err != nil {
		return stats, err
	}

	// Pass 2: import Markdown notes.
	err = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".obsidian" || name == ".git" || name == ".trash" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".md" && ext != ".markdown" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			stats.Skip++
			return nil
		}
		rel, _ := filepath.Rel(srcDir, path)
		relSlash := filepath.ToSlash(rel)
		baseTitle := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
		parsed := markdown.Parse(string(data), baseTitle)

		kind := store.KindNote
		if reDailyName.MatchString(baseTitle) || strings.Contains(strings.ToLower(relSlash), "daily/") {
			kind = store.KindDaily
		}
		fi, _ := d.Info()
		created := int64(0)
		if fi != nil {
			created = fi.ModTime().Unix()
		}

		// Update existing note at same path if re-importing.
		var id string
		if existing, ok := s.GetItemByRef(relSlash); ok && store.IsNoteKind(existing.Kind) {
			id = existing.ID
		}
		it := &store.Item{
			ID:         id,
			Kind:       kind,
			Path:       relSlash,
			Scope:      "shared",
			Title:      parsed.Title,
			Body:       string(data),
			Summary:    parsed.Summary,
			Properties: parsed.Properties,
			Tags:       parsed.Tags,
			Lang:       "id",
			Importance: 1,
			Status:     "active",
			Source:     "obsidian-import",
			CreatedAt:  created,
		}
		if err := s.PutItem(it); err != nil {
			return fmt.Errorf("import %s: %w", relSlash, err)
		}
		stats.Notes++
		if kind == store.KindDaily {
			stats.Daily++
		}
		return nil
	})
	return stats, err
}

// ExportStats summarizes an export to an Obsidian-compatible folder.
type ExportStats struct {
	Notes int
	Atoms int
	Blobs int
}

// ExportVault writes all active notes (with preserved paths & frontmatter),
// atomic AI memories (under _otak_memories/), and blobs (under _attachments/).
func ExportVault(s *store.Store, outDir string) (ExportStats, error) {
	var stats ExportStats
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return stats, err
	}

	notes := s.ListItems(store.ListFilter{OnlyNotes: true, Limit: 100000})
	for _, n := range notes {
		rel := n.Path
		if rel == "" {
			rel = markdown.Slugify(n.Title) + ".md"
		}
		if !strings.HasSuffix(strings.ToLower(rel), ".md") {
			rel += ".md"
		}
		dest := filepath.Join(outDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return stats, err
		}
		content := n.Body
		if !strings.HasPrefix(content, "---\n") && (len(n.Properties) > 0 || len(n.Tags) > 0) {
			props := map[string]any{}
			for k, v := range n.Properties {
				props[k] = v
			}
			if len(n.Tags) > 0 {
				props["tags"] = n.Tags
			}
			content = markdown.FormatFrontmatter(props) + "\n" + content
		}
		if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
			return stats, err
		}
		stats.Notes++
	}

	atoms := s.ListItems(store.ListFilter{OnlyAtoms: true, Limit: 100000})
	if len(atoms) > 0 {
		memDir := filepath.Join(outDir, "_otak_memories")
		if err := os.MkdirAll(memDir, 0o755); err != nil {
			return stats, err
		}
		for _, a := range atoms {
			props := map[string]any{
				"otak_id":    a.ID,
				"type":       a.Kind,
				"scope":      a.Scope,
				"importance": a.Importance,
				"pinned":     a.Pinned,
			}
			if a.Entity != "" {
				props["entity"] = a.Entity
			}
			if len(a.Tags) > 0 {
				props["tags"] = a.Tags
			}
			if a.SourceRef != "" {
				props["source_ref"] = a.SourceRef
			}
			md := markdown.FormatFrontmatter(props) + "\n# " + a.Title + "\n\n" + a.Body + "\n"
			if a.Caption != "" {
				md += "\n**Caption:** " + a.Caption + "\n"
			}
			fname := fmt.Sprintf("%s-%s.md", a.Kind, a.ID)
			if err := os.WriteFile(filepath.Join(memDir, fname), []byte(md), 0o644); err != nil {
				return stats, err
			}
			stats.Atoms++
		}
	}

	blobs := s.ListBlobs()
	if len(blobs) > 0 {
		attDir := filepath.Join(outDir, "_attachments")
		for _, b := range blobs {
			data, info, err := s.ReadBlob(b.SHA256)
			if err != nil {
				continue
			}
			rel := info.Name
			if rel == "" {
				rel = info.SHA256[:12] + extFromMime(info.MIME)
			}
			dest := filepath.Join(attDir, filepath.Base(rel))
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return stats, err
			}
			if err := os.WriteFile(dest, data, 0o644); err == nil {
				stats.Blobs++
			}
		}
	}
	return stats, nil
}

func extFromMime(m string) string {
	exts, _ := mime.ExtensionsByType(m)
	if len(exts) > 0 {
		return exts[0]
	}
	return ".bin"
}
