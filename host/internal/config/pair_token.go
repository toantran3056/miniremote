package config

import (
	"crypto/subtle"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// PairTokenRecord stores the currently active one-time pairing token on disk so
// `mrhost.exe pair`, localui, or a remote invite can mint a fresh token while Host is running.
type PairTokenRecord struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
	Used      bool   `json:"used"`
	InvitedBy string `json:"invitedBy,omitempty"`
}

var pairFileMu sync.Mutex

func PairTokenPath(dataDir string) string {
	return filepath.Join(dataDir, "pair_token.json")
}

// WritePairToken persists a new one-time pairing token atomically.
func WritePairToken(dataDir, token string, expiresAt int64) error {
	return WritePairTokenWithActor(dataDir, token, expiresAt, "")
}

// WritePairTokenWithActor persists a one-time pairing token along with the inviter label (e.g. device name).
func WritePairTokenWithActor(dataDir, token string, expiresAt int64, invitedBy string) error {
	pairFileMu.Lock()
	defer pairFileMu.Unlock()

	if err := EnsureDataDir(dataDir); err != nil {
		return err
	}
	rec := PairTokenRecord{
		Token:     token,
		ExpiresAt: expiresAt,
		Used:      false,
		InvitedBy: invitedBy,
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
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = ApplyRestrictedACL(p)
	return nil
}

// ConsumePairToken validates candidate against the stored one-time pairing token.
func ConsumePairToken(dataDir, candidate string, nowUnix int64) bool {
	ok, _ := ConsumePairTokenWithActor(dataDir, candidate, nowUnix)
	return ok
}

// ConsumePairTokenWithActor validates candidate, marks it used on disk, and returns (true, invitedBy).
func ConsumePairTokenWithActor(dataDir, candidate string, nowUnix int64) (bool, string) {
	if candidate == "" {
		return false, ""
	}
	pairFileMu.Lock()
	defer pairFileMu.Unlock()

	p := PairTokenPath(dataDir)
	b, err := os.ReadFile(p)
	if err != nil {
		return false, ""
	}
	var rec PairTokenRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return false, ""
	}
	if rec.Used || rec.Token == "" || nowUnix > rec.ExpiresAt {
		return false, ""
	}
	if subtle.ConstantTimeCompare([]byte(rec.Token), []byte(candidate)) != 1 {
		return false, ""
	}
	rec.Used = true
	if out, err := json.MarshalIndent(rec, "", "  "); err == nil {
		tmp := p + ".tmp"
		if os.WriteFile(tmp, out, 0o600) == nil {
			_ = os.Rename(tmp, p)
		}
	}
	return true, rec.InvitedBy
}
