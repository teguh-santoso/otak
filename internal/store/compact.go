package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"otak/internal/format"
)

// Stats describes the container for `otak stats` / `otak doctor`.
type Stats struct {
	Path            string        `json:"path"`
	FileSize        int64         `json:"file_size"`
	Header          format.Header `json:"header"`
	Meta            format.Meta   `json:"meta"`
	Records         int           `json:"records"`
	Vectors         int           `json:"vectors"`
	Blobs           int           `json:"blobs"`
	BlobBytes       int64         `json:"blob_bytes"`
	Frames          uint64        `json:"frames"`
	Tombstones      uint64        `json:"tombstones"`
	Supersedes      uint64        `json:"supersedes"`
	UnknownFrames   uint64        `json:"unknown_frames"`
	TrailingBytes   int64         `json:"trailing_bytes"`
	TruncatedOnOpen bool          `json:"truncated_on_open"`
	ReadOnly        bool          `json:"read_only"`
}

// Stats returns a snapshot of container statistics.
func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{
		Path:            s.path,
		Header:          s.header,
		Meta:            s.st.meta,
		Records:         len(s.st.records),
		Frames:          s.st.frames,
		Tombstones:      s.st.tombstones,
		Supersedes:      s.st.supersedes,
		UnknownFrames:   s.st.unknownFrames,
		TrailingBytes:   s.st.trailingBytes,
		TruncatedOnOpen: s.st.truncated,
		ReadOnly:        s.readOnly,
		Blobs:           len(s.st.blobs),
		BlobBytes:       s.st.blobBytes,
	}
	for _, kv := range s.st.vectors {
		st.Vectors += len(kv)
	}
	if fi, err := s.f.Stat(); err == nil {
		st.FileSize = fi.Size()
	}
	return st
}

// Compact rewrites the container keeping only live records, their vectors,
// referenced blobs and the latest META (docs/format.md §8). The swap is atomic.
func (s *Store) Compact() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("tidak bisa kompaksi: file dibuka read-only")
	}

	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()

	h := s.header
	h.LastCompactUnix = uint64(time.Now().Unix())
	raw, err := h.MarshalBinary()
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		return err
	}

	// Live records, oldest first for a deterministic layout.
	ids := make([]string, 0, len(s.st.records))
	for id := range s.st.records {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.st.records[ids[i]], s.st.records[ids[j]]
		if a.Created != b.Created {
			return a.Created < b.Created
		}
		return ids[i] < ids[j]
	})

	writeFrame := func(fr format.Frame) error {
		_, err := format.AppendFrame(f, fr)
		return err
	}

	usedSHA := map[[32]byte]bool{}
	for _, id := range ids {
		r := s.st.records[id]
		payload, err := format.EncodeRecord(r)
		if err != nil {
			return err
		}
		if err := writeFrame(format.Frame{Type: format.FrameRecordAdd, Payload: payload}); err != nil {
			return err
		}
		for key, vec := range s.st.vectors[id] {
			vp, err := format.EncodeVec(format.VecBlock{ID: id, Key: key, Vec: vec})
			if err != nil {
				return err
			}
			if err := writeFrame(format.Frame{Type: format.FrameVector, Payload: vp}); err != nil {
				return err
			}
		}
		if r.Type == format.TypeAsset && r.SHA256 != "" {
			if sha, err := format.ParseSHA256(r.SHA256); err == nil {
				usedSHA[sha] = true
			}
		}
	}

	for sha, ref := range s.st.blobs {
		if !usedSHA[sha] {
			continue
		}
		data := make([]byte, ref.length)
		if _, err := s.f.ReadAt(data, ref.offset); err != nil {
			return fmt.Errorf("gagal membaca blob %x: %w", sha[:8], err)
		}
		bp, err := format.EncodeBlob(ref.mime, ref.recID, data)
		if err != nil {
			return err
		}
		if err := writeFrame(format.Frame{Type: format.FrameBlob, Payload: bp}); err != nil {
			return err
		}
	}

	if s.st.meta != (format.Meta{}) {
		mp, err := format.EncodeMeta(s.st.meta)
		if err != nil {
			return err
		}
		if err := writeFrame(format.Frame{Type: format.FrameMeta, Payload: mp}); err != nil {
			return err
		}
	}

	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	// Swap: rename over the original while we still hold the lock on the old inode,
	// then reopen and relock the new file.
	_ = unlockFile(s.f)
	_ = s.f.Close()
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	ok = true

	nf, err := os.OpenFile(s.path, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	if _, err := lockFile(nf, true, false); err != nil {
		nf.Close()
		return err
	}
	s.f = nf
	s.header = h

	// Offsets changed: rescan from scratch.
	s.st = newState()
	return s.scan()
}

// Dir returns the directory containing the container.
func (s *Store) Dir() string { return filepath.Dir(s.path) }
