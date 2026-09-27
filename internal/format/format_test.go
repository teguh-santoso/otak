package format

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestHeaderRoundTrip(t *testing.T) {
	h := Header{
		VersionMajor: VersionMajor,
		VersionMinor: VersionMinor,
		FileUUID:     [16]byte{1, 2, 3},
		CreatedUnix:  1790000000,
	}
	raw, err := h.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != HeaderSize {
		t.Fatalf("header size = %d, want %d", len(raw), HeaderSize)
	}
	got, err := ParseHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got != h {
		t.Fatalf("round trip mismatch: %+v != %+v", got, h)
	}
}

func TestHeaderRejectsGarbage(t *testing.T) {
	raw := make([]byte, HeaderSize)
	if _, err := ParseHeader(raw); err == nil {
		t.Fatal("expected magic error")
	}
	h := Header{VersionMajor: VersionMajor}
	raw, _ = h.MarshalBinary()
	raw[10] ^= 0xFF // flip a covered byte
	if _, err := ParseHeader(raw); err == nil {
		t.Fatal("expected CRC error")
	}
}

func TestHeaderRejectsFutureMajor(t *testing.T) {
	h := Header{VersionMajor: 9}
	raw, _ := h.MarshalBinary()
	raw[48], raw[49], raw[50], raw[51] = 0, 0, 0, 0
	// recompute crc so only the version check fails
	crc := crc32c(raw[0:48])
	raw[48] = byte(crc)
	raw[49] = byte(crc >> 8)
	raw[50] = byte(crc >> 16)
	raw[51] = byte(crc >> 24)
	_, err := ParseHeader(raw)
	if !errors.Is(err, ErrVersion) {
		t.Fatalf("want ErrVersion, got %v", err)
	}
}

