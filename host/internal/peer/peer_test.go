package peer

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"miniremote/host/internal/config"
)

func TestInProcessPeerConnectionPingAndICERestart(t *testing.T) {
	cfg := config.DefaultConfig()
	var se webrtc.SettingEngine
	se.SetIncludeLoopbackCandidate(true)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))

	// Simulated Controller PeerConnection (Offerer)
	ctrlPC, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("new controller pc: %v", err)
	}
	defer ctrlPC.Close()

	var hostSess *Session
	hostSess, err = NewSession(
		api,
		cfg,
		nil,
		"sess-test-1",
		"ctrl-pub-test",
		nil,
		false,
		Callbacks{
			SendAnswer: func(_ string, sdp string) error {
				return ctrlPC.SetRemoteDescription(webrtc.SessionDescription{
					Type: webrtc.SDPTypeAnswer,
					SDP:  sdp,
				})
			},
			SendCandidate: func(_ string, cand webrtc.ICECandidateInit) error {
				return ctrlPC.AddICECandidate(cand)
			},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("new host session: %v", err)
	}
	defer hostSess.Close()

	ctrlPC.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		_ = hostSess.AddICECandidate(c.ToJSON())
	})

	orderedTrue := true
	orderedFalse := false
	maxRetrans0 := uint16(0)

	ctlDC, err := ctrlPC.CreateDataChannel("ctl", &webrtc.DataChannelInit{Ordered: &orderedTrue})
	if err != nil {
		t.Fatalf("create ctl dc: %v", err)
	}
	mouseDC, err := ctrlPC.CreateDataChannel("mouse", &webrtc.DataChannelInit{
		Ordered:        &orderedFalse,
		MaxRetransmits: &maxRetrans0,
	})
	if err != nil {
		t.Fatalf("create mouse dc: %v", err)
	}

	ctlOpen := make(chan struct{})
	mouseOpen := make(chan struct{})
	pongCh := make(chan int, 4)

	ctlDC.OnOpen(func() { close(ctlOpen) })
	mouseDC.OnOpen(func() { close(mouseOpen) })
	ctlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !msg.IsString {
			return
		}
		var m struct {
			T  string `json:"t"`
			ID int    `json:"id"`
		}
		if err := json.Unmarshal(msg.Data, &m); err == nil && m.T == "pong" {
			pongCh <- m.ID
		}
	})

	// 1. Initial Offer -> Answer handshake
	offer, err := ctrlPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	if err := ctrlPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local offer: %v", err)
	}
	if err := hostSess.HandleOffer(offer.SDP); err != nil {
		t.Fatalf("host handle offer: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	select {
	case <-ctlOpen:
	case <-ctx.Done():
		t.Fatal("timeout waiting for ctl DataChannel open")
	}
	select {
	case <-mouseOpen:
	case <-ctx.Done():
		t.Fatal("timeout waiting for mouse DataChannel open")
	}

	// 2. Verify ctl ping -> pong
	if err := ctlDC.SendText(`{"t":"ping","id":1,"ts":1000}`); err != nil {
		t.Fatalf("send ping 1: %v", err)
	}
	select {
	case id := <-pongCh:
		if id != 1 {
			t.Fatalf("expected pong id 1, got %d", id)
		}
	case <-ctx.Done():
		t.Fatal("timeout waiting for pong 1")
	}

	// 3. Verify DTLS fingerprint was verified against signed SDP
	hostSess.verifyDTLSFingerprint()
	hostSess.mu.Lock()
	verified := hostSess.dtlsVerified
	hostSess.mu.Unlock()
	if !verified {
		t.Fatal("expected DTLS fingerprint to be verified")
	}

	// 4. Verify ICE Restart renegotiation on same session
	restartOffer, err := ctrlPC.CreateOffer(&webrtc.OfferOptions{ICERestart: true})
	if err != nil {
		t.Fatalf("create ice restart offer: %v", err)
	}
	if err := ctrlPC.SetLocalDescription(restartOffer); err != nil {
		t.Fatalf("set local ice restart offer: %v", err)
	}
	if err := hostSess.HandleOffer(restartOffer.SDP); err != nil {
		t.Fatalf("host handle ice restart offer: %v", err)
	}

	// Send second ping after ICE restart
	if err := ctlDC.SendText(`{"t":"ping","id":2,"ts":2000}`); err != nil {
		t.Fatalf("send ping 2: %v", err)
	}
	select {
	case id := <-pongCh:
		if id != 2 {
			t.Fatalf("expected pong id 2 after ICE restart, got %d", id)
		}
	case <-ctx.Done():
		t.Fatal("timeout waiting for pong 2 after ICE restart")
	}
}
