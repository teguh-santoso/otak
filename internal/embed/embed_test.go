package embed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOllamaEmbedAndKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{{"name": "nomic-embed-text:latest"}},
			})
		case "/api/embed":
			var req embedReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Model != "nomic-embed-text:latest" {
				t.Errorf("model = %q", req.Model)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"embeddings": [][]float32{{3, 4, 0}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("OTAK_OLLAMA_HOST", srv.URL)
	t.Setenv("OTAK_EMBED_MODEL", "")

	e := Detect(context.Background())
	if e == nil {
		t.Fatal("Detect seharusnya menemukan model")
	}
	if e.Name() != "ollama/nomic-embed-text:latest" {
		t.Fatalf("name = %q", e.Name())
	}
	if e.Key() != "" {
		t.Fatalf("key sebelum embed seharusnya kosong, got %q", e.Key())
	}
	vec, err := e.Embed(context.Background(), "halo dunia")
	if err != nil {
		t.Fatal(err)
	}
	if len(vec) != 3 {
		t.Fatalf("dim = %d", len(vec))
	}
	if e.Key() != "ollama/nomic-embed-text:latest@3" {
		t.Fatalf("key = %q", e.Key())
	}
	norm := 0.0
	for _, x := range vec {
		norm += float64(x) * float64(x)
	}
	if norm < 0.999 || norm > 1.001 {
		t.Fatalf("vektor belum ternormalisasi: %v", norm)
	}
}

func TestDetectReturnsNilWhenOffline(t *testing.T) {
	t.Setenv("OTAK_OLLAMA_HOST", "http://127.0.0.1:1")
	t.Setenv("OTAK_EMBED_MODEL", "")
	if e := Detect(context.Background()); e != nil {
		t.Fatalf("seharusnya nil saat offline, got %v", e)
	}
}

func TestPickModelPrefersEmbeddingModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{
				{"name": "llama3.2:latest"},
				{"name": "bge-m3:latest"},
			},
		})
	}))
	defer srv.Close()

	name, ok := pickModel(context.Background(), srv.URL)
	if !ok || name != "bge-m3:latest" {
		t.Fatalf("picked %q ok=%v", name, ok)
	}
}

func TestPickModelRejectsChatOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{{"name": "qwen3:4b"}},
		})
	}))
	defer srv.Close()

	if _, ok := pickModel(context.Background(), srv.URL); ok {
		t.Fatal("model chat seharusnya tidak dipilih")
	}
}
