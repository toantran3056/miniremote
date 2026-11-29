package turn

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/pion/stun/v3"
	pionturn "github.com/pion/turn/v4"

	"miniremote/host/internal/netmap"
)

// STUNProbeResult reports the mapped public address from one STUN server.
type STUNProbeResult struct {
	Server    string
	Network   string // "udp4" or "udp6"
	PublicIP  string
	PublicPort int
	LatencyMS int64
	Error     string
}

// NATSummary summarizes public IPv4/IPv6 and estimated NAT behavior.
type NATSummary struct {
	IPv4Results []STUNProbeResult
	IPv6Results []STUNProbeResult
	IPv4NATType string
	IPv6Status  string
}

// ProbeSTUN queries all given STUN URLs from a shared local socket per IP family
// so mapped ports can be compared to estimate Endpoint-Independent vs Symmetric NAT.
func ProbeSTUN(ctx context.Context, stunURLs []string) NATSummary {
	summary := NATSummary{
		IPv4NATType: "Unknown",
		IPv6Status:  "Unavailable",
	}

	summary.IPv4Results = probeSTUNFamily(ctx, "udp4", "0.0.0.0:0", stunURLs)
	if netmap.HasGlobalIPv6() {
		summary.IPv6Results = probeSTUNFamily(ctx, "udp6", "[::]:0", stunURLs)
	} else {
		summary.IPv6Status = "Host không có IPv6 global, bỏ qua"
	}

	// Estimate IPv4 NAT type from successful results
	var okV4 []STUNProbeResult
	for _, r := range summary.IPv4Results {
		if r.Error == "" && r.PublicIP != "" {
			okV4 = append(okV4, r)
		}
	}
	if len(okV4) >= 2 {
		if okV4[0].PublicIP == okV4[1].PublicIP && okV4[0].PublicPort == okV4[1].PublicPort {
			summary.IPv4NATType = "Endpoint-Independent (Cone NAT — P2P friendly)"
		} else {
			summary.IPv4NATType = "Address/Port-Dependent (Symmetric NAT — may require TURN)"
		}
	} else if len(okV4) == 1 {
		summary.IPv4NATType = "Reachable (need >=2 STUN responses to classify NAT)"
	} else {
		summary.IPv4NATType = "STUN unreachable on IPv4"
	}

	for _, r := range summary.IPv6Results {
		if r.Error == "" && r.PublicIP != "" {
			summary.IPv6Status = fmt.Sprintf("Available (%s)", r.PublicIP)
			break
		}
	}
	return summary
}

func probeSTUNFamily(ctx context.Context, network, bindAddr string, stunURLs []string) []STUNProbeResult {
	results := make([]STUNProbeResult, 0, len(stunURLs))

	pc, err := net.ListenPacket(network, bindAddr)
	if err != nil {
		for _, u := range stunURLs {
			results = append(results, STUNProbeResult{
				Server:  u,
				Network: network,
				Error:   fmt.Sprintf("listen %s: %v", network, err),
			})
		}
		return results
	}
	defer pc.Close()

	for _, rawURL := range stunURLs {
		res := STUNProbeResult{Server: rawURL, Network: network}
		hostPort := stripSTUNScheme(rawURL)
		raddr, err := net.ResolveUDPAddr(network, hostPort)
		if err != nil {
			res.Error = fmt.Sprintf("resolve: %v", err)
			results = append(results, res)
			continue
		}

		msg := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
		start := time.Now()
		_ = pc.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err := pc.WriteTo(msg.Raw, raddr); err != nil {
			res.Error = fmt.Sprintf("send: %v", err)
			results = append(results, res)
			continue
		}

		buf := make([]byte, 1500)
		for {
			if ctx.Err() != nil {
				res.Error = "context canceled"
				break
			}
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				res.Error = fmt.Sprintf("recv: %v", err)
				break
			}
			var resp stun.Message
			resp.Raw = append([]byte(nil), buf[:n]...)
			if err := resp.Decode(); err != nil {
				continue
			}
			if resp.TransactionID != msg.TransactionID {
				continue
			}
			var xorAddr stun.XORMappedAddress
			if err := xorAddr.GetFrom(&resp); err != nil {
				res.Error = fmt.Sprintf("parse XOR-MAPPED-ADDRESS: %v", err)
				break
			}
			res.PublicIP = xorAddr.IP.String()
			res.PublicPort = xorAddr.Port
			res.LatencyMS = time.Since(start).Milliseconds()
			break
		}
		results = append(results, res)
	}
	return results
}

