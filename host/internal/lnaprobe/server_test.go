package lnaprobe

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestIsAllowedProbeIPAndSelection(t *testing.T) {
	ifaces := []InterfaceInfo{
		{
			Name:  "Loopback",
			Flags: net.FlagUp | net.FlagLoopback,
			Addrs: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		},
		{
			Name:  "vEthernet (WSL)",
			Flags: net.FlagUp,
			Addrs: []net.IP{net.ParseIP("172.25.0.1")},
		},
		{
			Name:  "DownNIC",
			Flags: 0,
			Addrs: []net.IP{net.ParseIP("192.168.50.10")},
		},
		{
			Name:  "Ethernet",
			Flags: net.FlagUp,
			Addrs: []net.IP{
				net.ParseIP("0.0.0.0"),
				net.ParseIP("127.0.0.1"),
				net.ParseIP("169.254.10.20"),
				net.ParseIP("100.64.0.10"),
				net.ParseIP("198.51.100.20"), // public IPv4 (RFC 5737 TEST-NET-2) - must be excluded
				net.ParseIP("172.32.0.1"),    // outside 172.16/12 - must be excluded
				net.ParseIP("192.168.1.20"),
				net.ParseIP("10.0.0.5"),
				net.ParseIP("172.16.4.8"),
				net.ParseIP("fe80::1"),       // link-local - must be excluded
				net.ParseIP("fd00::20"),      // ULA - must be excluded
				net.ParseIP("2001:db8::99"),  // temporary global IPv6
				net.ParseIP("2001:db8::20"),  // stable global IPv6
			},
		},
	}

	tempV6 := map[string]bool{"2001:db8::99": true}
	ignoreFn := func(name string) bool { return strings.Contains(strings.ToLower(name), "vethernet") }
	got := SelectProbeIPs(ifaces, ignoreFn, tempV6)

	var strs []string
	for _, ip := range got {
		strs = append(strs, ip.String())
	}
	want := []string{"192.168.1.20", "10.0.0.5", "172.16.4.8", "2001:db8::20"}
	if len(strs) != len(want) {
		t.Fatalf("SelectProbeIPs got %v, want %v", strs, want)
	}
	for i := range want {
		if strs[i] != want[i] {
			t.Fatalf("SelectProbeIPs[%d] got %q, want %q (all=%v)", i, strs[i], want[i], strs)
		}
	}

	if gotURL := BuildProbeURL(net.ParseIP("2001:db8::20"), 48766); gotURL != "http://[2001:db8::20]:48766/lna-probe" {
		t.Fatalf("BuildProbeURL IPv6 got %q", gotURL)
	}
	if gotURL := BuildProbeURL(net.ParseIP("192.168.1.20"), 48766); gotURL != "http://192.168.1.20:48766/lna-probe" {
		t.Fatalf("BuildProbeURL IPv4 got %q", gotURL)
	}
}

func TestStartRefusesPublicWildcardAndLoopback(t *testing.T) {
	srv, err := Start(Options{
		Port: 0,
		BindIPs: []net.IP{
			net.ParseIP("0.0.0.0"),
			net.ParseIP("::"),
			net.ParseIP("127.0.0.1"),
			net.ParseIP("::1"),
			net.ParseIP("198.51.100.20"),
			net.ParseIP("169.254.1.2"),
			net.ParseIP("100.64.1.2"),
			net.ParseIP("fd00::1"),
		},
	})
	if err == nil {
		srv.Close()
		t.Fatalf("expected Start to refuse public, wildcard, loopback, link-local, CGNAT, and ULA addresses")
	}
}

func TestHandlerCORSPathsPrivacyAndRateLimit(t *testing.T) {
	now := time.Unix(1700000000, 0)
	h := NewHandler(Options{
		RateLimitPerIP:  3,
		RateLimitGlobal: 10,
		RateLimitWindow: 10 * time.Second,
		Now:             func() time.Time { return now },
	})
	ts := httptest.NewServer(h)
	defer ts.Close()

	hostname, _ := os.Hostname()
	assertNoLeak := func(t *testing.T, resp *http.Response, body string) {
		t.Helper()
		if body != "" {
			t.Fatalf("expected empty body, got %q", body)
		}
		if hostname != "" && len(hostname) >= 3 {
			if strings.Contains(strings.ToLower(body), strings.ToLower(hostname)) {
				t.Fatalf("body leaked hostname")
			}
			for k, vals := range resp.Header {
				if strings.EqualFold(k, "Access-Control-Allow-Origin") || strings.EqualFold(k, "Date") {
					continue
				}
				for _, v := range vals {
					if strings.Contains(strings.ToLower(v), strings.ToLower(hostname)) {
						t.Fatalf("header %s leaked hostname", k)
					}
				}
			}
		}
	}

	// 1. GET /lna-probe with exact GitHub Pages origin -> 204 + CORS + PNA
	req, _ := http.NewRequest(http.MethodGet, ts.URL+ProbePath, nil)
	req.Header.Set("Origin", "https://toantran3056.github.io")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("GET allowed origin: got %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://toantran3056.github.io" {
		t.Fatalf("ACAO got %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("ACAPN got %q", got)
	}
	assertNoLeak(t, resp, string(b))

	// 2. OPTIONS /lna-probe with exact embedded origin -> 204 + CORS + PNA + methods
	req, _ = http.NewRequest(http.MethodOptions, ts.URL+ProbePath, nil)
	req.Header.Set("Origin", "http://127.0.0.1:48765")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS embedded origin: got %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://127.0.0.1:48765" {
		t.Fatalf("ACAO embedded got %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("ACAPN embedded got %q", got)
	}
	if !strings.Contains(resp.Header.Get("Access-Control-Allow-Methods"), "GET") {
		t.Fatalf("ACAM missing GET: %q", resp.Header.Get("Access-Control-Allow-Methods"))
	}
	assertNoLeak(t, resp, string(b))

	// 3. Disallowed origin -> 204 with NO ACAO and NO ACAPN
	req, _ = http.NewRequest(http.MethodGet, ts.URL+ProbePath, nil)
	req.Header.Set("Origin", "https://evil.example.test")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("GET evil origin: got %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("evil origin must not receive ACAO, got %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Private-Network"); got != "" {
		t.Fatalf("evil origin must not receive ACAPN, got %q", got)
	}
	assertNoLeak(t, resp, string(b))

	// 4. 4th request within same window from same loopback IP -> 429
	req, _ = http.NewRequest(http.MethodGet, ts.URL+ProbePath, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate limit: got %d, want 429", resp.StatusCode)
	}
	assertNoLeak(t, resp, string(b))

	// Advance window -> allowed again (no Origin simple no-cors GET -> ACAPN=true, no ACAO)
	now = now.Add(11 * time.Second)
	req, _ = http.NewRequest(http.MethodGet, ts.URL+ProbePath, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("after window reset: got %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("no-origin request must not emit ACAO, got %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("no-origin request must emit ACAPN=true, got %q", got)
	}
	assertNoLeak(t, resp, string(b))

	// 5. All other paths -> 404
	for _, p := range []string{"/", "/lna-probe/", "/lna-probe/extra", "/api/self-host", "/status"} {
		req, _ = http.NewRequest(http.MethodGet, ts.URL+p, nil)
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("path %s: got %d, want 404", p, resp.StatusCode)
		}
		assertNoLeak(t, resp, string(b))
	}

	// 6. Disallowed method on /lna-probe -> 405
	req, _ = http.NewRequest(http.MethodPost, ts.URL+ProbePath, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /lna-probe: got %d, want 405", resp.StatusCode)
	}
	assertNoLeak(t, resp, string(b))
}
