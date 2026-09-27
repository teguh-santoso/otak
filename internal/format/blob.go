package format

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
)

// MaxBlobSize is the hard limit for one stored binary payload (docs/format.md §7).
const MaxBlobSize = 8 << 20 // 8 MiB

// MIME codes used inside BLOB frames.
const (
	MIMEPNG         byte = 0
	MIMEJPEG        byte = 1
	MIMEWebP        byte = 2
	MIMEGIF         byte = 3
	MIMEOctetStream byte = 4
	MIMEText        byte = 5
	MIMEMarkdown    byte = 6
	MIMEUnknown     byte = 7
)

// Blob is the payload of a BLOB frame.
type Blob struct {
	MIME  byte
	RecID string
	SHA   [32]byte
	Data  []byte
}

// MIMEType maps a stored code to a MIME string.
func MIMEType(code byte) string {
	switch code {
	case MIMEPNG:
		return "image/png"
	case MIMEJPEG:
		return "image/jpeg"
	case MIMEWebP:
		return "image/webp"
	case MIMEGIF:
		return "image/gif"
	case MIMEText:
		return "text/plain"
	case MIMEMarkdown:
		return "text/markdown"
	default:
		return "application/octet-stream"
	}
}

// GuessMIMECode maps a filename or MIME string to a stored code.
func GuessMIMECode(nameOrType string) byte {
	s := strings.ToLower(nameOrType)
	switch {
	case strings.HasSuffix(s, ".png"), s == "image/png":
		return MIMEPNG
	case strings.HasSuffix(s, ".jpg"), strings.HasSuffix(s, ".jpeg"), s == "image/jpeg":
		return MIMEJPEG
	case strings.HasSuffix(s, ".webp"), s == "image/webp":
		return MIMEWebP
	case strings.HasSuffix(s, ".gif"), s == "image/gif":
		return MIMEGIF
	case strings.HasSuffix(s, ".md"), s == "text/markdown":
		return MIMEMarkdown
	case strings.HasPrefix(s, "text/"), strings.HasSuffix(s, ".txt"):
		return MIMEText
	default:
		return MIMEOctetStream
	}
}

// EncodeBlob renders a BLOB payload and fills SHA from the data.
func EncodeBlob(mime byte, recID string, data []byte) ([]byte, error) {
	if len(recID) == 0 || len(recID) > MaxVecID {
		return nil, fmt.Errorf("format: blob rec id tidak valid")
	}
	if len(data) > MaxBlobSize {
		return nil, fmt.Errorf("format: blob %d byte melebihi batas %d", len(data), MaxBlobSize)
	}
	sum := sha256.Sum256(data)
	buf := make([]byte, 1+2+len(recID)+4+32+len(data))
	o := 0
	buf[o] = mime
	o++
	binary.LittleEndian.PutUint16(buf[o:], uint16(len(recID)))
	o += 2
	o += copy(buf[o:], recID)
	binary.LittleEndian.PutUint32(buf[o:], uint32(len(data)))
	o += 4
	o += copy(buf[o:], sum[:])
	copy(buf[o:], data)
	return buf, nil
}

// DecodeBlob parses a BLOB payload.
func DecodeBlob(p []byte) (Blob, error) {
	var b Blob
	if len(p) < 1+2+4+32 {
		return b, fmt.Errorf("format: blob terpotong")
	}
	b.MIME = p[0]
	o := 1
	idLen := int(binary.LittleEndian.Uint16(p[o:]))
	o += 2
	if idLen == 0 || idLen > MaxVecID || o+idLen+4+32 > len(p) {
		return b, fmt.Errorf("format: blob header rusak")
	}
	b.RecID = string(p[o : o+idLen])
	o += idLen
	dataLen := int(binary.LittleEndian.Uint32(p[o:]))
	o += 4
	if dataLen > MaxBlobSize || o+32+dataLen != len(p) {
		return b, fmt.Errorf("format: panjang blob tidak cocok")
	}
	copy(b.SHA[:], p[o:o+32])
	o += 32
	b.Data = p[o:]
	return b, nil
}

// ParseSHA256 parses a 64-char hex digest.
func ParseSHA256(s string) ([32]byte, error) {
	var out [32]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return out, fmt.Errorf("sha256 tidak valid (butuh 64 karakter hex)")
	}
	copy(out[:], b)
	return out, nil
}

// BlobFileName is the deterministic cache name for a blob (used by `otak get --save`).
func BlobFileName(sha [32]byte, mime byte) string {
	ext := ".bin"
	switch mime {
	case MIMEPNG:
		ext = ".png"
	case MIMEJPEG:
		ext = ".jpg"
	case MIMEWebP:
		ext = ".webp"
	case MIMEGIF:
		ext = ".gif"
	case MIMEMarkdown:
		ext = ".md"
	case MIMEText:
		ext = ".txt"
	}
	return filepath.Join(fmt.Sprintf("%x", sha[:16]), "b"+ext)
}
