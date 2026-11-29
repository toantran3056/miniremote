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

// ReadText reads CF_UNICODETEXT from the Windows clipboard (max 1 MB UTF-8).
func ReadText() (string, error) {
	if !openClipboardWithRetry() {
		return "", errors.New("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()

	hMem, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if hMem == 0 {
		return "", nil
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return "", errors.New("GlobalLock failed")
	}
	defer procGlobalUnlock.Call(hMem)

	sz, _, _ := procGlobalSize.Call(hMem)
	maxUnits := int(sz / 2)
	if maxUnits <= 0 {
		return "", nil
	}
	// Cap read to avoid excessive allocation if clipboard holds huge text
	if maxUnits > MaxTextBytes {
		maxUnits = MaxTextBytes
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), maxUnits)
	n := 0
	for n < len(u16) && u16[n] != 0 {
		n++
	}
	s := string(utf16.Decode(u16[:n]))
	if len(s) > MaxTextBytes {
		return "", errors.New("clipboard text exceeds 1 MB")
	}
	return s, nil
}

// WriteText writes UTF-8 text as CF_UNICODETEXT (UTF-16LE) to the Windows clipboard.
func WriteText(text string) error {
	if len(text) > MaxTextBytes {
		return errors.New("clipboard text exceeds 1 MB")
	}
	u16 := utf16.Encode([]rune(text))
	u16 = append(u16, 0)
	byteLen := uintptr(len(u16) * 2)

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

	if !openClipboardWithRetry() {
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

func openClipboardWithRetry() bool {
	for i := 0; i < 10; i++ {
		r, _, _ := procOpenClipboard.Call(0)
		if r != 0 {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

// Watcher listens for Windows clipboard changes via AddClipboardFormatListener
// and invokes onChange for non-looped Unicode text updates.
type Watcher struct {
	guard    LoopGuard
	onChange func(text string)
	mu       sync.Mutex
	hwnd     uintptr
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
	hwnd := w.hwnd
	w.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmDestroy, 0, 0)
	}
	<-w.done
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
		if w != nil && w.onChange != nil {
			go func() {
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
