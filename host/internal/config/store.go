package config

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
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

func decodePersistedIdentity(raw []byte) (*identity.Identity, error) {
	var pi persistedIdentity
	if err := json.Unmarshal(raw, &pi); err != nil {
		return nil, fmt.Errorf("parse persisted identity: %w", err)
	}
	signSeed, err := hex.DecodeString(pi.SignSeedHex)
	if err != nil || len(signSeed) != 32 {
		return nil, errors.New("invalid signSeedHex in identity")
	}
	boxSec, err := hex.DecodeString(pi.BoxSecHex)
	if err != nil || len(boxSec) != 32 {
		return nil, errors.New("invalid boxSecHex in identity")
	}
	var s32, b32 [32]byte
	copy(s32[:], signSeed)
	copy(b32[:], boxSec)
	id, err := identity.FromSeeds(s32, b32)
	if err != nil {
		return nil, err
	}
	if pi.NostrSecHex != "" {
		id.NostrSec = pi.NostrSecHex
	} else {
		id.NostrSec = nostr.GeneratePrivateKey()
	}
	if pub, err := nostr.GetPublicKey(id.NostrSec); err == nil {
		id.NostrPub = pub
	}
	return id, nil
}

func saveIdentityDPAPI(dpapiPath string, id *identity.Identity) error {
	pi := persistedIdentity{
		Version:     1,
		SignSeedHex: hex.EncodeToString(id.SignSec.Seed()),
		BoxSecHex:   hex.EncodeToString(id.BoxSec[:]),
		NostrSecHex: id.NostrSec,
		CreatedAt:   time.Now().Unix(),
	}
	plain, err := json.Marshal(pi)
	if err != nil {
		return err
	}
	enc, err := ProtectMachine(plain)
	if err != nil {
		return err
	}
	tmp := dpapiPath + ".tmp"
	if err := os.WriteFile(tmp, enc, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dpapiPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = ApplyRestrictedACL(dpapiPath)
	return nil
}

// LoadOrCreateIdentity loads DPAPI-protected identity.dpapi from dir.
// If a legacy plaintext identity.json exists, it is automatically migrated to identity.dpapi
// with restricted ACLs and the legacy plaintext file is removed.
func LoadOrCreateIdentity(dir string) (*identity.Identity, bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("mkdir %s: %w", dir, err)
	}
	dpapiPath := IdentityDPAPIPath(dir)
	legacyPath := IdentityPath(dir)

	// 1. Prefer DPAPI-protected identity file
	if enc, err := os.ReadFile(dpapiPath); err == nil {
		plain, err := UnprotectMachine(enc)
		if err != nil {
			return nil, false, fmt.Errorf("unprotect %s: %w", dpapiPath, err)
		}
		id, err := decodePersistedIdentity(plain)
		if err != nil {
			return nil, false, err
		}
		// Clean up any leftover legacy plaintext file
		_ = os.Remove(legacyPath)
		return id, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("read %s: %w", dpapiPath, err)
	}

	// 2. Migrate legacy plaintext identity.json -> identity.dpapi
	if raw, err := os.ReadFile(legacyPath); err == nil {
		id, err := decodePersistedIdentity(raw)
		if err != nil {
			return nil, false, err
		}
		if err := saveIdentityDPAPI(dpapiPath, id); err != nil {
			return nil, false, fmt.Errorf("migrate identity to DPAPI: %w", err)
		}
		_ = os.Remove(legacyPath)
		return id, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("read %s: %w", legacyPath, err)
	}

	// 3. Generate fresh identity and protect with DPAPI
	id, err := identity.Generate()
	if err != nil {
		return nil, false, err
	}
	if err := saveIdentityDPAPI(dpapiPath, id); err != nil {
		return nil, false, fmt.Errorf("write %s: %w", dpapiPath, err)
	}
	return id, true, nil
}

// TrustedPeer represents a paired Controller stored on the Host.
type TrustedPeer struct {
	SignPub         string `json:"signPub"`
	BoxPub          string `json:"boxPub"`
	DeviceName      string `json:"deviceName"`
	PairedAt        int64  `json:"pairedAt"`
	LastConnectedAt int64  `json:"lastConnectedAt,omitempty"`
	LastIP          string `json:"lastIp,omitempty"`
	InvitedBy       string `json:"invitedBy,omitempty"`
}

