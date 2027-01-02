//go:build windows

package ipc

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
)

func pipePair(t *testing.T) (server, client *PipeConn) {
	t.Helper()
	name := fmt.Sprintf(`\\.\pipe\MiniRemote-stress-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ln, err := ListenPipe(name, "")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ch := make(chan *PipeConn, 1)
	go func() {
		c, _ := ln.Accept()
		ch <- c
	}()
	client, err = DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if server = <-ch; server == nil {
		t.Fatal("Accept failed")
	}
	return server, client
}

//go:noinline
func growStack(n int) int {
	var b [512]byte
	b[n%512] = 1
	if n == 0 {
		return int(b[0])
	}
	return growStack(n-1) + int(b[3])
}

// Goroutine stacks move when they grow or the GC shrinks them. Memory given to Windows for a pending
// read or write must not move with them, or the connection reports an end that never happened.
func TestPipeSurvivesStackMoves(t *testing.T) {
	sv, cl := pipePair(t)
	a, b := NewFrameConn(sv), NewFrameConn(cl)
	stop := make(chan struct{})
	gcDone := make(chan struct{})
	go func() {
		defer close(gcDone)
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
			}
		}
	}()
	errs := make(chan error, 2)
	go func() {
		for i := 0; ; i++ {
			if err := a.Send(MsgControl, make([]byte, 60)); err != nil {
				errs <- fmt.Errorf("send: %w", err)
				return
			}
			growStack(40)
			if i%3 == 0 {
				time.Sleep(time.Microsecond)
			}
		}
	}()
	go func() {
		for {
			mt, p, err := b.Recv()
			if err != nil || mt != MsgControl || len(p) != 60 {
				errs <- fmt.Errorf("recv: type=%d len=%d err=%v", mt, len(p), err)
				return
			}
			growStack(40)
		}
	}()
	select {
	case err := <-errs:
		t.Errorf("link broke although nobody closed it: %v", err)
	case <-time.After(5 * time.Second):
	}
	close(stop)
	<-gcDone
	_ = a.Close()
	_ = b.Close()
}

// Closing must return even if the other side stopped reading while a write is pending.
func TestPipeCloseDoesNotHang(t *testing.T) {
	for _, closeServer := range []bool{true, false} {
		sv, cl := pipePair(t)
		x, other := sv, cl
		if !closeServer {
			x, other = cl, sv
		}
		wrote := make(chan error, 1)
		go func() {
			buf := make([]byte, 256*1024)
			for {
				if _, err := x.Write(buf); err != nil {
					wrote <- err
					return
				}
			}
		}()
		time.Sleep(200 * time.Millisecond) // buffer is full by now, the write is pending
		closed := make(chan struct{})
		go func() { _ = x.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatalf("Close hung (server=%v)", closeServer)
		}
		select {
		case <-wrote:
		case <-time.After(5 * time.Second):
			t.Fatalf("pending Write did not return (server=%v)", closeServer)
		}
		_ = other.Close()
	}
}

// Messages sent just before closing (such as "shutdown") must still reach the other side.
func TestPipeDataReadableAfterClose(t *testing.T) {
	sv, cl := pipePair(t)
	defer cl.Close()
	if err := NewFrameConn(sv).Send(MsgControl, []byte("shutdown")); err != nil {
		t.Fatal(err)
	}
	_ = sv.Close()
	time.Sleep(100 * time.Millisecond)
	_, p, err := NewFrameConn(cl).Recv()
	if err != nil || string(p) != "shutdown" {
		t.Fatalf("got %q, %v", p, err)
	}
}

func TestListenerCloseUnblocksAccept(t *testing.T) {
	ln, err := ListenPipe(fmt.Sprintf(`\\.\pipe\MiniRemote-close-%d`, os.Getpid()), "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ln.Accept()
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	_ = ln.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Accept returned no error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Accept still blocked")
	}
}
