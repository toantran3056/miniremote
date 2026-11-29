//go:build windows

package capture

/*
#cgo CFLAGS: -O2
#cgo LDFLAGS: -ld3d11 -ldxgi -lgdi32 -luser32 -luuid
#include "capture_c.h"
*/
import "C"
import (
	"errors"
	"fmt"
	"unsafe"
)

// Capturer grabs the primary Windows desktop in BGRA format using DXGI Desktop Duplication
// with automatic recreation on ACCESS_LOST and GDI BitBlt fallback.
// Must be initialized and called on an OS-locked thread (runtime.LockOSThread()).
type Capturer struct {
	dxgi    *C.mr_dxgi_ctx
	usingGDI bool
	width   int
	height  int

	baseBuf []byte // last clean desktop pixels (without cursor)
	outBuf  []byte // composited frame (with cursor)
	hasBase bool

	lastCurX   int
	lastCurY   int
	lastCurSig uint64
}

// NewCapturer initializes DXGI Desktop Duplication, falling back to GDI BitBlt if DXGI fails.
func NewCapturer() (*Capturer, error) {
	c := &Capturer{lastCurX: -999, lastCurY: -999}
	if err := c.initDXGI(); err != nil {
		if err2 := c.initGDI(); err2 != nil {
			return nil, fmt.Errorf("capture init failed (dxgi: %v; gdi: %v)", err, err2)
		}
	}
	return c, nil
}

func (c *Capturer) initDXGI() error {
	if c.dxgi != nil {
		C.mr_dxgi_close(c.dxgi)
		c.dxgi = nil
	}
	var w, h C.int
	ctx := C.mr_dxgi_init(&w, &h)
	if ctx == nil || w <= 0 || h <= 0 {
		return errors.New("DXGI Desktop Duplication unavailable")
	}
	c.dxgi = ctx
	c.usingGDI = false
	c.resizeBuffers(int(w), int(h))
	return nil
}

func (c *Capturer) initGDI() error {
	var w, h C.int
	if C.mr_gdi_size(&w, &h) != C.MR_CAP_OK {
		return errors.New("GDI GetSystemMetrics failed")
	}
	c.usingGDI = true
	c.resizeBuffers(int(w), int(h))
	return nil
}

func (c *Capturer) resizeBuffers(w, h int) {
	if c.width == w && c.height == h && len(c.baseBuf) == w*h*4 {
		return
	}
	c.width = w
	c.height = h
	sz := w * h * 4
	c.baseBuf = make([]byte, sz)
	c.outBuf = make([]byte, sz)
	c.hasBase = false
}

// Size returns current captured desktop width and height.
func (c *Capturer) Size() (int, int) {
	return c.width, c.height
}

// Backend returns "dxgi" or "gdi".
func (c *Capturer) Backend() string {
	if c.usingGDI {
		return "gdi"
	}
	return "dxgi"
}

// Grab captures a frame into the internal reusable BGRA buffer.
// Returns (bgra, width, height, changed, err).
// When forceEmit is true (e.g. keyframe/latency marker update), returns the latest frame even if desktop is idle.
func (c *Capturer) Grab(timeoutMs int, drawCursor bool, forceEmit bool) ([]byte, int, int, bool, error) {
	desktopChanged := false

	if !c.usingGDI && c.dxgi != nil {
		rc := C.mr_dxgi_grab(c.dxgi, (*C.uint8_t)(unsafe.Pointer(&c.baseBuf[0])), C.int(len(c.baseBuf)), C.int(timeoutMs))
		switch rc {
		case C.MR_CAP_OK:
			desktopChanged = true
			c.hasBase = true
		case C.MR_CAP_NO_CHANGE:
			// Idle desktop
		case C.MR_CAP_ACCESS_LOST:
			// Desktop switched (UAC / lock / resolution change): recreate DXGI, fallback to GDI if needed.
			if err := c.initDXGI(); err != nil {
				_ = c.initGDI()
			}
			return nil, c.width, c.height, false, nil
		default:
			// Switch to GDI fallback
			if err := c.initGDI(); err != nil {
				return nil, 0, 0, false, errors.New("dxgi grab failed and gdi fallback failed")
			}
		}
	}

	if c.usingGDI {
		var w, h C.int
		if C.mr_gdi_size(&w, &h) == C.MR_CAP_OK {
			c.resizeBuffers(int(w), int(h))
		}
		rc := C.mr_gdi_grab((*C.uint8_t)(unsafe.Pointer(&c.baseBuf[0])), C.int(c.width), C.int(c.height))
		if rc != C.MR_CAP_OK {
			return nil, c.width, c.height, false, errors.New("gdi grab failed")
		}
		desktopChanged = true
		c.hasBase = true
	}

	cursorChanged := false
	if drawCursor {
		var cx, cy C.int
		var sig C.uint64_t
		C.mr_cursor_state(&cx, &cy, &sig)
		if int(cx) != c.lastCurX || int(cy) != c.lastCurY || uint64(sig) != c.lastCurSig {
			c.lastCurX = int(cx)
			c.lastCurY = int(cy)
			c.lastCurSig = uint64(sig)
			cursorChanged = true
		}
	}

	if !c.hasBase {
		return nil, c.width, c.height, false, nil
	}
	if !desktopChanged && !cursorChanged && !forceEmit {
		return nil, c.width, c.height, false, nil
	}

	copy(c.outBuf, c.baseBuf)
	if drawCursor {
		C.mr_draw_cursor_bgra((*C.uint8_t)(unsafe.Pointer(&c.outBuf[0])), C.int(c.width), C.int(c.height))
	}
	return c.outBuf, c.width, c.height, true, nil
}

// Close releases all DXGI / D3D11 resources.
func (c *Capturer) Close() {
	if c.dxgi != nil {
		C.mr_dxgi_close(c.dxgi)
		c.dxgi = nil
	}
}
