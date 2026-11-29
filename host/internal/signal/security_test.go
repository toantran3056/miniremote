package signal

import (
	"testing"
	"time"

	"miniremote/host/internal/identity"
)

func TestStrangerRevokedReplayAndRateLimit(t *testing.T) {
	host, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	ctrl, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}

	trusted := map[string][32]byte{
		ctrl.SignPubB64(): ctrl.BoxPub,
	}
	v := NewVerifier(host, func(pub string) ([32]byte, bool) {
		k, ok := trusted[pub]
		return k, ok
	})

	// 1. Stranger sending "hello" must be rejected (no reply)
	strangerEnv, err := SealEnvelope(stranger, host.SignPubB64(), host.BoxPub, []byte(`{"type":"hello","sessionId":"s1"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := v.Open(strangerEnv); err == nil {
		t.Fatalf("stranger hello must be rejected")
	}

	// 2. Trusted controller sending "offer" succeeds once, then replay is rejected
	offerEnv, err := SealEnvelope(ctrl, host.SignPubB64(), host.BoxPub, []byte(`{"type":"offer","sessionId":"s1","sdp":"v=0"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, isTrusted, err := v.Open(offerEnv); err != nil || !isTrusted {
		t.Fatalf("trusted offer should pass: isTrusted=%v err=%v", isTrusted, err)
	}
	if _, _, err := v.Open(offerEnv); err == nil {
		t.Fatalf("replayed offer must be rejected")
	}

	// 3. Revoked controller is immediately rejected
	delete(trusted, ctrl.SignPubB64())
	offerEnv2, err := SealEnvelope(ctrl, host.SignPubB64(), host.BoxPub, []byte(`{"type":"hello","sessionId":"s2"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := v.Open(offerEnv2); err == nil {
		t.Fatalf("revoked controller must be rejected")
	}

	// 4. InvalidRateLimiter caps burst within 1s window
	rl := NewInvalidRateLimiter(3)
	now := time.Now()
	if !rl.Allow(now) || !rl.Allow(now) || !rl.Allow(now) {
		t.Fatalf("first 3 invalid messages should be allowed")
	}
	if rl.Allow(now) {
		t.Fatalf("4th invalid message in same second should be rate-limited")
	}
	if !rl.Allow(now.Add(1100 * time.Millisecond)) {
		t.Fatalf("window should reset after 1s")
	}
}
