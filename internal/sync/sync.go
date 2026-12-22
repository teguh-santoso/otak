// Package sync implements multi-device synchronization using immutable delta
// segments (for zero-conflict folder/Syncthing/Drive sync) and an HTTP Hub
// client (for real-time sync with `otak hub`).
package sync

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"otak/internal/crypto"
	"otak/internal/store"
)

// Stats reports the outcome of a sync cycle.
type Stats struct {
	Pushed    int `json:"pushed"`
	Pulled    int `json:"pulled"`
	Skipped   int `json:"skipped"`
	Conflicts int `json:"conflicts"`
	BlobsUp   int `json:"blobs_up"`
	BlobsDown int `json:"blobs_down"`
}

// SegmentEnvelope wraps a batch of events written into an immutable .otakseg file.
type SegmentEnvelope struct {
	VaultID  string        `json:"vault_id"`
	DeviceID string        `json:"device_id"`
	FromHLC  string        `json:"from_hlc"`
	ToHLC    string        `json:"to_hlc"`
	Events   []store.Event `json:"events"`
}

// SyncFolder synchronizes s with a shared directory (Syncthing, iCloud, Google
// Drive, NAS, or local mount). Each device only writes immutable segment files
// under events/<device_id>/, eliminating filesystem conflict copies completely.
func SyncFolder(s *store.Store, syncDir, passphrase string) (Stats, error) {
	var stats Stats
	meta := s.Meta()
	evRoot := filepath.Join(syncDir, "events")
	blobRoot := filepath.Join(syncDir, "blobs")
	if err := os.MkdirAll(filepath.Join(evRoot, meta.DeviceID), 0o755); err != nil {
		return stats, err
	}
	if err := os.MkdirAll(blobRoot, 0o755); err != nil {
		return stats, err
	}

	// 1. PULL: read immutable segments from all peer devices.
	peerDirs, err := os.ReadDir(evRoot)
	if err != nil {
		return stats, err
	}
	for _, pd := range peerDirs {
		if !pd.IsDir() || pd.Name() == meta.DeviceID {
			continue
		}
		peerPath := filepath.Join(evRoot, pd.Name())
		files, err := os.ReadDir(peerPath)
		if err != nil {
			continue
		}
		var segs []string
		for _, f := range files {
			if !f.IsDir() && strings.HasSuffix(f.Name(), ".otakseg") {
				segs = append(segs, filepath.Join(peerPath, f.Name()))
			}
		}
		sort.Strings(segs)
		for _, segPath := range segs {
			raw, err := os.ReadFile(segPath)
			if err != nil {
				continue
			}
			env, err := decodeSegment(raw, passphrase)
			if err != nil {
				return stats, fmt.Errorf("segmen %s: %w", filepath.Base(segPath), err)
			}
			if env.VaultID != "" && meta.VaultID != "" && env.VaultID != meta.VaultID {
				return stats, fmt.Errorf("vault_id tidak cocok di %s (lokal=%s remote=%s)", filepath.Base(segPath), meta.VaultID, env.VaultID)
			}
			for _, ev := range env.Events {
				res, err := s.ApplyEvent(ev)
				if err != nil {
					return stats, err
				}
				if res.Applied {
					stats.Pulled++
				} else if res.Skipped {
					stats.Skipped++
				}
				if res.Conflict {
					stats.Conflicts++
				}
			}
		}
	}

	// 2. PUSH: emit one immutable segment containing new local events.
	cursorKey := "folder:" + syncDir
	since := s.GetCursor(cursorKey)
	outEvents := s.EventsSince(since, 10000)
	// Push only events authored locally so we don't re-broadcast pulled peer events.
	var localOnly []store.Event
	lastHLC := since
	for _, ev := range outEvents {
		if ev.HLC > lastHLC {
			lastHLC = ev.HLC
		}
		if ev.DeviceID == meta.DeviceID {
			localOnly = append(localOnly, ev)
		}
	}
	if len(localOnly) > 0 {
		env := SegmentEnvelope{
			VaultID:  meta.VaultID,
			DeviceID: meta.DeviceID,
			FromHLC:  localOnly[0].HLC,
			ToHLC:    localOnly[len(localOnly)-1].HLC,
			Events:   localOnly,
		}
		encoded, err := encodeSegment(env, passphrase)
		if err != nil {
			return stats, err
		}
		name := fmt.Sprintf("%s-%s.otakseg", safeFile(env.FromHLC), safeFile(env.ToHLC))
		dest := filepath.Join(evRoot, meta.DeviceID, name)
		tmp := dest + ".tmp"
		if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
			return stats, err
		}
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.Remove(tmp)
			return stats, err
		}
		stats.Pushed = len(localOnly)
	}
	if lastHLC != since {
		_ = s.SetCursor(cursorKey, lastHLC)
	}

	// 3. Sync content-addressed blobs.
	localBlobs := map[string]bool{}
	for _, b := range s.ListBlobs() {
		localBlobs[b.SHA256] = true
		p := filepath.Join(blobRoot, b.SHA256)
		if _, err := os.Stat(p); err == nil {
			continue
		}
		data, info, err := s.ReadBlob(b.SHA256)
		if err != nil {
			continue
		}
		blobRaw, _ := json.Marshal(blobPacket{Info: info, Data: data})
		if passphrase != "" {
			if enc, err := crypto.Encrypt(blobRaw, passphrase); err == nil {
				blobRaw = enc
			}
		}
		if os.WriteFile(p+".tmp", blobRaw, 0o600) == nil {
			if os.Rename(p+".tmp", p) == nil {
				stats.BlobsUp++
			}
		}
	}
	blobEntries, _ := os.ReadDir(blobRoot)
	for _, e := range blobEntries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") || localBlobs[e.Name()] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(blobRoot, e.Name()))
		if err != nil {
			continue
		}
		if crypto.IsEncrypted(raw) {
			raw, err = crypto.Decrypt(raw, passphrase)
			if err != nil {
				continue
			}
		}
		var bp blobPacket
		if json.Unmarshal(raw, &bp) == nil && len(bp.Data) > 0 {
			if _, err := s.PutBlob("", bp.Info.Name, bp.Info.MIME, bp.Info.Caption, bp.Data); err == nil {
				stats.BlobsDown++
			}
		}
	}
	return stats, nil
}

