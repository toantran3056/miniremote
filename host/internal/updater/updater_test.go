package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestVerifyManifestAndRejectInvalid(t *testing.T) {
	pub, priv, err := GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	payload := []byte("fake-setup-exe-bytes")
	sum := sha256.Sum256(payload)
	m := Manifest{
		Version: "1.1.0",
		URL:     "https://github.com/toantran3056/miniremote/releases/download/v1.1.0/MiniRemote-Setup-1.1.0.exe",
		SHA256:  hex.EncodeToString(sum[:]),
		Size:    int64(len(payload)),
		Notes:   "Bug fixes",
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	sig, err := SignManifest(raw, priv)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}

	// 1. Valid manifest + valid signature -> accepted
	got, err := VerifyManifest(raw, sig, pub)
	if err != nil {
		t.Fatalf("expected valid manifest, got err: %v", err)
	}
	if got.Version != "1.1.0" {
		t.Fatalf("version mismatch: %s", got.Version)
	}

	// 2. Tampered manifest with original signature -> rejected
	tampered := strings.Replace(string(raw), "1.1.0", "1.1.1", 1)
	if _, err := VerifyManifest([]byte(tampered), sig, pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered manifest, got: %v", err)
	}

	// 3. Wrong public key -> rejected
	otherPub, _, _ := GenerateKeypair()
	if _, err := VerifyManifest(raw, sig, otherPub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong pubkey, got: %v", err)
	}

	// 4. Malformed signature -> rejected
	if _, err := VerifyManifest(raw, "not-valid-sig", pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for bad sig, got: %v", err)
	}

	// 5. Older / same version -> not eligible
	for _, cur := range []string{"1.1.0", "1.2.0", "2.0.0"} {
		ok, err := CheckEligibility(cur, got)
		if err != nil {
			t.Fatalf("CheckEligibility(%s): %v", cur, err)
		}
		if ok {
			t.Fatalf("expected version %s NOT eligible for 1.1.0", cur)
		}
	}

	// 6. Newer version -> eligible
	ok, err := CheckEligibility("1.0.0", got)
	if err != nil || !ok {
		t.Fatalf("expected 1.0.0 eligible for 1.1.0, got ok=%v err=%v", ok, err)
	}

	// 7. MinVersion enforcement
	got.MinVersion = "1.0.5"
	if ok, err := CheckEligibility("1.0.0", got); ok || !errors.Is(err, ErrMinVersionTooLow) {
		t.Fatalf("expected ErrMinVersionTooLow, got ok=%v err=%v", ok, err)
	}
	if ok, err := CheckEligibility("1.0.5", got); !ok || err != nil {
		t.Fatalf("expected 1.0.5 eligible when minVersion=1.0.5, got ok=%v err=%v", ok, err)
	}
}

