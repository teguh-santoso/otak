package store

import (
	"encoding/json"
	"fmt"
	"time"

	"otak/internal/hlc"
	"otak/internal/markdown"
)

// EventsSince returns events strictly after sinceHLC ordered lexicographically.
func (s *Store) EventsSince(sinceHLC string, limit int) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.Query(`
		SELECT event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at
		FROM events WHERE hlc > ? ORDER BY hlc ASC LIMIT ?`, sinceHLC, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var ev Event
		if rows.Scan(&ev.EventID, &ev.HLC, &ev.DeviceID, &ev.Op, &ev.EntityID, &ev.ParentHLC, &ev.Payload, &ev.CreatedAt) == nil {
			out = append(out, ev)
		}
	}
	return out
}

// ApplyResult summarizes applying a remote sync event.
type ApplyResult struct {
	Applied  bool
	Skipped  bool
	Conflict bool
}

// ApplyEvent applies an incoming remote event idempotently using HLC causal
// ordering. For notes with concurrent offline edits, runs 3-way line merge and
// logs a Conflict record when overlapping lines collide.
func (s *Store) ApplyEvent(ev Event) (ApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return ApplyResult{}, fmt.Errorf("vault dibuka read-only")
	}
	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE event_id = ?`, ev.EventID).Scan(&exists)
	if exists > 0 {
		return ApplyResult{Skipped: true}, nil
	}
	if ts, err := hlc.Parse(ev.HLC); err == nil {
		s.clock.Observe(ts)
	}

	var res ApplyResult
	switch ev.Op {
	case OpItemUpsert:
		var remote Item
		if err := json.Unmarshal(ev.Payload, &remote); err != nil {
			return res, fmt.Errorf("event payload rusak: %w", err)
		}
		if remote.HLC == "" {
			remote.HLC = ev.HLC
		}
		local, hasLocal := s.getItemLocked(remote.ID, true)
		if hasLocal {
			cmp := hlc.CompareString(remote.HLC, local.HLC)
			// Detect concurrent edit: remote's base_hlc != local's hlc and local is active.
			isConcurrent := local.Status != "deleted" && remote.DeviceID != local.DeviceID &&
				ev.ParentHLC != local.HLC && local.BaseHLC != remote.HLC && local.Body != remote.Body
			isTextArtifact := IsArtifactKind(remote.Kind) && remote.SHA256 == ""
			if (IsNoteKind(remote.Kind) || isTextArtifact) && isConcurrent {
				baseBody := s.findRevisionBodyLocked(remote.ID, ev.ParentHLC)
				if baseBody == "" && local.BaseHLC != "" {
					baseBody = s.findRevisionBodyLocked(remote.ID, local.BaseHLC)
				}
				merged := markdown.Merge3Way(baseBody, local.Body, remote.Body)
				remote.Body = merged.Content
				if merged.Conflict {
					res.Conflict = true
					s.recordConflictLocked(local, &remote, "konflik 3-way merge catatan")
				}
				// Ensure the merged result has an HLC strictly newer than both.
				if cmp < 0 {
					remote.HLC = local.HLC
				}
				if err := s.applyUpsertLocked(&remote, ev); err != nil {
					return res, err
				}
				res.Applied = true
				return res, nil
			}
			if cmp < 0 {
				// Local is newer: still record conflict for atoms if concurrent.
				if IsAtomKind(remote.Kind) && isConcurrent {
					res.Conflict = true
					s.recordConflictLocked(local, &remote, "edit atom paralel (versi lokal menang LWW)")
				}
				s.recordEventOnlyLocked(ev)
				return ApplyResult{Skipped: true, Conflict: res.Conflict}, nil
			}
			if IsAtomKind(remote.Kind) && isConcurrent {
				res.Conflict = true
				s.recordConflictLocked(local, &remote, "edit atom paralel (versi remote menang LWW)")
			}
		}
		if err := s.applyUpsertLocked(&remote, ev); err != nil {
			return res, err
		}
		res.Applied = true

	case OpItemDelete:
		var del struct {
			ID       string `json:"id"`
			Reason   string `json:"reason"`
			At       int64  `json:"at"`
			HLC      string `json:"hlc"`
			DeviceID string `json:"device_id"`
		}
		if err := json.Unmarshal(ev.Payload, &del); err != nil {
			return res, err
		}
		delHLC := ev.HLC
		if del.HLC != "" {
			delHLC = del.HLC
		}
		local, hasLocal := s.getItemLocked(del.ID, true)
		if hasLocal && hlc.CompareString(local.HLC, delHLC) > 0 && local.Status != "deleted" {
			// Newer explicit update wins over older tombstone (observed-remove semantics).
			s.recordEventOnlyLocked(ev)
			return ApplyResult{Skipped: true}, nil
		}
		tx, err := s.db.Begin()
		if err != nil {
			return res, err
		}
		defer tx.Rollback()
		now := del.At
		if now == 0 {
			now = time.Now().Unix()
		}
		_, _ = tx.Exec(`UPDATE items SET status='deleted', deleted_at=?, updated_at=?, hlc=? WHERE id=?`, now, now, delHLC, del.ID)
		_, _ = tx.Exec(`DELETE FROM items_fts WHERE item_id = ?`, del.ID)
		_, _ = tx.Exec(`DELETE FROM chunks_fts WHERE item_id = ?`, del.ID)
		_, _ = tx.Exec(`DELETE FROM chunks WHERE item_id = ?`, del.ID)
		_, _ = tx.Exec(`DELETE FROM tags WHERE item_id = ?`, del.ID)
		_, _ = tx.Exec(`DELETE FROM tasks WHERE item_id = ?`, del.ID)
		_, _ = tx.Exec(`DELETE FROM links WHERE src_id = ?`, del.ID)
		_, _ = tx.Exec(`INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at) VALUES(?,?,?,?,?,?,?,?)`,
			ev.EventID, ev.HLC, ev.DeviceID, ev.Op, ev.EntityID, ev.ParentHLC, ev.Payload, ev.CreatedAt)
		if err := tx.Commit(); err != nil {
			return res, err
		}
		res.Applied = true

	case OpHandoff:
		var h Handoff
		if err := json.Unmarshal(ev.Payload, &h); err != nil {
			return res, err
		}
		if err := s.putHandoffLocked(&h, false); err != nil {
			return res, err
		}
		s.recordEventOnlyLocked(ev)
		res.Applied = true

	case OpWorkspaceUpsert:
		var ws Workspace
		if err := json.Unmarshal(ev.Payload, &ws); err != nil {
			return res, err
		}
		if err := s.putWorkspaceLocked(&ws, false); err != nil {
			return res, err
		}
		s.recordEventOnlyLocked(ev)
		res.Applied = true

	default:
		// Forward compatible: store unknown event op without failing.
		s.recordEventOnlyLocked(ev)
		res.Skipped = true
	}
	return res, nil
}

func (s *Store) applyUpsertLocked(it *Item, ev Event) error {
	var parsed markdown.Parsed
	if IsNoteKind(it.Kind) {
		parsed = markdown.Parse(it.Body, it.Title)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.writeItemTx(tx, it, parsed, false); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		ev.EventID, ev.HLC, ev.DeviceID, ev.Op, ev.EntityID, ev.ParentHLC, ev.Payload, ev.CreatedAt)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) recordEventOnlyLocked(ev Event) {
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO events(event_id, hlc, device_id, op, entity_id, parent_hlc, payload, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		ev.EventID, ev.HLC, ev.DeviceID, ev.Op, ev.EntityID, ev.ParentHLC, ev.Payload, ev.CreatedAt)
}

func (s *Store) findRevisionBodyLocked(itemID, targetHLC string) string {
	if targetHLC == "" {
		return ""
	}
	var body string
	_ = s.db.QueryRow(`SELECT body FROM revisions WHERE item_id = ? AND hlc = ? LIMIT 1`, itemID, targetHLC).Scan(&body)
	return body
}

func (s *Store) recordConflictLocked(local, remote *Item, note string) {
	cid := hlc.NewID()
	_, _ = s.db.Exec(`
		INSERT INTO conflicts(id, item_id, title, kind, local_hlc, remote_hlc, remote_device, local_body, remote_body, note, resolved, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,0,?)`,
		cid, local.ID, remote.Title, remote.Kind, local.HLC, remote.HLC, remote.DeviceID,
		local.Body, remote.Body, note, time.Now().Unix())
}

// ListConflicts returns unresolved (or all) multi-device conflicts.
func (s *Store) ListConflicts(includeResolved bool) []Conflict {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := `SELECT id, item_id, title, kind, local_hlc, remote_hlc, remote_device, local_body, remote_body, note, resolved, created_at FROM conflicts`
	if !includeResolved {
		q += ` WHERE resolved = 0`
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Conflict
	for rows.Next() {
		var c Conflict
		var res int
		if rows.Scan(&c.ID, &c.ItemID, &c.Title, &c.Kind, &c.LocalHLC, &c.RemoteHLC, &c.RemoteDevice,
			&c.LocalBody, &c.RemoteBody, &c.Note, &res, &c.CreatedAt) == nil {
			c.Resolved = res != 0
			out = append(out, c)
		}
	}
	return out
}

// ResolveConflict marks a conflict resolved, optionally choosing local or remote body.
func (s *Store) ResolveConflict(conflictID, choice string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Conflict
	err := s.db.QueryRow(`SELECT id, item_id, local_body, remote_body FROM conflicts WHERE id = ?`, conflictID).
		Scan(&c.ID, &c.ItemID, &c.LocalBody, &c.RemoteBody)
	if err != nil {
		return fmt.Errorf("%w: conflict %s", ErrNotFound, conflictID)
	}
	if choice == "local" || choice == "remote" {
		if it, ok := s.getItemLocked(c.ItemID, false); ok {
			if choice == "local" {
				it.Body = c.LocalBody
			} else {
				it.Body = c.RemoteBody
			}
			if err := s.putItemLocked(it, true); err != nil {
				return err
			}
		}
	}
	_, err = s.db.Exec(`UPDATE conflicts SET resolved = 1 WHERE id = ?`, conflictID)
	return err
}

// GetCursor returns the last synced HLC for peer.
func (s *Store) GetCursor(peer string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c string
	_ = s.db.QueryRow(`SELECT last_hlc FROM sync_cursors WHERE peer = ?`, peer).Scan(&c)
	return c
}

// SetCursor persists the last synced HLC for peer.
func (s *Store) SetCursor(peer, lastHLC string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT OR REPLACE INTO sync_cursors(peer, last_hlc, updated_at) VALUES(?,?,?)`,
		peer, lastHLC, time.Now().Unix())
	return err
}
