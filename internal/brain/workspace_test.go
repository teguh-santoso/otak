package brain_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otak/internal/backup"
	"otak/internal/brain"
	"otak/internal/contextpack"
	"otak/internal/hub"
	"otak/internal/store"
	syncpkg "otak/internal/sync"
	"otak/internal/webui"
)

func TestWorkspaceArtifactsVersionsAndExport(t *testing.T) {
	b := openTempBrain(t, "ws.otak")
	ctx := context.Background()

	// Create workspace with instructions.
	if err := b.Store().PutWorkspace(&store.Workspace{
		Slug:         "hermes-app",
		Name:         "Hermes App",
		Description:  "Workspace deliverable aplikasi Hermes",
		Instructions: "Selalu simpan laporan HTML dan kode skrip di workspace ini.",
	}); err != nil {
		t.Fatalf("PutWorkspace: %v", err)
	}

	// Save v1 text artifact, then update to v2.
	a1, err := b.SaveArtifact(ctx, brain.ArtifactInput{
		Workspace: "hermes-app",
		Path:      "src/helper.py",
		Content:   "def greet():\n    return 'v1'\n",
		Caption:   "Helper sapaan versi 1",
		Tags:      []string{"python"},
	})
	if err != nil {
		t.Fatalf("SaveArtifact v1: %v", err)
	}
	a2, err := b.SaveArtifact(ctx, brain.ArtifactInput{
		Workspace: "hermes-app",
		Path:      "src/helper.py",
		Content:   "def greet():\n    return 'v2'\n# updated\n",
		Caption:   "Helper sapaan versi 2",
	})
	if err != nil {
		t.Fatalf("SaveArtifact v2: %v", err)
	}
	if a1.ID != a2.ID {
		t.Fatalf("expected same artifact id on update: %s != %s", a1.ID, a2.ID)
	}

	// Save binary artifact.
	binData := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x01, 0x02}
	binArt, err := b.SaveArtifact(ctx, brain.ArtifactInput{
		Workspace: "hermes-app",
		Path:      "assets/chart.png",
		Data:      binData,
		MIME:      "image/png",
		Caption:   "Grafik hasil evaluasi",
	})
	if err != nil {
		t.Fatalf("SaveArtifact binary: %v", err)
	}

	// Line-range read for small models.
	slice, _, err := b.ReadArtifact("hermes-app", "src/helper.py", 2, 3)
	if err != nil || !strings.Contains(slice, "2:     return 'v2'") {
		t.Fatalf("ReadArtifact slice failed: err=%v out=%q", err, slice)
	}

	// Context pack surfaces workspace instructions + artifact pointer (not full code dump).
	packed := b.Context(ctx, contextpack.PackOpts{
		Workspace:    "hermes-app",
		Task:         "helper sapaan",
		BudgetTokens: 600,
	})
	if !strings.Contains(packed, "WORKSPACE hermes-app") || !strings.Contains(packed, "src/helper.py") {
		t.Fatalf("context pack missing workspace/artifact pointer:\n%s", packed)
	}

	// Revision restore back to v1.
	revs := b.Store().ListRevisions(a1.ID, 10)
	if len(revs) < 2 {
		t.Fatalf("expected >=2 revisions, got %d", len(revs))
	}
	if _, err := b.Store().RestoreRevision(a1.ID, revs[len(revs)-1].ID); err != nil {
		t.Fatalf("RestoreRevision: %v", err)
	}
	gotV1, _, err := b.ReadArtifact("hermes-app", "src/helper.py", 0, 0)
	if err != nil || !strings.Contains(gotV1, "v1") {
		t.Fatalf("expected restored v1 content, got: %v %q", err, gotV1)
	}

	// Workspace export to disk & re-import.
	outDir := filepath.Join(t.TempDir(), "export-ws")
	n, err := b.Store().ExportWorkspaceToDir("hermes-app", outDir)
	if err != nil || n != 2 {
		t.Fatalf("ExportWorkspaceToDir: n=%d err=%v", n, err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "assets", "chart.png")); err != nil {
		t.Fatalf("expected exported binary artifact: %v", err)
	}

	// Sync binary artifact + workspace metadata over HTTP Hub.
	bakPath := filepath.Join(t.TempDir(), "seed.otakbak")
	_, _ = backup.Create(b.Store(), bakPath, "")
	b2Path := filepath.Join(t.TempDir(), "peer.otak")
	s2, _ := store.Init(b2Path)
	_ = s2.SetMeta("vault_id", b.Store().Meta().VaultID)
	_ = s2.RotateDeviceID("peer-ws")
	s2.Close()
	b2, _ := brain.Open(brain.Options{Path: b2Path, NoEmbedder: true})
	defer b2.Close()

	cfg, _ := hub.LoadConfig(b.Path())
	ts := httptest.NewServer(hub.Server(b, cfg, "test"))
	defer ts.Close()

	st, err := syncpkg.SyncHTTP(ctx, b2.Store(), ts.URL, "", "")
	if err != nil || st.BlobsDown < 1 {
		t.Fatalf("SyncHTTP blob sync failed: err=%v stats=%+v", err, st)
	}
	if _, ok := b2.Store().GetWorkspace("hermes-app"); !ok {
		t.Fatal("expected workspace metadata to sync over Hub")
	}
	if syncedArt, ok := b2.Store().GetItem(binArt.ID); !ok || syncedArt.SHA256 == "" {
		t.Fatalf("expected binary artifact on peer: ok=%v art=%+v", ok, syncedArt)
	}

	// Smoke test Web UI workspace/artifact endpoints.
	h := webui.Handler(b, "test")
	for _, path := range []string{"/api/workspaces", "/api/items?only=artifacts&workspace=hermes-app", "/api/artifact/" + a1.ID + "/raw", "/api/workspace/hermes-app/zip"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("GET %s -> %d (%dB)", path, rec.Code, rec.Body.Len())
		}
	}
	var zipBuf bytes.Buffer
	if err := b.Store().ExportWorkspaceZip("hermes-app", &zipBuf); err != nil || zipBuf.Len() == 0 {
		t.Fatalf("ExportWorkspaceZip failed: err=%v len=%d", err, zipBuf.Len())
	}
}
