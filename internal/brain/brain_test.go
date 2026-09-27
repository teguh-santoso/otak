package brain

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"otak/internal/embed"
	"otak/internal/format"
	"otak/internal/search"
	"otak/internal/store"
)

func testBrain(t *testing.T) *Brain {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.otak")
	s, err := store.Init(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	b, err := Open(Options{Path: path, NoEmbedder: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestWriteSearchGet(t *testing.T) {
	b := testBrain(t)
	ctx := context.Background()

	res, err := b.Write(ctx, &format.Record{
		Type: format.TypePreferensi, Scope: "shared",
		Title: "Suka jawaban singkat", Body: "User ingin respons padat dan langsung ke inti.",
		Created: 1790000000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ID) != 6 {
		t.Fatalf("id otomatis = %q, ingin 6 karakter", res.ID)
	}
	if _, err := b.Write(ctx, &format.Record{
		Type: format.TypeFact, Scope: "shared",
		Title: "Server deploy", Body: "Deploy memakai make dist lalu salin binary.",
		Created: 1790000001,
	}); err != nil {
		t.Fatal(err)
	}

	hits, notes := b.Search(ctx, search.Query{Text: "respons padat", Limit: 5})
	if len(notes) != 0 {
		t.Fatalf("catatan tak terduga: %v", notes)
	}
	if len(hits) == 0 || hits[0].Record.Title != "Suka jawaban singkat" {
		t.Fatalf("hasil salah: %+v", hits)
	}

	r, ok := b.Get(res.ID)
	if !ok || r.Title != "Suka jawaban singkat" {
		t.Fatalf("get gagal: %+v", r)
	}
}

func TestWriteValidationErrorIsActionable(t *testing.T) {
	b := testBrain(t)
	_, err := b.Write(context.Background(), &format.Record{
		Type: format.TypeFact, Scope: "shared",
		Title: "Judul", Body: strings.Repeat("x", 500), Created: 1,
	})
	if err == nil {
		t.Fatal("seharusnya ditolak")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Fatalf("pesan error harus menyebut batas agar model kecil bisa memperbaiki: %v", err)
	}
}

func TestUpdateSupersedes(t *testing.T) {
	b := testBrain(t)
	ctx := context.Background()
	res, err := b.Write(ctx, &format.Record{
		Type: format.TypeFact, Scope: "shared",
		Title: "Versi awal", Body: "Isi lama.", Created: 1790000000,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldID := res.ID

	up, err := b.Update(ctx, oldID, func(r *format.Record) {
		r.Body = "Isi revisi."
	})
	if err != nil {
		t.Fatal(err)
	}
	if up.ID == oldID {
		t.Fatal("update harus membuat id baru (append-only)")
	}
	if _, ok := b.Get(oldID); ok {
		t.Fatal("record lama masih hidup")
	}
	newRec, ok := b.Get(up.ID)
	if !ok || newRec.Body != "Isi revisi." || newRec.Supersedes != oldID {
		t.Fatalf("revisi salah: %+v", newRec)
	}
}

func TestForget(t *testing.T) {
	b := testBrain(t)
	ctx := context.Background()
	res, _ := b.Write(ctx, &format.Record{
		Type: format.TypeFact, Scope: "shared", Title: "Dibuang", Body: "Tidak perlu.", Created: 1,
	})
	if err := b.Forget(res.ID, "user minta hapus"); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Get(res.ID); ok {
		t.Fatal("record masih ada")
	}
	hits, _ := b.Search(ctx, search.Query{Text: "dibuang"})
	for _, h := range hits {
		if h.Record.ID == res.ID {
			t.Fatal("record terhapus masih muncul di pencarian")
		}
	}
	if !errors.Is(b.Forget("missing", ""), store.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
}

func TestBriefingBudget(t *testing.T) {
	b := testBrain(t)
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		if _, err := b.Write(ctx, &format.Record{
			Type: format.TypeFact, Scope: "shared",
			Title:   "Fakta nomor " + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			Body:    "Isi fakta yang cukup panjang untuk memaksa pembatasan byte pada briefing.",
			Created: int64(1790000000 + i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	full := b.Briefing(BriefingOpts{})
	if !strings.HasPrefix(full, "OTAK briefing") {
		t.Fatalf("header salah: %q", full)
	}
	if !strings.Contains(full, "brain_search") {
		t.Fatal("briefing harus mengarahkan model ke tool berikutnya")
	}
	small := b.Briefing(BriefingOpts{MaxBytes: 400})
	if len(small) > 420 {
		t.Fatalf("budget dilanggar: %d byte", len(small))
	}
	limited := b.Briefing(BriefingOpts{MaxItems: 3})
	if strings.Count(limited, "\n") > 6 {
		t.Fatalf("MaxItems diabaikan:\n%s", limited)
	}
}

func TestBriefingPriorityPutsDecisionsFirst(t *testing.T) {
	b := testBrain(t)
	ctx := context.Background()
	if _, err := b.Write(ctx, &format.Record{
		Type: format.TypeEpisode, Scope: "shared", Title: "Catatan harian", Body: "Kegiatan hari ini.", Created: 1790000100,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, &format.Record{
		Type: format.TypeDecision, Scope: "shared", Title: "Putusan arsitektur", Body: "Pakai container satu file.", Created: 1790000050,
	}); err != nil {
		t.Fatal(err)
	}
	out := b.Briefing(BriefingOpts{})
	if strings.Index(out, "Putusan arsitektur") > strings.Index(out, "Catatan harian") {
		t.Fatalf("decision seharusnya lebih dulu:\n%s", out)
	}
}

func TestStatusAndWarnings(t *testing.T) {
	b := testBrain(t)
	st := b.Status()
	if st.Records != 0 || st.IndexSize != 0 {
		t.Fatalf("status awal salah: %+v", st)
	}
	if len(st.Warnings) == 0 {
		t.Fatal("tanpa provider embedding seharusnya ada peringatan")
	}
}

func TestReadOnlyBrainRejectsWrites(t *testing.T) {
	b := testBrain(t)
	path := b.Path()
	b.Close()

	ro, err := Open(Options{Path: path, ReadOnly: true, NoEmbedder: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Write(context.Background(), &format.Record{
		Type: format.TypeFact, Scope: "shared", Title: "x", Body: "y", Created: 1,
	}); err == nil {
		t.Fatal("read-only harus menolak tulis")
	}
}

// fakeEmb maps the first word of a text to a canned vector so tests can prove
// the vector path independently of the lexical index.
type fakeEmb struct {
	key string
	tab map[string][]float32
}

func (f *fakeEmb) Name() string { return strings.TrimSuffix(f.key, "@8") }
func (f *fakeEmb) Key() string  { return f.key }

func (f *fakeEmb) Embed(_ context.Context, text string) ([]float32, error) {
	fields := strings.Fields(strings.ToLower(text))
	var vec []float32
	if len(fields) > 0 {
		vec = f.tab[fields[0]]
	}
	if len(vec) == 0 {
		vec = []float32{0, 0, 0, 0}
	}
	out := make([]float32, len(vec))
	copy(out, vec)
	return out, nil
}

func openWith(t *testing.T, emb embed.Embedder) *Brain {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.otak")
	s, err := store.Init(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	b, err := Open(Options{Path: path, Embedder: emb})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestVectorPathStoresEmbeddingsAndMeta(t *testing.T) {
	emb := &fakeEmb{key: "fake/model@8", tab: map[string][]float32{
		"kopian":     {1, 0, 0, 0},
		"nasi":       {0, 1, 0, 0},
		"pertanyaan": {1, 0, 0, 0},
	}}
	b := openWith(t, emb)
	ctx := context.Background()

	res, err := b.Write(ctx, &format.Record{
		Type: format.TypeFact, Scope: "shared",
		Title: "Kopian favorit", Body: "User suka kopi susu setiap pagi.", Created: 1790000000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.VectorKey != "fake/model@8" {
		t.Fatalf("vector key = %q", res.VectorKey)
	}
	if got := b.Store().Vectors(res.ID); len(got) != 1 {
		t.Fatalf("vektor tidak tersimpan: %+v", got)
	}
	if b.Status().Meta.EmbeddingKey != "fake/model@8" {
		t.Fatalf("meta embedding_key = %q", b.Status().Meta.EmbeddingKey)
	}
}

func TestVectorOnlyRecallWorks(t *testing.T) {
	emb := &fakeEmb{key: "fake/model@8", tab: map[string][]float32{
		"kopian":     {1, 0, 0, 0},
		"pertanyaan": {1, 0, 0, 0}, // query sengaja tak punya kesamaan kata
	}}
	b := openWith(t, emb)
	ctx := context.Background()

	if _, err := b.Write(ctx, &format.Record{
		Type: format.TypeFact, Scope: "shared",
		Title: "Kopian favorit", Body: "User suka kopi susu setiap pagi.", Created: 1790000000,
	}); err != nil {
		t.Fatal(err)
	}

	hits, notes := b.Search(ctx, search.Query{Text: "pertanyaan tak kenal", Limit: 5})
	if len(notes) != 0 {
		t.Fatalf("catatan tak terduga: %v", notes)
	}
	if len(hits) == 0 || hits[0].Record.Title != "Kopian favorit" {
		t.Fatalf("recall vektor gagal: %+v", hits)
	}
	if hits[0].Vector <= 0 {
		t.Fatalf("kontribusi vektor seharusnya > 0: %+v", hits[0])
	}
}

func TestEmbeddingKeyMismatchStaysLexical(t *testing.T) {
	first := &fakeEmb{key: "fake/model@8", tab: map[string][]float32{"kopian": {1, 0, 0, 0}}}
	b := openWith(t, first)
	ctx := context.Background()
	res, err := b.Write(ctx, &format.Record{
		Type: format.TypeFact, Scope: "shared",
		Title: "Kopian favorit", Body: "User suka kopi susu.", Created: 1790000000,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := b.Path()
	b.Close()

	second := &fakeEmb{key: "lain/model@8", tab: map[string][]float32{"lain": {0, 1, 0, 0}}}
	b2, err := Open(Options{Path: path, Embedder: second})
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()

	res2, err := b2.Write(ctx, &format.Record{
		Type: format.TypeFact, Scope: "shared",
		Title: "Baru ditulis", Body: "Record kedua di mesin berbeda.", Created: 1790000001,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.VectorKey != "" {
		t.Fatalf("vektor seharusnya ditahan saat key beda, got %q", res2.VectorKey)
	}
	if len(b2.Store().Vectors(res2.ID)) != 0 {
		t.Fatal("vektor dengan key salah tidak boleh masuk file")
	}
	if b2.Status().Meta.EmbeddingKey != "fake/model@8" {
		t.Fatalf("meta berubah: %q", b2.Status().Meta.EmbeddingKey)
	}
	_ = res

	// reembed memigrasikan seluruh file ke provider baru
	n, err := b2.Reembed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("reembed n = %d, ingin 2", n)
	}
	if b2.Status().Meta.EmbeddingKey != "lain/model@8" {
		t.Fatalf("meta setelah reembed = %q", b2.Status().Meta.EmbeddingKey)
	}
}
