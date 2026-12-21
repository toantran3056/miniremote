package lnaprobe

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultPort is the default fixed TCP port for the LAN-only LNA probe endpoint.
	DefaultPort = 48766
	// ProbePath is the sole HTTP path served by the probe endpoint.
	ProbePath = "/lna-probe"

	defaultRatePerIP = 20
	defaultRateAll   = 120
	defaultWindow    = 10 * time.Second
	maxTrackedIPs    = 1024
)

// DefaultAllowedOrigins lists the exact origins permitted to probe this Host via CORS/PNA:
// the official GitHub Pages Controller origin and the embedded Windows Controller origin.
var DefaultAllowedOrigins = []string{
	"https://toantran3056.github.io",
	"http://127.0.0.1:48765",
}

// InterfaceInfo abstracts a network interface for pure unit testing of address selection.
type InterfaceInfo struct {
	Name  string
	Flags net.Flags
	Addrs []net.IP
}

// Options configures a Server instance.
type Options struct {
	Port             int
	IgnoreInterface  func(name string) bool
	TempIPv6         map[string]bool
	AllowedOrigins   []string
	BindIPs          []net.IP // Optional override; every entry is still strictly validated.
	RateLimitPerIP   int
	RateLimitGlobal  int
	RateLimitWindow  time.Duration
	Logger           *slog.Logger
	Now              func() time.Time
}

// Server serves GET/OPTIONS /lna-probe -> 204 strictly on private LAN IPv4 (and at most one
// global unicast IPv6) interfaces so Chromium can request Local Network Access permission.
type Server struct {
	port      int
	listeners []net.Listener
	urls      []string
	srv       *http.Server
	wg        sync.WaitGroup
}

// IsPrivateLANIPv4 returns true strictly for RFC 1918 private IPv4 addresses
// (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16). Loopback, link-local, CGNAT,
// unspecified, multicast, and public IPv4 addresses return false.
func IsPrivateLANIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() || v4.IsMulticast() || v4.IsUnspecified() {
		return false
	}
	return v4.IsPrivate()
}

// IsGlobalUnicastIPv6 returns true strictly for globally routable unicast IPv6 addresses
// (excluding IPv4-mapped, ULA fc00::/7, link-local, loopback, multicast, unspecified).
func IsGlobalUnicastIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsPrivate() {
		return false
	}
	return ip.IsGlobalUnicast()
}

// IsAllowedProbeIP returns true iff binding the probe HTTP server to ip is permitted.
func IsAllowedProbeIP(ip net.IP) bool {
	return IsPrivateLANIPv4(ip) || IsGlobalUnicastIPv6(ip)
}

// SelectProbeIPs selects all non-ignored RFC 1918 LAN IPv4 addresses (first) plus at most
// one stable global unicast IPv6 address (skipping temporary/privacy IPv6 when a stable one exists).
func SelectProbeIPs(ifaces []InterfaceInfo, ignoreFn func(string) bool, tempV6 map[string]bool) []net.IP {
	seen := make(map[string]bool)
	var v4Out []net.IP
	var v6Stable []net.IP
	var v6Fallback []net.IP

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if ignoreFn != nil && ignoreFn(iface.Name) {
			continue
		}
		for _, raw := range iface.Addrs {
			if raw == nil {
				continue
			}
			if IsPrivateLANIPv4(raw) {
				v4 := raw.To4()
				key := v4.String()
				if !seen[key] {
					seen[key] = true
					v4Out = append(v4Out, append(net.IP(nil), v4...))
				}
			} else if IsGlobalUnicastIPv6(raw) {
				key := raw.String()
				if seen[key] {
					continue
				}
				seen[key] = true
				cp := append(net.IP(nil), raw.To16()...)
				if tempV6 != nil && tempV6[key] {
					v6Fallback = append(v6Fallback, cp)
				} else {
					v6Stable = append(v6Stable, cp)
				}
			}
		}
	}

	out := make([]net.IP, 0, len(v4Out)+1)
	out = append(out, v4Out...)
	if len(v6Stable) > 0 {
		out = append(out, v6Stable[0])
	} else if len(v6Fallback) > 0 {
		out = append(out, v6Fallback[0])
	}
	return out
}

func enumerateSystemInterfaces() ([]InterfaceInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]InterfaceInfo, 0, len(ifaces))
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var ips []net.IP
		for _, a := range addrs {
			switch v := a.(type) {
			case *net.IPNet:
				ips = append(ips, v.IP)
			case *net.IPAddr:
				ips = append(ips, v.IP)
			}
		}
		out = append(out, InterfaceInfo{
			Name:  iface.Name,
			Flags: iface.Flags,
			Addrs: ips,
		})
	}
	return out, nil
}

