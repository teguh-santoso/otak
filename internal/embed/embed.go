// Package embed resolves an embedding provider. The default is a local Ollama
// server; when nothing is reachable the brain falls back to lexical search.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// Embedder produces unit-length vectors. Key() is stable once the dimension is
// known and looks like "ollama/nomic-embed-text@768".
type Embedder interface {
	Name() string
	Key() string
	Embed(ctx context.Context, text string) ([]float32, error)
}

type ollama struct {
	host  string
	model string
	key   string // "" until dim known
	dim   int
	hc    *http.Client
}

// Name returns "ollama/<model>".
func (o *ollama) Name() string { return "ollama/" + o.model }

// Key returns "ollama/<model>@<dim>", or "" before the first embedding.
func (o *ollama) Key() string { return o.key }

// Detect picks an embedding provider.
//
// OTAK_EMBED_PROVIDER selects it: "googleai" (Google AI API), "ollama"
// (local server), or "auto" (default): Google when an API key is present,
// otherwise Ollama. It returns nil (not an error) when nothing is
// available — lexical search stays fully functional.
func Detect(ctx context.Context) Embedder {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTAK_EMBED_PROVIDER"))) {
	case "googleai", "google", "gemini":
		return detectGoogle()
	case "ollama":
		return detectOllama(ctx)
	case "openai", "openai-compat":
		return detectOpenAI()
	case "hub", "remote":
		return detectHub()
	default: // auto
		if h := detectHub(); h != nil {
			return h
		}
		if o := detectOpenAI(); o != nil {
			return o
		}
		if g := detectGoogle(); g != nil {
			return g
		}
		return detectOllama(ctx)
	}
}

func detectOpenAI() Embedder {
	base := firstEnv("OTAK_OPENAI_BASE", "OPENAI_BASE_URL")
	key := firstEnv("OTAK_OPENAI_API_KEY", "OPENAI_API_KEY")
	model := firstEnv("OTAK_EMBED_MODEL")
	if base == "" && key == "" {
		return nil
	}
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	if model == "" {
		model = "text-embedding-3-small"
	}
	return newOpenAICompat("openai", base, key, model)
}

func detectHub() Embedder {
	hubURL := firstEnv("OTAK_HUB_URL")
	if hubURL == "" {
		return nil
	}
	tok := firstEnv("OTAK_HUB_TOKEN")
	return newOpenAICompat("hub", strings.TrimRight(hubURL, "/")+"/v1/embed", tok, "remote")
}

// detectGoogle builds the Google AI provider, or nil when no API key is set.
func detectGoogle() Embedder {
	key := firstEnv("GOOGLE_AI_API_KEY", "GEMINI_API_KEY")
	if key == "" {
		return nil
	}
	return newGoogleAI(key, os.Getenv("OTAK_GOOGLE_API_BASE"), os.Getenv("OTAK_EMBED_MODEL"))
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// detectOllama probes the local Ollama server and picks an embedding model.
func detectOllama(ctx context.Context) Embedder {
	host := os.Getenv("OLLAMA_HOST")
	if host == "" {
		host = os.Getenv("OTAK_OLLAMA_HOST")
	}
	if host == "" {
		host = "http://127.0.0.1:11434"
	}
	host = strings.TrimRight(host, "/")

	model := os.Getenv("OTAK_EMBED_MODEL")
	if model == "" {
		var ok bool
		model, ok = pickModel(ctx, host)
		if !ok {
			return nil
		}
	}
	return &ollama{host: host, model: model, hc: &http.Client{Timeout: 60 * time.Second}}
}

type tagsResp struct {
	Models []struct {
		Name string `json:"name"`
	} `json:"models"`
}

// pickModel chooses an embedding-capable model from `GET /api/tags`.
func pickModel(ctx context.Context, host string) (string, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, host+"/api/tags", nil)
	if err != nil {
		return "", false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", false
	}
	var t tagsResp
	if err := json.NewDecoder(res.Body).Decode(&t); err != nil {
		return "", false
	}
	var preferred, fallback []string
	for _, m := range t.Models {
		name := strings.TrimPrefix(m.Name, "registry.ollama.ai/library/")
		base := strings.ToLower(strings.SplitN(name, ":", 2)[0])
		switch {
		case strings.Contains(base, "embed"), strings.Contains(base, "bge"),
			strings.Contains(base, "gte"), strings.Contains(base, "nomic"),
			strings.Contains(base, "mxbai"), strings.Contains(base, "minilm"):
			preferred = append(preferred, name)
		case strings.Contains(base, "chat"), strings.Contains(base, "instruct"),
			strings.Contains(base, "llama"), strings.Contains(base, "qwen"),
			strings.Contains(base, "gemma"), strings.Contains(base, "mistral"):
			// chat models are not embedding models
		default:
			fallback = append(fallback, name)
		}
	}
	if len(preferred) == 0 {
		return "", false
	}
	sort.Strings(preferred)
	return preferred[0], true
}

type embedReq struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embedResp struct {
	Embeddings [][]float32 `json:"embeddings"`
	Embedding  []float32   `json:"embedding"` // legacy /api/embeddings
}

// Embed asks Ollama for a unit-length vector for text.
func (o *ollama) Embed(ctx context.Context, text string) ([]float32, error) {
	if text == "" {
		return nil, fmt.Errorf("embed: teks kosong")
	}
	vec, err := o.post(ctx, "/api/embed", embedReq{Model: o.model, Input: []string{text}})
	if err != nil {
		// Older Ollama builds only expose /api/embeddings.
		type legacy struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
		}
		vec, err = o.postLegacy(ctx, legacy{Model: o.model, Prompt: text})
		if err != nil {
			return nil, err
		}
	}
	if len(vec) == 0 {
		return nil, fmt.Errorf("embed: model %s mengembalikan vektor kosong", o.model)
	}
	normalize(vec)
	if o.dim == 0 {
		o.dim = len(vec)
		o.key = fmt.Sprintf("%s@%d", o.Name(), o.dim)
	} else if o.dim != len(vec) {
		return nil, fmt.Errorf("embed: dimensi berubah %d -> %d", o.dim, len(vec))
	}
	return vec, nil
}

func (o *ollama) post(ctx context.Context, path string, body any) ([]float32, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.host+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := o.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed: Ollama tidak terjangkau di %s: %w", o.host, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: %s -> HTTP %d", path, res.StatusCode)
	}
	var out embedResp
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, err
	}
	if len(out.Embeddings) > 0 {
		return out.Embeddings[0], nil
	}
	return out.Embedding, nil
}

func (o *ollama) postLegacy(ctx context.Context, body any) ([]float32, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.host+"/api/embeddings", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := o.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed: Ollama tidak terjangkau di %s: %w", o.host, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: /api/embeddings -> HTTP %d", res.StatusCode)
	}
	var out embedResp
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Embedding, nil
}

func normalize(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
}

// Dot returns the cosine similarity of two unit vectors (or 0 on mismatch).
func Dot(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}
