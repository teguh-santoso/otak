// Package store keeps the live state of one data.otak container and appends
// events to it. Source of truth is the file itself; all in-memory state is
// rebuilt on open (docs/format.md §2).
package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"otak/internal/format"
)

// ErrNotFound is returned when an id has no live record.
var ErrNotFound = errors.New("record tidak ditemukan")

// ErrExists is returned when adding a record whose id is already live.
var ErrExists = errors.New("record sudah ada")

// ErrBusy is returned when another process holds the container lock.
var ErrBusy = errors.New("file sedang dipakai proses lain")

type blobRef struct {
	offset int64 // absolute file offset of the data bytes
	length int
	mime   byte
	recID  string
}

type state struct {
	records    map[string]*format.Record
	deleted    map[string]bool
	superseded map[string]string // old id -> new id
	vectors    map[string]map[string][]float32
	blobs      map[[32]byte]blobRef
	meta       format.Meta

	frames        uint64
	unknownFrames uint64
	tombstones    uint64
	supersedes    uint64
	vectorBlocks  uint64
	blobBytes     int64
	trailingBytes int64
	truncated     bool
}

func newState() *state {
	return &state{
		records:    map[string]*format.Record{},
		deleted:    map[string]bool{},
		superseded: map[string]string{},
		vectors:    map[string]map[string][]float32{},
		blobs:      map[[32]byte]blobRef{},
	}
}

// Store is an open data.otak container. It is safe for concurrent use.
type Store struct {
	mu       sync.Mutex
	path     string
	f        *os.File
	header   format.Header
	readOnly bool
	st       *state
}

// Init creates a new container at path. It fails if the file already exists.
func Init(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, fmt.Errorf("gagal membuat %s: %w", path, err)
	}
	var uuid [16]byte
	if _, err := io.ReadFull(randReader(), uuid[:]); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	h := format.Header{
		VersionMajor: format.VersionMajor,
		VersionMinor: format.VersionMinor,
		FileUUID:     uuid,
		CreatedUnix:  uint64(time.Now().Unix()),
	}
	raw, err := h.MarshalBinary()
	if err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if _, err := lockFile(f, true, false); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return &Store{path: path, f: f, header: h, st: newState()}, nil
}

// Open loads an existing container and waits for the file lock.
// In write mode a corrupt trailing tail is truncated away so subsequent
// appends stay reachable.
func Open(path string, readOnly bool) (*Store, error) {
	return open(path, readOnly, lockBlocking)
}

// OpenTry is like Open but returns ErrBusy instead of waiting for the lock.
func OpenTry(path string, readOnly bool) (*Store, error) {
	return open(path, readOnly, lockTry)
}

// OpenUnlocked opens a container read-only without taking any lock. It is a
// fallback for diagnostics while another process owns the file; torn tails are
// handled by the frame CRC rules (docs/format.md §2).
func OpenUnlocked(path string) (*Store, error) {
	return open(path, true, lockNone)
}

type lockMode int

const (
	lockBlocking lockMode = iota
	lockTry
	lockNone
)

func open(path string, readOnly bool, mode lockMode) (*Store, error) {
	flag := os.O_RDWR
	if readOnly {
		flag = os.O_RDONLY
	}
	f, err := os.OpenFile(path, flag, 0o644)
	if err != nil {
		return nil, fmt.Errorf("gagal membuka %s: %w", path, err)
	}
	if mode != lockNone {
		got, err := lockFile(f, !readOnly, mode == lockTry)
		if err != nil {
			f.Close()
			return nil, err
		}
		if !got {
			f.Close()
			return nil, fmt.Errorf("%w: %s", ErrBusy, path)
		}
	} else if !readOnly {
		f.Close()
		return nil, fmt.Errorf("OpenUnlocked hanya untuk read-only")
	}
	hdr := make([]byte, format.HeaderSize)
	if _, err := io.ReadFull(f, hdr); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: header terpotong: %w", path, err)
	}
	h, err := format.ParseHeader(hdr)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	s := &Store{path: path, f: f, header: h, readOnly: readOnly, st: newState()}
	if err := s.scan(); err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) scan() error {
	st := s.st
	scan := format.NewScanner(io.NewSectionReader(s.f, format.HeaderSize, 1<<62))
	lastGood := int64(format.HeaderSize)
	for {
		off := scan.Offset() + format.HeaderSize
		f, err := scan.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			var ce *format.CorruptError
			if !errors.As(err, &ce) {
				return err
			}
			// Trailing corruption: stop, remember, and (in write mode) truncate.
			size, sizeErr := s.f.Seek(0, io.SeekEnd)
			if sizeErr == nil {
				st.trailingBytes = size - lastGood
				if !s.readOnly && st.trailingBytes > 0 {
					if err := s.f.Truncate(lastGood); err != nil {
						return fmt.Errorf("gagal memotong tail korup: %w", err)
					}
					if _, err := s.f.Seek(lastGood, io.SeekStart); err != nil {
						return err
					}
					st.truncated = true
					st.trailingBytes = 0
				}
			}
			break
		}
		lastGood = off + int64(format.FrameHeaderSize+len(f.Payload))
		st.frames++
		s.applyFrame(f, off)
	}
	s.dropDeadVectors()
	return nil
}