func stripSTUNScheme(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "stun:")
	s = strings.TrimPrefix(s, "stuns:")
	if idx := strings.Index(s, "?"); idx >= 0 {
		s = s[:idx]
	}
	if !strings.Contains(s, ":") {
		s += ":3478"
	}
	return s
}

// TURNProbeResult reports the result of a real TURN Allocate test on one URL.
type TURNProbeResult struct {
	Provider  string
	URL       string
	Transport string // "udp", "tcp", "tls"
	OK        bool
	RelayAddr string
	LatencyMS int64
	Error     string
}

// ProbeTURNServer performs a real TURN Allocate against every turn:/turns: URL in server.
func ProbeTURNServer(ctx context.Context, providerName string, server ICEServer) []TURNProbeResult {
	var results []TURNProbeResult
	for _, rawURL := range server.URLs {
		low := strings.ToLower(strings.TrimSpace(rawURL))
		if !strings.HasPrefix(low, "turn:") && !strings.HasPrefix(low, "turns:") {
			continue
		}
		results = append(results, probeSingleTURNURL(ctx, providerName, rawURL, server.Username, server.Credential))
	}
	return results
}

func probeSingleTURNURL(ctx context.Context, providerName, rawURL, username, password string) TURNProbeResult {
	scheme, hostPort, transport := parseTURNURL(rawURL)
	res := TURNProbeResult{
		Provider:  providerName,
		URL:       rawURL,
		Transport: transport,
	}

	start := time.Now()
	var (
		pconn     net.PacketConn
		closeBase func()
		err       error
	)

	switch transport {
	case "udp":
		var c net.PacketConn
		c, err = net.ListenPacket("udp4", "0.0.0.0:0")
		if err != nil {
			res.Error = fmt.Sprintf("listen udp: %v", err)
			return res
		}
		pconn = c
		closeBase = func() { _ = c.Close() }

	case "tcp":
		var d net.Dialer
		d.Timeout = 6 * time.Second
		var tc net.Conn
		tc, err = d.DialContext(ctx, "tcp", hostPort)
		if err != nil {
			res.Error = fmt.Sprintf("dial tcp: %v", err)
			return res
		}
		pconn = pionturn.NewSTUNConn(tc)
		closeBase = func() { _ = tc.Close() }

	case "tls":
		host, _, _ := net.SplitHostPort(hostPort)
		dialer := &tls.Dialer{
			NetDialer: &net.Dialer{Timeout: 6 * time.Second},
			Config:    &tls.Config{ServerName: host},
		}
		var tc net.Conn
		tc, err = dialer.DialContext(ctx, "tcp", hostPort)
		if err != nil {
			res.Error = fmt.Sprintf("dial tls: %v", err)
			return res
		}
		pconn = pionturn.NewSTUNConn(tc)
		closeBase = func() { _ = tc.Close() }

	default:
		res.Error = fmt.Sprintf("unsupported scheme/transport %s/%s", scheme, transport)
		return res
	}
	defer closeBase()

	client, err := pionturn.NewClient(&pionturn.ClientConfig{
		STUNServerAddr: hostPort,
		TURNServerAddr: hostPort,
		Conn:           pconn,
		Username:       username,
		Password:       password,
		RTO:            500 * time.Millisecond,
	})
	if err != nil {
		res.Error = fmt.Sprintf("new turn client: %v", err)
		return res
	}
	defer client.Close()

	if err := client.Listen(); err != nil {
		res.Error = fmt.Sprintf("turn listen: %v", err)
		return res
	}

	type allocRes struct {
		conn net.PacketConn
		err  error
	}
	ch := make(chan allocRes, 1)
	go func() {
		rc, aerr := client.Allocate()
		ch <- allocRes{conn: rc, err: aerr}
	}()

	select {
	case <-ctx.Done():
		res.Error = "allocate canceled"
		return res
	case <-time.After(7 * time.Second):
		res.Error = "allocate timeout (7s)"
		return res
	case ar := <-ch:
		if ar.err != nil {
			res.Error = fmt.Sprintf("allocate: %v", ar.err)
			return res
		}
		res.OK = true
		res.LatencyMS = time.Since(start).Milliseconds()
		if ar.conn != nil {
			res.RelayAddr = ar.conn.LocalAddr().String()
			_ = ar.conn.Close()
		}
		return res
	}
}

func parseTURNURL(raw string) (scheme, hostPort, transport string) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(s), "turns:") {
		scheme = "turns"
		s = s[len("turns:"):]
		transport = "tls"
	} else {
		scheme = "turn"
		s = s[len("turn:"):]
		transport = "udp"
	}

	hostPart := s
	if idx := strings.Index(s, "?"); idx >= 0 {
		hostPart = s[:idx]
		if q, err := url.ParseQuery(s[idx+1:]); err == nil {
			if t := strings.ToLower(q.Get("transport")); t == "tcp" && scheme == "turn" {
				transport = "tcp"
			}
		}
	}
	if !strings.Contains(hostPart, ":") {
		if scheme == "turns" {
			hostPart += ":5349"
		} else {
			hostPart += ":3478"
		}
	}
	return scheme, hostPart, transport
}