type blobPacket struct {
	Info store.BlobInfo `json:"info"`
	Data []byte         `json:"data"`
}

// SyncHTTP synchronizes s with a running `otak hub` server over HTTPS/HTTP.
func SyncHTTP(ctx context.Context, s *store.Store, hubURL, token, passphrase string) (Stats, error) {
	var stats Stats
	base := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	hc := &http.Client{Timeout: 60 * time.Second}
	meta := s.Meta()
	cursorKey := "hub:" + base

	doReq := func(method, url string, body []byte) (*http.Response, error) {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, url, rd)
		if err != nil {
			return nil, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return hc.Do(req)
	}

	// 1. Check hub vault info.
	infoRes, err := doReq(http.MethodGet, base+"/v1/sync/info", nil)
	if err != nil {
		return stats, fmt.Errorf("hub tidak terjangkau: %w", err)
	}
	defer infoRes.Body.Close()
	if infoRes.StatusCode != http.StatusOK {
		return stats, fmt.Errorf("hub info HTTP %d", infoRes.StatusCode)
	}
	var info struct {
		VaultID string `json:"vault_id"`
		LastHLC string `json:"last_hlc"`
	}
	if err := json.NewDecoder(infoRes.Body).Decode(&info); err != nil {
		return stats, err
	}
	if info.VaultID != "" && meta.VaultID != "" && info.VaultID != meta.VaultID {
		return stats, fmt.Errorf("vault_id tidak cocok (lokal=%s hub=%s)", meta.VaultID, info.VaultID)
	}

	// 2. PULL remote events since cursor.
	pullCursor := s.GetCursor(cursorKey + ":pull")
	for {
		u := fmt.Sprintf("%s/v1/sync/events?since=%s&limit=500", base, pullCursor)
		res, err := doReq(http.MethodGet, u, nil)
		if err != nil {
			return stats, err
		}
		var page struct {
			Events []store.Event `json:"events"`
		}
		decErr := json.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || decErr != nil {
			return stats, fmt.Errorf("pull gagal HTTP %d: %v", res.StatusCode, decErr)
		}
		if len(page.Events) == 0 {
			break
		}
		for _, ev := range page.Events {
			if passphrase != "" && crypto.IsEncrypted(ev.Payload) {
				if plain, err := crypto.Decrypt(ev.Payload, passphrase); err == nil {
					ev.Payload = plain
				}
			}
			ar, err := s.ApplyEvent(ev)
			if err != nil {
				return stats, err
			}
			if ar.Applied {
				stats.Pulled++
			} else if ar.Skipped {
				stats.Skipped++
			}
			if ar.Conflict {
				stats.Conflicts++
			}
			if ev.HLC > pullCursor {
				pullCursor = ev.HLC
			}
		}
		_ = s.SetCursor(cursorKey+":pull", pullCursor)
		if len(page.Events) < 500 {
			break
		}
	}

	// 3. PUSH local events since push cursor.
	pushCursor := s.GetCursor(cursorKey + ":push")
	for {
		evs := s.EventsSince(pushCursor, 250)
		if len(evs) == 0 {
			break
		}
		toSend := make([]store.Event, 0, len(evs))
		newCursor := pushCursor
		for _, ev := range evs {
			if ev.HLC > newCursor {
				newCursor = ev.HLC
			}
			if ev.DeviceID != meta.DeviceID {
				continue
			}
			cp := ev
			if passphrase != "" {
				enc, err := crypto.Encrypt(ev.Payload, passphrase)
				if err != nil {
					return stats, err
				}
				cp.Payload = enc
			}
			toSend = append(toSend, cp)
		}
		if len(toSend) > 0 {
			body, _ := json.Marshal(map[string]any{"vault_id": meta.VaultID, "events": toSend})
			res, err := doReq(http.MethodPost, base+"/v1/sync/events", body)
			if err != nil {
				return stats, err
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return stats, fmt.Errorf("push gagal HTTP %d", res.StatusCode)
			}
			stats.Pushed += len(toSend)
		}
		pushCursor = newCursor
		_ = s.SetCursor(cursorKey+":push", pushCursor)
		if len(evs) < 250 {
			break
		}
	}

	// 4. Sync content-addressed blobs (for binary artifacts & attachments).
	if res, err := doReq(http.MethodGet, base+"/v1/sync/blobs", nil); err == nil && res.StatusCode == http.StatusOK {
		var remoteList struct {
			Blobs []store.BlobInfo `json:"blobs"`
		}
		_ = json.NewDecoder(res.Body).Decode(&remoteList)
		res.Body.Close()
		remoteSet := map[string]bool{}
		for _, rb := range remoteList.Blobs {
			remoteSet[rb.SHA256] = true
		}
		localSet := map[string]bool{}
		for _, lb := range s.ListBlobs() {
			localSet[lb.SHA256] = true
			if remoteSet[lb.SHA256] {
				continue
			}
			data, info, err := s.ReadBlob(lb.SHA256)
			if err != nil {
				continue
			}
			pktBytes, _ := json.Marshal(blobPacket{Info: info, Data: data})
			if putRes, err := doReq(http.MethodPut, base+"/v1/sync/blobs/"+lb.SHA256, pktBytes); err == nil {
				if putRes.StatusCode == http.StatusOK {
					stats.BlobsUp++
				}
				putRes.Body.Close()
			}
		}
		for _, rb := range remoteList.Blobs {
			if localSet[rb.SHA256] {
				continue
			}
			getRes, err := doReq(http.MethodGet, base+"/v1/sync/blobs/"+rb.SHA256, nil)
			if err != nil {
				continue
			}
			var bp blobPacket
			err = json.NewDecoder(getRes.Body).Decode(&bp)
			getRes.Body.Close()
			if err == nil && len(bp.Data) > 0 {
				if _, err := s.PutBlob("", bp.Info.Name, bp.Info.MIME, bp.Info.Caption, bp.Data); err == nil {
					stats.BlobsDown++
				}
			}
		}
	} else if res != nil {
		res.Body.Close()
	}

	return stats, nil
}

func encodeSegment(env SegmentEnvelope, passphrase string) ([]byte, error) {
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if passphrase != "" {
		return crypto.Encrypt(out, passphrase)
	}
	return out, nil
}

func decodeSegment(raw []byte, passphrase string) (SegmentEnvelope, error) {
	var env SegmentEnvelope
	if crypto.IsEncrypted(raw) {
		if passphrase == "" {
			return env, fmt.Errorf("segmen terenkripsi — berikan --passphrase atau OTAK_PASSPHRASE")
		}
		var err error
		raw, err = crypto.Decrypt(raw, passphrase)
		if err != nil {
			return env, err
		}
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return env, err
	}
	defer gr.Close()
	if err := json.NewDecoder(gr).Decode(&env); err != nil {
		return env, err
	}
	return env, nil
}

func safeFile(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}
