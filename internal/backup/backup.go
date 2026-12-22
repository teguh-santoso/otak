// Package backup handles online snapshots (.otakbak), verification, atomic
// restore, auto-backup rotation, optional E2EE encryption, and JSONL export/import.
package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"otak/internal/crypto"
	"otak/internal/store"
)

// Manifest describes the contents and integrity hash of an .otakbak bundle.
type Manifest struct {
	Format    string `json:"format"`
	VaultID   string `json:"vault_id"`
	SchemaVer int    `json:"schema_version"`
	DeviceID  string `json:"device_id"`
	CreatedAt int64  `json:"created_at"`
	Notes     int    `json:"notes"`
	Atoms     int    `json:"atoms"`
	Blobs     int    `json:"blobs"`
	Events    int    `json:"events"`
	DBSHA256  string `json:"db_sha256"`
	DBSize    int64  `json:"db_size"`
}

// Create writes an online consistent snapshot of s into destPath.
// If passphrase is non-empty, the entire .otakbak bundle is encrypted with
// Argon2id + XChaCha20-Poly1305.
func Create(s *store.Store, destPath, passphrase string) (Manifest, error) {
	var m Manifest
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return m, err
	}
	tmpDB, err := os.CreateTemp("", "otak-snap-*.otak")
	if err != nil {
		return m, err
	}
	tmpDBPath := tmpDB.Name()
	tmpDB.Close()
	defer os.Remove(tmpDBPath)

	if err := s.BackupTo(tmpDBPath); err != nil {
		return m, fmt.Errorf("snapshot gagal: %w", err)
	}
	dbBytes, err := os.ReadFile(tmpDBPath)
	if err != nil {
		return m, err
	}
	sum := sha256.Sum256(dbBytes)
	st := s.Stats()
	m = Manifest{
		Format:    "otakbak-v1",
		VaultID:   st.Meta.VaultID,
		SchemaVer: st.Meta.SchemaVer,
		DeviceID:  st.Meta.DeviceID,
		CreatedAt: time.Now().Unix(),
		Notes:     st.Notes,
		Atoms:     st.Atoms,
		Blobs:     st.Blobs,
		Events:    st.Events,
		DBSHA256:  hex.EncodeToString(sum[:]),
		DBSize:    int64(len(dbBytes)),
	}
	manBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return m, err
	}

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	writeEntry := func(name string, data []byte) error {
		hdr := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: time.Now()}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := writeEntry("manifest.json", manBytes); err != nil {
		return m, err
	}
	if err := writeEntry("data.otak", dbBytes); err != nil {
		return m, err
	}
	if err := tw.Close(); err != nil {
		return m, err
	}
	if err := gw.Close(); err != nil {
		return m, err
	}

	outBytes := buf.Bytes()
	if passphrase != "" {
		outBytes, err = crypto.Encrypt(outBytes, passphrase)
		if err != nil {
			return m, err
		}
	}

	tmpOut := destPath + ".tmp"
	if err := os.WriteFile(tmpOut, outBytes, 0o600); err != nil {
		return m, err
	}
	if err := os.Rename(tmpOut, destPath); err != nil {
		_ = os.Remove(tmpOut)
		return m, err
	}
	return m, nil
}

// Verify checks an .otakbak bundle (or a raw .otak SQLite file) for integrity.
func Verify(path, passphrase string) (Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	// Allow verifying raw .otak vault directly.
	if strings.HasSuffix(strings.ToLower(path), ".otak") && !crypto.IsEncrypted(raw) {
		s, err := store.Open(path, true)
		if err != nil {
			return Manifest{}, err
		}
		defer s.Close()
		if err := s.Verify(); err != nil {
			return Manifest{}, err
		}
		st := s.Stats()
		return Manifest{
			Format:    "raw-otak",
			VaultID:   st.Meta.VaultID,
			SchemaVer: st.Meta.SchemaVer,
			DeviceID:  st.Meta.DeviceID,
			Notes:     st.Notes,
			Atoms:     st.Atoms,
			Blobs:     st.Blobs,
			Events:    st.Events,
			DBSize:    st.FileSize,
		}, nil
	}
	m, dbBytes, err := unpack(raw, passphrase)
	if err != nil {
		return Manifest{}, err
	}
	if err := verifyDBBytes(dbBytes); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Restore validates a backup and atomically replaces targetPath, saving any
// existing file as targetPath + ".bak.<ts>". When asNewDevice is true, a fresh
// device_id is assigned so the restored machine never collides with the old one.
func Restore(backupPath, targetPath, passphrase string, asNewDevice bool) (Manifest, error) {
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		return Manifest{}, err
	}
	var (
		m       Manifest
		dbBytes []byte
	)
	if strings.HasSuffix(strings.ToLower(backupPath), ".otak") && !crypto.IsEncrypted(raw) {
		dbBytes = raw
		m.Format = "raw-otak"
	} else {
		m, dbBytes, err = unpack(raw, passphrase)
		if err != nil {
			return Manifest{}, err
		}
	}
	if err := verifyDBBytes(dbBytes); err != nil {
		return Manifest{}, err
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return Manifest{}, err
	}
	tmpPath := targetPath + ".restore.tmp"
	if err := os.WriteFile(tmpPath, dbBytes, 0o600); err != nil {
		return Manifest{}, err
	}
	if asNewDevice {
		s, err := store.Open(tmpPath, false)
		if err != nil {
			_ = os.Remove(tmpPath)
			return Manifest{}, err
		}
		if err := s.RotateDeviceID(""); err != nil {
			s.Close()
			_ = os.Remove(tmpPath)
			return Manifest{}, err
		}
		m.DeviceID = s.DeviceID()
		s.Close()
	}
	if _, err := os.Stat(targetPath); err == nil {
		bak := fmt.Sprintf("%s.bak.%s", targetPath, time.Now().UTC().Format("20060102-150405"))
		_ = os.Rename(targetPath, bak)
		_ = os.Remove(targetPath + "-wal")
		_ = os.Remove(targetPath + "-shm")
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return Manifest{}, err
	}
	return m, nil
}