func TestUpdaterDefersWhenSessionActiveAndRejectsBadHash(t *testing.T) {
	pub, priv, err := GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	setupBytes := []byte("MZ-mock-miniremote-setup-installer-payload")
	sum := sha256.Sum256(setupBytes)
	goodHash := hex.EncodeToString(sum[:])

	var serveCorrupt atomic.Bool
	baseURL := "https://releases.miniremote.test"
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			m := Manifest{
				Version: "1.2.0",
				URL:     baseURL + "/MiniRemote-Setup-1.2.0.exe",
				SHA256:  goodHash,
				Size:    int64(len(setupBytes)),
				Notes:   "Phase 10 test",
			}
			raw, _ := json.Marshal(m)
			var body []byte
			status := http.StatusOK
			switch r.URL.Path {
			case "/manifest.json":
				body = raw
			case "/manifest.sig":
				sig, _ := SignManifest(raw, priv)
				body = []byte(sig)
			case "/MiniRemote-Setup-1.2.0.exe":
				if serveCorrupt.Load() {
					bad := append([]byte(nil), setupBytes...)
					bad[0] ^= 0xFF
					body = bad
				} else {
					body = setupBytes
				}
			default:
				status = http.StatusNotFound
			}
			return &http.Response{
				StatusCode: status,
				Status:     http.StatusText(status),
				Body:       io.NopCloser(bytes.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	// Case A: corrupted download hash must be rejected and temp file removed.
	serveCorrupt.Store(true)
	var applyCalled atomic.Int32
	uBad := New(Options{
		CurrentVersion:  "1.0.0",
		PubKeyB64:       pub,
		DataDir:         t.TempDir(),
		AutoUpdate:      true,
		ManifestBaseURL: baseURL,
		ActiveSessions:  func() int { return 0 },
		ApplyFunc:       func(string) error { applyCalled.Add(1); return nil },
		HTTPClient:      client,
	})
	applied, deferred, err := uBad.CheckAndApply(context.Background(), true)
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("expected ErrHashMismatch for corrupt installer, got applied=%v deferred=%v err=%v", applied, deferred, err)
	}
	if applyCalled.Load() != 0 {
		t.Fatalf("ApplyFunc must not be called on hash mismatch")
	}

	// Case B: valid download while session is active must NOT apply; must defer as pending_idle.
	serveCorrupt.Store(false)
	var active atomic.Int32
	active.Store(1)
	var appliedPath string
	uActive := New(Options{
		CurrentVersion:  "1.0.0",
		PubKeyB64:       pub,
		DataDir:         t.TempDir(),
		AutoUpdate:      true,
		ManifestBaseURL: baseURL,
		ActiveSessions:  func() int { return int(active.Load()) },
		ApplyFunc: func(p string) error {
			appliedPath = p
			applyCalled.Add(1)
			return nil
		},
		HTTPClient: client,
	})
	applied, deferred, err = uActive.CheckAndApply(context.Background(), true)
	if err != nil {
		t.Fatalf("CheckAndApply with active session failed: %v", err)
	}
	if applied || !deferred {
		t.Fatalf("expected deferred=true applied=false while session active, got applied=%v deferred=%v", applied, deferred)
	}
	if applyCalled.Load() != 0 {
		t.Fatalf("ApplyFunc must NEVER run while a remote session is active")
	}
	if st := uActive.Status(); st.State != "pending_idle" {
		t.Fatalf("expected state=pending_idle, got %q", st.State)
	}

	// Case C: when no session is active, CheckAndApply applies immediately.
	active.Store(0)
	applied, deferred, err = uActive.CheckAndApply(context.Background(), true)
	if err != nil {
		t.Fatalf("CheckAndApply when idle failed: %v", err)
	}
	if !applied || deferred {
		t.Fatalf("expected applied=true deferred=false when idle, got applied=%v deferred=%v", applied, deferred)
	}
	if applyCalled.Load() != 1 {
		t.Fatalf("expected ApplyFunc called once, got %d", applyCalled.Load())
	}
	if _, err := os.Stat(appliedPath); err != nil {
		t.Fatalf("expected verified setup file at %s: %v", appliedPath, err)
	}
}

func TestEncryptedReleaseKeyAndHandover(t *testing.T) {
	oldPub, oldPriv, err := GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair old: %v", err)
	}
	newPub, newPriv, err := GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair new: %v", err)
	}

	// 1. Password-encrypted release key roundtrip + wrong password rejected
	enc, err := EncryptReleaseKey(newPriv, "CorrectHorseBatteryStaple!")
	if err != nil {
		t.Fatalf("EncryptReleaseKey: %v", err)
	}
	if !IsEncryptedReleaseKey(enc) {
		t.Fatalf("expected IsEncryptedReleaseKey=true")
	}
	if _, err := DecryptReleaseKey(enc, "wrong-password"); err == nil {
		t.Fatalf("expected error on wrong password")
	}
	dec, err := DecryptReleaseKey(enc, "CorrectHorseBatteryStaple!")
	if err != nil || dec != newPriv {
		t.Fatalf("DecryptReleaseKey mismatch: err=%v", err)
	}

	// 2. Emergency key handover: old trusted key endorses newPub; manifest signed by newPriv
	hoSig, err := SignManifest([]byte("mr-key-handover:"+newPub), oldPriv)
	if err != nil {
		t.Fatalf("SignManifest handover: %v", err)
	}
	sum := sha256.Sum256([]byte("new-setup"))
	m := Manifest{
		Version: "2.0.0",
		URL:     "https://github.com/toantran3056/miniremote/releases/download/v2.0.0/MiniRemote-Setup-2.0.0.exe",
		SHA256:  hex.EncodeToString(sum[:]),
		Size:    9,
		Handover: &KeyHandover{
			NewPubKey:   newPub,
			HandoverSig: hoSig,
		},
	}
	raw, _ := json.Marshal(m)
	sig, err := SignManifest(raw, dec)
	if err != nil {
		t.Fatalf("SignManifest new: %v", err)
	}
	got, err := VerifyManifest(raw, sig, oldPub)
	if err != nil || got.Version != "2.0.0" {
		t.Fatalf("expected valid handover verification, got err=%v", err)
	}

	// Tampered handover endorsement must be rejected
	m.Handover.HandoverSig = sig
	rawBad, _ := json.Marshal(m)
	sigBad, _ := SignManifest(rawBad, dec)
	if _, err := VerifyManifest(rawBad, sigBad, oldPub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for bad handover, got: %v", err)
	}
}
