package format

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
)

// FrameType identifies the payload of a frame (docs/format.md §3).
type FrameType byte

const (
	FrameRecordAdd  FrameType = 0x01
	FrameTombstone  FrameType = 0x02
	FrameSupersede  FrameType = 0x03
	FrameVector     FrameType = 0x04
	FrameMeta       FrameType = 0x05
	FrameCheckpoint FrameType = 0x06
	FrameBlob       FrameType = 0x07
)

func (t FrameType) String() string {
	switch t {
	case FrameRecordAdd:
		return "REC_ADD"
	case FrameTombstone:
		return "REC_TOMBSTONE"
	case FrameSupersede:
		return "REC_SUPERSEDE"
	case FrameVector:
		return "VEC_BLOCK"
	case FrameMeta:
		return "META"
	case FrameCheckpoint:
		return "CHECKPOINT"
	case FrameBlob:
		return "BLOB"
	default:
		return fmt.Sprintf("UNKNOWN(0x%02x)", byte(t))
	}
}

// Frame is a decoded container frame.
type Frame struct {
	Type    FrameType
	Flags   byte
	Payload []byte
}

// EncodeFrame renders a full frame (header + payload + CRC32C).
func EncodeFrame(f Frame) ([]byte, error) {
	if len(f.Payload) > MaxPayload {
		return nil, fmt.Errorf("format: payload %d byte melebihi batas %d", len(f.Payload), MaxPayload)
	}
	buf := make([]byte, FrameHeaderSize+len(f.Payload))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(f.Payload)))
	buf[4] = byte(f.Type)
	buf[5] = f.Flags
	binary.LittleEndian.PutUint16(buf[6:8], 0)
	binary.LittleEndian.PutUint32(buf[8:12], crc32c(f.Payload))
	copy(buf[FrameHeaderSize:], f.Payload)
	return buf, nil
}

// AppendFrame writes one frame to w and returns the number of bytes written.
func AppendFrame(w io.Writer, f Frame) (int64, error) {
	b, err := EncodeFrame(f)
	if err != nil {
		return 0, err
	}
	n, err := w.Write(b)
	return int64(n), err
}

// CorruptError reports where scanning stopped. Everything after Offset is ignored.
type CorruptError struct {
	Offset int64
	Reason string
}

func (e *CorruptError) Error() string {
	return fmt.Sprintf("format: frame korup di offset %d (%s)", e.Offset, e.Reason)
}

// Scanner walks frames sequentially. Create it after consuming the header.
type Scanner struct {
	r      *bufio.Reader
	offset int64
	err    error
}

// NewScanner scans frames from r. The reader must be positioned right after the header.
func NewScanner(r io.Reader) *Scanner {
	return &Scanner{r: bufio.NewReaderSize(r, 64<<10)}
}

// Offset returns the byte offset of the next unread frame header.
func (s *Scanner) Offset() int64 { return s.offset }

// Next returns the next frame. io.EOF means the file ended cleanly.
// A *CorruptError means scanning must stop; remaining bytes are trailing garbage.
func (s *Scanner) Next() (Frame, error) {
	if s.err != nil {
		return Frame{}, s.err
	}
	var hdr [FrameHeaderSize]byte
	if _, err := io.ReadFull(s.r, hdr[:]); err != nil {
		if err == io.EOF {
			s.err = io.EOF
			return Frame{}, io.EOF
		}
		if err == io.ErrUnexpectedEOF {
			// A partial frame header at the tail: trailing corruption.
			s.err = &CorruptError{Offset: s.offset, Reason: "header frame terpotong"}
			return Frame{}, s.err
		}
		s.err = err
		return Frame{}, err
	}
	off := s.offset
	s.offset += FrameHeaderSize

	payloadLen := binary.LittleEndian.Uint32(hdr[0:4])
	if payloadLen > MaxPayload {
		s.err = &CorruptError{Offset: off, Reason: fmt.Sprintf("payload_len %d tidak wajar", payloadLen)}
		return Frame{}, s.err
	}
	want := binary.LittleEndian.Uint32(hdr[8:12])

	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(s.r, payload); err != nil {
		s.err = &CorruptError{Offset: off, Reason: "payload terpotong"}
		return Frame{}, s.err
	}
	s.offset += int64(payloadLen)

	if got := crc32c(payload); got != want {
		s.err = &CorruptError{Offset: off, Reason: fmt.Sprintf("CRC salah (got %08x want %08x)", got, want)}
		return Frame{}, s.err
	}
	return Frame{Type: FrameType(hdr[4]), Flags: hdr[5], Payload: payload}, nil
}
