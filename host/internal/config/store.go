package config

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/nbd-wtf/go-nostr"

	"miniremote/host/internal/identity"
)

type persistedIdentity struct {
	Version     int    `json:"version"`
	SignSeedHex string `json:"signSeedHex"`
	BoxSecHex   string `json:"boxSecHex"`
	NostrSecHex string `json:"nostrSecHex"`
	CreatedAt   int64  `json:"createdAt"`
}

// LoadOrCreateIdentity loads identity.json from dir or generates and persists a new Identity.
// Note: Plain JSON storage in Phase 2; DPAPI protection will be added in Phase 6.
func LoadOrCreateIdentity(dir string) (*identity.Identity, bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("mkdir %s: %w", dir, err)
	}
	p := IdentityPath(dir)
	raw, err := os.ReadFile(p)
	if err == nil {
		var pi persistedIdentity
		if err := json.Unmarshal(raw, &pi); err != nil {
			return nil, false, fmt.Errorf("parse %s: %w", p, err)
		}
		signSeed, err := hex.DecodeString(pi.SignSeedHex)
		if err != nil || len(signSeed) != 32 {
			return nil, false, errors.New("invalid signSeedHex in identity.json")
		}
		boxSec, err := hex.DecodeString(pi.BoxSecHex)
		if err != nil || len(boxSec) != 32 {
			return nil, false, errors.New("invalid boxSecHex in identity.json")
		}
		var s32, b32 [32]byte
		copy(s32[:], signSeed)
		copy(b32[:], boxSec)
		id, err := identity.FromSeeds(s32, b32)
		if err != nil {
			return nil, false, err
		}
		if pi.NostrSecHex != "" {
			id.NostrSec = pi.NostrSecHex
		} else {
			id.NostrSec = nostr.GeneratePrivateKey()
		}
		if pub, err := nostr.GetPublicKey(id.NostrSec); err == nil {
			id.NostrPub = pub
		}
		return id, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("read %s: %w", p, err)
	}

	id, err := identity.Generate()
	if err != nil {
		return nil, false, err
	}
	pi := persistedIdentity{
		Version:     1,
		SignSeedHex: hex.EncodeToString(id.SignSec.Seed()),
		BoxSecHex:   hex.EncodeToString(id.BoxSec[:]),
		NostrSecHex: id.NostrSec,
		CreatedAt:   time.Now().Unix(),
	}
	out, err := json.MarshalIndent(pi, "", "  ")
	if err != nil {
		return nil, false, err
	}
	if err := os.WriteFile(p, out, 0o600); err != nil {
		return nil, false, fmt.Errorf("write %s: %w", p, err)
	}
	return id, true, nil
}

// TrustedPeer represents a paired Controller stored on the Host.
type TrustedPeer struct {
	SignPub    string `json:"signPub"`
	BoxPub     string `json:"boxPub"`
	DeviceName string `json:"deviceName"`
	PairedAt   int64  `json:"pairedAt"`
}

// TrustedStore manages the persistent allowlist in trusted.json.
type TrustedStore struct {
	mu    sync.RWMutex
	path  string
	peers map[string]TrustedPeer
}

// LoadTrustedStore opens or initializes trusted.json in dir.
func LoadTrustedStore(dir string) (*TrustedStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	ts := &TrustedStore{
		path:  TrustedPath(dir),
		peers: make(map[string]TrustedPeer),
	}
	raw, err := os.ReadFile(ts.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ts, nil
		}
		return nil, fmt.Errorf("read %s: %w", ts.path, err)
	}
	var list []TrustedPeer
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ts.path, err)
	}
	for _, p := range list {
		if p.SignPub != "" && p.BoxPub != "" {
			ts.peers[p.SignPub] = p
		}
	}
	return ts, nil
}

func (ts *TrustedStore) Lookup(signPub string) ([32]byte, bool) {
	ts.mu.RLock()
	p, ok := ts.peers[signPub]
	ts.mu.RUnlock()
	if !ok {
		return [32]byte{}, false
	}
	k, err := identity.DecodePubKey32(p.BoxPub)
	if err != nil {
		return [32]byte{}, false
	}
	return k, true
}

func (ts *TrustedStore) Add(peer TrustedPeer) error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if peer.PairedAt == 0 {
		peer.PairedAt = time.Now().Unix()
	}
	ts.peers[peer.SignPub] = peer
	return ts.saveLocked()
}

func (ts *TrustedStore) Remove(signPub string) error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	delete(ts.peers, signPub)
	return ts.saveLocked()
}

func (ts *TrustedStore) List() []TrustedPeer {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	out := make([]TrustedPeer, 0, len(ts.peers))
	for _, p := range ts.peers {
		out = append(out, p)
	}
	return out
}

func (ts *TrustedStore) saveLocked() error {
	list := make([]TrustedPeer, 0, len(ts.peers))
	for _, p := range ts.peers {
		list = append(list, p)
	}
	out, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ts.path, out, 0o600)
}
