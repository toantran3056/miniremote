//go:build windows

package clipboard

import (
	"crypto/sha256"
	"errors"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	MaxTextBytes       = 1024 * 1024 // 1 MB UTF-8 limit
	cfUnicodeText      = 13
	gmemMoveable       = 0x0002
	wmClipboardUpdate  = 0x031D
	wmDestroy          = 0x0002
	loopSuppressWindow = 2500 * time.Millisecond
)

var (
	modUser32                      = windows.NewLazySystemDLL("user32.dll")
	modKernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procOpenClipboard              = modUser32.NewProc("OpenClipboard")
	procCloseClipboard             = modUser32.NewProc("CloseClipboard")
	procEmptyClipboard             = modUser32.NewProc("EmptyClipboard")
	procGetClipboardData           = modUser32.NewProc("GetClipboardData")
	procSetClipboardData           = modUser32.NewProc("SetClipboardData")
	procIsClipboardFormatAvailable = modUser32.NewProc("IsClipboardFormatAvailable")
	procEnumClipboardFormats       = modUser32.NewProc("EnumClipboardFormats")
	procGetClipboardOwner          = modUser32.NewProc("GetClipboardOwner")
	procRegisterClipboardFormatW   = modUser32.NewProc("RegisterClipboardFormatW")
	procAddClipboardFormatListener = modUser32.NewProc("AddClipboardFormatListener")
	procRemClipboardFormatListener = modUser32.NewProc("RemoveClipboardFormatListener")
	procRegisterClassExW           = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW            = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW             = modUser32.NewProc("DefWindowProcW")
	procGetMessageW                = modUser32.NewProc("GetMessageW")
	procTranslateMessage           = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW           = modUser32.NewProc("DispatchMessageW")
	procPostMessageW               = modUser32.NewProc("PostMessageW")
	procPostQuitMessage            = modUser32.NewProc("PostQuitMessage")
	procGetModuleHandleW           = modKernel32.NewProc("GetModuleHandleW")
	procGlobalAlloc                = modKernel32.NewProc("GlobalAlloc")
	procGlobalFree                 = modKernel32.NewProc("GlobalFree")
	procGlobalLock                 = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock               = modKernel32.NewProc("GlobalUnlock")
	procGlobalSize                 = modKernel32.NewProc("GlobalSize")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type msgStruct struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

// LoopGuard prevents echoing clipboard text that Host just wrote on behalf of Controller.
type LoopGuard struct {
	mu           sync.Mutex
	lastRemote   [32]byte
	lastRemoteAt time.Time
	lastSent     [32]byte
	hasSent      bool
}

func (g *LoopGuard) MarkFromRemote(text string, now time.Time) {
	h := sha256.Sum256([]byte(text))
	g.mu.Lock()
	g.lastRemote = h
	g.lastRemoteAt = now
	g.lastSent = h
	g.hasSent = true
	g.mu.Unlock()
}

// ShouldForwardLocal returns true iff text is non-empty, <= MaxTextBytes, not an echo of
// text recently written from remote, and different from the last forwarded text.
func (g *LoopGuard) ShouldForwardLocal(text string, now time.Time) bool {
	if len(text) == 0 || len(text) > MaxTextBytes {
		return false
	}
	h := sha256.Sum256([]byte(text))
	g.mu.Lock()
	defer g.mu.Unlock()
	if h == g.lastRemote && now.Sub(g.lastRemoteAt) <= loopSuppressWindow {
		return false
	}
	if g.hasSent && h == g.lastSent {
		return false
	}
	g.lastSent = h
	g.hasSent = true
	return true
}

// HasUnicodeText reports whether CF_UNICODETEXT is currently on the clipboard
// WITHOUT opening or locking the clipboard.
func HasUnicodeText() bool {
	r, _, _ := procIsClipboardFormatAvailable.Call(cfUnicodeText)
	return r != 0
}

// ReadText reads CF_UNICODETEXT from the Windows clipboard (max 1 MB UTF-8).
// It NEVER modifies or writes to the clipboard, checks IsClipboardFormatAvailable first,
// locks the OS thread so OpenClipboard and CloseClipboard ALWAYS execute on the same thread,
// and closes the clipboard immediately after copying the UTF-16 buffer.
func ReadText() (string, error) {
	// Fast path: if the clipboard has no CF_UNICODETEXT (e.g. AutoCAD geometry, images, files),
	// do NOT even open the clipboard!
	if !HasUnicodeText() {
		return "", nil
	}

	u16Copy, err := readUnicodeUnits()
	if err != nil || len(u16Copy) == 0 {
		return "", err
	}
	s := string(utf16.Decode(u16Copy))
	if len(s) > MaxTextBytes {
		return "", errors.New("clipboard text exceeds 1 MB")
	}
	return s, nil
}

func readUnicodeUnits() ([]uint16, error) {
	// CRITICAL on Windows: OpenClipboard associates the lock with the calling OS thread.
	// Locking the goroutine to its OS thread guarantees CloseClipboard ALWAYS runs on the
	// exact same thread and never leaks the clipboard lock.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if !openClipboardWithRetry(0) {
		return nil, errors.New("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()

	hMem, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if hMem == 0 {
		return nil, nil
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return nil, errors.New("GlobalLock failed")
	}
	defer procGlobalUnlock.Call(hMem)

	sz, _, _ := procGlobalSize.Call(hMem)
	maxUnits := int(sz / 2)
	if maxUnits <= 0 {
		return nil, nil
	}
	if maxUnits > MaxTextBytes {
		maxUnits = MaxTextBytes
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), maxUnits)
	n := 0
	for n < len(u16) && u16[n] != 0 {
		n++
	}
	if n == 0 {
		return nil, nil
	}
	out := make([]uint16, n)
	copy(out, u16[:n])
	return out, nil
}

// WriteText writes UTF-8 text as CF_UNICODETEXT (UTF-16LE) to the Windows clipboard.
// MUST ONLY be called when receiving NEW clipboard text from a remote Controller during
// an active connected session (or explicit user-invoked selftest).
func WriteText(text string) error {
	if len(text) > MaxTextBytes {
		return errors.New("clipboard text exceeds 1 MB")
	}
	u16 := utf16.Encode([]rune(text))
	u16 = append(u16, 0)
	byteLen := uintptr(len(u16) * 2)

	// Allocate and fill global memory BEFORE opening the clipboard so the lock is held < 1ms.
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return errors.New("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return errors.New("GlobalLock failed")
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(u16))
	copy(dst, u16)
	procGlobalUnlock.Call(hMem)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if !openClipboardWithRetry(0) {
		procGlobalFree.Call(hMem)
		return errors.New("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()

	procEmptyClipboard.Call()
	r, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
	if r == 0 {
		procGlobalFree.Call(hMem)
		return errors.New("SetClipboardData failed")
	}
	// Ownership of hMem transfers to Windows on success.
	return nil
}

// SavedFormat holds one raw clipboard format snapshot for lossless selftest backup/restore.
type SavedFormat struct {
	Format uint32
	Data   []byte
}

// SnapshotAllFormats captures all memory-backed clipboard formats (for explicit selftest backup).
func SnapshotAllFormats() []SavedFormat {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if !openClipboardWithRetry(0) {
		return nil
	}
	defer procCloseClipboard.Call()

	var out []SavedFormat
	var fmtID uintptr
	for {
		fmtID, _, _ = procEnumClipboardFormats.Call(fmtID)
		if fmtID == 0 {
			break
		}
		hMem, _, _ := procGetClipboardData.Call(fmtID)
		if hMem == 0 {
			continue
		}
		sz, _, _ := procGlobalSize.Call(hMem)
		if sz == 0 || sz > 16*1024*1024 {
			continue
		}
		ptr, _, _ := procGlobalLock.Call(hMem)
		if ptr == 0 {
			continue
		}
		buf := make([]byte, sz)
		copy(buf, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), sz))
		procGlobalUnlock.Call(hMem)
		out = append(out, SavedFormat{Format: uint32(fmtID), Data: buf})
	}
	return out
}

// RestoreAllFormats restores a snapshot captured by SnapshotAllFormats (used only by explicit selftest).
func RestoreAllFormats(formats []SavedFormat) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if !openClipboardWithRetry(0) {
		return errors.New("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()

	procEmptyClipboard.Call()
	for _, f := range formats {
		if len(f.Data) == 0 {
			continue
		}
		hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(f.Data)))
		if hMem == 0 {
			continue
		}
		ptr, _, _ := procGlobalLock.Call(hMem)
		if ptr == 0 {
			procGlobalFree.Call(hMem)
			continue
		}
		copy(unsafe.Slice((*byte)(unsafe.Pointer(ptr)), len(f.Data)), f.Data)
		procGlobalUnlock.Call(hMem)
		r, _, _ := procSetClipboardData.Call(uintptr(f.Format), hMem)
		if r == 0 {
			procGlobalFree.Call(hMem)
		}
	}
	return nil
}

