package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nbd-wtf/go-nostr"
	"golang.org/x/crypto/curve25519"
)

// Identity holds a device's cryptographic keys for MiniRemote signaling.
type Identity struct {
	SignPub  ed25519.PublicKey
	SignSec  ed25519.PrivateKey
	BoxPub   [32]byte
	BoxSec   [32]byte
	NostrSec string
	NostrPub string
}

// Generate creates a brand-new random device Identity.
func Generate() (*Identity, error) {
	var signSeed [32]byte
	if _, err := rand.Read(signSeed[:]); err != nil {
		return nil, fmt.Errorf("generate sign seed: %w", err)
	}
	var boxSec [32]byte
	if _, err := rand.Read(boxSec[:]); err != nil {
		return nil, fmt.Errorf("generate box secret: %w", err)
	}
	id, err := FromSeeds(signSeed, boxSec)
	if err != nil {
		return nil, err
	}
	id.NostrSec = nostr.GeneratePrivateKey()
	pub, err := nostr.GetPublicKey(id.NostrSec)
	if err != nil {
		return nil, fmt.Errorf("derive nostr pubkey: %w", err)
	}
	id.NostrPub = pub
	return id, nil
}

// FromSeeds deterministically constructs an Identity from a 32-byte Ed25519 seed
// and a 32-byte X25519 private scalar. Used for persistence and test vectors.
func FromSeeds(signSeed [32]byte, boxSec [32]byte) (*Identity, error) {
	signSec := ed25519.NewKeyFromSeed(signSeed[:])
	signPub := signSec.Public().(ed25519.PublicKey)

	boxPubSlice, err := curve25519.X25519(boxSec[:], curve25519.Basepoint)
	if err != nil {
		return nil, fmt.Errorf("derive x25519 pubkey: %w", err)
	}
	var boxPub [32]byte
	copy(boxPub[:], boxPubSlice)

	return &Identity{
		SignPub: signPub,
		SignSec: signSec,
		BoxPub:  boxPub,
		BoxSec:  boxSec,
	}, nil
}

// SignPubB64 returns the Base64URL (no padding) encoding of SignPub.
func (id *Identity) SignPubB64() string {
	return base64.RawURLEncoding.EncodeToString(id.SignPub)
}

// BoxPubB64 returns the Base64URL (no padding) encoding of BoxPub.
func (id *Identity) BoxPubB64() string {
	return base64.RawURLEncoding.EncodeToString(id.BoxPub[:])
}

// HostID returns the human-readable 9-digit Host ID ("123 456 789") derived from SignPub.
func (id *Identity) HostID() string {
	return HostIDFromPub(id.SignPub)
}

// Topic returns the 32-char lowercase hex signaling topic derived from SignPub.
func (id *Identity) Topic() string {
	return TopicFromPub(id.SignPub)
}

// HostIDFromPub derives the 9-digit formatted Host ID from a 32-byte Ed25519 public key.
func HostIDFromPub(signPub []byte) string {
	sum := sha256.Sum256(signPub)
	num := binary.BigEndian.Uint32(sum[0:4]) % 1_000_000_000
	s := fmt.Sprintf("%09d", num)
	return s[0:3] + " " + s[3:6] + " " + s[6:9]
}

// TopicFromPub derives hex(SHA256("miniremote/v1/" + base64url(signPub)))[0:32].
func TopicFromPub(signPub []byte) string {
	return TopicFromPubB64(base64.RawURLEncoding.EncodeToString(signPub))
}

// TopicFromPubB64 derives the signaling topic from a Base64URL-encoded Ed25519 public key.
func TopicFromPubB64(signPubB64 string) string {
	sum := sha256.Sum256([]byte("miniremote/v1/" + signPubB64))
	return hex.EncodeToString(sum[:16])
}

// DecodePubKey32 decodes a Base64URL-encoded 32-byte public key.
func DecodePubKey32(b64 string) ([32]byte, error) {
	var out [32]byte
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		return out, fmt.Errorf("invalid base64url key: %w", err)
	}
	if len(raw) != 32 {
		return out, fmt.Errorf("invalid key length: got %d, want 32", len(raw))
	}
	copy(out[:], raw)
	return out, nil
}

// PairingCode matches PROTOCOL.md §2.3.
type PairingCode struct {
	V           int    `json:"v"`
	Name        string `json:"name"`
	HostSignPub string `json:"hostSignPub"`
	HostBoxPub  string `json:"hostBoxPub"`
	PairToken   string `json:"pairToken"`
	Exp         int64  `json:"exp"`
}

// EncodePairingCode encodes a PairingCode as "mr1:<base64url(json)>".
func EncodePairingCode(c PairingCode) (string, error) {
	if c.V == 0 {
		c.V = 1
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return "mr1:" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodePairingCode parses a pairing code string (with or without "mr1:" prefix).
func DecodePairingCode(s string) (PairingCode, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "mr1:")
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return PairingCode{}, fmt.Errorf("decode pairing code base64url: %w", err)
	}
	var c PairingCode
	if err := json.Unmarshal(raw, &c); err != nil {
		return PairingCode{}, fmt.Errorf("decode pairing code json: %w", err)
	}
	if c.V != 1 || c.HostSignPub == "" || c.HostBoxPub == "" || c.PairToken == "" {
		return PairingCode{}, errors.New("incomplete pairing code")
	}
	return c, nil
}

// RandomToken16 generates a 16-byte (128-bit) random Base64URL token.
func RandomToken16() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
