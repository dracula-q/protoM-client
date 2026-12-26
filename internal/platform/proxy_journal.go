package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	proxyJournalVersion  = 1
	proxyJournalFilename = "proxy-recovery.json"
	proxyLockFilename    = "proxy-recovery.lock"
)

var errJournalNotFound = errors.New("platform: proxy recovery journal not found")

// ProxyJournal records original and applied proxy state atomically on disk so
// crashes never strand the OS pointing at a dead local proxy.
type ProxyJournal struct {
	Version            int                   `json:"version"`
	OwnerID            string                `json:"owner_id"`
	CreatedAt          time.Time             `json:"created_at"`
	Original           ProxyState            `json:"original"`
	Applied            ProxyState            `json:"applied"`
	MechanismOriginals map[string]ProxyState `json:"mechanism_originals,omitempty"`
	MechanismApplied   map[string]ProxyState `json:"mechanism_applied,omitempty"`
}

func proxyJournalPath(stateDir string) string {
	return filepath.Join(stateDir, proxyJournalFilename)
}

func proxyLockPath(stateDir string) string {
	return filepath.Join(stateDir, proxyLockFilename)
}

func writeProxyJournal(path string, j *ProxyJournal) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".proxy-recovery-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func readProxyJournal(path string) (*ProxyJournal, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errJournalNotFound
		}
		return nil, err
	}
	var j ProxyJournal
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("platform: corrupt proxy recovery journal %s: %w", path, err)
	}
	if j.Version != proxyJournalVersion || j.OwnerID == "" {
		return nil, fmt.Errorf("platform: invalid proxy recovery journal %s", path)
	}
	j.Original = j.Original.Normalize()
	j.Applied = j.Applied.Normalize()
	if len(j.MechanismOriginals) > 0 {
		norm := make(map[string]ProxyState, len(j.MechanismOriginals))
		for k, v := range j.MechanismOriginals {
			norm[k] = v.Normalize()
		}
		j.MechanismOriginals = norm
	}
	if len(j.MechanismApplied) > 0 {
		norm := make(map[string]ProxyState, len(j.MechanismApplied))
		for k, v := range j.MechanismApplied {
			norm[k] = v.Normalize()
		}
		j.MechanismApplied = norm
	}
	return &j, nil
}

func removeProxyJournal(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
