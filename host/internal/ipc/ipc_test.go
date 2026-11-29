//go:build windows

package ipc

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"miniremote/host/internal/winutil"
)

func TestFramingAndVideoPayload(t *testing.T) {
	var buf bytes.Buffer
	ts := time.Now().UnixNano()
	annexB := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84}
	payload := EncodeVideoPayload(ts, true, annexB)

	if err := WriteFrame(&buf, MsgVideoFrame, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	mt, got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if mt != MsgVideoFrame {
		t.Fatalf("msgType = %d, want %d", mt, MsgVideoFrame)
	}
	gotTS, gotKey, gotAnnexB, err := DecodeVideoPayload(got)
	if err != nil {
		t.Fatalf("DecodeVideoPayload: %v", err)
	}
	if gotTS != ts || !gotKey || !bytes.Equal(gotAnnexB, annexB) {
		t.Fatalf("decoded mismatch: ts=%d key=%v len=%d", gotTS, gotKey, len(gotAnnexB))
	}
}

func TestLatestVideoSlot(t *testing.T) {
	slot := NewLatestVideoSlot()
	defer slot.Close()

	// P-frame overwritten by newer P-frame
	slot.Push(VideoFrame{CaptureUnixNano: 1, IsKey: false, Data: []byte{1}})
	slot.Push(VideoFrame{CaptureUnixNano: 2, IsKey: false, Data: []byte{2}})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	f, ok := slot.Pop(ctx)
	if !ok || f.CaptureUnixNano != 2 {
		t.Fatalf("got frame %+v ok=%v, want ts=2", f, ok)
	}
	if slot.Dropped() != 1 {
		t.Fatalf("dropped = %d, want 1", slot.Dropped())
	}

	// Keyframe must not be overwritten by a subsequent P-frame
	slot.Push(VideoFrame{CaptureUnixNano: 10, IsKey: true, Data: []byte{10}})
	slot.Push(VideoFrame{CaptureUnixNano: 11, IsKey: false, Data: []byte{11}})
	f, ok = slot.Pop(ctx)
	if !ok || !f.IsKey || f.CaptureUnixNano != 10 {
		t.Fatalf("expected preserved keyframe ts=10, got %+v", f)
	}
	if slot.Dropped() != 2 {
		t.Fatalf("dropped = %d, want 2", slot.Dropped())
	}
}

func TestNamedPipeRoundTripAndVerifyClientExe(t *testing.T) {
	pipeName := fmt.Sprintf(`\\.\pipe\MiniRemote-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	// Empty SDDL uses current user's default security descriptor (works in non-elevated tests).
	ln, err := ListenPipe(pipeName, "")
	if err != nil {
		t.Fatalf("ListenPipe: %v", err)
	}
	defer ln.Close()

	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	srvErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		defer conn.Close()

		if err := conn.VerifyClientExecutable(selfExe); err != nil {
			srvErr <- fmt.Errorf("VerifyClientExecutable(self) failed: %w", err)
			return
		}
		if err := conn.VerifyClientExecutable(`C:\Windows\System32\notepad.exe`); err == nil {
			srvErr <- fmt.Errorf("VerifyClientExecutable(notepad) unexpectedly succeeded")
			return
		}

		fc := NewFrameConn(conn)
		mt, payload, err := fc.Recv()
		if err != nil {
			srvErr <- err
			return
		}
		if err := fc.Send(mt, payload); err != nil {
			srvErr <- err
			return
		}
		srvErr <- nil
	}()

	cli, err := DialPipe(pipeName, 3*time.Second)
	if err != nil {
		t.Fatalf("DialPipe: %v", err)
	}
	defer cli.Close()

	fc := NewFrameConn(cli)
	want := []byte(`{"cmd":"ping"}`)
	if err := fc.Send(MsgControl, want); err != nil {
		t.Fatalf("client Send: %v", err)
	}
	mt, got, err := fc.Recv()
	if err != nil {
		t.Fatalf("client Recv: %v", err)
	}
	if mt != MsgControl || !bytes.Equal(got, want) {
		t.Fatalf("echo mismatch: type=%d payload=%q", mt, got)
	}
	if err := <-srvErr; err != nil {
		t.Fatalf("server error: %v", err)
	}
}

func TestHostNamedMutexMutualExclusion(t *testing.T) {
	name := fmt.Sprintf(`Local\MiniRemoteTestMutex-%d-%d`, os.Getpid(), time.Now().UnixNano())
	h1, err := winutil.AcquireNamedMutex(name)
	if err != nil {
		t.Fatalf("first AcquireNamedMutex: %v", err)
	}
	defer winutil.ReleaseMutex(h1)

	h2, err := winutil.AcquireNamedMutex(name)
	if err != winutil.ErrHostAlreadyRunning {
		if h2 != 0 {
			winutil.ReleaseMutex(h2)
		}
		t.Fatalf("second AcquireNamedMutex = %v, want ErrHostAlreadyRunning", err)
	}
}
