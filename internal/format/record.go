package format

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Record type enum (docs/format.md §4).
const (
	TypeFact       = "fact"
	TypeDecision   = "decision"
	TypePreferensi = "preferensi"
	TypeEpisode    = "episode"
	TypeSkill      = "skill"
	TypeAsset      = "asset"
)

// RecordTypeLimits is the max body length in runes per record type.
var RecordTypeLimits = map[string]int{
	TypeFact:       400,
	TypeDecision:   400,
	TypePreferensi: 400,
	TypeEpisode:    1200,
	TypeSkill:      400,
	TypeAsset:      400,
}

const (
	MaxIDLen      = 32
	MaxScopeLen   = 32
	MaxTitleLen   = 80
	MaxBodyLen    = 400 // default; episode allows 1200
	MaxTags       = 5
	MaxTagLen     = 24
	MaxLangLen    = 16
	MaxSourceLen  = 64
	MaxCaptionLen = 400
	MaxOCRLen     = 1000
)

// Record is one memory entry as stored in a REC_ADD frame.
type Record struct {
	ID         string   `json:"id"`
	Type       string   `json:"type"`
	Scope      string   `json:"scope"`
	Title      string   `json:"title"`
	Body       string   `json:"body"`
	Tags       []string `json:"tags,omitempty"`
	Lang       string   `json:"lang,omitempty"`
	Created    int64    `json:"created"`
	Updated    int64    `json:"updated"`
	Source     string   `json:"source,omitempty"`
	Supersedes string   `json:"supersedes"`
	// Asset fields (required when Type == TypeAsset).
	Caption string `json:"caption,omitempty"`
	OCR     string `json:"ocr,omitempty"`
	MIME    string `json:"mime,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

// EncodeRecord marshals a record to a REC_ADD payload.
func EncodeRecord(r *Record) ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

// DecodeRecord parses a REC_ADD payload. Unknown JSON fields are ignored
// so newer writers stay readable by older readers (minor version skew).
func DecodeRecord(payload []byte) (*Record, error) {
	var r Record
	if err := json.Unmarshal(payload, &r); err != nil {
		return nil, fmt.Errorf("format: record JSON rusak: %w", err)
	}
	return &r, nil
}

func runes(s string) int { return utf8.RuneCountInString(s) }

func isSlug(s string) bool {
	if s == "" || len(s) > MaxIDLen {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// Validate enforces the write-side rules that keep records cheap for small models.
// Error messages are deliberately short and actionable so a weak model can self-correct.
func (r *Record) Validate() error {
	if !isSlug(r.ID) {
		return fmt.Errorf("id tidak valid: gunakan 1-%d karakter kecil [a-z0-9_-]", MaxIDLen)
	}
	if _, ok := RecordTypeLimits[r.Type]; !ok {
		return fmt.Errorf("type tidak dikenal %q (pilih: fact, decision, preferensi, episode, skill, asset)", r.Type)
	}
	if !isSlug(r.Scope) {
		return fmt.Errorf("scope tidak valid: gunakan 1-%d karakter kecil [a-z0-9_-]", MaxScopeLen)
	}
	if r.Title == "" {
		return fmt.Errorf("title wajib diisi")
	}
	if strings.ContainsAny(r.Title, "\n\r") {
		return fmt.Errorf("title harus satu baris")
	}
	if n := runes(r.Title); n > MaxTitleLen {
		return fmt.Errorf("title terlalu panjang: %d>%d. Pendekkan.", n, MaxTitleLen)
	}
	if strings.TrimSpace(r.Body) == "" {
		return ifAsset(r, fmt.Errorf("body wajib diisi"))
	}
	bodyLimit := RecordTypeLimits[r.Type]
	if n := runes(r.Body); n > bodyLimit {
		return fmt.Errorf("body terlalu panjang: %d>%d. Kirim lebih pendek.", n, bodyLimit)
	}
	if len(r.Tags) > MaxTags {
		return fmt.Errorf("tags terlalu banyak: %d>%d. Kurangi.", len(r.Tags), MaxTags)
	}
	for _, t := range r.Tags {
		if n := runes(t); n == 0 || n > MaxTagLen {
			return fmt.Errorf("tag %q tidak valid: panjang 1-%d", t, MaxTagLen)
		}
	}
	if len(r.Lang) > MaxLangLen {
		return fmt.Errorf("lang terlalu panjang: %d>%d", len(r.Lang), MaxLangLen)
	}
	if len(r.Source) > MaxSourceLen {
		return fmt.Errorf("source terlalu panjang: %d>%d", len(r.Source), MaxSourceLen)
	}
	if r.Created <= 0 {
		return fmt.Errorf("created wajib berupa unix timestamp")
	}
	if r.Type == TypeAsset {
		if r.Caption == "" {
			return fmt.Errorf("asset butuh caption (teks yang dibaca model)")
		}
		if n := runes(r.Caption); n > MaxCaptionLen {
			return fmt.Errorf("caption terlalu panjang: %d>%d. Pendekkan.", n, MaxCaptionLen)
		}
		if n := runes(r.OCR); n > MaxOCRLen {
			return fmt.Errorf("ocr terlalu panjang: %d>%d", n, MaxOCRLen)
		}
		if r.SHA256 != "" {
			if _, err := ParseSHA256(r.SHA256); err != nil {
				return err
			}
		}
	}
	return nil
}

func ifAsset(r *Record, err error) error {
	if r.Type == TypeAsset {
		return fmt.Errorf("asset butuh body (deskripsi singkat) dan caption")
	}
	return err
}