func (s *Store) applyFrame(f format.Frame, frameOffset int64) {
	st := s.st
	switch f.Type {
	case format.FrameRecordAdd:
		r, err := format.DecodeRecord(f.Payload)
		if err != nil {
			return
		}
		// Last event wins: a re-add after a tombstone resurrects the id.
		st.records[r.ID] = r
		delete(st.deleted, r.ID)
		delete(st.superseded, r.ID)
	case format.FrameTombstone:
		t, err := format.DecodeTombstone(f.Payload)
		if err != nil {
			return
		}
		st.deleted[t.ID] = true
		delete(st.records, t.ID)
		delete(st.vectors, t.ID)
		st.tombstones++
	case format.FrameSupersede:
		sup, err := format.DecodeSupersede(f.Payload)
		if err != nil {
			return
		}
		if sup.OldID != sup.NewID {
			delete(st.records, sup.OldID)
			delete(st.vectors, sup.OldID)
			st.superseded[sup.OldID] = sup.NewID
			st.supersedes++
		}
	case format.FrameVector:
		v, err := format.DecodeVec(f.Payload)
		if err != nil {
			return
		}
		if st.vectors[v.ID] == nil {
			st.vectors[v.ID] = map[string][]float32{}
		}
		st.vectors[v.ID][v.Key] = v.Vec
		st.vectorBlocks++
	case format.FrameMeta:
		m, err := format.DecodeMeta(f.Payload)
		if err != nil {
			return
		}
		st.meta = m
	case format.FrameBlob:
		b, err := format.DecodeBlob(f.Payload)
		if err != nil {
			return
		}
		idLen := 1 + 2 + len(b.RecID) + 4 + 32
		if _, dup := st.blobs[b.SHA]; dup {
			return
		}
		st.blobs[b.SHA] = blobRef{
			offset: frameOffset + format.FrameHeaderSize + int64(idLen),
			length: len(b.Data),
			mime:   b.MIME,
			recID:  b.RecID,
		}
		st.blobBytes += int64(len(b.Data))
	default:
		st.unknownFrames++
	}
}

func (s *Store) dropDeadVectors() {
	for id := range s.st.vectors {
		if _, live := s.st.records[id]; !live {
			delete(s.st.vectors, id)
		}
	}
}

// Close releases the file lock.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	_ = unlockFile(s.f)
	err := s.f.Close()
	s.f = nil
	return err
}

// Path returns the container path.
func (s *Store) Path() string { return s.path }

// Header returns the parsed file header.
func (s *Store) Header() format.Header { return s.header }

// Meta returns the last META frame.
func (s *Store) Meta() format.Meta { s.mu.Lock(); defer s.mu.Unlock(); return s.st.meta }

// Get returns a live record by id.
func (s *Store) Get(id string) (*format.Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.st.records[id]
	if !ok {
		return nil, false
	}
	cp := *r
	return &cp, true
}

// List returns live records ordered by created (newest first), then id.
func (s *Store) List() []*format.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked(nil)
}

