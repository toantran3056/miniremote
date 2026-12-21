//go:build windows

package clipboard

import (
	"bytes"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"
)

func registerTestFormat(t *testing.T, name string) uint32 {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		t.Fatalf("UTF16PtrFromString(%q): %v", name, err)
	}
	r, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(p)))
	if r == 0 {
		t.Fatalf("RegisterClipboardFormatW(%q) failed", name)
	}
	return uint32(r)
}

func setGlobalFormat(t *testing.T, format uint32, data []byte) {
	t.Helper()
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(data)))
	if hMem == 0 {
		t.Fatalf("GlobalAlloc failed for format %d", format)
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		t.Fatalf("GlobalLock failed for format %d", format)
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(ptr)), len(data)), data)
	procGlobalUnlock.Call(hMem)
	r, _, _ := procSetClipboardData.Call(uintptr(format), hMem)
	if r == 0 {
		procGlobalFree.Call(hMem)
		t.Fatalf("SetClipboardData failed for format %d", format)
	}
}

func readRawFormat(t *testing.T, format uint32) []byte {
	t.Helper()
	hMem, _, _ := procGetClipboardData.Call(uintptr(format))
	if hMem == 0 {
		return nil
	}
	sz, _, _ := procGlobalSize.Call(hMem)
	if sz == 0 {
		return nil
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return nil
	}
	defer procGlobalUnlock.Call(hMem)
	out := make([]byte, sz)
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), sz))
	return out
}

func createTestOwnerWindow(t *testing.T) (hwnd uintptr, cleanup func()) {
	t.Helper()
	hInst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString("MiniRemoteClipTestOwner")
	title, _ := syscall.UTF16PtrFromString("ClipTestOwner")
	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(func(h uintptr, m uint32, w, l uintptr) uintptr {
			r, _, _ := procDefWindowProcW.Call(h, uintptr(m), w, l)
			return r
		}),
		hInstance:     hInst,
		lpszClassName: cls,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	h, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), 0, 0, 0, 0, 0, 0, 0, hInst, 0)
	if h == 0 {
		t.Fatalf("CreateWindowExW test owner failed")
	}
	return h, func() {
		procPostMessageW.Call(h, wmDestroy, 0, 0)
	}
}

func TestClipboardPreservesMultiFormatsAndOwner(t *testing.T) {
	saved := SnapshotAllFormats()
	t.Cleanup(func() { _ = RestoreAllFormats(saved) })

	fmtHTML := registerTestFormat(t, "HTML Format")
	fmtCAD := registerTestFormat(t, "AutoCAD.r24.CustomTest")

	textStr := "AutoCAD block + Blender script tiếng Việt"
	u16 := append(utf16.Encode([]rune(textStr)), 0)
	u16Bytes := unsafe.Slice((*byte)(unsafe.Pointer(&u16[0])), len(u16)*2)
	htmlBytes := []byte("Version:0.9\r\n<html><body><b>AutoCAD</b></body></html>\x00")
	cadBytes := []byte{0x41, 0x43, 0x31, 0x30, 0x33, 0x32, 0x00, 0xFF, 0x01, 0x02, 0x03, 0x04}

	runPhase := func(t *testing.T, withActiveSession bool, waitDur time.Duration) {
		var mu sync.Mutex
		var forwarded []string
		var watcher *Watcher
		if withActiveSession {
			watcher = StartWatcher(func(txt string) {
				mu.Lock()
				forwarded = append(forwarded, txt)
				mu.Unlock()
			})
			defer watcher.Close()
		}

		// Run owner window & clipboard write on a locked OS thread
		done := make(chan error, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()

			ownerHWND, cleanup := createTestOwnerWindow(t)
			defer cleanup()

			if !openClipboardWithRetry(ownerHWND) {
				done <- errTest("OpenClipboard(ownerHWND) failed")
				return
			}
			procEmptyClipboard.Call()
			setGlobalFormat(t, cfUnicodeText, u16Bytes)
			setGlobalFormat(t, fmtHTML, htmlBytes)
			setGlobalFormat(t, fmtCAD, cadBytes)
			procCloseClipboard.Call()

			origOwner, _, _ := procGetClipboardOwner.Call()
			if origOwner != ownerHWND {
				done <- errTest("expected GetClipboardOwner to equal test ownerHWND")
				return
			}

			time.Sleep(waitDur)

			afterOwner, _, _ := procGetClipboardOwner.Call()
			if afterOwner != origOwner {
				done <- errTest("GetClipboardOwner changed! Host illegally modified/stole clipboard ownership")
				return
			}

			if !openClipboardWithRetry(0) {
				done <- errTest("OpenClipboard after wait failed (clipboard lock leaked!)")
				return
			}
			defer procCloseClipboard.Call()

			gotU16 := readRawFormat(t, cfUnicodeText)
			gotHTML := readRawFormat(t, fmtHTML)
			gotCAD := readRawFormat(t, fmtCAD)

			if len(gotU16) < len(u16Bytes) || !bytes.Equal(gotU16[:len(u16Bytes)], u16Bytes) {
				done <- errTest("CF_UNICODETEXT was altered or lost")
				return
			}
			if len(gotHTML) < len(htmlBytes) || !bytes.Equal(gotHTML[:len(htmlBytes)], htmlBytes) {
				done <- errTest("HTML Format was stripped or altered")
				return
			}
			if len(gotCAD) < len(cadBytes) || !bytes.Equal(gotCAD[:len(cadBytes)], cadBytes) {
				done <- errTest("Custom AutoCAD format was stripped or altered")
				return
			}
			done <- nil
		}()

		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if withActiveSession {
			mu.Lock()
			gotLen := len(forwarded)
			mu.Unlock()
			if gotLen == 0 {
				t.Fatalf("expected active Watcher to read & forward CF_UNICODETEXT without altering clipboard")
			}
		}
	}

	t.Run("Idle_NoSession_5s", func(t *testing.T) {
		runPhase(t, false, 2500*time.Millisecond)
	})
	t.Run("ActiveSession_WatcherRunning_5s", func(t *testing.T) {
		runPhase(t, true, 5*time.Second)
	})
}

