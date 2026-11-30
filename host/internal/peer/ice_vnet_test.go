package peer

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/stun/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/webrtc/v4"
)

// startVNetSTUNServer runs a lightweight RFC 5389 STUN Binding server inside a vnet.Net.
func startVNetSTUNServer(t *testing.T, vnetNet transport.Net, listenIP string) (string, func()) {
	t.Helper()
	conn, err := vnetNet.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(listenIP), Port: 3478})
	if err != nil {
		t.Fatalf("stun ListenUDP: %v", err)
	}
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 1500)
		for {
			n, raddr, rErr := conn.ReadFrom(buf)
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
			ua, ok := raddr.(*net.UDPAddr)
			if !ok {
				continue
			}
			resp := stun.MustBuild(
				stun.NewTransactionIDSetter(req.TransactionID),
				stun.BindingSuccess,
				&stun.XORMappedAddress{
					IP:   ua.IP,
					Port: ua.Port,
				},
			)
			_, _ = conn.WriteTo(resp.Raw, raddr)
		}
	}()
	return fmt.Sprintf("stun:%s:3478", listenIP), func() {
		close(done)
		_ = conn.Close()
	}
}

// runVNetWebRTCPair runs a full Pion Offerer (Controller) <-> Answerer (Host) WebRTC handshake
// over virtual vnet networks using our exact production NewDualStackUDPMux + NewAPIWithConfig.
func runVNetWebRTCPair(
	t *testing.T,
	ctrlNet transport.Net,
	hostNet transport.Net,
	stunURLs []string,
	hostFixedPort int,
	hostMappedPublicIP string,
	timeout time.Duration,
) (connected bool, hostCands []webrtc.ICECandidate, ctrlCands []webrtc.ICECandidate) {
	t.Helper()

	// Host side: use our exact production NewDualStackUDPMux + NewAPIWithConfig
	var dualMux *DualStackUDPMux
	var err error
	if hostFixedPort > 0 {
		dualMux, err = NewDualStackUDPMux(hostFixedPort, nil, hostNet, nil)
		if err != nil {
			t.Fatalf("NewDualStackUDPMux(host): %v", err)
		}
		defer dualMux.Close()
	}
	var muxRef = dualMux.Mux
	hostAPI := NewAPIWithConfig(APIOptions{
		UDPMux:         muxRef,
		MappedPublicIP: hostMappedPublicIP,
		RegisterH264:   false,
		Net:            hostNet,
	})

	// Controller side: standard Pion peer on ctrlNet (simulating browser ICE)
	ctrlAPI := NewAPIWithConfig(APIOptions{
		RegisterH264: false,
		Net:          ctrlNet,
	})

	var iceServers []webrtc.ICEServer
	if len(stunURLs) > 0 {
		iceServers = append(iceServers, webrtc.ICEServer{URLs: stunURLs})
	}
	pcCtrl, err := ctrlAPI.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		t.Fatalf("ctrl NewPeerConnection: %v", err)
	}
	defer pcCtrl.Close()

	pcHost, err := hostAPI.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		t.Fatalf("host NewPeerConnection: %v", err)
	}
	defer pcHost.Close()

	var mu sync.Mutex
	var hostPending, ctrlPending []webrtc.ICECandidateInit
	hostRemoteSet, ctrlRemoteSet := false, false

	// Trickle ICE in both directions (handles candidates arriving before or after SDP!)
	pcCtrl.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		mu.Lock()
		ctrlCands = append(ctrlCands, *c)
		if !hostRemoteSet {
			hostPending = append(hostPending, init)
			mu.Unlock()
			return
		}
		mu.Unlock()
		_ = pcHost.AddICECandidate(init)
	})
	pcHost.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		mu.Lock()
		hostCands = append(hostCands, *c)
		if !ctrlRemoteSet {
			ctrlPending = append(ctrlPending, init)
			mu.Unlock()
			return
		}
		mu.Unlock()
		_ = pcCtrl.AddICECandidate(init)
	})

	dcOpenCh := make(chan struct{}, 1)
	dc, err := pcCtrl.CreateDataChannel("ctl", nil)
	if err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	dc.OnOpen(func() {
		select {
		case dcOpenCh <- struct{}{}:
		default:
		}
	})

	offer, err := pcCtrl.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	if err := pcCtrl.SetLocalDescription(offer); err != nil {
		t.Fatalf("ctrl SetLocalDescription: %v", err)
	}

	if err := pcHost.SetRemoteDescription(offer); err != nil {
		t.Fatalf("host SetRemoteDescription: %v", err)
	}
	mu.Lock()
	hostRemoteSet = true
	hp := append([]webrtc.ICECandidateInit(nil), hostPending...)
	hostPending = nil
	mu.Unlock()
	for _, c := range hp {
		_ = pcHost.AddICECandidate(c)
	}

	answer, err := pcHost.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	if err := pcHost.SetLocalDescription(answer); err != nil {
		t.Fatalf("host SetLocalDescription: %v", err)
	}

	if err := pcCtrl.SetRemoteDescription(answer); err != nil {
		t.Fatalf("ctrl SetRemoteDescription: %v", err)
	}
	mu.Lock()
	ctrlRemoteSet = true
	cp := append([]webrtc.ICECandidateInit(nil), ctrlPending...)
	ctrlPending = nil
	mu.Unlock()
	for _, c := range cp {
		_ = pcCtrl.AddICECandidate(c)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	select {
	case <-dcOpenCh:
		return true, hostCands, ctrlCands
	case <-ctx.Done():
		return false, hostCands, ctrlCands
	}
}

