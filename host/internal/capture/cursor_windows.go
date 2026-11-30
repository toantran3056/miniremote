//go:build windows

package capture

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32Cur       = windows.NewLazySystemDLL("user32.dll")
	modGdi32Cur        = windows.NewLazySystemDLL("gdi32.dll")
	procGetCursorInfo  = modUser32Cur.NewProc("GetCursorInfo")
	procGetIconInfo    = modUser32Cur.NewProc("GetIconInfo")
	procGetSystemMetr  = modUser32Cur.NewProc("GetSystemMetrics")
	procGetDC          = modUser32Cur.NewProc("GetDC")
	procReleaseDC      = modUser32Cur.NewProc("ReleaseDC")
	procCreateCompDC   = modGdi32Cur.NewProc("CreateCompatibleDC")
	procDeleteDC       = modGdi32Cur.NewProc("DeleteDC")
	procCreateDIBSect  = modGdi32Cur.NewProc("CreateDIBSection")
	procSelectObject   = modGdi32Cur.NewProc("SelectObject")
	procDeleteObject   = modGdi32Cur.NewProc("DeleteObject")
	procDrawIconEx     = modUser32Cur.NewProc("DrawIconEx")
)

const (
	cursorShowing = 0x00000001
	diNormal      = 0x0003
)

type pointW struct {
	X, Y int32
}

type cursorInfoW struct {
	CbSize      uint32
	Flags       uint32
	HCursor     uintptr
	PtScreenPos pointW
}

type iconInfoW struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

// CursorShape represents a cached Windows mouse cursor bitmap (PNG base64) + hotspot.
type CursorShape struct {
	ID      string `json:"id"`
	Visible bool   `json:"vis"`
	Width   int    `json:"w"`
	Height  int    `json:"h"`
	HotX    int    `json:"hx"`
	HotY    int    `json:"hy"`
	PNG     string `json:"png,omitempty"`
}

// CursorTracker polls the Windows cursor on the capture thread, caches shape PNGs by HCURSOR,
// and only reports when position or shape actually changes.
type CursorTracker struct {
	mu           sync.Mutex
	cache        map[uintptr]CursorShape
	lastHCursor  uintptr
	lastVisible  bool
	lastX, lastY uint16
	hasPos       bool
}

func NewCursorTracker() *CursorTracker {
	return &CursorTracker{
		cache: make(map[uintptr]CursorShape, 16),
	}
}

// Poll returns (posChanged, x, y, shapeChanged, shape).
func (ct *CursorTracker) Poll() (posChanged bool, normX, normY uint16, shapeChanged bool, shape CursorShape) {
	var ci cursorInfoW
	ci.CbSize = uint32(unsafe.Sizeof(ci))
	r, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if r == 0 {
		return false, 0, 0, false, CursorShape{}
	}

	vis := (ci.Flags & cursorShowing) != 0
	primW, _, _ := procGetSystemMetr.Call(0)
	primH, _, _ := procGetSystemMetr.Call(1)
	if primW <= 1 {
		primW = 1920
	}
	if primH <= 1 {
		primH = 1080
	}

	nx := clampU16((int64(ci.PtScreenPos.X) * 65535) / int64(primW-1))
	ny := clampU16((int64(ci.PtScreenPos.Y) * 65535) / int64(primH-1))

	ct.mu.Lock()
	defer ct.mu.Unlock()

	if !ct.hasPos || nx != ct.lastX || ny != ct.lastY {
		ct.hasPos = true
		ct.lastX, ct.lastY = nx, ny
		posChanged = true
	}

	if vis != ct.lastVisible || (vis && ci.HCursor != ct.lastHCursor) {
		ct.lastVisible = vis
		ct.lastHCursor = ci.HCursor
		if !vis || ci.HCursor == 0 {
			return posChanged, nx, ny, true, CursorShape{ID: "hidden", Visible: false}
		}
		if cached, ok := ct.cache[ci.HCursor]; ok {
			return posChanged, nx, ny, true, cached
		}
		if sh, ok := extractCursorPNG(ci.HCursor); ok {
			if len(ct.cache) > 64 {
				ct.cache = make(map[uintptr]CursorShape, 16)
			}
			ct.cache[ci.HCursor] = sh
			return posChanged, nx, ny, true, sh
		}
	}

	return posChanged, nx, ny, false, CursorShape{}
}

func clampU16(v int64) uint16 {
	if v < 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return uint16(v)
}

func extractCursorPNG(hCursor uintptr) (CursorShape, bool) {
	var ii iconInfoW
	r, _, _ := procGetIconInfo.Call(hCursor, uintptr(unsafe.Pointer(&ii)))
	if r == 0 {
		return CursorShape{}, false
	}
	if ii.HbmColor != 0 {
		procDeleteObject.Call(ii.HbmColor)
	}
	if ii.HbmMask != 0 {
		procDeleteObject.Call(ii.HbmMask)
	}

	const size = 32
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return CursorShape{}, false
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompDC.Call(screenDC)
	if memDC == 0 {
		return CursorShape{}, false
	}
	defer procDeleteDC.Call(memDC)

	var bi bitmapInfoHeader
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = size
	bi.BiHeight = -size // top-down DIB
	bi.BiPlanes = 1
	bi.BiBitCount = 32

	var bitsPtr uintptr
	hBmp, _, _ := procCreateDIBSect.Call(memDC, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if hBmp == 0 || bitsPtr == 0 {
		return CursorShape{}, false
	}
	defer procDeleteObject.Call(hBmp)

	oldObj, _, _ := procSelectObject.Call(memDC, hBmp)
	defer procSelectObject.Call(memDC, oldObj)

	pix := unsafe.Slice((*byte)(unsafe.Pointer(bitsPtr)), size*size*4)
	for i := range pix {
		pix[i] = 0
	}
	procDrawIconEx.Call(memDC, 0, 0, hCursor, size, size, 0, 0, diNormal)

	// Convert BGRA -> RGBA (ensure monochrome/XOR cursors without alpha are visible)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	hasAlpha := false
	for i := 0; i < len(pix); i += 4 {
		if pix[i+3] != 0 {
			hasAlpha = true
			break
		}
	}
	for i := 0; i < len(pix); i += 4 {
		b, g, rr, a := pix[i], pix[i+1], pix[i+2], pix[i+3]
		if !hasAlpha && (b != 0 || g != 0 || rr != 0) {
			a = 255
		}
		img.Pix[i] = rr
		img.Pix[i+1] = g
		img.Pix[i+2] = b
		img.Pix[i+3] = a
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return CursorShape{}, false
	}
	h := fnv.New64a()
	_, _ = h.Write(buf.Bytes())
	return CursorShape{
		ID:      fmt.Sprintf("%x", h.Sum64()),
		Visible: true,
		Width:   size,
		Height:  size,
		HotX:    int(ii.XHotspot),
		HotY:    int(ii.YHotspot),
		PNG:     base64.StdEncoding.EncodeToString(buf.Bytes()),
	}, true
}
