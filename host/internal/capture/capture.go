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
	"strings"
	"time"
	"unsafe"
)

// Capturer grabs the primary Windows desktop in BGRA format using DXGI Desktop Duplication
// (hybrid-GPU safe) with automatic recreation on ACCESS_LOST and GDI BitBlt fallback.
type Capturer struct {
	dxgi        *C.mr_dxgi_ctx
	usingGDI    bool
	nextDXGITry time.Time
	dxgiBackoff time.Duration
	adapterName string
	lastDXGIErr string
	width       int
	height      int

	baseBuf []byte
	outBuf  []byte
	hasBase bool
	changed bool

	lastCurX   int
	lastCurY   int
	lastCurSig uint64
}

// GDI is slower and cannot tell whether the screen changed, so it is only a stopgap: DXGI is retried
// with a growing delay (it stays unavailable on some remote/virtual displays).
const (
	dxgiRetryMin = 2 * time.Second
	dxgiRetryMax = 60 * time.Second
)

func (c *Capturer) retryDXGI(now time.Time) {
	if !c.usingGDI || now.Before(c.nextDXGITry) {
		return
	}
	if err := c.initDXGI(); err != nil {
		c.lastDXGIErr = err.Error()
		c.dxgiBackoff = min(c.dxgiBackoff*2, dxgiRetryMax)
		c.nextDXGITry = now.Add(c.dxgiBackoff)
	}
}

func NewCapturer() (*Capturer, error) {
	c := &Capturer{lastCurX: -999, lastCurY: -999}
	if err := c.initDXGI(); err != nil {
		c.lastDXGIErr = err.Error()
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
	errBuf := make([]byte, 256)
	adBuf := make([]byte, 256)
	ctx := C.mr_dxgi_init(
		&w, &h,
		(*C.char)(unsafe.Pointer(&errBuf[0])), C.int(len(errBuf)),
		(*C.char)(unsafe.Pointer(&adBuf[0])), C.int(len(adBuf)),
	)
	if ctx == nil || w <= 0 || h <= 0 {
		msg := strings.TrimSpace(C.GoString((*C.char)(unsafe.Pointer(&errBuf[0]))))
		if msg == "" {
			msg = "DXGI Desktop Duplication unavailable"
		}
		return errors.New(msg)
	}
	c.dxgi = ctx
	c.usingGDI = false
	c.lastDXGIErr = ""
	c.adapterName = strings.TrimSpace(C.GoString((*C.char)(unsafe.Pointer(&adBuf[0]))))
	c.resizeBuffers(int(w), int(h))
	return nil
}

func (c *Capturer) initGDI() error {
	var w, h C.int
	if C.mr_gdi_size(&w, &h) != C.MR_CAP_OK {
		return errors.New("GDI GetSystemMetrics failed")
	}
	if !c.usingGDI {
		c.dxgiBackoff = dxgiRetryMin
		c.nextDXGITry = time.Now().Add(c.dxgiBackoff)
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

func (c *Capturer) Size() (int, int)       { return c.width, c.height }
func (c *Capturer) AdapterName() string    { return c.adapterName }
func (c *Capturer) LastDXGIError() string  { return c.lastDXGIErr }
func (c *Capturer) Backend() string {
	if c.usingGDI {
		return "gdi"
	}
	return "dxgi"
}

func (c *Capturer) Grab(timeoutMs int, drawCursor bool, forceEmit bool) ([]byte, int, int, bool, error) {
	desktopChanged := false
	c.retryDXGI(time.Now())

	if !c.usingGDI && c.dxgi != nil {
		rc := C.mr_dxgi_grab(c.dxgi, (*C.uint8_t)(unsafe.Pointer(&c.baseBuf[0])), C.int(len(c.baseBuf)), C.int(timeoutMs))
		switch rc {
		case C.MR_CAP_OK:
			desktopChanged = true
			c.hasBase = true
		case C.MR_CAP_NO_CHANGE:
			// Idle desktop
		case C.MR_CAP_ACCESS_LOST:
			if err := c.initDXGI(); err != nil {
				c.lastDXGIErr = err.Error()
				_ = c.initGDI()
			}
			return nil, c.width, c.height, false, nil
		default:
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

	c.changed = desktopChanged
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

// ScreenChanged reports whether the last Grab saw new desktop content (not just a forced re-send).
func (c *Capturer) ScreenChanged() bool { return c.changed }

func (c *Capturer) Close() {
	if c.dxgi != nil {
		C.mr_dxgi_close(c.dxgi)
		c.dxgi = nil
	}
}