// BuildProbeURL formats the probe endpoint URL for ip and port.
func BuildProbeURL(ip net.IP, port int) string {
	host := ip.String()
	if v4 := ip.To4(); v4 != nil {
		host = v4.String()
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + ProbePath
}

type rateWindow struct {
	count int
	reset time.Time
}

type probeRateLimiter struct {
	mu       sync.Mutex
	perIP    int
	global   int
	window   time.Duration
	nowFn    func() time.Time
	ipStates map[string]*rateWindow
	allState rateWindow
}

func newProbeRateLimiter(perIP, global int, window time.Duration, nowFn func() time.Time) *probeRateLimiter {
	if perIP <= 0 {
		perIP = defaultRatePerIP
	}
	if global <= 0 {
		global = defaultRateAll
	}
	if window <= 0 {
		window = defaultWindow
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &probeRateLimiter{
		perIP:    perIP,
		global:   global,
		window:   window,
		nowFn:    nowFn,
		ipStates: make(map[string]*rateWindow),
	}
}

func (l *probeRateLimiter) allow(remoteAddr string) bool {
	now := l.nowFn()
	ip := remoteAddr
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		ip = host
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.allState.reset.IsZero() || !now.Before(l.allState.reset) {
		l.allState.count = 0
		l.allState.reset = now.Add(l.window)
	}
	if l.allState.count >= l.global {
		return false
	}

	if len(l.ipStates) >= maxTrackedIPs {
		for k, st := range l.ipStates {
			if !now.Before(st.reset) {
				delete(l.ipStates, k)
			}
		}
		if len(l.ipStates) >= maxTrackedIPs {
			return false
		}
	}

	st, ok := l.ipStates[ip]
	if !ok || !now.Before(st.reset) {
		st = &rateWindow{count: 0, reset: now.Add(l.window)}
		l.ipStates[ip] = st
	}
	if st.count >= l.perIP {
		return false
	}
	st.count++
	l.allState.count++
	return true
}

// NewHandler builds the minimal zero-disclosure HTTP handler for GET/OPTIONS /lna-probe.
func NewHandler(opts Options) http.Handler {
	origins := opts.AllowedOrigins
	if len(origins) == 0 {
		origins = DefaultAllowedOrigins
	}
	allowed := make(map[string]struct{}, len(origins))
	for _, o := range origins {
		o = strings.TrimSpace(strings.TrimSuffix(o, "/"))
		if o != "" {
			allowed[o] = struct{}{}
		}
	}
	limiter := newProbeRateLimiter(opts.RateLimitPerIP, opts.RateLimitGlobal, opts.RateLimitWindow, opts.Now)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if r.URL.Path != ProbePath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodOptions {
			w.Header().Set("Allow", "GET, OPTIONS")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !limiter.allow(r.RemoteAddr) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" {
			// Simple no-cors GET requests omit Origin; still advertise PNA header without wildcard ACAO.
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		} else if _, ok := allowed[origin]; ok {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
			w.Header().Set("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			if _, ok := allowed[origin]; ok || origin == "" {
				w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
				w.Header().Set("Access-Control-Max-Age", "600")
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// Start binds the LAN-only LNA probe HTTP server strictly on allowed private LAN IPv4
// and global unicast IPv6 addresses. It never binds 0.0.0.0, [::], loopback, or public IPv4.
func Start(opts Options) (*Server, error) {
	port := opts.Port
	if port <= 0 || port > 65535 {
		port = DefaultPort
	}

	var candidates []net.IP
	if opts.BindIPs != nil {
		for _, ip := range opts.BindIPs {
			if IsAllowedProbeIP(ip) {
				candidates = append(candidates, ip)
			}
		}
	} else {
		ifaces, err := enumerateSystemInterfaces()
		if err != nil {
			return nil, fmt.Errorf("lnaprobe list interfaces: %w", err)
		}
		candidates = SelectProbeIPs(ifaces, opts.IgnoreInterface, opts.TempIPv6)
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("lnaprobe: no allowed private LAN IPv4 or global IPv6 addresses to bind")
	}

	srv := &http.Server{
		Handler:           NewHandler(opts),
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       3 * time.Second,
		WriteTimeout:      3 * time.Second,
		IdleTimeout:       10 * time.Second,
		MaxHeaderBytes:    8192,
	}

	s := &Server{
		port: port,
		srv:  srv,
	}

	var bindErrs []string
	for _, ip := range candidates {
		network := "tcp4"
		if ip.To4() == nil {
			network = "tcp6"
		}
		addr := net.JoinHostPort(ip.String(), strconv.Itoa(port))
		ln, err := net.Listen(network, addr)
		if err != nil {
			bindErrs = append(bindErrs, fmt.Sprintf("%s %s: %v", network, addr, err))
			if opts.Logger != nil {
				opts.Logger.Warn("lna-probe bind failed", "network", network, "port", port, "err", err)
			}
			continue
		}
		s.listeners = append(s.listeners, ln)
		s.urls = append(s.urls, BuildProbeURL(ip, port))
		s.wg.Add(1)
		go func(l net.Listener) {
			defer s.wg.Done()
			_ = srv.Serve(l)
		}(ln)
	}

	if len(s.listeners) == 0 {
		return nil, fmt.Errorf("lnaprobe: failed to bind TCP port %d (%s)", port, strings.Join(bindErrs, "; "))
	}
	return s, nil
}

// Port returns the configured TCP listening port.
func (s *Server) Port() int {
	if s == nil {
		return 0
	}
	return s.port
}

// URLs returns a copy of the active http://<ip>:<port>/lna-probe URLs (IPv4 LAN first).
func (s *Server) URLs() []string {
	if s == nil || len(s.urls) == 0 {
		return nil
	}
	out := make([]string, len(s.urls))
	copy(out, s.urls)
	return out
}

// Close gracefully stops all probe listeners.
func (s *Server) Close() {
	if s == nil || s.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
	s.wg.Wait()
}
