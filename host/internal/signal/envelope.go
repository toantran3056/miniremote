package signal

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/crypto/nacl/box"

	"miniremote/host/internal/identity"
)

const (
	ProtocolVersion = 1
	DefaultMaxSkew  = 120 * time.Second
	DefaultReplayTT = 10 * time.Minute
)

var (
	ErrBadVersion   = errors.New("unsupported envelope version")
	ErrWrongTarget  = errors.New("envelope target mismatch")
	ErrExpired      = errors.New("envelope timestamp outside allowed window")
	ErrBadSignature = errors.New("invalid envelope signature")
	ErrReplay       = errors.New("replayed envelope id")
	ErrUntrusted    = errors.New("sender not in allowlist")
	ErrDecrypt      = errors.New("failed to decrypt envelope box")
)

// Envelope is the outer signed + encrypted signaling container shared by Nostr and MQTT.
type Envelope struct {
	V       int    `json:"v"`
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Ts      int64  `json:"ts"`
	Nonce   string `json:"nonce"`
	Box     string `json:"box"`
	Sig     string `json:"sig"`
	FromBox string `json:"fromBox,omitempty"`
}

// CanonicalString returns the exact UTF-8 string signed by Ed25519:
// v|id|from|to|ts|nonce|box
func (e *Envelope) CanonicalString() string {
	return fmt.Sprintf("%d|%s|%s|%s|%d|%s|%s", e.V, e.ID, e.From, e.To, e.Ts, e.Nonce, e.Box)
}

// SealOptions allows overriding random/time fields for deterministic test vectors
// or attaching FromBox for initial pairing messages.
type SealOptions struct {
	ID             string
	Nonce          *[24]byte
	Timestamp      int64
	IncludeFromBox bool
}

// SealEnvelope encrypts plaintext with NaCl box and signs the envelope with Ed25519.
func SealEnvelope(
	sender *identity.Identity,
	recipientSignPubB64 string,
	recipientBoxPub [32]byte,
	plaintext []byte,
	opts *SealOptions,
) (*Envelope, error) {
	var idStr string
	var nonce [24]byte
	var ts int64
	var includeFromBox bool

	if opts != nil {
		idStr = opts.ID
		ts = opts.Timestamp
		includeFromBox = opts.IncludeFromBox
		if opts.Nonce != nil {
			nonce = *opts.Nonce
		}
	}

	if idStr == "" {
		var rawID [16]byte
		if _, err := rand.Read(rawID[:]); err != nil {
			return nil, fmt.Errorf("generate envelope id: %w", err)
		}
		idStr = base64.RawURLEncoding.EncodeToString(rawID[:])
	}
	if opts == nil || opts.Nonce == nil {
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, fmt.Errorf("generate nonce: %w", err)
		}
	}
	if ts == 0 {
		ts = time.Now().Unix()
	}

	sealed := box.Seal(nil, plaintext, &nonce, &recipientBoxPub, &sender.BoxSec)

	env := &Envelope{
		V:     ProtocolVersion,
		ID:    idStr,
		From:  sender.SignPubB64(),
		To:    recipientSignPubB64,
		Ts:    ts,
		Nonce: base64.RawURLEncoding.EncodeToString(nonce[:]),
		Box:   base64.RawURLEncoding.EncodeToString(sealed),
	}
	if includeFromBox {
		env.FromBox = sender.BoxPubB64()
	}

	sig := ed25519.Sign(sender.SignSec, []byte(env.CanonicalString()))
	env.Sig = base64.RawURLEncoding.EncodeToString(sig)
	return env, nil
}

// ReplayCache tracks recently seen message IDs to reject replays.
type ReplayCache struct {
	mu   sync.Mutex
	ttl  time.Duration
	seen map[string]time.Time
}

// NewReplayCache creates a replay cache with the given TTL (defaults to 10 minutes).
func NewReplayCache(ttl time.Duration) *ReplayCache {
	if ttl <= 0 {
		ttl = DefaultReplayTT
	}
	return &ReplayCache{
		ttl:  ttl,
		seen: make(map[string]time.Time),
	}
}

