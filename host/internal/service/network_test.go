//go:build windows

package service

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"miniremote/host/internal/config"
	"miniremote/host/internal/netmap"
	"miniremote/host/internal/peer"
)

// Service started before the network was up: the fixed port must open by itself once it is.
func TestWatchOpensPortWhenNetworkAppears(t *testing.T) {
	cfg := &config.Config{}
	if len(peer.UsableLocalIPs(cfg)) == 0 {
		t.Skip("no network on this machine")
	}
	c, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	_ = c.Close()

	status := make(chan peer.UDPMuxStatus, 4)
	n := newHostNetwork(cfg, port, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), func(st peer.UDPMuxStatus) { status <- st })
	n.poll = 50 * time.Millisecond
	n.mapPort = func(context.Context, int, netmap.STUNProbeFunc, *slog.Logger) *netmap.Mapping { return nil } // leave the router alone
	n.status.Error = "no usable addresses"
	n.api = n.buildAPI(nil, "", port)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.watch(ctx, func() bool { return false }); close(done) }()
	select {
	case st := <-status:
		if !st.Active {
			t.Errorf("fixed port still closed: %s", st.Error)
		}
	case <-time.After(20 * time.Second):
		t.Error("port was not reopened")
	}
	if n.sessionAPI(ctx) == nil {
		t.Error("no API for new sessions")
	}
	time.Sleep(300 * time.Millisecond)
	if len(status) != 0 {
		t.Error("reopened again although nothing changed")
	}
	cancel()
	<-done
	n.close()
}

func TestShouldReopen(t *testing.T) {
	home, office := []string{"192.0.2.10"}, []string{"198.51.100.7"}
	both := []string{"192.0.2.10", "198.51.100.7"}
	for _, c := range []struct {
		name                           string
		wanted, current                []string
		healthy, retryDue, hasSessions bool
		want                           bool
	}{
		{"unchanged and working", home, home, true, true, false, false},
		{"offline", home, nil, true, true, false, false},
		{"started before Wi-Fi", nil, home, false, false, false, true},
		{"started before Wi-Fi, session on random port", nil, home, false, true, true, false},
		{"moved to another network", home, office, true, false, false, true},
		{"moved, old session is dead anyway", home, office, true, false, true, true},
		{"second adapter added during a session", home, both, true, false, true, false},
		{"second adapter added while idle", home, both, true, false, false, true},
		{"port busy, too early to retry", home, home, false, false, false, false},
		{"port busy, retry", home, home, false, true, false, true},
	} {
		if got := shouldReopen(c.wanted, c.current, c.healthy, c.retryDue, c.hasSessions); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