func TestClipboardOpen1000TimesNoContention(t *testing.T) {
	saved := SnapshotAllFormats()
	t.Cleanup(func() { _ = RestoreAllFormats(saved) })

	for _, active := range []bool{false, true} {
		name := "Idle"
		if active {
			name = "ActiveWatcher"
		}
		t.Run(name, func(t *testing.T) {
			var watcher *Watcher
			if active {
				watcher = StartWatcher(func(_ string) {})
				defer watcher.Close()
			}

			errCh := make(chan error, 1)
			go func() {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				okCount := 0
				for i := 0; i < 1000; i++ {
					r, _, _ := procOpenClipboard.Call(0)
					if r == 0 {
						// One short retry in case OS/Watcher is finishing a sub-ms read
						time.Sleep(5 * time.Millisecond)
						r, _, _ = procOpenClipboard.Call(0)
					}
					if r == 0 {
						errCh <- errTest("OpenClipboard failed during 1000-iteration stress test")
						return
					}
					procCloseClipboard.Call()
					okCount++
				}
				if okCount != 1000 {
					errCh <- errTest("expected 1000/1000 OpenClipboard successes")
					return
				}
				errCh <- nil
			}()

			if err := <-errCh; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClipboardWriteFromRemoteVietnamese(t *testing.T) {
	saved := SnapshotAllFormats()
	t.Cleanup(func() { _ = RestoreAllFormats(saved) })

	var mu sync.Mutex
	echoed := false
	watcher := StartWatcher(func(_ string) {
		mu.Lock()
		echoed = true
		mu.Unlock()
	})
	defer watcher.Close()

	want := "Xin chào từ iPhone: ăâđêôơư ĂÂĐÊÔƠƯ ✓"
	if err := watcher.WriteFromRemote(want); err != nil {
		t.Fatalf("WriteFromRemote failed: %v", err)
	}
	got, err := ReadText()
	if err != nil {
		t.Fatalf("ReadText failed: %v", err)
	}
	if got != want {
		t.Fatalf("clipboard mismatch: got %q, want %q", got, want)
	}
	// Give WM_CLIPBOARDUPDATE time to fire and verify LoopGuard suppresses echo
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	wasEchoed := echoed
	mu.Unlock()
	if wasEchoed {
		t.Fatalf("WriteFromRemote text was echoed back by local Watcher!")
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

func TestClipboardBinaryOnlyFormatSkipped(t *testing.T) {
	saved := SnapshotAllFormats()
	t.Cleanup(func() { _ = RestoreAllFormats(saved) })

	fmtCAD := registerTestFormat(t, "AutoCAD.r24.BinaryOnlyTest")
	cadBytes := []byte{0x41, 0x43, 0x31, 0x30, 0x33, 0x32, 0x00, 0xFF, 0xAA, 0x55}

	var mu sync.Mutex
	var forwarded []string
	watcher := StartWatcher(func(txt string) {
		mu.Lock()
		forwarded = append(forwarded, txt)
		mu.Unlock()
	})
	defer watcher.Close()

	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		ownerHWND, cleanup := createTestOwnerWindow(t)
		defer cleanup()

		if !openClipboardWithRetry(ownerHWND) {
			errCh <- errTest("OpenClipboard(ownerHWND) failed")
			return
		}
		procEmptyClipboard.Call()
		setGlobalFormat(t, fmtCAD, cadBytes)
		procCloseClipboard.Call()

		origOwner, _, _ := procGetClipboardOwner.Call()
		time.Sleep(150 * time.Millisecond)
		afterOwner, _, _ := procGetClipboardOwner.Call()
		if afterOwner != origOwner {
			errCh <- errTest("clipboard owner changed for binary-only format")
			return
		}
		if HasUnicodeText() {
			errCh <- errTest("expected HasUnicodeText() == false for binary-only clipboard")
			return
		}
		t0 := time.Now()
		txt, err := ReadText()
		if err != nil || txt != "" {
			errCh <- errTest("expected empty ReadText() with nil error for binary-only clipboard")
			return
		}
		if time.Since(t0) > 5*time.Millisecond {
			errCh <- errTest("ReadText() fast-path took longer than 5ms")
			return
		}
		errCh <- nil
	}()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	n := len(forwarded)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("expected 0 forwarded items for binary-only clipboard, got %d", n)
	}
}