func (s *Store) listLocked(filter func(*format.Record) bool) []*format.Record {
	out := make([]*format.Record, 0, len(s.st.records))
	for _, r := range s.st.records {
		if filter != nil && !filter(r) {
			continue
		}
		cp := *r
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created > out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// appendFrames writes frames at the current end of file and syncs once.
func (s *Store) appendFrames(frames ...format.Frame) error {
	if s.readOnly {
		return fmt.Errorf("file dibuka read-only")
	}
	var buf []byte
	for _, f := range frames {
		b, err := format.EncodeFrame(f)
		if err != nil {
			return err
		}
		buf = append(buf, b...)
	}
	if _, err := s.f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	if _, err := s.f.Write(buf); err != nil {
		return err
	}
	return s.f.Sync()
}

// Add appends a new record. The id must not be live.
func (s *Store) Add(r *format.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.records[r.ID]; ok {
		return fmt.Errorf("%w: id %q sudah dipakai", ErrExists, r.ID)
	}
	payload, err := format.EncodeRecord(r)
	if err != nil {
		return err
	}
	if err := s.appendFrames(format.Frame{Type: format.FrameRecordAdd, Payload: payload}); err != nil {
		return err
	}
	s.st.records[r.ID] = r
	delete(s.st.deleted, r.ID)
	return nil
}

// Tombstone marks a record as deleted (logical delete; the event is append-only).
func (s *Store) Tombstone(id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.records[id]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	payload, err := format.EncodeTombstone(format.Tombstone{ID: id, Reason: reason, At: time.Now().Unix()})
	if err != nil {
		return err
	}
	if err := s.appendFrames(format.Frame{Type: format.FrameTombstone, Payload: payload}); err != nil {
		return err
	}
	delete(s.st.records, id)
	s.st.deleted[id] = true
	delete(s.st.vectors, id)
	return nil
}

// Supersede appends a supersede event plus the replacement record in one fsync.
func (s *Store) Supersede(oldID string, new *format.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.records[oldID]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, oldID)
	}
	if oldID == new.ID {
		return fmt.Errorf("id baru harus berbeda dari id lama")
	}
	if _, ok := s.st.records[new.ID]; ok {
		return fmt.Errorf("%w: id %q sudah dipakai", ErrExists, new.ID)
	}
	now := time.Now().Unix()
	if new.Created == 0 {
		new.Created = now
	}
	new.Updated = now
	new.Supersedes = oldID
	recPayload, err := format.EncodeRecord(new)
	if err != nil {
		return err
	}
	supPayload, err := format.EncodeSupersede(format.Supersede{OldID: oldID, NewID: new.ID, At: now})
	if err != nil {
		return err
	}
	if err := s.appendFrames(
		format.Frame{Type: format.FrameSupersede, Payload: supPayload},
		format.Frame{Type: format.FrameRecordAdd, Payload: recPayload},
	); err != nil {
		return err
	}
	delete(s.st.records, oldID)
	delete(s.st.deleted, oldID)
	s.st.records[new.ID] = new
	s.st.superseded[oldID] = new.ID
	s.st.supersedes++
	return nil
}

// PutVector stores an embedding for a live record.
func (s *Store) PutVector(id, key string, vec []float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.records[id]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	payload, err := format.EncodeVec(format.VecBlock{ID: id, Key: key, Vec: vec})
	if err != nil {
		return err
	}
	if err := s.appendFrames(format.Frame{Type: format.FrameVector, Payload: payload}); err != nil {
		return err
	}
	if s.st.vectors[id] == nil {
		s.st.vectors[id] = map[string][]float32{}
	}
	s.st.vectors[id][key] = vec
	s.st.vectorBlocks++
	return nil
}

// Vectors returns the embeddings of one record, keyed by embedding key.
func (s *Store) Vectors(id string) map[string][]float32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]float32{}
	for k, v := range s.st.vectors[id] {
		out[k] = v
	}
	return out
}

// PutBlob stores binary data, deduplicated by SHA-256. Returns the hash.
func (s *Store) PutBlob(recID string, mime byte, data []byte) ([32]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var zero [32]byte
	if _, ok := s.st.records[recID]; !ok {
		return zero, fmt.Errorf("%w: %s", ErrNotFound, recID)
	}
	sum := sha256.Sum256(data)
	if _, dup := s.st.blobs[sum]; dup {
		return sum, nil
	}
	payload, err := format.EncodeBlob(mime, recID, data)
	if err != nil {
		return zero, err
	}
	frameOffset, err := s.f.Seek(0, io.SeekEnd)
	if err != nil {
		return zero, err
	}
	if err := s.appendFrames(format.Frame{Type: format.FrameBlob, Payload: payload}); err != nil {
		return zero, err
	}
	idLen := 1 + 2 + len(recID) + 4 + 32
	s.st.blobs[sum] = blobRef{
		offset: frameOffset + int64(format.FrameHeaderSize+idLen),
		length: len(data),
		mime:   mime,
		recID:  recID,
	}
	s.st.blobBytes += int64(len(data))
	return sum, nil
}

// ReadBlob returns the binary payload for a stored hash.
func (s *Store) ReadBlob(sha [32]byte) ([]byte, byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.st.blobs[sha]
	if !ok {
		return nil, 0, fmt.Errorf("%w: blob %x", ErrNotFound, sha[:8])
	}
	buf := make([]byte, ref.length)
	if _, err := s.f.ReadAt(buf, ref.offset); err != nil {
		return nil, 0, err
	}
	return buf, ref.mime, nil
}

// SetMeta appends a META frame (last one wins).
func (s *Store) SetMeta(m format.Meta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	payload, err := format.EncodeMeta(m)
	if err != nil {
		return err
	}
	if err := s.appendFrames(format.Frame{Type: format.FrameMeta, Payload: payload}); err != nil {
		return err
	}
	s.st.meta = m
	return nil
}
