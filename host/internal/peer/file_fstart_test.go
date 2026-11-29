//go:build windows

package peer

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// TestHostAlwaysRepliesToFstart verifies that Host ALWAYS responds to `fstart` with either
// `fready` (on success) or `ferror` (with exact reason on permission/login failure), never silent.
func TestHostAlwaysRepliesToFstart(t *testing.T) {
	cases := []struct {
		name       string
		wrapperErr error
		wantType   string
		wantReason string
	}{
		{
			name:       "permission_error_replies_ferror",
			wrapperErr: errors.New("Cần đăng nhập Windows để dùng tính năng này"),
			wantType:   "ferror",
			wantReason: "Cần đăng nhập Windows để dùng tính năng này",
		},
		{
			name:       "success_replies_fready",
			wrapperErr: nil,
			wantType:   "fready",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := NewAPIWithOptions(nil, nil, "", false)
			ctrlPC, err := api.NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatalf("ctrlPC: %v", err)
			}
			defer ctrlPC.Close()

			ctlDC, err := ctrlPC.CreateDataChannel("ctl", nil)
			if err != nil {
				t.Fatalf("create ctl: %v", err)
			}

			gotCh := make(chan map[string]any, 4)
			ctlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
				if !msg.IsString {
					return
				}
				var m map[string]any
				if json.Unmarshal(msg.Data, &m) == nil {
					if m["t"] == "fready" || m["t"] == "ferror" {
						gotCh <- m
					}
				}
			})

			tmpDir := t.TempDir()
			var hostSess *Session
			hostSess, err = NewSession(api, nil, "s-test", "peer-1", nil, Callbacks{
				SendAnswer: func(_ string, sdp string) error {
					return ctrlPC.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp})
				},
				SendCandidate: func(_ string, cand webrtc.ICECandidateInit) error {
					return ctrlPC.AddICECandidate(cand)
				},
				FileOpWrapper: func(fn func(profileDir string) error) error {
					if tc.wrapperErr != nil {
						return tc.wrapperErr
					}
					return fn(tmpDir)
				},
			}, nil)
			if err != nil {
				t.Fatalf("NewSession: %v", err)
			}
			defer hostSess.Close()

			ctrlPC.OnICECandidate(func(c *webrtc.ICECandidate) {
				if c != nil {
					_ = hostSess.AddICECandidate(c.ToJSON())
				}
			})

			offer, err := ctrlPC.CreateOffer(nil)
			if err != nil {
				t.Fatalf("CreateOffer: %v", err)
			}
			if err := ctrlPC.SetLocalDescription(offer); err != nil {
				t.Fatalf("SetLocalDescription: %v", err)
			}
			if err := hostSess.HandleOffer(offer.SDP); err != nil {
				t.Fatalf("HandleOffer: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := hostSess.WaitReady(ctx); err != nil {
				t.Fatalf("WaitReady: %v", err)
			}

			// Send fstart over ctl DataChannel
			if err := ctlDC.SendText(`{"t":"fstart","id":"0123456789abcdef0123456789abcdef","name":"photo.jpg","size":1024}`); err != nil {
				t.Fatalf("SendText(fstart): %v", err)
			}

			select {
			case resp := <-gotCh:
				if resp["t"] != tc.wantType {
					t.Fatalf("got t=%v, want %s (full=%v)", resp["t"], tc.wantType, resp)
				}
				if tc.wantReason != "" && resp["reason"] != tc.wantReason {
					t.Fatalf("got reason=%v, want %q", resp["reason"], tc.wantReason)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("Host did not reply to fstart within 3s")
			}
		})
	}
}
