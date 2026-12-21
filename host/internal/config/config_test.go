package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigAndInterfaceFilter(t *testing.T) {
	dir := t.TempDir()

	// Missing config.json -> defaults
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig default: %v", err)
	}
	if len(cfg.Network.STUNServers) == 0 {
		t.Fatalf("expected default STUN servers")
	}
	if !cfg.ShouldIgnoreInterface("vEthernet (WSL)") || !cfg.ShouldIgnoreInterface("VMware Network Adapter VMnet1") {
		t.Fatalf("expected virtual interfaces to be ignored")
	}
	if cfg.ShouldIgnoreInterface("Wi-Fi") || cfg.ShouldIgnoreInterface("Ethernet") {
		t.Fatalf("expected physical interfaces not to be ignored")
	}

	if cfg.Network.LNAProbePort != 0 || cfg.EffectiveLNAProbePort() != DefaultLNAProbePort {
		t.Fatalf("expected default LNA probe port %d, got %d", DefaultLNAProbePort, cfg.EffectiveLNAProbePort())
	}

	// Custom config.json (even with legacy turn section, must load cleanly)
	custom := `{
		"hostName": "LabPC",
		"network": {
			"lnaProbePort": 49123
		},
		"turn": {
			"monthlyBudgetMB": 250
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig custom: %v", err)
	}
	if cfg2.HostName != "LabPC" || cfg2.EffectiveLNAProbePort() != 49123 {
		t.Fatalf("unexpected custom config: %+v", cfg2)
	}
}

func TestIdentityAndTrustedPersistence(t *testing.T) {
	dir := t.TempDir()

	id1, created, err := LoadOrCreateIdentity(dir)
	if err != nil || !created {
		t.Fatalf("first LoadOrCreateIdentity: created=%v err=%v", created, err)
	}
	id2, created2, err := LoadOrCreateIdentity(dir)
	if err != nil || created2 {
		t.Fatalf("second LoadOrCreateIdentity: created=%v err=%v", created2, err)
	}
	if id1.SignPubB64() != id2.SignPubB64() || id1.BoxPubB64() != id2.BoxPubB64() || id1.NostrSec != id2.NostrSec {
		t.Fatalf("persisted identity mismatch")
	}

	ts, err := LoadTrustedStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.Add(TrustedPeer{SignPub: id1.SignPubB64(), BoxPub: id1.BoxPubB64(), DeviceName: "Phone"}); err != nil {
		t.Fatal(err)
	}

	ts2, err := LoadTrustedStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ts2.Lookup(id1.SignPubB64()); !ok {
		t.Fatalf("expected peer to persist across reload")
	}
}

func TestLegacyConfigIgnoresTurnField(t *testing.T) {
	dir := t.TempDir()
	legacyJSON := `{"hostName":"LegacyPC","turn":{"monthlyBudgetMB":500,"providers":[{"type":"metered","enabled":true,"apiKey":"secret"}]}}`
	if err := os.WriteFile(ConfigPath(dir), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("legacy config with turn field must load cleanly: %v", err)
	}
	if cfg.HostName != "LegacyPC" {
		t.Fatalf("unexpected hostName: %q", cfg.HostName)
	}
}

func TestPairTokenOneTimeAndExpiry(t *testing.T) {
	dir := t.TempDir()
	now := int64(1700000000)
	if err := WritePairToken(dir, "tok-secret-123", now+600); err != nil {
		t.Fatal(err)
	}
	if ConsumePairToken(dir, "wrong-token", now+10) {
		t.Fatalf("wrong token must be rejected")
	}
	if ConsumePairToken(dir, "tok-secret-123", now+601) {
		t.Fatalf("expired token must be rejected")
	}
	if !ConsumePairToken(dir, "tok-secret-123", now+30) {
		t.Fatalf("valid token should succeed once")
	}
	if ConsumePairToken(dir, "tok-secret-123", now+31) {
		t.Fatalf("reused token must be rejected")
	}
}

func TestDPAPIEncryptDecryptAndLegacyMigration(t *testing.T) {
	secret := []byte("miniremote-dpapi-test-payload-123456")
	enc, err := ProtectMachine(secret)
	if err != nil {
		t.Fatalf("ProtectMachine: %v", err)
	}
	if string(enc) == string(secret) {
		t.Fatalf("DPAPI ciphertext must not equal plaintext")
	}
	dec, err := UnprotectMachine(enc)
	if err != nil {
		t.Fatalf("UnprotectMachine: %v", err)
	}
	if string(dec) != string(secret) {
		t.Fatalf("DPAPI round-trip mismatch: got %q", string(dec))
	}

	// Legacy plaintext identity.json -> auto-migrated to identity.dpapi and plaintext deleted
	dir := t.TempDir()
	id1, created, err := LoadOrCreateIdentity(dir)
	if err != nil || !created {
		t.Fatalf("initial create: created=%v err=%v", created, err)
	}
	// Simulate legacy plaintext file by unprotecting dpapi and writing identity.json
	encBytes, err := os.ReadFile(IdentityDPAPIPath(dir))
	if err != nil {
		t.Fatalf("expected identity.dpapi to exist: %v", err)
	}
	plainJSON, err := UnprotectMachine(encBytes)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(IdentityDPAPIPath(dir))
	if err := os.WriteFile(IdentityPath(dir), plainJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	id2, created2, err := LoadOrCreateIdentity(dir)
	if err != nil || created2 {
		t.Fatalf("migrate legacy: created=%v err=%v", created2, err)
	}
	if id2.SignPubB64() != id1.SignPubB64() || id2.BoxPubB64() != id1.BoxPubB64() {
		t.Fatalf("migrated identity keys mismatch")
	}
	if _, err := os.Stat(IdentityPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("legacy plaintext identity.json should have been deleted after DPAPI migration")
	}
	if _, err := os.Stat(IdentityDPAPIPath(dir)); err != nil {
		t.Fatalf("identity.dpapi should exist after migration: %v", err)
	}
}
