// Package webui serves the embedded Obsidian-replacing Web App / PWA and its
// JSON API directly from the single otak binary (zero external runtime deps).
package webui

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"otak/internal/backup"
	"otak/internal/brain"
	"otak/internal/markdown"
	"otak/internal/search"
	"otak/internal/store"
)

//go:embed static/*
var staticFS embed.FS

// Handler returns an http.Handler serving both the PWA UI and /api/* routes.
func Handler(b *brain.Brain, version string) http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(staticFS, "static")
	fileServer := http.FileServer(http.FS(sub))

	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		st := b.Status()
		writeJSON(w, http.StatusOK, map[string]any{"version": version, "status": st})
	})

	mux.HandleFunc("GET /api/items", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f := store.ListFilter{
			OnlyAtoms:     q.Get("only") == "atoms",
			OnlyNotes:     q.Get("only") == "notes",
			OnlyArtifacts: q.Get("only") == "artifacts",
			Workspace:     q.Get("workspace"),
			Scope:         q.Get("scope"),
			Tag:           q.Get("tag"),
			PathPrefix:    q.Get("prefix"),
			OrderBy:       q.Get("order"),
			Limit:         500,
		}
		if f.OnlyAtoms && f.OrderBy == "" {
			f.OrderBy = "importance"
		}
		items := b.Store().ListItems(f)
		// Strip full note/artifact body from listing payload for snappy startup.
		type summary struct {
			ID         string   `json:"id"`
			Kind       string   `json:"kind"`
			Workspace  string   `json:"workspace"`
			Path       string   `json:"path,omitempty"`
			Title      string   `json:"title"`
			Summary    string   `json:"summary,omitempty"`
			Body       string   `json:"body,omitempty"`
			Caption    string   `json:"caption,omitempty"`
			MIME       string   `json:"mime,omitempty"`
			SHA256     string   `json:"sha256,omitempty"`
			Tags       []string `json:"tags,omitempty"`
			Entity     string   `json:"entity,omitempty"`
			Scope      string   `json:"scope"`
			Importance int      `json:"importance"`
			Pinned     bool     `json:"pinned"`
			UpdatedAt  int64    `json:"updated_at"`
			SourceRef  string   `json:"source_ref,omitempty"`
		}
		out := make([]summary, 0, len(items))
		for _, it := range items {
			s := summary{
				ID: it.ID, Kind: it.Kind, Workspace: it.Workspace, Path: it.Path, Title: it.Title,
				Summary: it.Summary, Caption: it.Caption, MIME: it.MIME, SHA256: it.SHA256,
				Tags: it.Tags, Entity: it.Entity, Scope: it.Scope, Importance: it.Importance,
				Pinned: it.Pinned, UpdatedAt: it.UpdatedAt, SourceRef: it.SourceRef,
			}
			if store.IsAtomKind(it.Kind) {
				s.Body = it.Body
			}
			out = append(out, s)
		}
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("GET /api/item", func(w http.ResponseWriter, r *http.Request) {
		ref := r.URL.Query().Get("ref")
		it, ok := b.Store().GetItemByRef(ref)
		if !ok {
			writeErr(w, http.StatusNotFound, "item tidak ditemukan")
			return
		}
		parsed := markdown.Parse(it.Body, it.Title)
		writeJSON(w, http.StatusOK, map[string]any{
			"item":      it,
			"outline":   parsed.Outline,
			"backlinks": b.Store().Backlinks(it.ID),
			"outlinks":  b.Store().Outlinks(it.ID),
			"revisions": b.Store().ListRevisions(it.ID, 15),
		})
	})

	mux.HandleFunc("POST /api/note", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID    string   `json:"id"`
			Path  string   `json:"path"`
			Title string   `json:"title"`
			Body  string   `json:"body"`
			Kind  string   `json:"kind"`
			Tags  []string `json:"tags"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.ID != "" {
			if existing, ok := b.Store().GetItem(req.ID); ok && store.IsNoteKind(existing.Kind) {
				existing.Body = req.Body
				if req.Title != "" {
					existing.Title = req.Title
				}
				if req.Path != "" {
					existing.Path = req.Path
				}
				if req.Tags != nil {
					existing.Tags = req.Tags
				}
				if err := b.Store().PutItem(existing); err != nil {
					writeErr(w, http.StatusBadRequest, err.Error())
					return
				}
				parsed := markdown.Parse(existing.Body, existing.Title)
				writeJSON(w, http.StatusOK, map[string]any{
					"item":      existing,
					"outline":   parsed.Outline,
					"backlinks": b.Store().Backlinks(existing.ID),
					"outlinks":  b.Store().Outlinks(existing.ID),
				})
				return
			}
		}
		res, err := b.WriteNote(r.Context(), req.Path, req.Title, req.Body, req.Kind, false, req.Tags)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		it, _ := b.Store().GetItem(res.ID)
		parsed := markdown.Parse(it.Body, it.Title)
		writeJSON(w, http.StatusOK, map[string]any{
			"item":      it,
			"outline":   parsed.Outline,
			"backlinks": b.Store().Backlinks(it.ID),
			"outlinks":  b.Store().Outlinks(it.ID),
		})
	})

	mux.HandleFunc("POST /api/daily", func(w http.ResponseWriter, r *http.Request) {
		it, err := b.GetOrCreateDaily(r.Context(), r.URL.Query().Get("date"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		parsed := markdown.Parse(it.Body, it.Title)
		writeJSON(w, http.StatusOK, map[string]any{
			"item":      it,
			"outline":   parsed.Outline,
			"backlinks": b.Store().Backlinks(it.ID),
			"outlinks":  b.Store().Outlinks(it.ID),
		})
	})

	mux.HandleFunc("POST /api/atom", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID         string   `json:"id"`
			Kind       string   `json:"kind"`
			Scope      string   `json:"scope"`
			Entity     string   `json:"entity"`
			Title      string   `json:"title"`
			Body       string   `json:"body"`
			Tags       []string `json:"tags"`
			Importance int      `json:"importance"`
			Pinned     bool     `json:"pinned"`
			SourceRef  string   `json:"source_ref"`
			Force      bool     `json:"force"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.ID != "" {
			res, err := b.UpdateAtom(r.Context(), req.ID, func(it *store.Item) {
				if req.Kind != "" {
					it.Kind = req.Kind
				}
				if req.Title != "" {
					it.Title = req.Title
				}
				if req.Body != "" {
					it.Body = req.Body
				}
				if req.Entity != "" {
					it.Entity = req.Entity
				}
				if req.Scope != "" {
					it.Scope = req.Scope
				}
				if req.Tags != nil {
					it.Tags = req.Tags
				}
				if req.Importance > 0 {
					it.Importance = req.Importance
				}
				it.Pinned = req.Pinned
			})
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
		it := &store.Item{
			Kind: req.Kind, Scope: req.Scope, Entity: req.Entity,
			Title: req.Title, Body: req.Body, Tags: req.Tags,
			Importance: req.Importance, Pinned: req.Pinned,
			SourceRef: req.SourceRef, Source: "webui",
		}
		res, err := b.WriteAtom(r.Context(), it, req.Force)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("DELETE /api/item/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := b.Forget(id, "deleted via webui"); err != nil {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
	})

	mux.HandleFunc("GET /api/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = 20
		}
		res := b.Search(r.Context(), search.Query{
			Text:      q.Get("q"),
			OnlyAtoms: q.Get("only") == "atoms",
			OnlyNotes: q.Get("only") == "notes",
			Limit:     limit,
		})
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, b.Store().ListTags())
	})

	mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		openOnly := r.URL.Query().Get("open") == "1"
		writeJSON(w, http.StatusOK, b.Store().ListTasks(openOnly, 300))
	})

	mux.HandleFunc("POST /api/tasks/toggle", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ItemID string `json:"item_id"`
			Line   int    `json:"line"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := b.Store().ToggleTask(req.ItemID, req.Line); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /api/graph", func(w http.ResponseWriter, r *http.Request) {
		incAtoms := r.URL.Query().Get("atoms") == "1"
		writeJSON(w, http.StatusOK, b.Store().Graph(incAtoms))
	})

	mux.HandleFunc("GET /api/handoff", func(w http.ResponseWriter, r *http.Request) {
		ho, ok := b.Store().LatestHandoff("")
		if !ok {
			writeJSON(w, http.StatusOK, nil)
			return
		}
		writeJSON(w, http.StatusOK, ho)
	})

	mux.HandleFunc("GET /api/conflicts", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, b.Store().ListConflicts(false))
	})

	mux.HandleFunc("POST /api/conflicts/resolve", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     string `json:"id"`
			Choice string `json:"choice"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := b.Store().ResolveConflict(req.ID, req.Choice); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/blobs", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(store.MaxBlobSize); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "file wajib diisi")
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, store.MaxBlobSize+1))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		ct := hdr.Header.Get("Content-Type")
		if ct == "" {
			ct = mime.TypeByExtension(strings.ToLower(filepath.Ext(hdr.Filename)))
		}
		if ct == "" {
			ct = "application/octet-stream"
		}
		sha, err := b.Store().PutBlob(r.FormValue("item_id"), hdr.Filename, ct, hdr.Filename, data)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"sha256": sha,
			"name":   hdr.Filename,
			"mime":   ct,
			"url":    "/api/blobs/" + sha,
		})
	})

	mux.HandleFunc("GET /api/blobs/{sha}", func(w http.ResponseWriter, r *http.Request) {
		data, info, err := b.Store().ReadBlob(r.PathValue("sha"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", info.MIME)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = w.Write(data)
	})

	mux.HandleFunc("GET /api/backup", func(w http.ResponseWriter, r *http.Request) {
		tmp, err := filepath.Abs(b.Path() + ".dl.otakbak")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if _, err := backup.Create(b.Store(), tmp, ""); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="otak-backup.otakbak"`))
		http.ServeFile(w, r, tmp)
	})

	mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, b.Store().ListWorkspaces())
	})

	mux.HandleFunc("POST /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var ws store.Workspace
		if err := json.NewDecoder(r.Body).Decode(&ws); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(ws.Slug) == "" && strings.TrimSpace(ws.Name) != "" {
			ws.Slug = ws.Name
		}
		if err := b.Store().PutWorkspace(&ws); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ws)
	})

	mux.HandleFunc("GET /api/workspace/{slug}/zip", func(w http.ResponseWriter, r *http.Request) {
		slug := store.NormalizeWorkspaceSlug(r.PathValue("slug"))
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="otak-%s.zip"`, slug))
		_ = b.Store().ExportWorkspaceZip(slug, w)
	})

	mux.HandleFunc("POST /api/artifact", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			if err := r.ParseMultipartForm(store.MaxBlobSize); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			file, hdr, err := r.FormFile("file")
			if err != nil {
				writeErr(w, http.StatusBadRequest, "file wajib diisi")
				return
			}
			defer file.Close()
			data, err := io.ReadAll(io.LimitReader(file, store.MaxBlobSize+1))
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			p := r.FormValue("path")
			if p == "" {
				p = hdr.Filename
			}
			res, err := b.SaveArtifact(r.Context(), brain.ArtifactInput{
				Workspace: r.FormValue("workspace"),
				Path:      p,
				Title:     r.FormValue("title"),
				Data:      data,
				Caption:   r.FormValue("caption"),
				Source:    "webui",
			})
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			it, _ := b.Store().GetItem(res.ID)
			writeJSON(w, http.StatusOK, map[string]any{"item": it, "revisions": b.Store().ListRevisions(it.ID, 15)})
			return
		}
		var req struct {
			ID        string   `json:"id"`
			Workspace string   `json:"workspace"`
			Path      string   `json:"path"`
			Title     string   `json:"title"`
			Body      string   `json:"body"`
			Caption   string   `json:"caption"`
			MIME      string   `json:"mime"`
			Tags      []string `json:"tags"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		res, err := b.SaveArtifact(r.Context(), brain.ArtifactInput{
			ID: req.ID, Workspace: req.Workspace, Path: req.Path, Title: req.Title,
			Content: req.Body, Caption: req.Caption, MIME: req.MIME, Tags: req.Tags, Source: "webui",
		})
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		it, _ := b.Store().GetItem(res.ID)
		writeJSON(w, http.StatusOK, map[string]any{"item": it, "revisions": b.Store().ListRevisions(it.ID, 15)})
	})

	mux.HandleFunc("GET /api/artifact/{id}/raw", func(w http.ResponseWriter, r *http.Request) {
		it, ok := b.Store().GetItem(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		name := filepath.Base(it.Path)
		if name == "" || name == "." {
			name = it.ID
		}
		ct := it.MIME
		if ct == "" {
			ct = "text/plain; charset=utf-8"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
		if it.SHA256 != "" {
			data, _, err := b.Store().ReadBlob(it.SHA256)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
			return
		}
		_, _ = w.Write([]byte(it.Body))
	})

	mux.HandleFunc("POST /api/revisions/restore", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ItemID string `json:"item_id"`
			RevID  int64  `json:"rev_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		it, err := b.Store().RestoreRevision(req.ItemID, req.RevID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		parsed := markdown.Parse(it.Body, it.Title)
		writeJSON(w, http.StatusOK, map[string]any{
			"item":      it,
			"outline":   parsed.Outline,
			"backlinks": b.Store().Backlinks(it.ID),
			"revisions": b.Store().ListRevisions(it.ID, 15),
		})
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			if _, err := fs.Stat(sub, strings.TrimPrefix(r.URL.Path, "/")); err != nil {
				r.URL.Path = "/"
			}
		}
		fileServer.ServeHTTP(w, r)
	})

	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
