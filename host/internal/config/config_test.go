package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadConfigAndInterfaceFilter(t *testing.T) {
	dir := t.TempDir()

	// Missing config.json -> defaults
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig default: %v", err)
	}
	if cfg.TURN.MonthlyBudgetMB != 500 || cfg.TURN.WarnAtPercent != 80 || cfg.TURN.BlockWhenExceeded {
		t.Fatalf("unexpected default TURN config: %+v", cfg.TURN)
	}
	if !cfg.ShouldIgnoreInterface("vEthernet (WSL)") || !cfg.ShouldIgnoreInterface("VMware Network Adapter VMnet1") {
		t.Fatalf("expected virtual interfaces to be ignored")
	}
	if cfg.ShouldIgnoreInterface("Wi-Fi") || cfg.ShouldIgnoreInterface("Ethernet") {
		t.Fatalf("expected physical interfaces not to be ignored")
	}

	// Custom config.json
	custom := `{
		"hostName": "LabPC",
		"turn": {
			"monthlyBudgetMB": 250,
			"warnAtPercent": 75,
			"blockWhenExceeded": true,
			"providers": [
				{"type": "metered", "enabled": true, "appName": "demo.metered.live", "apiKey": "secret123"}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig custom: %v", err)
	}
	if cfg2.HostName != "LabPC" || cfg2.TURN.MonthlyBudgetMB != 250 || !cfg2.TURN.BlockWhenExceeded || len(cfg2.TURN.Providers) != 1 {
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

func TestUsageTrackerAndMonthRollover(t *testing.T) {
	dir := t.TempDir()
	ut, err := LoadUsageTracker(dir)
	if err != nil {
		t.Fatal(err)
	}
	curTime := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	ut.now = func() time.Time { return curTime }

	// Add 410 MB (82% of 500 MB -> warning true, exceeded false)
	if err := ut.Add(210*1024*1024, 200*1024*1024); err != nil {
		t.Fatal(err)
	}
	snap := ut.Snapshot(500, 80)
	if !snap.Warning || snap.Exceeded || snap.UsedMB < 409.9 || snap.UsedMB > 410.1 {
		t.Fatalf("unexpected usage snapshot: %+v", snap)
	}

	// Add 100 MB -> 510 MB -> exceeded true
	if err := ut.Add(100*1024*1024, 0); err != nil {
		t.Fatal(err)
	}
	snap2 := ut.Snapshot(500, 80)
	if !snap2.Exceeded {
		t.Fatalf("expected exceeded=true, got %+v", snap2)
	}

	// Reload from disk preserves count
	ut2, err := LoadUsageTracker(dir)
	if err != nil {
		t.Fatal(err)
	}
	ut2.now = func() time.Time { return curTime }
	if ut2.Snapshot(500, 80).TotalBytes != snap2.TotalBytes {
		t.Fatalf("usage did not persist across reload")
	}

	// Next month resets automatically
	curTime = time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC)
	snapNext := ut2.Snapshot(500, 80)
	if snapNext.TotalBytes != 0 || snapNext.Month != "2026-12" {
		t.Fatalf("expected month rollover reset, got %+v", snapNext)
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
