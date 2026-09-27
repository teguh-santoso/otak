package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultGoogleModel is used when OTAK_EMBED_MODEL is empty for the Google provider.
const DefaultGoogleModel = "gemini-embedding-001"

const defaultGoogleBase = "https://generativelanguage.googleapis.com/v1beta"

// googleai embeds text through the Google AI embedContent endpoint.
type googleai struct {
	apiKey  string
	baseURL string
	model   string
	key     string // "" until dim known
	dim     int
	hc      *http.Client
}

func newGoogleAI(apiKey, baseURL, model string) *googleai {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultGoogleBase
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultGoogleModel
	}
	return &googleai{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   strings.TrimSpace(model),
		hc:      &http.Client{Timeout: 60 * time.Second},
	}
}

// Name returns "googleai/<model>".
func (g *googleai) Name() string { return "googleai/" + g.model }

// Key returns "googleai/<model>@<dim>", or "" before the first embedding.
func (g *googleai) Key() string { return g.key }

// Embed asks Google AI for a unit-length vector for text.
func (g *googleai) Embed(ctx context.Context, text string) ([]float32, error) {
	if g.apiKey == "" {
		return nil, fmt.Errorf("embed: googleai butuh API key")
	}
	if text == "" {
		return nil, fmt.Errorf("embed: teks kosong")
	}
	reqBody := map[string]any{
		"model":   "models/" + g.model,
		"content": map[string]any{"parts": []map[string]any{{"text": text}}},
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/models/%s:embedContent?key=%s",
		g.baseURL, url.PathEscape(g.model), url.QueryEscape(g.apiKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := g.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed: googleai tidak terjangkau: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: googleai HTTP %d: %s", res.StatusCode, truncate(string(data), 300))
	}
	var out struct {
		Embedding struct {
			Values []float32 `json:"values"`
		} `json:"embedding"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("embed: googleai decode: %w", err)
	}
	vec := out.Embedding.Values
	if len(vec) == 0 {
		return nil, fmt.Errorf("embed: model %s mengembalikan vektor kosong", g.model)
	}
	normalize(vec)
	if g.dim == 0 {
		g.dim = len(vec)
		g.key = fmt.Sprintf("%s@%d", g.Name(), g.dim)
	} else if g.dim != len(vec) {
		return nil, fmt.Errorf("embed: dimensi berubah %d -> %d", g.dim, len(vec))
	}
	return vec, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
