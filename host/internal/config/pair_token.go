package config

import (
	"crypto/subtle"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// PairTokenRecord stores the currently active one-time pairing token on disk so
// `mrhost.exe pair` can mint a fresh token while `run-console` (or the service) is running.
type PairTokenRecord struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
	Used      bool   `json:"used"`
}

var pairFileMu sync.Mutex

func PairTokenPath(dataDir string) string {
	return filepath.Join(dataDir, "pair_token.json")
}

// WritePairToken persists a new one-time pairing token atomically.
func WritePairToken(dataDir, token string, expiresAt int64) error {
	pairFileMu.Lock()
	defer pairFileMu.Unlock()

	if err := EnsureDataDir(dataDir); err != nil {
		return err
	}
	rec := PairTokenRecord{
		Token:     token,
		ExpiresAt: expiresAt,
		Used:      false,
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	p := PairTokenPath(dataDir)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ConsumePairToken validates candidate against the stored one-time pairing token.
// If valid and unexpired, it marks the token as used on disk and returns true.
func ConsumePairToken(dataDir, candidate string, nowUnix int64) bool {
	if candidate == "" {
		return false
	}
	pairFileMu.Lock()
	defer pairFileMu.Unlock()

	p := PairTokenPath(dataDir)
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	var rec PairTokenRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return false
	}
	if rec.Used || rec.Token == "" || nowUnix > rec.ExpiresAt {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(rec.Token), []byte(candidate)) != 1 {
		return false
	}
	rec.Used = true
	if out, err := json.MarshalIndent(rec, "", "  "); err == nil {
		tmp := p + ".tmp"
		if os.WriteFile(tmp, out, 0o600) == nil {
			_ = os.Rename(tmp, p)
		}
	}
	return true
}