// CheckAndAdd returns true if id was already seen within TTL; otherwise records it and returns false.
func (rc *ReplayCache) CheckAndAdd(id string, now time.Time) bool {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	for k, exp := range rc.seen {
		if now.After(exp) {
			delete(rc.seen, k)
		}
	}
	if _, exists := rc.seen[id]; exists {
		return true
	}
	rc.seen[id] = now.Add(rc.ttl)
	return false
}

// Verifier validates and decrypts incoming signaling envelopes.
type Verifier struct {
	Self               *identity.Identity
	Replay             *ReplayCache
	Now                func() time.Time
	MaxClockSkew       time.Duration
	LookupPeerBoxPub   func(senderSignPubB64 string) ([32]byte, bool)
	AllowUnpairedTypes map[string]bool
}

// NewVerifier creates a Verifier with secure defaults.
func NewVerifier(self *identity.Identity, lookup func(string) ([32]byte, bool)) *Verifier {
	return &Verifier{
		Self:             self,
		Replay:           NewReplayCache(DefaultReplayTT),
		Now:              time.Now,
		MaxClockSkew:     DefaultMaxSkew,
		LookupPeerBoxPub: lookup,
		AllowUnpairedTypes: map[string]bool{
			"pair":    true,
			"pwauth":  true,
			"pwproof": true,
		},
	}
}

type unpairedHeader struct {
	Type       string `json:"type"`
	CtrlBoxPub string `json:"ctrlBoxPub"`
}

// Open verifies version, target, timestamp window, Ed25519 signature, replay cache,
// allowlist, and decrypts the NaCl box payload.
func (v *Verifier) Open(env *Envelope) (plaintext []byte, trusted bool, err error) {
	if env == nil || env.V != ProtocolVersion {
		return nil, false, ErrBadVersion
	}
	if env.To != v.Self.SignPubB64() {
		return nil, false, ErrWrongTarget
	}

	nowFn := v.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	maxSkew := v.MaxClockSkew
	if maxSkew <= 0 {
		maxSkew = DefaultMaxSkew
	}
	diff := now.Sub(time.Unix(env.Ts, 0))
	if diff < 0 {
		diff = -diff
	}
	if diff > maxSkew {
		return nil, false, ErrExpired
	}

	senderPubBytes, err := identity.DecodePubKey32(env.From)
	if err != nil {
		return nil, false, ErrBadSignature
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(env.Sig)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return nil, false, ErrBadSignature
	}
	if !ed25519.Verify(ed25519.PublicKey(senderPubBytes[:]), []byte(env.CanonicalString()), sigBytes) {
		return nil, false, ErrBadSignature
	}

	if v.Replay != nil && v.Replay.CheckAndAdd(env.ID, now) {
		return nil, false, ErrReplay
	}

	nonceSlice, err := base64.RawURLEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonceSlice) != 24 {
		return nil, false, ErrDecrypt
	}
	var nonce [24]byte
	copy(nonce[:], nonceSlice)

	cipherBytes, err := base64.RawURLEncoding.DecodeString(env.Box)
	if err != nil {
		return nil, false, ErrDecrypt
	}

	var senderBoxPub [32]byte
	if v.LookupPeerBoxPub != nil {
		senderBoxPub, trusted = v.LookupPeerBoxPub(env.From)
	}

	if !trusted {
		if env.FromBox == "" {
			return nil, false, ErrUntrusted
		}
		fb, err := identity.DecodePubKey32(env.FromBox)
		if err != nil {
			return nil, false, ErrUntrusted
		}
		senderBoxPub = fb
	}

	plain, ok := box.Open(nil, cipherBytes, &nonce, &senderBoxPub, &v.Self.BoxSec)
	if !ok {
		return nil, false, ErrDecrypt
	}

	if !trusted {
		var hdr unpairedHeader
		if err := json.Unmarshal(plain, &hdr); err != nil {
			return nil, false, ErrUntrusted
		}
		if !v.AllowUnpairedTypes[hdr.Type] || hdr.CtrlBoxPub != env.FromBox {
			return nil, false, ErrUntrusted
		}
	}

	return plain, trusted, nil
}