func buildFile(t *testing.T, frames ...Frame) []byte {
	t.Helper()
	h := Header{VersionMajor: VersionMajor, CreatedUnix: 1}
	raw, err := h.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.Write(raw)
	for _, f := range frames {
		if _, err := AppendFrame(&buf, f); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func scanAll(t *testing.T, data []byte) ([]Frame, error) {
	t.Helper()
	if _, err := ParseHeader(data[:HeaderSize]); err != nil {
		return nil, err
	}
	s := NewScanner(bytes.NewReader(data[HeaderSize:]))
	var out []Frame
	for {
		f, err := s.Next()
		if err != nil {
			return out, err
		}
		out = append(out, f)
	}
}

func TestFrameRoundTrip(t *testing.T) {
	rec := &Record{ID: "abc123", Type: TypeFact, Scope: "shared", Title: "Judul",
		Body: "Isi fakta.", Created: 1790000000, Supersedes: ""}
	payload, err := EncodeRecord(rec)
	if err != nil {
		t.Fatal(err)
	}
	data := buildFile(t,
		Frame{Type: FrameRecordAdd, Payload: payload},
		Frame{Type: 0x7F, Payload: []byte("unknown type di depan tetap dilewati")},
		Frame{Type: FrameMeta, Payload: []byte(`{"embedding_key":"ollama/x@768"}`)},
	)
	frames, err := scanAll(t, data)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("clean scan should end with EOF, got %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("got %d frames, want 3", len(frames))
	}
	if frames[0].Type != FrameRecordAdd {
		t.Fatalf("frame 0 type = %v", frames[0].Type)
	}
	got, err := DecodeRecord(frames[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != rec.ID || got.Body != rec.Body {
		t.Fatalf("record mismatch: %+v", got)
	}
	if frames[1].Type != FrameType(0x7F) {
		t.Fatalf("unknown frame should be returned as-is, got %v", frames[1].Type)
	}
}

func TestScannerStopsOnCorruptFrame(t *testing.T) {
	data := buildFile(t,
		Frame{Type: FrameRecordAdd, Payload: []byte(`{"id":"ok1"}`)},
		Frame{Type: FrameRecordAdd, Payload: []byte(`{"id":"bad"}`)},
	)
	// Corrupt the payload of the second frame (after its 12-byte header).
	second := HeaderSize + FrameHeaderSize + len(`{"id":"ok1"}`) + FrameHeaderSize + 2
	data[second] ^= 0xFF

	frames, err := scanAll(t, data)
	if len(frames) != 1 {
		t.Fatalf("got %d valid frames, want 1", len(frames))
	}
	var ce *CorruptError
	if !errors.As(err, &ce) {
		t.Fatalf("want CorruptError, got %v", err)
	}
}

func TestScannerStopsOnTruncatedTail(t *testing.T) {
	data := buildFile(t, Frame{Type: FrameMeta, Payload: []byte(`{}`)})
	data = append(data, 0x10, 0x00, 0x00) // partial frame header
	_, err := scanAll(t, data)
	var ce *CorruptError
	if !errors.As(err, &ce) {
		t.Fatalf("want CorruptError for truncated tail, got %v", err)
	}
}

func TestVecRoundTrip(t *testing.T) {
	v := VecBlock{ID: "abc123", Key: "ollama/nomic-embed-text@768", Vec: []float32{0.1, -0.5, 1}}
	raw, err := EncodeVec(v)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeVec(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != v.ID || got.Key != v.Key || len(got.Vec) != 3 || got.Vec[1] != -0.5 {
		t.Fatalf("vec mismatch: %+v", got)
	}
	if _, err := DecodeVec(raw[:len(raw)-2]); err == nil {
		t.Fatal("expected error for truncated vec")
	}
}

func TestBlobRoundTripAndHash(t *testing.T) {
	data := []byte("\x89PNG fake image bytes")
	raw, err := EncodeBlob(MIMEPNG, "img001", data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeBlob(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, data) || got.MIME != MIMEPNG || got.RecID != "img001" {
		t.Fatalf("blob mismatch: %+v", got)
	}
	if got.SHA == ([32]byte{}) {
		t.Fatal("sha not computed")
	}
}

func TestBlobRejectsOversize(t *testing.T) {
	if _, err := EncodeBlob(MIMEPNG, "x", make([]byte, MaxBlobSize+1)); err == nil {
		t.Fatal("expected oversize error")
	}
}

func TestRecordValidation(t *testing.T) {
	base := func() *Record {
		return &Record{ID: "abc123", Type: TypeFact, Scope: "shared",
			Title: "Judul", Body: "Isi.", Created: 1790000000}
	}
	cases := []struct {
		name   string
		mutate func(*Record)
		ok     bool
	}{
		{"valid", func(r *Record) {}, true},
		{"id uppercase", func(r *Record) { r.ID = "ABC" }, false},
		{"id too long", func(r *Record) { r.ID = string(make([]byte, 40)) }, false},
		{"bad type", func(r *Record) { r.Type = "catatan" }, false},
		{"title multiline", func(r *Record) { r.Title = "a\nb" }, false},
		{"title too long", func(r *Record) { r.Title = string(make([]rune, 81)) }, false},
		{"body too long", func(r *Record) { r.Body = string(make([]rune, 401)) }, false},
		{"episode 1200 ok", func(r *Record) { r.Type = TypeEpisode; r.Body = string(make([]rune, 1200)) }, true},
		{"episode 1201 bad", func(r *Record) { r.Type = TypeEpisode; r.Body = string(make([]rune, 1201)) }, false},
		{"too many tags", func(r *Record) { r.Tags = []string{"a", "b", "c", "d", "e", "f"} }, false},
		{"empty body", func(r *Record) { r.Body = " " }, false},
		{"missing created", func(r *Record) { r.Created = 0 }, false},
		{"asset needs caption", func(r *Record) { r.Type = TypeAsset }, false},
		{"asset with caption", func(r *Record) { r.Type = TypeAsset; r.Caption = "diagram arsitektur" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base()
			tc.mutate(r)
			err := r.Validate()
			if tc.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

// FuzzFrame feeds arbitrary bytes after a valid header to the scanner: it must
// never panic and must always terminate with io.EOF or *CorruptError.
func FuzzFrame(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 'x'})
	f.Add([]byte{0xFF, 0xFF, 0xFF, 0xFF, 1})
	f.Fuzz(func(t *testing.T, tail []byte) {
		h := Header{VersionMajor: VersionMajor, CreatedUnix: 1}
		raw, err := h.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		data := append(raw, tail...)
		s := NewScanner(bytes.NewReader(data[HeaderSize:]))
		for i := 0; i < 64; i++ {
			fm, err := s.Next()
			if err != nil {
				if err != io.EOF {
					var ce *CorruptError
					if !errors.As(err, &ce) {
						t.Fatalf("unexpected error type: %v", err)
					}
				}
				return
			}
			switch fm.Type {
			case FrameRecordAdd, FrameTombstone, FrameSupersede, FrameMeta:
				_ = fm.Payload
			case FrameVector:
				if _, err := DecodeVec(fm.Payload); err == nil {
					t.Log("decoded vec")
				}
			case FrameBlob:
				if _, err := DecodeBlob(fm.Payload); err == nil {
					t.Log("decoded blob")
				}
			}
		}
	})
}
