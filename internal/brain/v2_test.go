package brain_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"otak/internal/obsidian"
	"otak/internal/search"
	"otak/internal/store"
	syncpkg "otak/internal/sync"
)

func openTempBrain(t *testing.T, name string) *brain.Brain {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	s, err := store.Init(p)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	s.Close()
	b, err := brain.Open(brain.Options{Path: p, NoEmbedder: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestNotesAtomsSearchAndContextPack(t *testing.T) {
	b := openTempBrain(t, "data.otak")
	ctx := context.Background()

	// Write pinned preference atom.
	res, err := b.WriteAtom(ctx, &store.Item{
		Kind: store.KindPreferensi, Title: "Gaya jawaban singkat",
		Body: "User suka jawaban padat dalam Bahasa Indonesia tanpa basa-basi.",
		Entity: "user", Tags: []string{"gaya"}, Pinned: true, Importance: 3,
	}, false)
	if err != nil || res.DupBlocked {
		t.Fatalf("WriteAtom failed: %v dup=%v", err, res.DupBlocked)
	}

	// Duplicate should be blocked politely.
	dupRes, err := b.WriteAtom(ctx, &store.Item{
		Kind: store.KindPreferensi, Title: "Gaya jawaban singkat",
		Body: "User suka jawaban padat tanpa basa-basi.",
		Entity: "user",
	}, false)
	if err != nil || !dupRes.DupBlocked {
		t.Fatalf("expected duplicate to be blocked, got err=%v dup=%v", err, dupRes.DupBlocked)
	}

	// Write two linked notes.
	n1, err := b.WriteNote(ctx, "proyek/otak.md", "Proyek Otak", "# Proyek Otak\n\n## Arsitektur\nMenyimpan catatan panjang dan memori AI.\nLihat [[Sync Protocol]].\n\n## Tugas\n- [ ] Rilis v2\n", store.KindNote, false, []string{"otak"})
	if err != nil {
		t.Fatalf("WriteNote 1: %v", err)
	}
	n2, err := b.WriteNote(ctx, "proyek/sync.md", "Sync Protocol", "# Sync Protocol\n\n## Strategi\nMemakai Hybrid Logical Clock untuk sinkronisasi.\n", store.KindNote, false, []string{"sync"})
	if err != nil {
		t.Fatalf("WriteNote 2: %v", err)
	}

	// Check backlink resolution.
	bls := b.Store().Backlinks(n2.ID)
	if len(bls) != 1 || bls[0].SrcID != n1.ID {
		t.Fatalf("expected backlink from %s to %s, got %+v", n1.ID, n2.ID, bls)
	}

	// Check Indonesian stemming ("penyimpanan" -> "simpan" matches "Menyimpan") & typo fuzzy ("arsitktur").
	s1 := b.Search(ctx, search.Query{Text: "penyimpanan catatan", Limit: 5})
	if len(s1.Hits) == 0 || s1.Hits[0].Item.ID != n1.ID {
		t.Fatalf("expected stemming hit for %s, got %+v", n1.ID, s1.Hits)
	}
	s2 := b.Search(ctx, search.Query{Text: "arsitktur", Limit: 5})
	if len(s2.Hits) == 0 {
		t.Fatal("expected fuzzy typo match for 'arsitktur'")
	}

	// Check L3 section read.
	sec, _, err := b.ReadSection("proyek/otak.md", "Arsitektur")
	if err != nil || !strings.Contains(sec, "Menyimpan catatan") {
		t.Fatalf("ReadSection failed: %v %q", err, sec)
	}
	outline, _, err := b.ReadSection("proyek/otak.md", "outline")
	if err != nil || !strings.Contains(outline, "Arsitektur") {
		t.Fatalf("ReadSection outline failed: %v %q", err, outline)
	}

	// Check context packing budget.
	packed := b.Context(ctx, contextpack.PackOpts{Task: "bagaimana sinkronisasi otak", BudgetTokens: 500})
	if !strings.Contains(packed, "ATURAN INTI") || !strings.Contains(packed, "Sync Protocol") {
		t.Fatalf("context pack missing expected layers:\n%s", packed)
	}
}

func TestBackupVerifyRestoreAndObsidianRoundtrip(t *testing.T) {
	b := openTempBrain(t, "src.otak")
	ctx := context.Background()
	_, _ = b.WriteAtom(ctx, &store.Item{Kind: store.KindDecision, Title: "Pakai SQLite pure Go", Body: "Nol CGO agar mudah cross-compile.", Pinned: true}, false)
	_, _ = b.WriteNote(ctx, "catatan/ide.md", "Ide Besar", "# Ide Besar\n\nIni catatan untuk [[Obsidian]].\n- [ ] Uji ekspor\n", store.KindNote, false, []string{"ide"})

	// Encrypted backup -> verify -> restore with rotated device_id.
	bakPath := filepath.Join(t.TempDir(), "vault.otakbak")
	if _, err := backup.Create(b.Store(), bakPath, "rahasia-123"); err != nil {
		t.Fatalf("backup.Create: %v", err)
	}
	if _, err := backup.Verify(bakPath, "salah"); err == nil {
		t.Fatal("expected wrong passphrase to fail verify")
	}
	m, err := backup.Verify(bakPath, "rahasia-123")
	if err != nil || m.Notes != 1 || m.Atoms != 1 {
		t.Fatalf("backup.Verify: err=%v manifest=%+v", err, m)
	}

	restoredPath := filepath.Join(t.TempDir(), "restored.otak")
	rm, err := backup.Restore(bakPath, restoredPath, "rahasia-123", true)
	if err != nil {
		t.Fatalf("backup.Restore: %v", err)
	}
	if rm.DeviceID == b.Store().DeviceID() {
		t.Fatal("expected --as-new-device to rotate device_id")
	}

	// Obsidian export -> import into fresh vault.
	expDir := filepath.Join(t.TempDir(), "obsidian-out")
	es, err := obsidian.ExportVault(b.Store(), expDir)
	if err != nil || es.Notes != 1 || es.Atoms != 1 {
		t.Fatalf("ExportVault: err=%v stats=%+v", err, es)
	}
	b2 := openTempBrain(t, "reimport.otak")
	is, err := obsidian.ImportVault(b2.Store(), expDir)
	if err != nil || is.Notes < 1 {
		t.Fatalf("ImportVault: err=%v stats=%+v", err, is)
	}
	if _, err := os.Stat(filepath.Join(expDir, "catatan", "ide.md")); err != nil {
		t.Fatalf("expected exported note file: %v", err)
	}
}

func TestFolderSyncAndHubSync(t *testing.T) {
	// Prepare Device A vault.
	a := openTempBrain(t, "a.otak")
	meta := a.Store().Meta()
	ctx := context.Background()

	// Clone A to B with same vault_id and different device_id.
	bakPath := filepath.Join(t.TempDir(), "seed.otakbak")
	_, _ = backup.Create(a.Store(), bakPath, "")
	bPath := filepath.Join(t.TempDir(), "b.otak")
	if _, err := backup.Restore(bakPath, bPath, "", true); err != nil {
		t.Fatalf("clone restore: %v", err)
	}
	bStore, err := store.Open(bPath, false)
	if err != nil {
		t.Fatalf("open b: %v", err)
	}
	defer bStore.Close()
	if bStore.Meta().VaultID != meta.VaultID {
		t.Fatal("vault_id mismatch after clone")
	}
	b := brain.Wrap(bStore, nil)

	// Offline edits on both devices.
	_, _ = a.WriteAtom(ctx, &store.Item{Kind: store.KindFact, Title: "Dari Laptop", Body: "Ditulis offline di laptop."}, false)
	_, _ = b.WriteNote(ctx, "pc.md", "Dari PC", "# Dari PC\n\nDitulis offline di PC.", store.KindNote, false, nil)
	_ = a.Store().PutHandoff(&store.Handoff{Goal: "Test sync", Done: "A done", NextStep: "Verify B"})

	// Folder segment sync (encrypted E2EE!).
	syncDir := filepath.Join(t.TempDir(), "shared-sync")
	if _, err := syncpkg.SyncFolder(a.Store(), syncDir, "sync-pass"); err != nil {
		t.Fatalf("sync A->folder: %v", err)
	}
	if _, err := syncpkg.SyncFolder(b.Store(), syncDir, "sync-pass"); err != nil {
		t.Fatalf("sync B<->folder: %v", err)
	}
	if _, err := syncpkg.SyncFolder(a.Store(), syncDir, "sync-pass"); err != nil {
		t.Fatalf("sync A<-folder: %v", err)
	}

	if a.Status().Notes != 1 || b.Status().Atoms != 1 {
		t.Fatalf("convergence failed: A(notes=%d,atoms=%d) B(notes=%d,atoms=%d)",
			a.Status().Notes, a.Status().Atoms, b.Status().Notes, b.Status().Atoms)
	}
	if ho, ok := b.Store().LatestHandoff(""); !ok || ho.Goal != "Test sync" {
		t.Fatalf("expected handoff to sync to B, got %+v ok=%v", ho, ok)
	}

	// Test Hub HTTP Sync + Pairing.
	cfg, _ := hub.LoadConfig(a.Path())
	code, _ := cfg.NewPairCode()
	ts := httptest.NewServer(hub.Server(a, cfg, "test"))
	defer ts.Close()

	claimBody, _ := json.Marshal(map[string]string{"code": code, "device": "device-c"})
	resp, err := http.Post(ts.URL+"/v1/pair/claim", "application/json", bytes.NewReader(claimBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("pair claim failed: err=%v code=%v", err, resp.StatusCode)
	}
	var claimed struct {
		Token   string `json:"token"`
		VaultID string `json:"vault_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&claimed)
	resp.Body.Close()

	cPath := filepath.Join(t.TempDir(), "c.otak")
	cStore, _ := store.Init(cPath)
	_ = cStore.SetMeta("vault_id", claimed.VaultID)
	_ = cStore.RotateDeviceID("device-c")
	cStore.Close()
	c, _ := brain.Open(brain.Options{Path: cPath, NoEmbedder: true})
	defer c.Close()

	_, _ = c.WriteAtom(ctx, &store.Item{Kind: store.KindFact, Title: "Dari Device C", Body: "Sinkron lewat Hub HTTP."}, false)
	st, err := syncpkg.SyncHTTP(ctx, c.Store(), ts.URL, claimed.Token, "")
	if err != nil || st.Pulled < 2 || st.Pushed < 1 {
		t.Fatalf("SyncHTTP failed: err=%v stats=%+v", err, st)
	}
	if a.Status().Atoms != 2 {
		t.Fatalf("expected Hub A to receive Device C atom, got atoms=%d", a.Status().Atoms)
	}
}
