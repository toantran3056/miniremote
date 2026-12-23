//go:build windows

package input

import (
	"math"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/time/rate"
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseEventMove        = 0x0001
	mouseEventLeftDown    = 0x0002
	mouseEventLeftUp      = 0x0004
	mouseEventRightDown   = 0x0008
	mouseEventRightUp     = 0x0010
	mouseEventMiddleDown  = 0x0020
	mouseEventMiddleUp    = 0x0040
	mouseEventXDown       = 0x0080
	mouseEventXUp         = 0x0100
	mouseEventWheel       = 0x0800
	mouseEventHWheel      = 0x1000
	mouseEventVirtualDesk = 0x4000
	mouseEventAbsolute    = 0x8000

	xbutton1 = 0x0001
	xbutton2 = 0x0002

	keyEventExtendedKey = 0x0001
	keyEventKeyUp       = 0x0002
	keyEventUnicode     = 0x0004
	keyEventScancode    = 0x0008

	smCXScreen        = 0
	smCYScreen        = 1
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
)

// Win32 INPUT struct layout on 64-bit Windows (40 bytes total: 4-byte Type + 4-byte pad + 32-byte union).
type winInput struct {
	Type uint32
	_    uint32
	Data [32]byte
}

type mouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	_           uint32
	DwExtraInfo uintptr
}

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	_           uint32
	DwExtraInfo uintptr
}

// ScreenMetrics describes primary monitor and virtual desktop bounds in physical pixels.
type ScreenMetrics struct {
	PrimW, PrimH int
	VirtX, VirtY int
	VirtW, VirtH int
}

// PrimaryNormToVirtualDesktop maps normalized 0..65535 coordinates on the primary monitor
// to 0..65535 MOUSEEVENTF_ABSOLUTE|MOUSEEVENTF_VIRTUALDESK coordinates.
func PrimaryNormToVirtualDesktop(normX, normY uint16, m ScreenMetrics) (int32, int32) {
	if m.PrimW <= 1 || m.PrimH <= 1 || m.VirtW <= 1 || m.VirtH <= 1 {
		return int32(normX), int32(normY)
	}
	px := (int64(normX) * int64(m.PrimW-1)) / 65535
	py := (int64(normY) * int64(m.PrimH-1)) / 65535
	vx := ((px - int64(m.VirtX)) * 65535) / int64(m.VirtW-1)
	vy := ((py - int64(m.VirtY)) * 65535) / int64(m.VirtH-1)
	if vx < 0 {
		vx = 0
	} else if vx > 65535 {
		vx = 65535
	}
	if vy < 0 {
		vy = 0
	} else if vy > 65535 {
		vy = 65535
	}
	return int32(vx), int32(vy)
}

// Injector abstracts Win32 SendInput for unit testing.
type Injector interface {
	ScreenMetrics() ScreenMetrics
	SendMouse(dx, dy int32, mouseData, flags uint32)
	SendKey(vk, scan uint16, flags uint32)
}

type win32Injector struct {
	procSendInput        *syscall.LazyProc
	procGetSystemMetrics *syscall.LazyProc
}

func NewWin32Injector() Injector {
	u32 := syscall.NewLazyDLL("user32.dll")
	return &win32Injector{
		procSendInput:        u32.NewProc("SendInput"),
		procGetSystemMetrics: u32.NewProc("GetSystemMetrics"),
	}
}

func (w *win32Injector) metric(idx int) int {
	r, _, _ := w.procGetSystemMetrics.Call(uintptr(idx))
	return int(int32(r))
}

func (w *win32Injector) ScreenMetrics() ScreenMetrics {
	return ScreenMetrics{
		PrimW: w.metric(smCXScreen),
		PrimH: w.metric(smCYScreen),
		VirtX: w.metric(smXVirtualScreen),
		VirtY: w.metric(smYVirtualScreen),
		VirtW: w.metric(smCXVirtualScreen),
		VirtH: w.metric(smCYVirtualScreen),
	}
}

