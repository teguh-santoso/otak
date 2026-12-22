package store

import (
	"encoding/binary"
	"math"
)

// QuantizeInt8 compresses a unit-length float32 embedding to int8 (4x smaller).
func QuantizeInt8(vec []float32) (data []byte, scale float64) {
	if len(vec) == 0 {
		return nil, 1
	}
	var maxAbs float64
	for _, x := range vec {
		if a := math.Abs(float64(x)); a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs == 0 {
		return make([]byte, len(vec)), 1
	}
	scale = maxAbs / 127.0
	inv := 1.0 / scale
	data = make([]byte, len(vec))
	for i, x := range vec {
		q := math.Round(float64(x) * inv)
		if q > 127 {
			q = 127
		} else if q < -127 {
			q = -127
		}
		data[i] = byte(int8(q))
	}
	return data, scale
}

// DequantizeInt8 restores an int8-quantized vector back to float32.
func DequantizeInt8(data []byte, scale float64) []float32 {
	out := make([]float32, len(data))
	s := float32(scale)
	for i, b := range data {
		out[i] = float32(int8(b)) * s
	}
	return out
}

// EncodeFloat32 packs a float32 slice as little-endian bytes.
func EncodeFloat32(vec []float32) []byte {
	out := make([]byte, len(vec)*4)
	for i, x := range vec {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(x))
	}
	return out
}

// DecodeFloat32 unpacks little-endian bytes into a float32 slice.
func DecodeFloat32(data []byte) []float32 {
	n := len(data) / 4
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return out
}
