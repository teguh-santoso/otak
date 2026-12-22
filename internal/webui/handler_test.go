package webui_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"otak/internal/brain"
	"otak/internal/store"
	"otak/internal/webui"
)

func TestWebUIEndpointsReturn200(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ui.otak")
	s, err := store.Init(p)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	b, err := brain.Open(brain.Options{Path: p, NoEmbedder: true})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	n1, _ := b.WriteNote(ctx, "proyek/a.md", "A", "# A\n\nLink [[B]]\n- [ ] Task 1\n#otak", store.KindNote, false, nil)
	_, _ = b.WriteNote(ctx, "proyek/b.md", "B", "# B\n\nBody B", store.KindNote, false, nil)
	_, _ = b.WriteAtom(ctx, &store.Item{Kind: store.KindFact, Title: "F1", Body: "Fakta 1", Pinned: true}, false)
	_ = b.Store().PutHandoff(&store.Handoff{Goal: "G", Done: "D", NextStep: "N"})

	h := webui.Handler(b, "test")
	paths := []string{
		"/",
		"/style.css",
		"/app.js",
		"/manifest.json",
		"/sw.js",
		"/api/status",
		"/api/items?only=notes",
		"/api/items?only=atoms",
		"/api/item?ref=" + n1.ID,
		"/api/item?ref=proyek/b.md",
		"/api/search?q=Body",
		"/api/tags",
		"/api/tasks?open=0",
		"/api/graph?atoms=1",
		"/api/handoff",
		"/api/conflicts",
	}
	for _, path := range paths {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s -> HTTP %d: %s", path, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
	}
}
