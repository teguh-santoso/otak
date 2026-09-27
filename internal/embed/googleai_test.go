package embed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func googleStub(t *testing.T, values []float32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ":embedContent") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("key") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embedding": map[string]any{"values": values},
		})
	}))
}

func TestGoogleAIEmbedAndKey(t *testing.T) {
	srv := googleStub(t, []float32{3, 4, 0})
	defer srv.Close()

	t.Setenv("GOOGLE_AI_API_KEY", "kunci-uji")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OTAK_GOOGLE_API_BASE", srv.URL)
	t.Setenv("OTAK_EMBED_MODEL", "")
	t.Setenv("OTAK_EMBED_PROVIDER", "googleai")

	e := Detect(context.Background())
	if e == nil {
		t.Fatal("Detect seharusnya membangun provider googleai")
	}
	if e.Name() != "googleai/gemini-embedding-001" {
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
	if e.Key() != "googleai/gemini-embedding-001@3" {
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

func TestGoogleAIHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"quota habis"}}`))
	}))
	defer srv.Close()

	t.Setenv("GOOGLE_AI_API_KEY", "kunci-uji")
	t.Setenv("OTAK_GOOGLE_API_BASE", srv.URL)
	t.Setenv("OTAK_EMBED_PROVIDER", "googleai")

	e := Detect(context.Background())
	if _, err := e.Embed(context.Background(), "halo"); err == nil {
		t.Fatal("HTTP 429 harus menjadi error")
	} else if !strings.Contains(err.Error(), "429") {
		t.Fatalf("error harus menyebut status, got %v", err)
	}
}

func TestDetectProviderSelection(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{{"name": "nomic-embed-text:latest"}},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ollama.Close()
	google := googleStub(t, []float32{1, 0})
	defer google.Close()

	t.Run("auto pakai google bila ada key", func(t *testing.T) {
		t.Setenv("OTAK_EMBED_PROVIDER", "")
		t.Setenv("GOOGLE_AI_API_KEY", "kunci-uji")
		t.Setenv("OTAK_GOOGLE_API_BASE", google.URL)
		t.Setenv("OTAK_OLLAMA_HOST", ollama.URL)
		t.Setenv("OTAK_EMBED_MODEL", "")
		e := Detect(context.Background())
		if e == nil || !strings.HasPrefix(e.Name(), "googleai/") {
			t.Fatalf("auto harus memilih googleai, got %v", e)
		}
	})

	t.Run("auto jatuh ke ollama tanpa key", func(t *testing.T) {
		t.Setenv("OTAK_EMBED_PROVIDER", "")
		t.Setenv("GOOGLE_AI_API_KEY", "")
		t.Setenv("GEMINI_API_KEY", "")
		t.Setenv("OTAK_OLLAMA_HOST", ollama.URL)
		t.Setenv("OTAK_EMBED_MODEL", "")
		e := Detect(context.Background())
		if e == nil || !strings.HasPrefix(e.Name(), "ollama/") {
			t.Fatalf("auto harus memilih ollama, got %v", e)
		}
	})

	t.Run("ollama eksplisit mengalahkan key", func(t *testing.T) {
		t.Setenv("OTAK_EMBED_PROVIDER", "ollama")
		t.Setenv("GOOGLE_AI_API_KEY", "kunci-uji")
		t.Setenv("OTAK_GOOGLE_API_BASE", google.URL)
		t.Setenv("OTAK_OLLAMA_HOST", ollama.URL)
		t.Setenv("OTAK_EMBED_MODEL", "")
		e := Detect(context.Background())
		if e == nil || !strings.HasPrefix(e.Name(), "ollama/") {
			t.Fatalf("provider ollama harus dipakai, got %v", e)
		}
	})

	t.Run("googleai tanpa key mengembalikan nil", func(t *testing.T) {
		t.Setenv("OTAK_EMBED_PROVIDER", "googleai")
		t.Setenv("GOOGLE_AI_API_KEY", "")
		t.Setenv("GEMINI_API_KEY", "")
		if e := Detect(context.Background()); e != nil {
			t.Fatalf("tanpa key harus nil, got %v", e.Name())
		}
	})
}
