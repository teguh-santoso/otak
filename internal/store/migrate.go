package store

import (
	"errors"
	"fmt"
	"io"
	"os"

	"otak/internal/format"
)

// MigrateStats reports what was migrated from a legacy OTAK1 container.
type MigrateStats struct {
	Records int
	Vectors int
	Blobs   int
}

// MigrateFromOTAK1 reads a legacy binary OTAK1 file and imports all live
// records, vectors, and blobs into this v2 SQLite vault.
func (s *Store) MigrateFromOTAK1(srcPath string) (MigrateStats, error) {
	var stats MigrateStats
	f, err := os.Open(srcPath)
	if err != nil {
		return stats, err
	}
	defer f.Close()

	hdr := make([]byte, format.HeaderSize)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return stats, fmt.Errorf("header OTAK1 tidak valid: %w", err)
	}
	if _, err := format.ParseHeader(hdr); err != nil {
		return stats, err
	}

	records := map[string]*format.Record{}
	vectors := map[string]map[string][]float32{}
	blobs := map[[32]byte]struct {
		mime  byte
		recID string
		data  []byte
	}{}
	var meta format.Meta

	scan := format.NewScanner(io.NewSectionReader(f, format.HeaderSize, 1<<62))
	for {
		fr, err := scan.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			var ce *format.CorruptError
			if errors.As(err, &ce) {
				break
			}
			return stats, err
		}
		switch fr.Type {
		case format.FrameRecordAdd:
			r, err := format.DecodeRecord(fr.Payload)
			if err == nil {
				records[r.ID] = r
			}
		case format.FrameTombstone:
			t, err := format.DecodeTombstone(fr.Payload)
			if err == nil {
				delete(records, t.ID)
				delete(vectors, t.ID)
			}
		case format.FrameSupersede:
			sup, err := format.DecodeSupersede(fr.Payload)
			if err == nil && sup.OldID != sup.NewID {
				delete(records, sup.OldID)
				delete(vectors, sup.OldID)
			}
		case format.FrameVector:
			v, err := format.DecodeVec(fr.Payload)
			if err == nil {
				if vectors[v.ID] == nil {
					vectors[v.ID] = map[string][]float32{}
				}
				vectors[v.ID][v.Key] = v.Vec
			}
		case format.FrameMeta:
			if m, err := format.DecodeMeta(fr.Payload); err == nil {
				meta = m
			}
		case format.FrameBlob:
			if b, err := format.DecodeBlob(fr.Payload); err == nil {
				blobs[b.SHA] = struct {
					mime  byte
					recID string
					data  []byte
				}{mime: b.MIME, recID: b.RecID, data: b.Data}
			}
		}
	}

	if meta.EmbeddingKey != "" {
		_ = s.SetMeta("embedding_key", meta.EmbeddingKey)
	}
	for _, r := range records {
		it := &Item{
			ID:         r.ID,
			Kind:       r.Type,
			Scope:      r.Scope,
			Title:      r.Title,
			Body:       r.Body,
			Tags:       r.Tags,
			Lang:       r.Lang,
			CreatedAt:  r.Created,
			UpdatedAt:  r.Updated,
			Source:     r.Source,
			Supersedes: r.Supersedes,
			Caption:    r.Caption,
			OCR:        r.OCR,
			MIME:       r.MIME,
			SHA256:     r.SHA256,
			Importance: 1,
			Status:     "active",
		}
		if r.Type == format.TypeDecision || r.Type == format.TypePreferensi {
			it.Importance = 2
		}
		if err := s.PutItem(it); err != nil {
			return stats, fmt.Errorf("migrasi record %s: %w", r.ID, err)
		}
		stats.Records++
		for k, vec := range vectors[r.ID] {
			if err := s.PutVector(r.ID, "item", k, vec); err == nil {
				stats.Vectors++
			}
		}
	}
	for _, b := range blobs {
		mimeStr := format.MIMEType(b.mime)
		if _, err := s.PutBlob(b.recID, b.recID, mimeStr, "", b.data); err == nil {
			stats.Blobs++
		}
	}
	return stats, nil
}
