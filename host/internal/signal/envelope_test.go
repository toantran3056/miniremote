package signal

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"miniremote/host/internal/identity"
)

var generateVectors = flag.Bool("generate", false, "regenerate protocol/testvectors/envelope_v1.json")

type actorVector struct {
	SignSeedHex string `json:"signSeedHex"`
	BoxSecHex   string `json:"boxSecHex"`
	SignPubB64  string `json:"signPubB64"`
	BoxPubB64   string `json:"boxPubB64"`
	HostID      string `json:"hostId"`
	Topic       string `json:"topic"`
}

type vectorFile struct {
	Version          int         `json:"version"`
	NowUnix          int64       `json:"nowUnix"`
	Host             actorVector `json:"host"`
	Controller       actorVector `json:"controller"`
	Stranger         actorVector `json:"stranger"`
	ValidPingPlain   string      `json:"validPingPlain"`
	ValidPingID      string      `json:"validPingId"`
	ValidPingNonce   string      `json:"validPingNonceHex"`
	ValidPingEnv     *Envelope   `json:"validPingEnvelope"`
	ValidPairPlain   string      `json:"validPairPlain"`
	ValidPairEnv     *Envelope   `json:"validPairEnvelope"`
	ExpiredEnv       *Envelope   `json:"expiredEnvelope"`
	FutureEnv        *Envelope   `json:"futureEnvelope"`
	BadSigEnv        *Envelope   `json:"badSigEnvelope"`
	UntrustedPingEnv *Envelope   `json:"untrustedPingEnvelope"`
}

func makeSeed(b byte) [32]byte {
	var out [32]byte
	for i := range out {
		out[i] = b + byte(i)
	}
	return out
}

func decode32Hex(t *testing.T, s string) [32]byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		t.Fatalf("bad 32-byte hex %q: %v", s, err)
	}
	var out [32]byte
	copy(out[:], b)
	return out
}

func decode24Hex(t *testing.T, s string) [24]byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 24 {
		t.Fatalf("bad 24-byte hex %q: %v", s, err)
	}
	var out [24]byte
	copy(out[:], b)
	return out
}

func toActor(signSeed, boxSec [32]byte, id *identity.Identity) actorVector {
	return actorVector{
		SignSeedHex: hex.EncodeToString(signSeed[:]),
		BoxSecHex:   hex.EncodeToString(boxSec[:]),
		SignPubB64:  id.SignPubB64(),
		BoxPubB64:   id.BoxPubB64(),
		HostID:      id.HostID(),
		Topic:       id.Topic(),
	}
}

func vectorPath() string {
	return filepath.Join("..", "..", "..", "protocol", "testvectors", "envelope_v1.json")
}

