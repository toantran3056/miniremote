package peer

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"

	"miniremote/host/internal/config"
)

func findGlobalIPv6ForTest(t *testing.T) net.IP {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Skipf("list interfaces: %v", err)
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP != nil && ipn.IP.To4() == nil && ipn.IP.IsGlobalUnicast() && !ipn.IP.IsPrivate() {
				return ipn.IP
			}
		}
	}
	t.Skip("no global unicast IPv6 interface available")
	return nil
}

// startLocalIPv6STUNServer runs a minimal RFC 5389 STUN Binding server bound on ip:0 (udp6).
func startLocalIPv6STUNServer(t *testing.T, ip net.IP) (stunURL string, stop func()) {
	t.Helper()
	conn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: ip, Port: 0})
	if err != nil {
		t.Skipf("IPv6 UDP unavailable in this environment: %v", err)
	}
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 1500)
		for {
			n, raddr, rErr := conn.ReadFromUDP(buf)
			if rErr != nil {
				select {
				case <-done:
					return
				default:
					continue
				}
			}
			var req stun.Message
			req.Raw = append([]byte(nil), buf[:n]...)
			if err := req.Decode(); err != nil || req.Type != stun.BindingRequest {
				continue
			}
			t.Logf("STUNv6 server got BindingRequest from port %d", raddr.Port)
			resp := stun.MustBuild(
				stun.NewTransactionIDSetter(req.TransactionID),
				stun.BindingSuccess,
				&stun.XORMappedAddress{
					IP:   raddr.IP,
					Port: raddr.Port,
				},
			)
			_, _ = conn.WriteToUDP(resp.Raw, raddr)
		}
	}()
	port := conn.LocalAddr().(*net.UDPAddr).Port
	return fmt.Sprintf("stun:[%s]:%d", ip.String(), port), func() {
		close(done)
		_ = conn.Close()
	}
}

func TestSrflxIPv6SocketRemainsOpenAndCountsBindings(t *testing.T) {
	v6IP := findGlobalIPv6ForTest(t)
	stunURL, stopSTUN := startLocalIPv6STUNServer(t, v6IP)
	defer stopSTUN()

	// Bind a fixed-port UDPMux on v6IP:0 and wrap stdnet with NewStunObservingNet (same as production Host).
	cfg := config.DefaultConfig()
	obsNet, err := NewStunObservingNet(nil, nil)
	if err != nil {
		t.Fatalf("NewStunObservingNet: %v", err)
	}
	var se webrtc.SettingEngine
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP6})
	se.SetNet(obsNet)
	se.SetIPFilter(func(ip net.IP) bool {
		return ip != nil && ip.Equal(v6IP)
	})
	rawV6, err := net.ListenUDP("udp6", &net.UDPAddr{IP: v6IP, Port: 0})
	if err != nil {
		t.Skipf("IPv6 bind unavailable: %v", err)
	}
	defer rawV6.Close()
	fixedPort := rawV6.LocalAddr().(*net.UDPAddr).Port
	obsMuxConn := &stunObservingPacketConn{PacketConn: rawV6, localPort: fixedPort}
	muxV6 := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: obsMuxConn})
	defer muxV6.Close()
	se.SetICEUDPMux(muxV6)
	hostAPI := webrtc.NewAPI(webrtc.WithSettingEngine(se))

	// Use production NewSession with stunURL so Pion ALSO opens an ephemeral udp6 srflx socket!
	srflxCh := make(chan webrtc.ICECandidateInit, 4)
	sess, err := NewSession(hostAPI, cfg, "srflx-v6-test", "ctrl", []string{stunURL}, Callbacks{
		SendCandidate: func(_ string, cand webrtc.ICECandidateInit) error {
			if strings.Contains(cand.Candidate, " typ srflx ") {
				select {
				case srflxCh <- cand:
				default:
				}
			}
			return nil
		},
	}, nil)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	// Offerer with UDP6 enabled
	var ctrlSE webrtc.SettingEngine
	ctrlSE.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP6})
	ctrlAPI := webrtc.NewAPI(webrtc.WithSettingEngine(ctrlSE))
	ctrlPC, err := ctrlAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("ctrlPC: %v", err)
	}
	defer ctrlPC.Close()
	if _, err := ctrlPC.CreateDataChannel("ctl", nil); err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	offer, err := ctrlPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	if err := sess.HandleOffer(offer.SDP); err != nil {
		t.Fatalf("HandleOffer: %v", err)
	}

	// Wait for Host to emit an ephemeral srflx IPv6 candidate (port != fixedPort).
	var srflxCand webrtc.ICECandidateInit
	select {
	case srflxCand = <-srflxCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for Host srflx IPv6 candidate (diag=%+v)", sess.BuildHostDiag())
	}
	fields := strings.Fields(srflxCand.Candidate)
	if len(fields) < 8 {
		t.Fatalf("unexpected candidate format: %s", srflxCand.Candidate)
	}
	srflxPort := fields[5]
	t.Logf("Host fixed UDPMux IPv6 port=%d, ephemeral srflx IPv6 port=%s", fixedPort, srflxPort)
	if srflxPort == fmt.Sprintf("%d", fixedPort) {
		t.Fatalf("expected ephemeral srflx port != fixed port %d", fixedPort)
	}

	// Send a real STUN Binding Request from a standalone udp6 socket straight to the Host's srflx IPv6 port!
	probeAddr, err := net.ResolveUDPAddr("udp6", net.JoinHostPort(v6IP.String(), srflxPort))
	if err != nil {
		t.Fatalf("ResolveUDPAddr: %v", err)
	}
	probeConn, err := net.DialUDP("udp6", nil, probeAddr)
	if err != nil {
		t.Fatalf("DialUDP: %v", err)
	}
	defer probeConn.Close()
	_ = probeConn.SetReadDeadline(time.Now().Add(2 * time.Second))

	ufrag := ""
	if ld := sess.pc.LocalDescription(); ld != nil {
		for _, line := range strings.Split(ld.SDP, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "a=ice-ufrag:") {
				ufrag = strings.TrimPrefix(line, "a=ice-ufrag:")
				break
			}
		}
	}
	ctrlUfrag := ""
	for _, line := range strings.Split(offer.SDP, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "a=ice-ufrag:") {
			ctrlUfrag = strings.TrimPrefix(line, "a=ice-ufrag:")
			break
		}
	}
	req := stun.MustBuild(
		stun.TransactionID,
		stun.BindingRequest,
		stun.NewUsername(ufrag+":"+ctrlUfrag),
		stun.Fingerprint,
	)
	if _, err := probeConn.Write(req.Raw); err != nil {
		t.Fatalf("Write STUN to srflx IPv6 port: %v", err)
	}

	// Verify the Host's ephemeral srflx IPv6 socket is STILL OPEN and read loop increments bindingsRecv!
	deadline := time.Now().Add(2 * time.Second)
	var diag map[string]any
	for time.Now().Before(deadline) {
		diag = sess.BuildHostDiag()
		if v, ok := diag["bindingsRecv"].(int64); ok && v > 0 {
			t.Logf("srflx IPv6 socket received STUN binding request! bindingsRecv=%v", v)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("Host srflx IPv6 socket did NOT receive/count STUN Binding Request! diag=%+v", diag)
}
