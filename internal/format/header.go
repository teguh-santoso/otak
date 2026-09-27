// Package format implements the OTAK1 container codec described in docs/format.md.
package format

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
)

const (
	Magic        = "OTAK1"
	VersionMajor = 1
	VersionMinor = 0

	HeaderSize      = 64
	FrameHeaderSize = 12
	MaxPayload      = 64 << 20 // 64 MiB
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

func crc32c(b []byte) uint32 { return crc32.Checksum(b, crcTable) }

// ErrVersion is returned when the container major version is not supported.
var ErrVersion = errors.New("format: versi container tidak didukung")

// Header is the fixed 64-byte file header.
type Header struct {
	VersionMajor    byte
	VersionMinor    byte
	Flags           uint16
	FileUUID        [16]byte
	CreatedUnix     uint64
	LastCompactUnix uint64
}

// MarshalBinary encodes the header including its CRC32C.
func (h Header) MarshalBinary() ([]byte, error) {
	if h.VersionMajor == 0 {
		h.VersionMajor = VersionMajor
	}
	b := make([]byte, HeaderSize)
	copy(b[0:5], Magic)
	b[5] = h.VersionMajor
	b[6] = h.VersionMinor
	binary.LittleEndian.PutUint16(b[8:10], h.Flags)
	copy(b[16:32], h.FileUUID[:])
	binary.LittleEndian.PutUint64(b[32:40], h.CreatedUnix)
	binary.LittleEndian.PutUint64(b[40:48], h.LastCompactUnix)
	binary.LittleEndian.PutUint32(b[48:52], crc32c(b[0:48]))
	return b, nil
}

// ParseHeader validates and decodes a 64-byte header.
func ParseHeader(b []byte) (Header, error) {
	var h Header
	if len(b) < HeaderSize {
		return h, fmt.Errorf("format: header terpotong (%d byte)", len(b))
	}
	if string(b[0:5]) != Magic {
		return h, fmt.Errorf("format: magic salah, bukan file OTAK1")
	}
	if got, want := crc32c(b[0:48]), binary.LittleEndian.Uint32(b[48:52]); got != want {
		return h, fmt.Errorf("format: header CRC salah (got %08x want %08x)", got, want)
	}
	h.VersionMajor = b[5]
	h.VersionMinor = b[6]
	if h.VersionMajor != VersionMajor {
		return h, fmt.Errorf("%w: major %d (didukung %d)", ErrVersion, h.VersionMajor, VersionMajor)
	}
	h.Flags = binary.LittleEndian.Uint16(b[8:10])
	copy(h.FileUUID[:], b[16:32])
	h.CreatedUnix = binary.LittleEndian.Uint64(b[32:40])
	h.LastCompactUnix = binary.LittleEndian.Uint64(b[40:48])
	return h, nil
}
