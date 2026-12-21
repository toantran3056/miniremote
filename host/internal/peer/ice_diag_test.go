package peer

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/webrtc/v4"

	"miniremote/host/internal/config"
)

func TestBuildHostDiag_CountsChecksSentWithoutUDPMux(t *testing.T) {
	wan, err := vnet.NewRouter(&vnet.RouterConfig{
		CIDR:          "0.0.0.0/0",
		MinDelay:      2 * time.Millisecond,
		QueueSize:     64,
		LoggerFactory: logging.NewDefaultLoggerFactory(),
	})
	if err != nil {
		t.Fatalf("wan router: %v", err)
	}
	hostNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.99.0.2"}})
	if err != nil {
		t.Fatalf("hostNet: %v", err)
	}
	if err := wan.AddNet(hostNet); err != nil {
		t.Fatalf("AddNet: %v", err)
	}
	if err := wan.Start(); err != nil {
		t.Fatalf("wan.Start: %v", err)
	}
	defer wan.Stop()

	// Ephemeral fallback: UDPMux is nil, Net is hostNet -> NewAPIWithConfig wraps Net with stunObservingNet.
	hostAPI := NewAPIWithConfig(APIOptions{
		Config:       config.DefaultConfig(),
		UDPMux:       nil,
		RegisterH264: false,
		Net:          hostNet,
	})

	sess, err := NewSession(hostAPI, config.DefaultConfig(), "ephemeral-diag-test", "ctrl-pub", nil, Callbacks{}, nil)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	// Offerer with an unreachable remote candidate so Host sends STUN checks on its ephemeral socket.
	ctrlAPI := NewAPIWithConfig(APIOptions{RegisterH264: false, Net: hostNet})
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
	_ = sess.AddICECandidate(webrtc.ICECandidateInit{
		Candidate: "candidate:1 1 udp 2130706431 192.0.2.55 45000 typ host generation 0",
	})

	// Wait briefly for Pion ICE agent to send connectivity checks on the ephemeral socket.
	deadline := time.Now().Add(3 * time.Second)
	var checksSent int64
	for time.Now().Before(deadline) {
		diag := sess.BuildHostDiag()
		if v, ok := diag["checksSent"].(int64); ok && v > 0 {
			checksSent = v
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if checksSent <= 0 {
		t.Fatalf("expected checksSent > 0 on ephemeral socket fallback (UDPMux=nil), got %d (diag=%+v)", checksSent, sess.BuildHostDiag())
	}
}

func TestNewDualStackUDPMux_ReportsDetailedErrorOnBindFailure(t *testing.T) {
	wan, err := vnet.NewRouter(&vnet.RouterConfig{
		CIDR:          "0.0.0.0/0",
		LoggerFactory: logging.NewDefaultLoggerFactory(),
	})
	if err != nil {
		t.Fatalf("wan router: %v", err)
	}
	vNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.77.0.10"}})
	if err != nil {
		t.Fatalf("vnet.NewNet: %v", err)
	}
	if err := wan.AddNet(vNet); err != nil {
		t.Fatalf("AddNet: %v", err)
	}
	if err := wan.Start(); err != nil {
		t.Fatalf("wan.Start: %v", err)
	}
	defer wan.Stop()

	const port = 47777
	// Occupy the exact IP+port so NewDualStackUDPMux fails to bind.
	occ, err := vNet.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("10.77.0.10"), Port: port})
	if err != nil {
		t.Fatalf("occupy ListenUDP: %v", err)
	}
	defer occ.Close()

	_, dmErr := NewDualStackUDPMux(port, nil, vNet, nil)
	if dmErr == nil {
		t.Fatalf("expected NewDualStackUDPMux to fail when port %d is occupied", port)
	}
	msg := dmErr.Error()
	if !strings.Contains(msg, "47777") || !strings.Contains(msg, "10.77.0.10") {
		t.Fatalf("expected detailed bind error containing port and masked/LAN IP, got: %s", msg)
	}
}

func TestExtractLocalCandidatesFromSDP_PreservesMidAndSkipsComp2(t *testing.T) {
	sdpText := strings.Join([]string{
		"v=0",
		"a=group:BUNDLE 0 1",
		"m=video 9 UDP/TLS/RTP/SAVPF 106",
		"a=mid:0",
		"a=rtcp-mux",
		"a=candidate:111 1 udp 2130706431 192.168.1.16 45678 typ host generation 0",
		"a=candidate:111 2 udp 2130706431 192.168.1.16 45678 typ host generation 0",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
		"a=mid:1",
		"a=candidate:222 1 udp 2130706431 192.168.1.16 45678 typ host generation 0",
	}, "\r\n")

	cands := extractLocalCandidatesFromSDP(sdpText)
	if len(cands) != 2 {
		t.Fatalf("expected 2 component-1 candidates (skipping comp 2 under rtcp-mux), got %d: %+v", len(cands), cands)
	}
	if cands[0].SDPMid == nil || *cands[0].SDPMid != "0" || cands[0].SDPMLineIndex == nil || *cands[0].SDPMLineIndex != 0 {
		t.Fatalf("cand[0] unexpected mid/index: %+v", cands[0])
	}
	if cands[1].SDPMid == nil || *cands[1].SDPMid != "1" || cands[1].SDPMLineIndex == nil || *cands[1].SDPMLineIndex != 1 {
		t.Fatalf("cand[1] unexpected mid/index: %+v", cands[1])
	}
}