// InboundFilterResult reports the outcome of an RFC 5780 STUN CHANGE-REQUEST test
// sent from the exact UPnP-mapped UDP socket.
type InboundFilterResult struct {
	Server        string
	ServerSupport bool
	InboundOpen   bool
	FilteringType string // "Endpoint-Independent", "Address-Dependent", "Address-and-Port-Dependent", "Unknown"
	StatusText    string
}

var defaultRFC5780Servers = []string{
	"stun.stunprotocol.org:3478",
	"stun.voip.blackberry.com:3478",
	"stun.freeswitch.org:3478",
}

// ProbeInboundFiltering runs RFC 5780 CHANGE-REQUEST tests (ChangeIP+ChangePort, then ChangePort)
// on the exact bound UDP PacketConn to determine if unsolicited inbound UDP packets reach the mapped port.
func ProbeInboundFiltering(ctx context.Context, pc net.PacketConn) InboundFilterResult {
	res := InboundFilterResult{
		FilteringType: "Unknown",
		StatusText:    "Không xác định (STUN server RFC 5780 không phản hồi)",
	}
	if pc == nil {
		return res
	}

	const attrChangeRequest stun.AttrType = 0x0003
	const attrOtherAddress stun.AttrType = 0x802C
	const attrChangedAddress stun.AttrType = 0x0005

	for _, hostPort := range defaultRFC5780Servers {
		if ctx.Err() != nil {
			break
		}
		raddr, err := net.ResolveUDPAddr("udp4", hostPort)
		if err != nil {
			continue
		}

		// Step 1: Normal binding request to verify server supports RFC 5780 OTHER-ADDRESS / CHANGED-ADDRESS
		resp1, err := stunRoundTrip(pc, raddr, nil, 2500*time.Millisecond)
		if err != nil {
			continue
		}
		if !resp1.Contains(attrOtherAddress) && !resp1.Contains(attrChangedAddress) {
			continue
		}

		res.Server = hostPort
		res.ServerSupport = true

		// Step 2: Request reply from DIFFERENT IP + DIFFERENT PORT (flags = 0x06)
		changeBoth := []byte{0x00, 0x00, 0x00, 0x06}
		if _, err := stunRoundTrip(pc, raddr, func(m *stun.Message) {
			m.Add(attrChangeRequest, changeBoth)
		}, 2500*time.Millisecond); err == nil {
			res.InboundOpen = true
			res.FilteringType = "Endpoint-Independent"
			res.StatusText = "Chiều vào: MỞ (Endpoint-Independent Filtering)"
			return res
		}

		// Step 3: Request reply from SAME IP + DIFFERENT PORT (flags = 0x02)
		changePort := []byte{0x00, 0x00, 0x00, 0x02}
		if _, err := stunRoundTrip(pc, raddr, func(m *stun.Message) {
			m.Add(attrChangeRequest, changePort)
		}, 2500*time.Millisecond); err == nil {
			res.InboundOpen = false
			res.FilteringType = "Address-Dependent"
			res.StatusText = "Chiều vào: BỊ CHẶN (Address-Dependent Filtering; có thể có 2 lớp NAT)"
			return res
		}

		res.InboundOpen = false
		res.FilteringType = "Address-and-Port-Dependent"
		res.StatusText = "Chiều vào: BỊ CHẶN (Address-and-Port-Dependent Filtering; có thể có 2 lớp NAT)"
		return res
	}
	return res
}

func stunRoundTrip(pc net.PacketConn, raddr *net.UDPAddr, mutate func(*stun.Message), timeout time.Duration) (*stun.Message, error) {
	msg := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	if mutate != nil {
		mutate(msg)
		msg.Encode()
	}
	_ = pc.SetDeadline(time.Now().Add(timeout))
	defer pc.SetDeadline(time.Time{})

	if _, err := pc.WriteTo(msg.Raw, raddr); err != nil {
		return nil, err
	}
	buf := make([]byte, 1500)
	for {
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			return nil, err
		}
		var resp stun.Message
		resp.Raw = append([]byte(nil), buf[:n]...)
		if err := resp.Decode(); err != nil {
			continue
		}
		if resp.TransactionID == msg.TransactionID {
			return &resp, nil
		}
	}
}
