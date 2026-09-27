package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"otak/internal/format"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.otak")
	s, err := Init(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func rec(id, title, body string) *format.Record {
	return &format.Record{
		ID: id, Type: format.TypeFact, Scope: "shared",
		Title: title, Body: body, Created: 1790000000,
	}
}

func TestInitOpenRoundTrip(t *testing.T) {
	s, path := newStore(t)
	if err := s.Add(rec("abc123", "Judul", "Isi fakta.")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, ok := s2.Get("abc123")
	if !ok || got.Body != "Isi fakta." {
		t.Fatalf("record hilang setelah reload: %+v", got)
	}
	if s2.Stats().FileSize <= format.HeaderSize {
		t.Fatal("file tidak bertambah")
	}
}

func TestInitFailsIfExists(t *testing.T) {
	s, path := newStore(t)
	s.Close()
	if _, err := Init(path); err == nil {
		t.Fatal("expected error for existing file")
	}
}

func TestAddDuplicateAndNotFound(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Add(rec("abc123", "a", "b")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Add(rec("abc123", "a", "b")), ErrExists) {
		t.Fatal("expected ErrExists")
	}
	if !errors.Is(s.Tombstone("missing1", "x"), ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
}

func TestTombstoneRemovesLiveState(t *testing.T) {
	s, path := newStore(t)
	if err := s.Add(rec("abc123", "a", "b")); err != nil {
		t.Fatal(err)
	}
	if err := s.Tombstone("abc123", "user said forget"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("abc123"); ok {
		t.Fatal("record masih hidup")
	}
	s.Close()

	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, ok := s2.Get("abc123"); ok {
		t.Fatal("tombstone tidak bertahan reload")
	}
}

func TestSupersedeKeepsLineage(t *testing.T) {
	s, path := newStore(t)
	if err := s.Add(rec("old001", "lama", "versi awal")); err != nil {
		t.Fatal(err)
	}
	if err := s.Supersede("old001", rec("new001", "baru", "versi revisi")); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("old001"); ok {
		t.Fatal("record lama seharusnya digantikan")
	}
	got, ok := s.Get("new001")
	if !ok || got.Supersedes != "old001" {
		t.Fatalf("record baru tidak menunjuk lama: %+v", got)
	}
	s.Close()

	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, ok := s2.Get("old001"); ok {
		t.Fatal("record lama hidup lagi setelah reload")
	}
	if _, ok := s2.Get("new001"); !ok {
		t.Fatal("record baru hilang setelah reload")
	}
}

func TestVectorPersistence(t *testing.T) {
	s, path := newStore(t)
	if err := s.Add(rec("abc123", "a", "b")); err != nil {
		t.Fatal(err)
	}
	vec := []float32{0.1, 0.2, 0.3}
	if err := s.PutVector("abc123", "ollama/test@3", vec); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got := s2.Vectors("abc123")
	if len(got) != 1 || len(got["ollama/test@3"]) != 3 || got["ollama/test@3"][1] != 0.2 {
		t.Fatalf("vektor hilang: %+v", got)
	}
}

func TestBlobStoreReadAndDedup(t *testing.T) {
	s, path := newStore(t)
	if err := s.Add(&format.Record{
		ID: "img001", Type: format.TypeAsset, Scope: "shared",
		Title: "Logo", Body: "Logo proyek", Caption: "Logo kotak berwarna biru",
		Created: 1790000000,
	}); err != nil {
		t.Fatal(err)
	}
	data := []byte{0x89, 'P', 'N', 'G', 1, 2, 3}
	sha, err := s.PutBlob("img001", format.MIMEPNG, data)
	if err != nil {
		t.Fatal(err)
	}
	sha2, err := s.PutBlob("img001", format.MIMEPNG, data)
	if err != nil {
		t.Fatal(err)
	}
	if sha != sha2 {
		t.Fatal("blob tidak terdedup")
	}
	if n := s.Stats().Blobs; n != 1 {
		t.Fatalf("blobs = %d, want 1", n)
	}
	s.Close()

	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, mime, err := s2.ReadBlob(sha)
	if err != nil {
		t.Fatal(err)
	}
	if mime != format.MIMEPNG || string(got) != string(data) {
		t.Fatalf("blob rusak: mime=%d data=%x", mime, got)
	}
}

func TestMetaLastWins(t *testing.T) {
	s, path := newStore(t)
	if err := s.SetMeta(format.Meta{EmbeddingKey: "a@1", Schema: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(format.Meta{EmbeddingKey: "b@2", Schema: 1}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.Meta().EmbeddingKey != "b@2" {
		t.Fatalf("meta = %+v, want b@2", s2.Meta())
	}
}

func TestCorruptTailTruncatedOnOpen(t *testing.T) {
	s, path := newStore(t)
	if err := s.Add(rec("abc123", "a", "b")); err != nil {
		t.Fatal(err)
	}
	s.Close()

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte{0x01, 0x02, 0x03}); err != nil {
		t.Fatal(err)
	}
	f.Close()

	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if !s2.Stats().TruncatedOnOpen {
		t.Fatal("tail korup seharusnya dipotong saat open")
	}
	if _, ok := s2.Get("abc123"); !ok {
		t.Fatal("record valid ikut hilang")
	}
	// file tetap bisa ditulis
	if err := s2.Add(rec("def456", "x", "y")); err != nil {
		t.Fatal(err)
	}
}

func TestCompactShrinksAndKeepsState(t *testing.T) {
	s, _ := newStore(t)
	for i := 0; i < 20; i++ {
		id := "rec" + string(rune('a'+i))
		if err := s.Add(rec(id, "judul", "badan fakta")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Tombstone("reca", "buang"); err != nil {
		t.Fatal(err)
	}
	if err := s.Supersede("recb", rec("recz", "baru", "revisi")); err != nil {
		t.Fatal(err)
	}
	before := s.Stats()
	if err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	after := s.Stats()
	if after.FileSize >= before.FileSize {
		t.Fatalf("kompaksi tidak memperkecil: %d -> %d", before.FileSize, after.FileSize)
	}
	if after.Tombstones != 0 || after.Supersedes != 0 {
		t.Fatalf("event mati belum dibersihkan: %+v", after)
	}
	want := 19 // 20 - 1 tombstone (supersede tetap 1 record)
	if after.Records != want {
		t.Fatalf("records = %d, want %d", after.Records, want)
	}
	if after.Header.LastCompactUnix == 0 {
		t.Fatal("last_compact_unix tidak diisi")
	}
	if _, ok := s.Get("reca"); ok {
		t.Fatal("record ditombstone masih ada")
	}
	if _, ok := s.Get("recz"); !ok {
		t.Fatal("record hasil supersede hilang")
	}
}

func TestReadOnlyOpenRejectsWrites(t *testing.T) {
	s, path := newStore(t)
	if err := s.Add(rec("abc123", "a", "b")); err != nil {
		t.Fatal(err)
	}
	s.Close()

	ro, err := Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.Add(rec("def456", "a", "b")); err == nil {
		t.Fatal("expected read-only error")
	}
	if _, ok := ro.Get("abc123"); !ok {
		t.Fatal("read-only harus tetap bisa baca")
	}
}

func TestListOrdersNewestFirst(t *testing.T) {
	s, _ := newStore(t)
	a := rec("aaa111", "old", "b")
	a.Created = 100
	b := rec("bbb222", "new", "b")
	b.Created = 200
	if err := s.Add(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(b); err != nil {
		t.Fatal(err)
	}
	list := s.List()
	if len(list) != 2 || list[0].ID != "bbb222" {
		t.Fatalf("urutan salah: %+v", list)
	}
}