func TestVNet_ICE_Scenarios(t *testing.T) {
	lf := logging.NewDefaultLoggerFactory()

	t.Run("A_EIM_APDF_BothSides_HomeToCompany", func(t *testing.T) {
		wan, err := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "0.0.0.0/0",
			MinDelay:      10 * time.Millisecond,
			MaxJitter:     5 * time.Millisecond,
			QueueSize:     128,
			LoggerFactory: lf,
		})
		if err != nil {
			t.Fatalf("wan router: %v", err)
		}
		stunNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"1.2.3.10"}})
		if err != nil {
			t.Fatalf("stunNet: %v", err)
		}
		if err := wan.AddNet(stunNet); err != nil {
			t.Fatalf("add stunNet: %v", err)
		}

		// Home NAT: EIM + APDF
		homeNAT, err := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "192.168.1.0/24",
			StaticIPs:     []string{"1.2.3.20"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		if err != nil {
			t.Fatalf("homeNAT: %v", err)
		}
		ctrlNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"192.168.1.50"}})
		if err != nil {
			t.Fatalf("ctrlNet: %v", err)
		}
		if err := homeNAT.AddNet(ctrlNet); err != nil {
			t.Fatalf("homeNAT.AddNet: %v", err)
		}
		if err := wan.AddRouter(homeNAT); err != nil {
			t.Fatalf("wan.AddRouter(homeNAT): %v", err)
		}

		// Company NAT: EIM + APDF
		compNAT, err := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "10.0.0.0/24",
			StaticIPs:     []string{"1.2.3.30"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		if err != nil {
			t.Fatalf("compNAT: %v", err)
		}
		hostNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.0.0.50"}})
		if err != nil {
			t.Fatalf("hostNet: %v", err)
		}
		if err := compNAT.AddNet(hostNet); err != nil {
			t.Fatalf("compNAT.AddNet: %v", err)
		}
		if err := wan.AddRouter(compNAT); err != nil {
			t.Fatalf("wan.AddRouter(compNAT): %v", err)
		}

		if err := wan.Start(); err != nil {
			t.Fatalf("wan.Start: %v", err)
		}
		defer wan.Stop()

		stunURL, stopSTUN := startVNetSTUNServer(t, stunNet, "1.2.3.10")
		defer stopSTUN()

		ok, hostCands, _ := runVNetWebRTCPair(t, ctrlNet, hostNet, []string{stunURL}, 46651, "", 10*time.Second)
		if !ok {
			t.Fatalf("EIM+APDF both sides MUST connect via hole punching! hostCands=%d", len(hostCands))
		}
		hasHostFixedPort := false
		hasSrflx := false
		for _, c := range hostCands {
			if c.Typ == webrtc.ICECandidateTypeHost && c.Port == 46651 {
				hasHostFixedPort = true
			}
			if c.Typ == webrtc.ICECandidateTypeSrflx {
				hasSrflx = true
			}
		}
		if !hasHostFixedPort {
			t.Fatalf("expected Host host candidate on fixed UDPMux port 46651, got %+v", hostCands)
		}
		if !hasSrflx {
			t.Fatalf("expected Host srflx candidate, got %+v", hostCands)
		}
	})

	t.Run("B_DoubleNAT_HostSide_EIM", func(t *testing.T) {
		wan, _ := vnet.NewRouter(&vnet.RouterConfig{CIDR: "0.0.0.0/0", MinDelay: 10 * time.Millisecond, LoggerFactory: lf})
		stunNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"1.2.4.10"}})
		_ = wan.AddNet(stunNet)

		homeNAT, _ := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "192.168.2.0/24",
			StaticIPs:     []string{"1.2.4.20"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		ctrlNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"192.168.2.50"}})
		if err := homeNAT.AddNet(ctrlNet); err != nil {
			t.Fatalf("homeNAT.AddNet: %v", err)
		}
		if err := wan.AddRouter(homeNAT); err != nil {
			t.Fatalf("wan.AddRouter(homeNAT): %v", err)
		}

		// Outer ISP/CGNAT (EIM) -> Inner Router (EIM) -> Host
		outerNAT, _ := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "100.64.0.0/24",
			StaticIPs:     []string{"1.2.4.30"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		innerNAT, _ := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "10.10.0.0/24",
			StaticIPs:     []string{"100.64.0.2"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		hostNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.10.0.50"}})
		_ = innerNAT.AddNet(hostNet)
		_ = outerNAT.AddRouter(innerNAT)
		_ = wan.AddRouter(outerNAT)

		if err := wan.Start(); err != nil {
			t.Fatalf("wan.Start: %v", err)
		}
		defer wan.Stop()

		stunURL, stopSTUN := startVNetSTUNServer(t, stunNet, "1.2.4.10")
		defer stopSTUN()

		ok, _, _ := runVNetWebRTCPair(t, ctrlNet, hostNet, []string{stunURL}, 46652, "", 10*time.Second)
		if !ok {
			t.Fatalf("Double NAT (EIM) on Host side MUST connect via hole punching!")
		}
	})

	t.Run("C_SymmetricController_ConeHost", func(t *testing.T) {
		wan, _ := vnet.NewRouter(&vnet.RouterConfig{CIDR: "0.0.0.0/0", MinDelay: 10 * time.Millisecond, LoggerFactory: lf})
		stunNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"1.2.5.10"}})
		_ = wan.AddNet(stunNet)

		// Symmetric NAT (APDM) on Controller
		symNAT, _ := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "192.168.3.0/24",
			StaticIPs:     []string{"1.2.5.20"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointAddrPortDependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		ctrlNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"192.168.3.50"}})
		_ = symNAT.AddNet(ctrlNet)
		_ = wan.AddRouter(symNAT)

		// Full-Cone / UPnP-mapped (1:1) Host: Symmetric Controller CAN connect directly because Host port is open/reachable!
		coneNAT, _ := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "10.20.0.0/24",
			StaticIPs:     []string{"1.2.5.30"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointIndependent,
			},
		})
		hostNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.20.0.50"}})
		_ = coneNAT.AddNet(hostNet)
		_ = wan.AddRouter(coneNAT)

		if err := wan.Start(); err != nil {
			t.Fatalf("wan.Start: %v", err)
		}
		defer wan.Stop()

		stunURL, stopSTUN := startVNetSTUNServer(t, stunNet, "1.2.5.10")
		defer stopSTUN()

		// Expected: Symmetric Controller + Full-Cone (EIM+EIF / UPnP open) Host SUCCEEDS via prflx on Host!
		// (Note: Symmetric Controller + Restricted/APDF Host without UPnP cannot connect P2P without TURN.)
		ok, _, _ := runVNetWebRTCPair(t, ctrlNet, hostNet, []string{stunURL}, 46653, "", 10*time.Second)
		if !ok {
			t.Fatalf("Symmetric Controller + Full-Cone (EIM+EIF) Host should succeed via prflx!")
		}
	})

	t.Run("D_DirectNoNAT_StatefulFirewallBothSides", func(t *testing.T) {
		wan, _ := vnet.NewRouter(&vnet.RouterConfig{CIDR: "0.0.0.0/0", MinDelay: 10 * time.Millisecond, LoggerFactory: lf})

		fwA, _ := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "10.30.1.0/24",
			StaticIPs:     []string{"1.2.6.20"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		ctrlNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.30.1.50"}})
		_ = fwA.AddNet(ctrlNet)
		_ = wan.AddRouter(fwA)

		fwB, _ := vnet.NewRouter(&vnet.RouterConfig{
			CIDR:          "10.30.2.0/24",
			StaticIPs:     []string{"1.2.6.30"},
			LoggerFactory: lf,
			NATType: &vnet.NATType{
				Mode:              vnet.NATModeNormal,
				MappingBehavior:   vnet.EndpointIndependent,
				FilteringBehavior: vnet.EndpointAddrPortDependent,
			},
		})
		hostNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.30.2.50"}})
		_ = fwB.AddNet(hostNet)
		_ = wan.AddRouter(fwB)

		stunNet, _ := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"1.2.6.10"}})
		_ = wan.AddNet(stunNet)

		if err := wan.Start(); err != nil {
			t.Fatalf("wan.Start: %v", err)
		}
		defer wan.Stop()

		stunURL, stopSTUN := startVNetSTUNServer(t, stunNet, "1.2.6.10")
		defer stopSTUN()

		// Both sides behind stateful APDF firewalls + Host has mapped global address on fixed UDPMux port 46654:
		ok, hostCands, _ := runVNetWebRTCPair(t, ctrlNet, hostNet, []string{stunURL}, 46654, "1.2.6.30", 10*time.Second)
		if !ok {
			t.Fatalf("Direct routing with stateful firewalls on both sides MUST connect!")
		}
		// Verify mapped global IP candidate was attached directly to fixed UDPMux port 46654!
		hasMappedFixed := false
		for _, c := range hostCands {
			if c.Address == "1.2.6.30" && c.Port == 46654 {
				hasMappedFixed = true
			}
		}
		if !hasMappedFixed {
			t.Fatalf("expected mapped public candidate 1.2.6.30:46654 on fixed UDPMux port, got %+v", hostCands)
		}
	})
}
