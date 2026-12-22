package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// openaiCompat supports any OpenAI-compatible /embeddings endpoint
// (LM Studio, llama.cpp, vLLM, OpenRouter, OpenAI, or `otak hub`).
type openaiCompat struct {
	name    string
	baseURL string
	apiKey  string
	model   string
	key     string
	dim     int
	hc      *http.Client
}

func newOpenAICompat(name, baseURL, apiKey, model string) *openaiCompat {
	if name == "" {
		name = "openai"
	}
	return &openaiCompat{
		name:    name,
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  strings.TrimSpace(apiKey),
		model:   strings.TrimSpace(model),
		hc:      &http.Client{Timeout: 60 * time.Second},
	}
}

func (o *openaiCompat) Name() string { return o.name + "/" + o.model }
func (o *openaiCompat) Key() string  { return o.key }

func (o *openaiCompat) Embed(ctx context.Context, text string) ([]float32, error) {
	if text == "" {
		return nil, fmt.Errorf("embed: teks kosong")
	}
	endpoint := o.baseURL + "/embeddings"
	if strings.HasSuffix(o.baseURL, "/v1/embed") || strings.HasSuffix(o.baseURL, "/embed") {
		endpoint = o.baseURL
	}
	raw, err := json.Marshal(map[string]any{
		"model": o.model,
		"input": text,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.apiKey)
	}
	res, err := o.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed: %s tidak terjangkau: %w", o.name, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: %s HTTP %d: %s", o.name, res.StatusCode, truncate(string(data), 240))
	}
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Embedding []float32 `json:"embedding"`
		Key       string    `json:"key"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("embed: decode: %w", err)
	}
	var vec []float32
	if len(out.Data) > 0 {
		vec = out.Data[0].Embedding
	} else {
		vec = out.Embedding
	}
	if len(vec) == 0 {
		return nil, fmt.Errorf("embed: respons vektor kosong dari %s", o.name)
	}
	normalize(vec)
	if out.Key != "" {
		o.key = out.Key
		o.dim = len(vec)
	} else if o.dim == 0 {
		o.dim = len(vec)
		o.key = fmt.Sprintf("%s@%d", o.Name(), o.dim)
	}
	return vec, nil
}