func openClipboardWithRetry(hwnd uintptr) bool {
	// Short bounded retry (5 × 5ms = 25ms max) so we never stall or contend aggressively.
	for i := 0; i < 5; i++ {
		r, _, _ := procOpenClipboard.Call(hwnd)
		if r != 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// Watcher listens for Windows clipboard changes via AddClipboardFormatListener (event-driven,
// zero polling) and invokes onChange for non-looped Unicode text updates.
// Callers MUST only run Watcher while at least one remote session is actively connected,
// and call Close() immediately when the last session disconnects.
type Watcher struct {
	guard    LoopGuard
	onChange func(text string)
	mu       sync.Mutex
	hwnd     uintptr
	closed   bool
	done     chan struct{}
}

var (
	activeWatchersMu sync.RWMutex
	activeWatchers   = map[uintptr]*Watcher{}
)

func StartWatcher(onChange func(text string)) *Watcher {
	w := &Watcher{
		onChange: onChange,
		done:     make(chan struct{}),
	}
	ready := make(chan struct{})
	go w.runLoop(ready)
	<-ready
	return w
}

// WriteFromRemote sets the Windows clipboard and suppresses the resulting local change notification.
func (w *Watcher) WriteFromRemote(text string) error {
	if w != nil {
		w.guard.MarkFromRemote(text, time.Now())
	}
	return WriteText(text)
}

func (w *Watcher) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	hwnd := w.hwnd
	w.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmDestroy, 0, 0)
	}
	<-w.done
}

