//go:build windows

package tray

import (
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmDestroy     = 0x0002
	wmCommand     = 0x0111
	wmUser        = 0x0400
	wmTrayIcon      = wmUser + 1
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmNull        = 0x0000

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo = 0x00000001

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	idiApplication = 32512

	cmdShowPair      = 1001
	cmdDevices       = 1002
	cmdDisconnect    = 1003
	cmdOpenDownloads = 1004
	cmdOpenLogs      = 1005
	cmdCheckUpdate   = 1007
	cmdTogglePause   = 1008
	cmdOpenRemote    = 1009
	cmdQuit          = 1006
)

var (
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	modShell32              = windows.NewLazySystemDLL("shell32.dll")
	modKernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procGetModuleHandleW    = modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procGetMessageW         = modUser32.NewProc("GetMessageW")
	procTranslateMessage    = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = modUser32.NewProc("DispatchMessageW")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procPostQuitMessage     = modUser32.NewProc("PostQuitMessage")
	procLoadIconW           = modUser32.NewProc("LoadIconW")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = modUser32.NewProc("AppendMenuW")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procTrackPopupMenu      = modUser32.NewProc("TrackPopupMenu")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procFindWindowExW       = modUser32.NewProc("FindWindowExW")
	procShellNotifyIconW    = modShell32.NewProc("Shell_NotifyIconW")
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

type point struct {
	x, y int32
}

type msgStruct struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

// Callbacks connects system tray menu actions to the Host process.
type Callbacks struct {
	LocalUIURL    func() string
	OpenApp       func(tab string)
	DownloadsDir  func() string
	LogsDir       func() string
	ActiveDevice  func() string
	IsPaused      func() bool
	OnTogglePause func() bool
	OnDisconnect  func()
	OnCheckUpdate func() string
	OnQuit        func()
}

// Tray manages a Win32 system tray icon with balloon notifications and context menu.
type Tray struct {
	cb   Callbacks
	mu   sync.Mutex
	hwnd uintptr
	icon uintptr
	done chan struct{}
}

var (
	activeTrayMu sync.Mutex
	activeTray   *Tray
)

var trayClassName = "MiniRemoteTrayClass" // variable so that tests never touch the real icon

// closeOtherTrays removes icons left by earlier tray processes in this desktop session. When the
// service crashes it cannot stop its tray, and the restarted service then starts another one.
func closeOtherTrays() int {
	cls, _ := syscall.UTF16PtrFromString(trayClassName)
	var hwnds []uintptr
	var h uintptr
	for {
		h, _, _ = procFindWindowExW.Call(0, h, uintptr(unsafe.Pointer(cls)), 0)
		if h == 0 {
			break
		}
		hwnds = append(hwnds, h)
	}
	for _, h := range hwnds {
		procPostMessageW.Call(h, wmDestroy, 0, 0)
	}
	return len(hwnds)
}

func Start(cb Callbacks) *Tray {
	t := &Tray{
		cb:   cb,
		done: make(chan struct{}),
	}
	activeTrayMu.Lock()
	activeTray = t
	activeTrayMu.Unlock()

	ready := make(chan struct{})
	go t.runLoop(ready)
	<-ready
	return t
}

func (t *Tray) runLoop(ready chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	hIcon, _, _ := procLoadIconW.Call(hInst, 1)
	if hIcon == 0 {
		hIcon, _, _ = procLoadIconW.Call(0, uintptr(idiApplication))
	}
	className, _ := syscall.UTF16PtrFromString(trayClassName)
	winTitle, _ := syscall.UTF16PtrFromString("MiniRemote")

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(trayWndProc),
		hInstance:     hInst,
		hIcon:         hIcon,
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

	t.mu.Lock()
	t.hwnd = hwnd
	t.icon = hIcon
	t.mu.Unlock()

	if hwnd != 0 {
		nid := t.baseNID()
		nid.uFlags = nifMessage | nifIcon | nifTip
		copyUTF16(nid.szTip[:], "MiniRemote chạy ngầm – tắt icon không tắt dịch vụ")
		procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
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

	nid := t.baseNID()
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) baseNID() notifyIconDataW {
	t.mu.Lock()
	hwnd := t.hwnd
	icon := t.icon
	t.mu.Unlock()
	return notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uCallbackMessage: wmTrayIcon,
		hIcon:            icon,
	}
}

// SetConnected updates tooltip and displays a Windows notification balloon.
func (t *Tray) SetConnected(deviceName string) {
	if t == nil {
		return
	}
	nid := t.baseNID()
	if nid.hWnd == 0 {
		return
	}
	nid.uFlags = nifTip | nifInfo
	copyUTF16(nid.szTip[:], "Đang bị điều khiển bởi "+deviceName)
	copyUTF16(nid.szInfoTitle[:], "MiniRemote — Đã kết nối")
	copyUTF16(nid.szInfo[:], "Thiết bị "+deviceName+" đang điều khiển máy này.")
	nid.dwInfoFlags = niifInfo
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// SetIdle resets tooltip to ready and optionally shows a disconnect notification.
func (t *Tray) SetIdle(disconnectedDevice string) {
	if t == nil {
		return
	}
	nid := t.baseNID()
	if nid.hWnd == 0 {
		return
	}
	nid.uFlags = nifTip
	if t.cb.IsPaused != nil && t.cb.IsPaused() {
		copyUTF16(nid.szTip[:], "MiniRemote – Tạm ngưng nhận kết nối")
	} else {
		copyUTF16(nid.szTip[:], "MiniRemote chạy ngầm – tắt icon không tắt dịch vụ")
	}
	if disconnectedDevice != "" {
		nid.uFlags |= nifInfo
		copyUTF16(nid.szInfoTitle[:], "MiniRemote — Đã ngắt kết nối")
		copyUTF16(nid.szInfo[:], "Thiết bị "+disconnectedDevice+" đã ngắt kết nối.")
		nid.dwInfoFlags = niifInfo
	}
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// NotifyFileReceived shows a Windows balloon notification when a file upload completes.
func (t *Tray) NotifyFileReceived(fileName string) {
	t.NotifyInfo("MiniRemote — Đã nhận tệp", "Đã nhận "+fileName+" (Mở thư mục tải về từ menu khay hệ thống)")
}

// NotifyInfo shows a generic Windows balloon notification.
func (t *Tray) NotifyInfo(title, msg string) {
	if t == nil {
		return
	}
	nid := t.baseNID()
	if nid.hWnd == 0 {
		return
	}
	nid.uFlags = nifInfo
	copyUTF16(nid.szInfoTitle[:], title)
	copyUTF16(nid.szInfo[:], msg)
	nid.dwInfoFlags = niifInfo
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmDestroy, 0, 0)
	}
	<-t.done
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.Lock()
	t := activeTray
	activeTrayMu.Unlock()

	switch msg {
	case wmTrayIcon:
		if lParam == wmLButtonDblClk {
			if t != nil {
				t.openApp("host")
			}
			return 0
		}
		if lParam == wmRButtonUp || lParam == wmLButtonUp {
			if t != nil {
				t.showMenu(hwnd)
			}
			return 0
		}
	case wmCommand:
		if t != nil {
			t.handleCommand(uint32(wParam & 0xFFFF))
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (t *Tray) showMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	appendItem := func(flags uintptr, id uintptr, label string) {
		p, _ := syscall.UTF16PtrFromString(label)
		procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
	}

	appendItem(mfString|mfGrayed, 0, "MiniRemote — Dịch vụ đang chạy")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendItem(mfString, cmdDevices, "Mở MiniRemote")
	appendItem(mfString, cmdShowPair, "Thêm thiết bị điều khiển (mã QR)")
	appendItem(mfString, cmdOpenRemote, "Truy cập máy khác")

	discFlags := uintptr(mfString)
	if t.cb.ActiveDevice == nil || t.cb.ActiveDevice() == "" {
		discFlags |= mfGrayed
	}
	appendItem(discFlags, cmdDisconnect, "Ngắt kết nối ngay")
	if t.cb.OnTogglePause != nil {
		pauseLabel := "Tạm ngưng nhận kết nối"
		if t.cb.IsPaused != nil && t.cb.IsPaused() {
			pauseLabel = "Tiếp tục nhận kết nối"
		}
		appendItem(mfString, cmdTogglePause, pauseLabel)
	}
	appendItem(mfString, cmdOpenDownloads, "Mở thư mục tải về")
	appendItem(mfString, cmdOpenLogs, "Mở thư mục log")
	appendItem(mfString, cmdCheckUpdate, "Kiểm tra cập nhật ngay")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendItem(mfString, cmdQuit, "Thoát")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)
	procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign, uintptr(pt.x), uintptr(pt.y), 0, hwnd, 0)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)
}