// StaleThresholdSec is 90 days in seconds.
const StaleThresholdSec = 90 * 24 * 60 * 60

// IsStale reports whether this trusted device has not connected for more than 90 days.
func (p TrustedPeer) IsStale(nowUnix int64) bool {
	ref := p.LastConnectedAt
	if ref == 0 {
		ref = p.PairedAt
	}
	return ref > 0 && (nowUnix-ref) > StaleThresholdSec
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

func (ts *TrustedStore) GetName(signPub string) string {
	ts.mu.RLock()
	p, ok := ts.peers[signPub]
	ts.mu.RUnlock()
	if ok && p.DeviceName != "" {
		return p.DeviceName
	}
	if len(signPub) > 10 {
		return signPub[:10] + "..."
	}
	return signPub
}

func (ts *TrustedStore) List() []TrustedPeer {
	ts.mu.RLock()
	list := make([]TrustedPeer, 0, len(ts.peers))
	for _, p := range ts.peers {
		list = append(list, p)
	}
	ts.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool {
		return list[i].PairedAt > list[j].PairedAt
	})
	return list
}

func (ts *TrustedStore) Add(peer TrustedPeer) error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if existing, ok := ts.peers[peer.SignPub]; ok {
		if peer.PairedAt == 0 {
			peer.PairedAt = existing.PairedAt
		}
		if peer.LastConnectedAt == 0 {
			peer.LastConnectedAt = existing.LastConnectedAt
		}
		if peer.InvitedBy == "" {
			peer.InvitedBy = existing.InvitedBy
		}
	}
	if peer.PairedAt == 0 {
		peer.PairedAt = time.Now().Unix()
	}
	ts.peers[peer.SignPub] = peer
	return ts.saveLocked()
}

func (ts *TrustedStore) TouchConnected(signPub string) {
	ts.TouchConnectedWithIP(signPub, "")
}

func (ts *TrustedStore) TouchConnectedWithIP(signPub, remoteIP string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	p, ok := ts.peers[signPub]
	if !ok {
		return
	}
	p.LastConnectedAt = time.Now().Unix()
	if remoteIP != "" {
		p.LastIP = remoteIP
	}
	ts.peers[signPub] = p
	_ = ts.saveLocked()
}

// RotatePeer atomically replaces oldSignPub with newSignPub and newBoxPub while
// preserving device metadata (used for seamless Controller upgrade to non-extractable keys).
func (ts *TrustedStore) RotatePeer(oldSignPub, newSignPub, newBoxPub string) (string, error) {
	if _, err := identity.DecodePubKey32(newSignPub); err != nil {
		return "", fmt.Errorf("invalid newSignPub: %w", err)
	}
	if _, err := identity.DecodePubKey32(newBoxPub); err != nil {
		return "", fmt.Errorf("invalid newBoxPub: %w", err)
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	p, ok := ts.peers[oldSignPub]
	if !ok {
		return "", errors.New("peer not found")
	}
	p.SignPub = newSignPub
	p.BoxPub = newBoxPub
	delete(ts.peers, oldSignPub)
	ts.peers[newSignPub] = p
	if err := ts.saveLocked(); err != nil {
		return "", err
	}
	return p.DeviceName, nil
}

func (ts *TrustedStore) Revoke(signPub string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if _, ok := ts.peers[signPub]; !ok {
		return false
	}
	delete(ts.peers, signPub)
	_ = ts.saveLocked()
	return true
}

func (ts *TrustedStore) Rename(signPub, newName string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	p, ok := ts.peers[signPub]
	if !ok {
		return false
	}
	p.DeviceName = newName
	ts.peers[signPub] = p
	_ = ts.saveLocked()
	return true
}

func (ts *TrustedStore) saveLocked() error {
	list := make([]TrustedPeer, 0, len(ts.peers))
	for _, p := range ts.peers {
		list = append(list, p)
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := ts.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, ts.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = ApplyRestrictedACL(ts.path)
	return nil
}