func (w *Watcher) isClosed() bool {
	w.mu.Lock()
	c := w.closed
	w.mu.Unlock()
	return c
}

func (w *Watcher) runLoop(ready chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(w.done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("MiniRemoteClipboardClass")
	winTitle, _ := syscall.UTF16PtrFromString("MiniRemoteClipboard")

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(clipWndProc),
		hInstance:     hInst,
		lpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		0, 0, 0, 0, 0,
		0, 0, hInst, 0,
	)

	w.mu.Lock()
	w.hwnd = hwnd
	w.mu.Unlock()

	if hwnd != 0 {
		activeWatchersMu.Lock()
		activeWatchers[hwnd] = w
		activeWatchersMu.Unlock()
		procAddClipboardFormatListener.Call(hwnd)
	}
	close(ready)

	if hwnd == 0 {
		return
	}

	var m msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	procRemClipboardFormatListener.Call(hwnd)
	activeWatchersMu.Lock()
	delete(activeWatchers, hwnd)
	activeWatchersMu.Unlock()
}

func clipWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmClipboardUpdate:
		activeWatchersMu.RLock()
		w := activeWatchers[hwnd]
		activeWatchersMu.RUnlock()
		if w != nil && w.onChange != nil && !w.isClosed() {
			// If clipboard has no CF_UNICODETEXT (e.g. AutoCAD/Blender binary formats),
			// do NOT open the clipboard at all.
			if !HasUnicodeText() {
				return 0
			}
			go func() {
				// Short 25ms settle so multi-format apps (AutoCAD, Office, Blender, browsers)
				// finish writing all clipboard formats before we perform our read-only peek.
				time.Sleep(25 * time.Millisecond)
				if w.isClosed() || !HasUnicodeText() {
					return
				}
				text, err := ReadText()
				if err != nil || text == "" {
					return
				}
				if w.guard.ShouldForwardLocal(text, time.Now()) {
					w.onChange(text)
				}
			}()
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
