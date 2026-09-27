package format

import (
	"encoding/json"
	"fmt"
)

// Tombstone is the payload of a REC_TOMBSTONE frame: a logical delete.
type Tombstone struct {
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
	At     int64  `json:"at"`
}

// Supersede is the payload of a REC_SUPERSEDE frame: old record replaced by new.
type Supersede struct {
	OldID string `json:"old_id"`
	NewID string `json:"new_id"`
	At    int64  `json:"at"`
}

// Meta is the payload of a META frame. The last META frame in the file wins.
type Meta struct {
	EmbeddingKey string `json:"embedding_key,omitempty"`
	Schema       int    `json:"schema,omitempty"`
}

func encodeJSON(v any) ([]byte, error) { return json.Marshal(v) }

func decodeJSON(payload []byte, v any) error {
	if err := json.Unmarshal(payload, v); err != nil {
		return fmt.Errorf("format: frame JSON rusak: %w", err)
	}
	return nil
}

// EncodeTombstone renders a REC_TOMBSTONE payload.
func EncodeTombstone(t Tombstone) ([]byte, error) { return encodeJSON(t) }

// DecodeTombstone parses a REC_TOMBSTONE payload.
func DecodeTombstone(p []byte) (Tombstone, error) {
	var t Tombstone
	err := decodeJSON(p, &t)
	return t, err
}

// EncodeSupersede renders a REC_SUPERSEDE payload.
func EncodeSupersede(s Supersede) ([]byte, error) { return encodeJSON(s) }

// DecodeSupersede parses a REC_SUPERSEDE payload.
func DecodeSupersede(p []byte) (Supersede, error) {
	var s Supersede
	err := decodeJSON(p, &s)
	return s, err
}

// EncodeMeta renders a META payload.
func EncodeMeta(m Meta) ([]byte, error) { return encodeJSON(m) }

// DecodeMeta parses a META payload.
func DecodeMeta(p []byte) (Meta, error) {
	var m Meta
	err := decodeJSON(p, &m)
	return m, err
}
