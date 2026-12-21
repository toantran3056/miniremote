package localui

import (
	"net/http"
	"strings"
	"testing"

	"miniremote/host/internal/config"
)

func TestLocalUISecurityAndEndpoints(t *testing.T) {
	revokedPub := ""
	srv, err := Start(Backend{
		HostName:      func() string { return "TestPC" },
		HostID:        func() string { return "123 456 789" },
		UDPMuxStatus:  func() any { return map[string]any{"active": false, "port": 45678, "error": "port busy"} },
		ActiveDevice:  func() string { return "" },
		ListPeers:     func() []config.TrustedPeer { return nil },
		RecentLogs:    func() []string { return nil },
		CreatePair:    func() (string, int64, error) { return "mr1:testcode", 1900000000, nil },
		RevokePeer:    func(p string) error { revokedPub = p; return nil },
		DisconnectNow: func() {},
		RenameHost:    func(string) error { return nil },
	})
	if err != nil {
		t.Fatalf("start localui: %v", err)
	}
	defer srv.Close()

	// 1. Missing token -> 403
	resp, err := http.Get("http://" + srv.Addr() + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing token: want 403, got %d", resp.StatusCode)
	}

	// 2. Wrong token -> 403
	resp, err = http.Get("http://" + srv.Addr() + "/?token=wrong-token")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong token: want 403, got %d", resp.StatusCode)
	}

	// 3. DNS rebinding Host header -> 403
	req, _ := http.NewRequest("GET", "http://"+srv.Addr()+"/api/status", nil)
	req.Host = "evil.example.com"
	req.Header.Set("X-MR-Token", srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("invalid Host header: want 403, got %d", resp.StatusCode)
	}

	// 4. Cross-origin Origin header -> 403
	req, _ = http.NewRequest("POST", "http://"+srv.Addr()+"/api/pair", nil)
	req.Header.Set("X-MR-Token", srv.Token())
	req.Header.Set("Origin", "https://attacker.com")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("invalid Origin header: want 403, got %d", resp.StatusCode)
	}

	// 5. Valid token + valid Host -> 200
	req, _ = http.NewRequest("POST", "http://"+srv.Addr()+"/api/revoke", strings.NewReader(`{"signPub":"peer-1"}`))
	req.Header.Set("X-MR-Token", srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || revokedPub != "peer-1" {
		t.Fatalf("valid revoke: status=%d revoked=%q", resp.StatusCode, revokedPub)
	}

	// 6. Status endpoint exposes udpMux status when fixed UDPMux fails
	req, _ = http.NewRequest("GET", "http://"+srv.Addr()+"/api/status", nil)
	req.Header.Set("X-MR-Token", srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 4096)
	n, _ := resp.Body.Read(buf)
	body := string(buf[:n])
	if !strings.Contains(body, `"udpMux"`) || !strings.Contains(body, "port busy") {
		t.Fatalf("expected /api/status to include udpMux failure info, got: %s", body)
	}
}