// AutoBackup creates a timestamped snapshot in <vaultDir>/backups and keeps
// at most keepCount newest snapshots.
func AutoBackup(s *store.Store, keepCount int) (string, error) {
	if keepCount <= 0 {
		keepCount = 7
	}
	dir := filepath.Join(filepath.Dir(s.Path()), "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("auto-%s.otakbak", time.Now().UTC().Format("20060102-150405"))
	dest := filepath.Join(dir, name)
	if _, err := Create(s, dest, ""); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err == nil {
		var autos []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "auto-") && strings.HasSuffix(e.Name(), ".otakbak") {
				autos = append(autos, filepath.Join(dir, e.Name()))
			}
		}
		sort.Strings(autos)
		for len(autos) > keepCount {
			_ = os.Remove(autos[0])
			autos = autos[1:]
		}
	}
	return dest, nil
}

// ExportJSONL writes all active items (notes + atoms) as portable JSON Lines.
func ExportJSONL(s *store.Store, w io.Writer) (int, error) {
	items := s.ListItems(store.ListFilter{Limit: 100000, OrderBy: "created"})
	enc := json.NewEncoder(w)
	count := 0
	for _, it := range items {
		if err := enc.Encode(it); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// ImportJSONL merges items from a JSONL stream into s using PutItem.
func ImportJSONL(s *store.Store, r io.Reader) (int, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	count := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var it store.Item
		if err := json.Unmarshal([]byte(line), &it); err != nil {
			return count, fmt.Errorf("baris %d rusak: %w", count+1, err)
		}
		if err := s.PutItem(&it); err != nil {
			return count, fmt.Errorf("item %s: %w", it.ID, err)
		}
		count++
	}
	return count, sc.Err()
}

func unpack(raw []byte, passphrase string) (Manifest, []byte, error) {
	if crypto.IsEncrypted(raw) {
		if passphrase == "" {
			return Manifest{}, nil, fmt.Errorf("backup terenkripsi — berikan --passphrase atau OTAK_PASSPHRASE")
		}
		var err error
		raw, err = crypto.Decrypt(raw, passphrase)
		if err != nil {
			return Manifest{}, nil, err
		}
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("backup gzip rusak: %w", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	var m Manifest
	var dbBytes []byte
	var gotMan bool
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Manifest{}, nil, fmt.Errorf("backup tar rusak: %w", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return Manifest{}, nil, err
		}
		switch hdr.Name {
		case "manifest.json":
			if err := json.Unmarshal(data, &m); err != nil {
				return Manifest{}, nil, fmt.Errorf("manifest rusak: %w", err)
			}
			gotMan = true
		case "data.otak":
			dbBytes = data
		}
	}
	if !gotMan || len(dbBytes) == 0 {
		return Manifest{}, nil, fmt.Errorf("backup tidak lengkap (manifest/data hilang)")
	}
	sum := sha256.Sum256(dbBytes)
	if hexSum := hex.EncodeToString(sum[:]); m.DBSHA256 != "" && hexSum != m.DBSHA256 {
		return Manifest{}, nil, fmt.Errorf("checksum database tidak cocok (got %s want %s)", hexSum, m.DBSHA256)
	}
	return m, dbBytes, nil
}

func verifyDBBytes(dbBytes []byte) error {
	tmp, err := os.CreateTemp("", "otak-verify-*.otak")
	if err != nil {
		return err
	}
	p := tmp.Name()
	defer os.Remove(p)
	if _, err := tmp.Write(dbBytes); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	s, err := store.Open(p, true)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.Verify()
}
