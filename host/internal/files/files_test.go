//go:build windows

package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestUniqueFilenameCollision(t *testing.T) {
	dir := t.TempDir()
	n1, p1 := UniqueFilename(dir, "report.pdf")
	if n1 != "report.pdf" {
		t.Fatalf("got %q, want report.pdf", n1)
	}
	_ = os.WriteFile(p1, []byte("a"), 0o644)

	n2, p2 := UniqueFilename(dir, "report.pdf")
	if n2 != "report (1).pdf" {
		t.Fatalf("got %q, want report (1).pdf", n2)
	}
	_ = os.WriteFile(p2, []byte("b"), 0o644)

	n3, _ := UniqueFilename(dir, "report.pdf")
	if n3 != "report (2).pdf" {
		t.Fatalf("got %q, want report (2).pdf", n3)
	}
}

func TestPathTraversalAndOutsideRootBlocked(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	roots := []RootEntry{{Label: "Allowed", Path: rootDir}}

	insideFile := filepath.Join(rootDir, "ok.txt")
	_ = os.WriteFile(insideFile, []byte("hi"), 0o644)
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("no"), 0o644)

	if _, err := ValidatePath(insideFile, roots); err != nil {
		t.Fatalf("valid inside file rejected: %v", err)
	}
	if _, err := ValidatePath(filepath.Join(rootDir, "..", "secret.txt"), roots); err == nil {
		t.Fatalf("path traversal '..' must be rejected")
	}
	if _, err := ValidatePath(outsideFile, roots); err == nil {
		t.Fatalf("path outside allowed root must be rejected")
	}
}

func TestReceiverSHA256VerifyMismatchAndCancelDeletesPart(t *testing.T) {
	dir := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	payload := []byte("Xin chào tiếng Việt — MiniRemote Phase 7!")
	h := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(h[:])

	// 1. Valid transfer -> renamed to final file, .part gone
	rec, err := NewReceiver(dir, id, "hello.txt", int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.WriteChunk(0, payload); err != nil {
		t.Fatal(err)
	}
	if err := rec.Finish(wantHex); err != nil {
		t.Fatalf("Finish valid: %v", err)
	}
	if _, err := os.Stat(rec.PartPath); !os.IsNotExist(err) {
		t.Fatalf(".part file should not exist after Finish")
	}
	got, _ := os.ReadFile(rec.FinalPath)
	if string(got) != string(payload) {
		t.Fatalf("file content mismatch")
	}

	// 2. Bad SHA-256 -> error + .part deleted
	recBad, err := NewReceiver(dir, id, "bad.txt", int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	_ = recBad.WriteChunk(0, payload)
	if err := recBad.Finish("0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatalf("expected sha256 mismatch error")
	}
	if _, err := os.Stat(recBad.PartPath); !os.IsNotExist(err) {
		t.Fatalf(".part file must be deleted on hash mismatch")
	}

	// 3. Cancel mid-transfer -> .part deleted
	recCancel, err := NewReceiver(dir, id, "cancel.txt", 1000)
	if err != nil {
		t.Fatal(err)
	}
	_ = recCancel.WriteChunk(0, payload)
	recCancel.Abort()
	if _, err := os.Stat(recCancel.PartPath); !os.IsNotExist(err) {
		t.Fatalf(".part file must be deleted on Abort")
	}
}

func TestTwoPeer200MBBidirectionalTransfer(t *testing.T) {
	const fileSize = 200 * 1024 * 1024 // 200 MB
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "source200mb.bin")

	// Create 200 MB synthetic file by repeating a 1 MB random block (fast, non-trivial data)
	block := make([]byte, 1024*1024)
	if _, err := rand.Read(block); err != nil {
		t.Fatal(err)
	}
	sf, err := os.Create(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	srcHasher := sha256.New()
	for i := 0; i < 200; i++ {
		block[0] = byte(i)
		if _, err := sf.Write(block); err != nil {
			t.Fatal(err)
		}
		_, _ = srcHasher.Write(block)
	}
	_ = sf.Close()
	expectedHash := hex.EncodeToString(srcHasher.Sum(nil))

	var se webrtc.SettingEngine
	se.SetIncludeLoopbackCandidate(true)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))

	pcA, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pcA.Close()
	pcB, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pcB.Close()

	pcA.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			_ = pcB.AddICECandidate(c.ToJSON())
		}
	})
	pcB.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			_ = pcA.AddICECandidate(c.ToJSON())
		}
	})

	runTransfer := func(label, idHex string, senderPC, receiverPC *webrtc.PeerConnection, inFile, outDir string) float64 {
		recvDone := make(chan error, 1)
		rec, err := NewReceiver(outDir, idHex, label+".bin", fileSize)
		if err != nil {
			t.Fatal(err)
		}
		defer rec.Abort()

		receiverPC.OnDataChannel(func(dc *webrtc.DataChannel) {
			if dc.Label() != "file-"+idHex {
				return
			}
			dc.OnMessage(func(msg webrtc.DataChannelMessage) {
				if msg.IsString && string(msg.Data) == "DONE" {
					recvDone <- rec.Finish(expectedHash)
					return
				}
				_, seq, payload, err := DecodeChunkFrame(msg.Data)
				if err != nil {
					recvDone <- err
					return
				}
				if err := rec.WriteChunk(seq, payload); err != nil {
					recvDone <- err
				}
			})
		})

		ordered := true
		dc, err := senderPC.CreateDataChannel("file-"+idHex, &webrtc.DataChannelInit{Ordered: &ordered})
		if err != nil {
			t.Fatal(err)
		}
		openCh := make(chan struct{})
		dc.OnOpen(func() { close(openCh) })

		// Initial SDP handshake only needed once (on first transfer)
		if senderPC.SignalingState() == webrtc.SignalingStateStable && senderPC.RemoteDescription() == nil {
			offer, err := senderPC.CreateOffer(nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = senderPC.SetLocalDescription(offer)
			_ = receiverPC.SetRemoteDescription(offer)
			ans, err := receiverPC.CreateAnswer(nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = receiverPC.SetLocalDescription(ans)
			_ = senderPC.SetRemoteDescription(ans)
		}

		select {
		case <-openCh:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: datachannel open timeout", label)
		}

		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		gotHash, err := SendFileOverDataChannel(ctx, dc, inFile, idHex, DefaultChunkSize64K, nil)
		if err != nil {
			t.Fatalf("%s send failed: %v", label, err)
		}
		if gotHash != expectedHash {
			t.Fatalf("%s sender hash mismatch", label)
		}
		if err := dc.SendText("DONE"); err != nil {
			t.Fatal(err)
		}
		if err := <-recvDone; err != nil {
			t.Fatalf("%s receiver finish failed: %v", label, err)
		}
		elapsed := time.Since(t0).Seconds()
		mbps := 200.0 / elapsed
		t.Logf("%s: 200 MB transferred & SHA-256 verified in %.2fs (%.1f MB/s)", label, elapsed, mbps)
		return mbps
	}

	// Direction 1: A -> B (200 MB)
	outB := filepath.Join(tmpDir, "outB")
	mbpsAB := runTransfer("AtoB", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", pcA, pcB, srcPath, outB)

	// Direction 2: B -> A (200 MB)
	outA := filepath.Join(tmpDir, "outA")
	mbpsBA := runTransfer("BtoA", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", pcB, pcA, filepath.Join(outB, "AtoB.bin"), outA)

	if mbpsAB <= 0 || mbpsBA <= 0 {
		t.Fatalf("unexpected throughput: AB=%.1f BA=%.1f", mbpsAB, mbpsBA)
	}
}
