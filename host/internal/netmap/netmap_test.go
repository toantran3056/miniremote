package netmap

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
)

func TestIsPublicIPv4(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"116.108.185.34", true},
		{"8.8.8.8", true},
		{"10.0.0.1", false},
		{"172.16.5.4", false},
		{"172.31.255.254", false},
		{"172.32.0.1", true},
		{"192.168.1.10", false},
		{"100.64.0.1", false},
		{"100.127.255.254", false},
		{"100.128.0.1", true},
		{"127.0.0.1", false},
		{"169.254.1.1", false},
		{"2001:4860:4860::8888", false},
	}
	for _, tc := range cases {
		got := IsPublicIPv4(net.ParseIP(tc.ip))
		if got != tc.want {
			t.Errorf("IsPublicIPv4(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

type mockUPnP struct {
	extIP   string
	extErr  error
	added   bool
	deleted bool
}

func (m *mockUPnP) GetExternalIPAddressCtx(_ context.Context) (string, error) {
	return m.extIP, m.extErr
}
func (m *mockUPnP) AddPortMappingCtx(_ context.Context, _ string, _ uint16, _ string, _ uint16, _ string, _ bool, _ string, _ uint32) error {
	m.added = true
	return nil
}
func (m *mockUPnP) DeletePortMappingCtx(_ context.Context, _ string, _ uint16, _ string) error {
	m.deleted = true
	return nil
}

func TestUPnPThreeWayClassificationAndSTUNVerify(t *testing.T) {
	ctx := context.Background()
	logger := slog.Default()

	// Case (c): Router returns real public IP -> mapped directly
	mc := &mockUPnP{extIP: "116.108.185.34"}
	m := &Mapping{logger: logger}
	if !m.mapWithUPnPClient(ctx, "UPnP-mock", mc, "192.168.68.100", 51250, nil) {
		t.Fatalf("case (c) expected success, got %+v", m.Res)
	}
	if !mc.added || m.Res.ExternalIP != "116.108.185.34" || m.Res.ExternalIPKind != ExtIPPublic {
		t.Fatalf("case (c) unexpected result: %+v", m.Res)
	}

	// Case (b): Router returns private IP (real double-NAT) -> rejected without mapping
	mb := &mockUPnP{extIP: "192.168.1.2"}
	m2 := &Mapping{logger: logger}
	if m2.mapWithUPnPClient(ctx, "UPnP-mock", mb, "192.168.68.100", 51250, nil) {
		t.Fatalf("case (b) expected failure for double-NAT")
	}
	if mb.added || m2.Res.ExternalIPKind != ExtIPPrivate || !strings.Contains(m2.Res.Note, "2 lớp NAT") {
		t.Fatalf("case (b) unexpected result: added=%v res=%+v", mb.added, m2.Res)
	}

	// Case (a1): Router returns empty IP -> maps + STUN verifies matching port -> OK!
	ma1 := &mockUPnP{extIP: ""}
	m3 := &Mapping{logger: logger}
	stunOK := func(_ context.Context) (string, int, error) {
		return "116.108.185.34", 51250, nil
	}
	if !m3.mapWithUPnPClient(ctx, "UPnP-mock", ma1, "192.168.68.100", 51250, stunOK) {
		t.Fatalf("case (a1) expected STUN-verified success, got %+v", m3.Res)
	}
	if !ma1.added || ma1.deleted || !m3.Res.STUNVerified || m3.Res.ExternalIP != "116.108.185.34" {
		t.Fatalf("case (a1) unexpected result: %+v", m3.Res)
	}

	// Case (a2): Router returns error -> maps + STUN port MISMATCH -> deletes mapping & fails!
	ma2 := &mockUPnP{extErr: errors.New("501 action failed")}
	m4 := &Mapping{logger: logger}
	stunMismatch := func(_ context.Context) (string, int, error) {
		return "116.108.185.34", 49999, nil // port changed by outer NAT!
	}
	if m4.mapWithUPnPClient(ctx, "UPnP-mock", ma2, "192.168.68.100", 51250, stunMismatch) {
		t.Fatalf("case (a2) expected failure when STUN port mismatches")
	}
	if !ma2.added || !ma2.deleted {
		t.Fatalf("case (a2) expected mapping to be added then deleted on mismatch: added=%v deleted=%v", ma2.added, ma2.deleted)
	}
}
