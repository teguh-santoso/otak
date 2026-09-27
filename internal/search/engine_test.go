package search

import (
	"testing"

	"otak/internal/format"
)

func rec(id, title, body string) *format.Record {
	return &format.Record{
		ID: id, Type: format.TypeFact, Scope: "shared",
		Title: title, Body: body, Created: 1790000000,
	}
}

func TestTokenizeDropsStopwords(t *testing.T) {
	got := Tokenize("User memakai Go untuk proyek otak!")
	want := []string{"user", "memakai", "go", "proyek", "otak"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestTokenizeIndonesianStopwords(t *testing.T) {
	got := Tokenize("ini adalah catatan yang dan di ke dari untuk dengan")
	if len(got) != 1 {
		t.Fatalf("semua seharusnya stopword, got %v", got)
	}
}

func TestBM25RanksRelevantDocFirst(t *testing.T) {
	e := New()
	e.Index(rec("aaa111", "Preferensi bahasa", "User lebih suka komunikasi singkat dan padat."))
	e.Index(rec("bbb222", "Konfigurasi server", "Nginx dipakai sebagai reverse proxy di depan aplikasi."))
	e.Index(rec("ccc333", "Bahasa pemrograman", "Proyek otak ditulis memakai bahasa Go."))

	hits := e.Search(Query{Text: "bahasa go", Limit: 3})
	if len(hits) == 0 {
		t.Fatal("tidak ada hasil")
	}
	if hits[0].Record.ID != "ccc333" {
		t.Fatalf("top hit = %s, want ccc333 (%+v)", hits[0].Record.ID, hits)
	}
}

func TestSearchFilters(t *testing.T) {
	e := New()
	a := rec("aaa111", "Fakta bersama", "isi")
	b := rec("bbb222", "Fakta hermes", "isi")
	b.Scope = "hermes"
	b.Type = format.TypeDecision
	b.Tags = []string{"deploy"}

	e.Index(a)
	e.Index(b)

	hits := e.Search(Query{Text: "fakta", Scope: "hermes"})
	if len(hits) != 1 || hits[0].Record.ID != "bbb222" {
		t.Fatalf("scope filter gagal: %+v", hits)
	}
	hits = e.Search(Query{Text: "fakta", Type: format.TypeDecision})
	if len(hits) != 1 || hits[0].Record.ID != "bbb222" {
		t.Fatalf("type filter gagal: %+v", hits)
	}
	hits = e.Search(Query{Text: "fakta", Tags: []string{"deploy"}})
	if len(hits) != 1 || hits[0].Record.ID != "bbb222" {
		t.Fatalf("tag filter gagal: %+v", hits)
	}
	hits = e.Search(Query{Text: "fakta", Tags: []string{"tidak-ada"}})
	if len(hits) != 0 {
		t.Fatalf("tag filter seharusnya kosong: %+v", hits)
	}
}

func TestVectorOnlyMatchIsFound(t *testing.T) {
	e := New()
	e.Index(rec("aaa111", "Catatan kuliner", "Resep nasi goreng spesial."))
	e.Index(rec("bbb222", "Catatan perjalanan", "Rute perjalanan ke Bandung naik kereta."))

	// Query text matches nothing lexical, but the vector is close to bbb222.
	queryVec := []float32{0, 1, 0}
	e.SetVector("aaa111", "test@3", []float32{1, 0, 0})
	e.SetVector("bbb222", "test@3", []float32{0, 1, 0})

	hits := e.Search(Query{
		Text:   "kata-kata-tak-ada-padanya",
		Vector: queryVec, VectorKey: "test@3", Limit: 5,
	})
	if len(hits) == 0 || hits[0].Record.ID != "bbb222" {
		t.Fatalf("vector search gagal: %+v", hits)
	}
	if hits[0].Vector <= 0 {
		t.Fatalf("skor vektor seharusnya > 0: %+v", hits[0])
	}
}

func TestRRFFusesLexicalAndVector(t *testing.T) {
	e := New()
	e.Index(rec("lex001", "Preferensi warna", "User memilih tema gelap untuk semua aplikasi."))
	e.Index(rec("vec001", "Catatan lain", "Topik yang sama sekali berbeda."))

	e.SetVector("lex001", "test@3", []float32{1, 0, 0})
	e.SetVector("vec001", "test@3", []float32{0.9, 0.1, 0})

	hits := e.Search(Query{
		Text:   "tema gelap preferensi",
		Vector: []float32{0, 1, 0}, VectorKey: "test@3", Limit: 5,
	})
	ids := map[string]bool{}
	for _, h := range hits {
		ids[h.Record.ID] = true
		if h.Score <= 0 {
			t.Fatalf("RRF score harus > 0: %+v", h)
		}
	}
	if !ids["lex001"] || !ids["vec001"] {
		t.Fatalf("kedua kandidat harus ikut ranking: %+v", hits)
	}
	if hits[0].Record.ID != "lex001" {
		t.Fatalf("dokumen dengan dua sinyal seharusnya di atas: %+v", hits)
	}
}

func TestEmptyQueryListsNewestFirst(t *testing.T) {
	e := New()
	old := rec("aaa111", "lama", "isi")
	old.Created = 100
	fresh := rec("bbb222", "baru", "isi")
	fresh.Created = 200
	e.Index(old)
	e.Index(fresh)

	hits := e.Search(Query{Limit: 10})
	if len(hits) != 2 || hits[0].Record.ID != "bbb222" {
		t.Fatalf("urutan listing salah: %+v", hits)
	}
}

func TestReindexReplacesDocument(t *testing.T) {
	e := New()
	r := rec("aaa111", "Judul awal", "isi")
	e.Index(r)
	if e.Len() != 1 {
		t.Fatalf("len = %d", e.Len())
	}
	r2 := rec("aaa111", "Judul revisi", "isi lain")
	e.Index(r2)
	if e.Len() != 1 {
		t.Fatalf("reindex menambah dokumen: len = %d", e.Len())
	}
	hits := e.Search(Query{Text: "revisi"})
	if len(hits) == 0 || hits[0].Record.Title != "Judul revisi" {
		t.Fatalf("indeks belum diperbarui: %+v", hits)
	}
	hits = e.Search(Query{Text: "awal"})
	if len(hits) != 0 {
		t.Fatalf("kata lama masih ada di indeks: %+v", hits)
	}
}

func TestRemoveDropsDocument(t *testing.T) {
	e := New()
	e.Index(rec("aaa111", "Judul unik", "isi"))
	e.Remove("aaa111")
	if e.Len() != 0 {
		t.Fatalf("len = %d", e.Len())
	}
	if hits := e.Search(Query{Text: "unik"}); len(hits) != 0 {
		t.Fatalf("hasil masih muncul: %+v", hits)
	}
}