func writeVectors(t *testing.T) {
	t.Helper()
	hostSignSeed, hostBoxSec := makeSeed(0x10), makeSeed(0x20)
	ctrlSignSeed, ctrlBoxSec := makeSeed(0x30), makeSeed(0x40)
	strSignSeed, strBoxSec := makeSeed(0x50), makeSeed(0x60)

	hostID, err := identity.FromSeeds(hostSignSeed, hostBoxSec)
	if err != nil {
		t.Fatal(err)
	}
	ctrlID, err := identity.FromSeeds(ctrlSignSeed, ctrlBoxSec)
	if err != nil {
		t.Fatal(err)
	}
	strID, err := identity.FromSeeds(strSignSeed, strBoxSec)
	if err != nil {
		t.Fatal(err)
	}

	nowUnix := int64(1732860000)

	var nonce1, nonce2, nonce3, nonce4, nonce5 [24]byte
	for i := 0; i < 24; i++ {
		nonce1[i] = byte(0xA0 + i)
		nonce2[i] = byte(0xB0 + i)
		nonce3[i] = byte(0xC0 + i)
		nonce4[i] = byte(0xD0 + i)
		nonce5[i] = byte(0xE0 + i)
	}

	pingPlain := `{"type":"ping","sentAt":1732860000123}`
	pingID := base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef"))
	validPing, err := SealEnvelope(ctrlID, hostID.SignPubB64(), hostID.BoxPub, []byte(pingPlain), &SealOptions{
		ID:        pingID,
		Nonce:     &nonce1,
		Timestamp: nowUnix,
	})
	if err != nil {
		t.Fatal(err)
	}

	pairPlain := fmt.Sprintf(`{"type":"pair","pairToken":"tok1234567890abc","deviceName":"Pixel 8","ctrlBoxPub":"%s"}`, ctrlID.BoxPubB64())
	validPair, err := SealEnvelope(ctrlID, hostID.SignPubB64(), hostID.BoxPub, []byte(pairPlain), &SealOptions{
		ID:             base64.RawURLEncoding.EncodeToString([]byte("pair_msg_id_0001")),
		Nonce:          &nonce2,
		Timestamp:      nowUnix,
		IncludeFromBox: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	expiredEnv, err := SealEnvelope(ctrlID, hostID.SignPubB64(), hostID.BoxPub, []byte(pingPlain), &SealOptions{
		ID:        base64.RawURLEncoding.EncodeToString([]byte("expired_id_00001")),
		Nonce:     &nonce3,
		Timestamp: nowUnix - 121,
	})
	if err != nil {
		t.Fatal(err)
	}

	futureEnv, err := SealEnvelope(ctrlID, hostID.SignPubB64(), hostID.BoxPub, []byte(pingPlain), &SealOptions{
		ID:        base64.RawURLEncoding.EncodeToString([]byte("future_id_000001")),
		Nonce:     &nonce4,
		Timestamp: nowUnix + 121,
	})
	if err != nil {
		t.Fatal(err)
	}

	badSigCopy := *validPing
	badSigCopy.ID = base64.RawURLEncoding.EncodeToString([]byte("badsig_id_000001"))
	badSigCopy.Ts = nowUnix + 1

	untrustedPing, err := SealEnvelope(strID, hostID.SignPubB64(), hostID.BoxPub, []byte(pingPlain), &SealOptions{
		ID:             base64.RawURLEncoding.EncodeToString([]byte("untrust_id_00001")),
		Nonce:          &nonce5,
		Timestamp:      nowUnix,
		IncludeFromBox: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	vf := vectorFile{
		Version:          1,
		NowUnix:          nowUnix,
		Host:             toActor(hostSignSeed, hostBoxSec, hostID),
		Controller:       toActor(ctrlSignSeed, ctrlBoxSec, ctrlID),
		Stranger:         toActor(strSignSeed, strBoxSec, strID),
		ValidPingPlain:   pingPlain,
		ValidPingID:      pingID,
		ValidPingNonce:   hex.EncodeToString(nonce1[:]),
		ValidPingEnv:     validPing,
		ValidPairPlain:   pairPlain,
		ValidPairEnv:     validPair,
		ExpiredEnv:       expiredEnv,
		FutureEnv:        futureEnv,
		BadSigEnv:        &badSigCopy,
		UntrustedPingEnv: untrustedPing,
	}

	raw, err := json.MarshalIndent(vf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(vectorPath(), raw, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestEnvelopeCrossVectors(t *testing.T) {
	if *generateVectors {
		writeVectors(t)
	}

	raw, err := os.ReadFile(vectorPath())
	if err != nil {
		t.Fatalf("read test vector: %v", err)
	}
	var vf vectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("parse test vector: %v", err)
	}

	hostID, err := identity.FromSeeds(decode32Hex(t, vf.Host.SignSeedHex), decode32Hex(t, vf.Host.BoxSecHex))
	if err != nil {
		t.Fatal(err)
	}
	ctrlID, err := identity.FromSeeds(decode32Hex(t, vf.Controller.SignSeedHex), decode32Hex(t, vf.Controller.BoxSecHex))
	if err != nil {
		t.Fatal(err)
	}

	// Verify deterministic identity derivation
	if hostID.SignPubB64() != vf.Host.SignPubB64 || hostID.BoxPubB64() != vf.Host.BoxPubB64 {
		t.Fatalf("host key derivation mismatch")
	}
	if hostID.HostID() != vf.Host.HostID || hostID.Topic() != vf.Host.Topic {
		t.Fatalf("host id/topic mismatch: got (%s, %s), want (%s, %s)", hostID.HostID(), hostID.Topic(), vf.Host.HostID, vf.Host.Topic)
	}

	// Verify deterministic SealEnvelope matches vector byte-for-byte
	nonce := decode24Hex(t, vf.ValidPingNonce)
	reSealed, err := SealEnvelope(ctrlID, hostID.SignPubB64(), hostID.BoxPub, []byte(vf.ValidPingPlain), &SealOptions{
		ID:        vf.ValidPingID,
		Nonce:     &nonce,
		Timestamp: vf.NowUnix,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reSealed.Box != vf.ValidPingEnv.Box || reSealed.Sig != vf.ValidPingEnv.Sig {
		t.Fatalf("deterministic seal mismatch")
	}

	trustedMap := map[string][32]byte{
		ctrlID.SignPubB64(): ctrlID.BoxPub,
	}
	verifier := NewVerifier(hostID, func(pub string) ([32]byte, bool) {
		k, ok := trustedMap[pub]
		return k, ok
	})
	verifier.Now = func() time.Time { return time.Unix(vf.NowUnix, 0) }

	// 1. Valid trusted ping
	plain, trusted, err := verifier.Open(vf.ValidPingEnv)
	if err != nil {
		t.Fatalf("open valid ping failed: %v", err)
	}
	if !trusted || string(plain) != vf.ValidPingPlain {
		t.Fatalf("unexpected ping result: trusted=%v plain=%q", trusted, string(plain))
	}

	// 2. Replay of same envelope must fail
	if _, _, err := verifier.Open(vf.ValidPingEnv); !errors.Is(err, ErrReplay) {
		t.Fatalf("expected ErrReplay, got %v", err)
	}

	// 3. Expired envelope must fail
	if _, _, err := verifier.Open(vf.ExpiredEnv); !errors.Is(err, ErrExpired) {
		t.Fatalf("expected ErrExpired for past ts, got %v", err)
	}

	// 4. Future envelope must fail
	if _, _, err := verifier.Open(vf.FutureEnv); !errors.Is(err, ErrExpired) {
		t.Fatalf("expected ErrExpired for future ts, got %v", err)
	}

	// 5. Bad signature must fail
	if _, _, err := verifier.Open(vf.BadSigEnv); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("expected ErrBadSignature, got %v", err)
	}

	// 6. Untrusted sender sending non-pair message must fail
	if _, _, err := verifier.Open(vf.UntrustedPingEnv); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("expected ErrUntrusted, got %v", err)
	}

	// 7. Unpaired controller sending valid pair message succeeds with trusted=false
	unpairedVerifier := NewVerifier(hostID, func(string) ([32]byte, bool) { return [32]byte{}, false })
	unpairedVerifier.Now = func() time.Time { return time.Unix(vf.NowUnix, 0) }
	pairPlain, pairTrusted, err := unpairedVerifier.Open(vf.ValidPairEnv)
	if err != nil {
		t.Fatalf("open valid pair failed: %v", err)
	}
	if pairTrusted || string(pairPlain) != vf.ValidPairPlain {
		t.Fatalf("unexpected pair result: trusted=%v plain=%q", pairTrusted, string(pairPlain))
	}
}