func (t *Tray) handleCommand(id uint32) {
	switch id {
	case cmdShowPair:
		t.openApp("host-pair")
	case cmdDevices:
		t.openApp("host")
	case cmdOpenRemote:
		t.openApp("remote")
	case cmdDisconnect:
		if t.cb.OnDisconnect != nil {
			go t.cb.OnDisconnect()
		}
	case cmdTogglePause:
		if t.cb.OnTogglePause != nil {
			go func() {
				paused := t.cb.OnTogglePause()
				if paused {
					t.SetIdle("")
					t.NotifyInfo("MiniRemote — Tạm ngưng", "Đã tạm ngưng nhận kết nối từ xa (dịch vụ vẫn chạy ngầm).")
				} else {
					t.SetIdle("")
					t.NotifyInfo("MiniRemote — Sẵn sàng", "Đã tiếp tục nhận kết nối từ xa.")
				}
			}()
		}
	case cmdOpenDownloads:
		if t.cb.DownloadsDir != nil {
			_ = exec.Command("explorer.exe", t.cb.DownloadsDir()).Start()
		}
	case cmdOpenLogs:
		if t.cb.LogsDir != nil {
			_ = exec.Command("explorer.exe", t.cb.LogsDir()).Start()
		}
	case cmdCheckUpdate:
		if t.cb.OnCheckUpdate != nil {
			go func() {
				if msg := t.cb.OnCheckUpdate(); msg != "" {
					t.NotifyInfo("MiniRemote — Cập nhật", msg)
				}
			}()
		}
	case cmdQuit:
		if t.cb.OnQuit != nil {
			go t.cb.OnQuit()
		}
	}
}

// openApp opens the unified MiniRemote window on the given tab ("host", "host-pair", "remote").
func (t *Tray) openApp(tab string) {
	if t.cb.OpenApp != nil {
		go t.cb.OpenApp(tab)
		return
	}
	if t.cb.LocalUIURL != nil {
		if u := t.cb.LocalUIURL(); u != "" {
			openURL(u)
		}
	}
}

func openURL(u string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}

func copyUTF16(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}