func (w *win32Injector) SendMouse(dx, dy int32, mouseData, flags uint32) {
	var in winInput
	in.Type = inputMouse
	mi := (*mouseInput)(unsafe.Pointer(&in.Data[0]))
	mi.Dx = dx
	mi.Dy = dy
	mi.MouseData = mouseData
	mi.DwFlags = flags
	_, _, _ = w.procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func (w *win32Injector) SendKey(vk, scan uint16, flags uint32) {
	var in winInput
	in.Type = inputKeyboard
	ki := (*keybdInput)(unsafe.Pointer(&in.Data[0]))
	ki.WVk = vk
	ki.WScan = scan
	ki.DwFlags = flags
	_, _, _ = w.procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

// Controller manages authenticated input injection, held-key tracking, smooth scroll accumulation,
// and flood protection for one remote session.
type Controller struct {
	inj     Injector
	limiter *rate.Limiter

	mu          sync.Mutex
	heldKeys    map[string]KeySpec
	heldButtons map[int]bool
	wheelRemX   float64
	wheelRemY   float64
}

func NewController(inj Injector) *Controller {
	if inj == nil {
		inj = NewWin32Injector()
	}
	return &Controller{
		inj:         inj,
		limiter:     rate.NewLimiter(rate.Limit(600), 120),
		heldKeys:    make(map[string]KeySpec),
		heldButtons: make(map[int]bool),
	}
}

func (c *Controller) allow() bool {
	return c.limiter == nil || c.limiter.Allow()
}

// MoveAbs moves the cursor to normalized 0..65535 coordinates on the primary monitor.
func (c *Controller) MoveAbs(normX, normY uint16) {
	if !c.allow() {
		return
	}
	c.moveAbs(normX, normY)
}

func (c *Controller) moveAbs(normX, normY uint16) {
	m := c.inj.ScreenMetrics()
	vx, vy := PrimaryNormToVirtualDesktop(normX, normY, m)
	c.inj.SendMouse(vx, vy, 0, mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk)
}

// MouseButton injects button press/release (0=Left, 1=Middle, 2=Right, 3=X1, 4=X2).
// Buttons, keys and text are not rate limited: dropping one loses typed text or leaves a key stuck.
func (c *Controller) MouseButton(btn int, down bool) {
	flags, data := mouseButtonFlags(btn, down)
	if flags == 0 {
		return
	}
	c.mu.Lock()
	if down {
		c.heldButtons[btn] = true
	} else {
		delete(c.heldButtons, btn)
	}
	c.mu.Unlock()
	c.inj.SendMouse(0, 0, data, flags)
}

// MouseButtonAt is MouseButton at an explicit position. Moves travel on a separate lossy channel, so a
// click carries its own position; x/y are nil when the controller did not just move the pointer.
func (c *Controller) MouseButtonAt(btn int, down bool, x, y *uint16) {
	if x != nil && y != nil {
		c.moveAbs(*x, *y)
	}
	c.MouseButton(btn, down)
}

func mouseButtonFlags(btn int, down bool) (uint32, uint32) {
	switch btn {
	case 0:
		if down {
			return mouseEventLeftDown, 0
		}
		return mouseEventLeftUp, 0
	case 1:
		if down {
			return mouseEventMiddleDown, 0
		}
		return mouseEventMiddleUp, 0
	case 2:
		if down {
			return mouseEventRightDown, 0
		}
		return mouseEventRightUp, 0
	case 3:
		if down {
			return mouseEventXDown, xbutton1
		}
		return mouseEventXUp, xbutton1
	case 4:
		if down {
			return mouseEventXDown, xbutton2
		}
		return mouseEventXUp, xbutton2
	}
	return 0, 0
}

// MouseWheel injects vertical (dy) and horizontal (dx) scroll deltas with fractional accumulation.
func (c *Controller) MouseWheel(dx, dy float64) {
	if !c.allow() {
		return
	}
	c.mu.Lock()
	c.wheelRemX += dx
	c.wheelRemY += dy
	ix := int32(math.Trunc(c.wheelRemX))
	iy := int32(math.Trunc(c.wheelRemY))
	c.wheelRemX -= float64(ix)
	c.wheelRemY -= float64(iy)
	c.mu.Unlock()

	if iy != 0 {
		c.inj.SendMouse(0, 0, uint32(iy), mouseEventWheel)
	}
	if ix != 0 {
		c.inj.SendMouse(0, 0, uint32(ix), mouseEventHWheel)
	}
}

// Key injects a physical key press or release by W3C KeyboardEvent.code.
func (c *Controller) Key(code string, down bool) {
	spec, ok := CodeToKeySpec(code)
	if !ok {
		return
	}
	c.mu.Lock()
	if down {
		c.heldKeys[code] = spec
	} else {
		delete(c.heldKeys, code)
	}
	c.mu.Unlock()
	c.sendKeySpec(spec, down)
}

func (c *Controller) sendKeySpec(spec KeySpec, down bool) {
	var flags uint32
	if !down {
		flags |= keyEventKeyUp
	}
	if spec.VK != 0 {
		c.inj.SendKey(spec.VK, 0, flags)
		return
	}
	flags |= keyEventScancode
	if spec.Extended {
		flags |= keyEventExtendedKey
	}
	c.inj.SendKey(0, spec.Scan, flags)
}

// Text injects arbitrary Unicode text (including Vietnamese & emoji surrogate pairs) via KEYEVENTF_UNICODE.
func (c *Controller) Text(s string) {
	if s == "" {
		return
	}
	// Cap single text burst to prevent accidental flood
	runes := []rune(s)
	if len(runes) > 512 {
		runes = runes[:512]
	}
	units := utf16.Encode(runes)
	for _, u := range units {
		c.inj.SendKey(0, u, keyEventUnicode)
		c.inj.SendKey(0, u, keyEventUnicode|keyEventKeyUp)
	}
}

// Combo presses a sequence of keys in order and releases them in reverse order.
func (c *Controller) Combo(codes []string) {
	if len(codes) == 0 {
		return
	}
	specs := make([]KeySpec, 0, len(codes))
	for _, code := range codes {
		if sp, ok := CodeToKeySpec(code); ok {
			specs = append(specs, sp)
		}
	}
	for _, sp := range specs {
		c.sendKeySpec(sp, true)
	}
	for i := len(specs) - 1; i >= 0; i-- {
		c.sendKeySpec(specs[i], false)
	}
}

// ReleaseAll releases every currently held key and mouse button (called on disconnect / blur).
func (c *Controller) ReleaseAll() {
	c.mu.Lock()
	keys := make([]KeySpec, 0, len(c.heldKeys))
	for k, sp := range c.heldKeys {
		keys = append(keys, sp)
		delete(c.heldKeys, k)
	}
	btns := make([]int, 0, len(c.heldButtons))
	for b := range c.heldButtons {
		btns = append(btns, b)
		delete(c.heldButtons, b)
	}
	c.mu.Unlock()

	for _, sp := range keys {
		c.sendKeySpec(sp, false)
	}
	for _, b := range btns {
		if flags, data := mouseButtonFlags(b, false); flags != 0 {
			c.inj.SendMouse(0, 0, data, flags)
		}
	}
}
