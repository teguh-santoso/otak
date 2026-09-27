package format

import (
	"encoding/binary"
	"fmt"
	"math"
)

const (
	MaxVecDim = 4096
	MaxVecKey = 128
	MaxVecID  = 64
	MinVecDim = 1
)

// VecBlock is the payload of a VEC_BLOCK frame (docs/format.md §5).
type VecBlock struct {
	ID  string
	Key string // embedding_key, e.g. "ollama/nomic-embed-text@768"
	Vec []float32
}

// EncodeVec renders a VEC_BLOCK payload.
func EncodeVec(v VecBlock) ([]byte, error) {
	if len(v.ID) == 0 || len(v.ID) > MaxVecID {
		return nil, fmt.Errorf("format: vec id tidak valid")
	}
	if len(v.Key) == 0 || len(v.Key) > MaxVecKey {
		return nil, fmt.Errorf("format: embedding key tidak valid")
	}
	dim := len(v.Vec)
	if dim < MinVecDim || dim > MaxVecDim {
		return nil, fmt.Errorf("format: dimensi vektor %d di luar %d..%d", dim, MinVecDim, MaxVecDim)
	}
	buf := make([]byte, 2+len(v.ID)+2+len(v.Key)+2+2+dim*4)
	o := 0
	binary.LittleEndian.PutUint16(buf[o:], uint16(len(v.ID)))
	o += 2
	o += copy(buf[o:], v.ID)
	binary.LittleEndian.PutUint16(buf[o:], uint16(len(v.Key)))
	o += 2
	o += copy(buf[o:], v.Key)
	binary.LittleEndian.PutUint16(buf[o:], uint16(dim))
	o += 2
	binary.LittleEndian.PutUint16(buf[o:], 0) // reserved
	o += 2
	for _, x := range v.Vec {
		binary.LittleEndian.PutUint32(buf[o:], math.Float32bits(x))
		o += 4
	}
	return buf, nil
}

// DecodeVec parses a VEC_BLOCK payload.
func DecodeVec(p []byte) (VecBlock, error) {
	var v VecBlock
	if len(p) < 8 {
		return v, fmt.Errorf("format: vektor terpotong")
	}
	o := 0
	idLen := int(binary.LittleEndian.Uint16(p[o:]))
	o += 2
	if idLen == 0 || idLen > MaxVecID || o+idLen+2 > len(p) {
		return v, fmt.Errorf("format: vektor id rusak")
	}
	v.ID = string(p[o : o+idLen])
	o += idLen
	keyLen := int(binary.LittleEndian.Uint16(p[o:]))
	o += 2
	if keyLen == 0 || keyLen > MaxVecKey || o+keyLen+4 > len(p) {
		return v, fmt.Errorf("format: vektor key rusak")
	}
	v.Key = string(p[o : o+keyLen])
	o += keyLen
	dim := int(binary.LittleEndian.Uint16(p[o:]))
	o += 4 // dim + reserved
	if dim < MinVecDim || dim > MaxVecDim {
		return v, fmt.Errorf("format: dimensi vektor %d tidak wajar", dim)
	}
	if o+dim*4 != len(p) {
		return v, fmt.Errorf("format: panjang payload vektor tidak cocok (dim %d)", dim)
	}
	vec := make([]float32, dim)
	for i := 0; i < dim; i++ {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(p[o:]))
		o += 4
	}
	v.Vec = vec
	return v, nil
}
