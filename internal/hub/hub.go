// Package hub runs the optional self-hosted otak central server exposing:
//   - /v1/sync/*   (delta event sync for multi-device Hermes & notes)
//   - /v1/embed    (shared remote embedding worker for thin devices)
//   - /mcp         (Streamable HTTP MCP server)
//   - /            (embedded Obsidian-replacing Web UI / PWA)
package hub

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otak/internal/brain"
	"otak/internal/mcp"
	"otak/internal/store"
	"otak/internal/webui"
)

// Config holds hub auth tokens (stored separately from data.otak so backups stay secret-free).
type Config struct {
	mu     sync.Mutex
	path   string
	Tokens map[string]string `json:"tokens"` // token -> device label
	Codes  map[string]int64  `json:"codes"`  // one-time pair code -> expiry unix
}

// LoadConfig reads or initializes the hub config file.
func LoadConfig(vaultPath string) (*Config, error) {
	p := filepath.Join(filepath.Dir(vaultPath), "hub.json")
	cfg := &Config{path: p, Tokens: map[string]string{}, Codes: map[string]int64{}}
	if data, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(data, cfg)
		if cfg.Tokens == nil {
			cfg.Tokens = map[string]string{}
		}
		if cfg.Codes == nil {
			cfg.Codes = map[string]int64{}
		}
	}
	return cfg, nil
}

func (c *Config) saveLocked() error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.path, data, 0o600)
}

// NewToken creates a persistent device token.
func (c *Config) NewToken(label string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tok := randHex(24)
	c.Tokens[tok] = label
	return tok, c.saveLocked()
}

// NewPairCode generates a 10-minute one-time pairing code.
func (c *Config) NewPairCode() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	code := strings.ToUpper(randHex(4))
	c.Codes[code] = time.Now().Add(10 * time.Minute).Unix()
	return code, c.saveLocked()
}

// ClaimPairCode exchanges a valid one-time code for a device token.
func (c *Config) ClaimPairCode(code, label string) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	code = strings.ToUpper(strings.TrimSpace(code))
	exp, ok := c.Codes[code]
	if !ok || time.Now().Unix() > exp {
		return "", false, nil
	}
	delete(c.Codes, code)
	tok := randHex(24)
	c.Tokens[tok] = label
	return tok, true, c.saveLocked()
}

func (c *Config) validToken(r *http.Request) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.Tokens) == 0 {
		return true // dev/LAN mode when no tokens configured yet
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	tok := strings.TrimPrefix(auth, "Bearer ")
	_, ok := c.Tokens[strings.TrimSpace(tok)]
	return ok
}

// Server builds the unified http.Handler for `otak hub`.
func Server(b *brain.Brain, cfg *Config, version string) http.Handler {
	mux := http.NewServeMux()
	requireAuth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if cfg != nil && !cfg.validToken(r) {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}

	mux.HandleFunc("GET /v1/sync/info", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		m := b.Store().Meta()
		writeJSON(w, http.StatusOK, map[string]any{
			"vault_id": m.VaultID,
			"last_hlc": m.LastHLC,
			"version":  version,
		})
	}))

	mux.HandleFunc("GET /v1/sync/events", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		since := r.URL.Query().Get("since")
		limit := 500
		if v := r.URL.Query().Get("limit"); v != "" {
			fmt.Sscanf(v, "%d", &limit)
		}
		evs := b.Store().EventsSince(since, limit)
		writeJSON(w, http.StatusOK, map[string]any{"events": evs})
	}))

	mux.HandleFunc("POST /v1/sync/events", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			VaultID string        `json:"vault_id"`
			Events  []store.Event `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		meta := b.Store().Meta()
		if req.VaultID != "" && meta.VaultID != "" && req.VaultID != meta.VaultID {
			http.Error(w, `{"error":"vault_id mismatch"}`, http.StatusConflict)
			return
		}
		applied, conflicts := 0, 0
		for _, ev := range req.Events {
			res, err := b.Store().ApplyEvent(ev)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if res.Applied {
				applied++
			}
			if res.Conflict {
				conflicts++
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"applied": applied, "conflicts": conflicts})
	}))

	mux.HandleFunc("GET /v1/sync/blobs", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"blobs": b.Store().ListBlobs()})
	}))

	mux.HandleFunc("GET /v1/sync/blobs/{sha}", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		sha := r.PathValue("sha")
		data, info, err := b.Store().ReadBlob(sha)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"info": info, "data": data})
	}))

	mux.HandleFunc("PUT /v1/sync/blobs/{sha}", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		var pkt struct {
			Info store.BlobInfo `json:"info"`
			Data []byte         `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&pkt); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sha, err := b.Store().PutBlob("", pkt.Info.Name, pkt.Info.MIME, pkt.Info.Caption, pkt.Data)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sha256": sha})
	}))

	mux.HandleFunc("POST /v1/pair/claim", func(w http.ResponseWriter, r *http.Request) {
		if cfg == nil {
			http.Error(w, `{"error":"pairing disabled"}`, http.StatusForbidden)
			return
		}
		var req struct {
			Code   string `json:"code"`
			Device string `json:"device"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tok, ok, err := cfg.ClaimPairCode(req.Code, req.Device)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, `{"error":"kode pairing salah atau kedaluwarsa"}`, http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"token":    tok,
			"vault_id": b.Store().Meta().VaultID,
		})
	})

	// Shared remote embedding worker for thin devices (e.g. mobile/Termux).
	mux.HandleFunc("POST /v1/embed", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		emb := b.Embedder()
		if emb == nil {
			http.Error(w, `{"error":"hub tidak memiliki provider embedding"}`, http.StatusServiceUnavailable)
			return
		}
		var req struct {
			Input string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		vec, err := emb.Embed(r.Context(), req.Input)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"embedding": vec, "key": emb.Key()})
	}))

	// Streamable HTTP MCP server at /mcp.
	mcpHandler := mcp.HTTPHandler(b, version)
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cfg != nil && !cfg.validToken(r) {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	}))

	// Embedded Obsidian-replacing Web UI / PWA.
	mux.Handle("/", webui.Handler(b, version))
	return mux
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
