//go:build windows

package encode

/*
#cgo CFLAGS: -O2 -I${SRCDIR}/../../third_party/openh264/include
#include <stdlib.h>
#include "openh264_c.h"
*/
import "C"
import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"
)

// OpenH264Encoder implements Encoder using Cisco's official OpenH264 Win64 DLL.
type OpenH264Encoder struct {
	mu           sync.Mutex
	ctx          *C.mr_h264_enc
	w            int
	h            int
	pendingKey   bool
	lastKeyTime  time.Time
	hasFirstKey  bool
	outCopy      []byte
}

// NewOpenH264Encoder opens and configures OpenH264 for real-time screen sharing.
func NewOpenH264Encoder(cfg Config) (*OpenH264Encoder, error) {
	dllPath, err := FindOpenH264DLL()
	if err != nil {
		return nil, err
	}
	w, h := EvenDim(cfg.Width), EvenDim(cfg.Height)
	fps := cfg.FPS
	if fps <= 0 {
		fps = 30
	}
	bps := cfg.BitrateBPS
	if bps <= 0 {
		bps = 2_500_000
	}
	threads := cfg.Threads
	if threads <= 0 {
		threads = runtime.NumCPU()
		if threads > 4 {
			threads = 4
		}
		if threads < 1 {
			threads = 1
		}
	}

	cPath := C.CString(dllPath)
	defer C.free(unsafe.Pointer(cPath))

	var errCode C.int
	screenFlag := C.int(0)
	if cfg.ScreenMode {
		screenFlag = 1
	}
	ctx := C.mr_h264_open(cPath, C.int(w), C.int(h), C.int(fps), C.int(bps), C.int(threads), screenFlag, &errCode)
	if ctx == nil {
		return nil, fmt.Errorf("openh264 open failed (err=%d) for %dx%d@%dfps", int(errCode), w, h, fps)
	}

	return &OpenH264Encoder{
		ctx:        ctx,
		w:          w,
		h:          h,
		pendingKey: true, // always emit IDR on first frame
	}, nil
}

func (e *OpenH264Encoder) Name() string { return "OpenH264 (SW)" }

// ForceKeyframe schedules an IDR frame, throttled to at most once every 2 seconds after the first keyframe.
func (e *OpenH264Encoder) ForceKeyframe() {
	e.mu.Lock()
	e.pendingKey = true
	e.mu.Unlock()
}

func (e *OpenH264Encoder) SetBitrate(bps int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx == nil {
		return errors.New("encoder closed")
	}
	if rc := C.mr_h264_set_bitrate(e.ctx, C.int(bps)); rc != 0 {
		return fmt.Errorf("openh264 set bitrate failed (rc=%d)", int(rc))
	}
	return nil
}

func (e *OpenH264Encoder) Encode(i420 []byte, ptsMs int64) ([]byte, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx == nil {
		return nil, false, errors.New("encoder closed")
	}
	if len(i420) < I420Size(e.w, e.h) {
		return nil, false, fmt.Errorf("i420 too small: got %d, need %d", len(i420), I420Size(e.w, e.h))
	}

	if e.pendingKey {
		now := time.Now()
		if !e.hasFirstKey || now.Sub(e.lastKeyTime) >= 2*time.Second {
			C.mr_h264_force_idr(e.ctx)
			e.lastKeyTime = now
			e.hasFirstKey = true
			e.pendingKey = false
		}
	}

	var outPtr *C.uint8_t
	var outLen C.int
	var isKey C.int
	rc := C.mr_h264_encode(
		e.ctx,
		(*C.uint8_t)(unsafe.Pointer(&i420[0])),
		C.int(e.w), C.int(e.h),
		C.int64_t(ptsMs),
		&outPtr, &outLen, &isKey,
	)
	if rc != 0 {
		return nil, false, fmt.Errorf("openh264 encode failed (rc=%d)", int(rc))
	}
	if outLen <= 0 || outPtr == nil {
		return nil, false, nil
	}

	n := int(outLen)
	if cap(e.outCopy) < n {
		e.outCopy = make([]byte, n)
	}
	e.outCopy = e.outCopy[:n]
	copy(e.outCopy, unsafe.Slice((*byte)(unsafe.Pointer(outPtr)), n))
	return e.outCopy, isKey != 0, nil
}

func (e *OpenH264Encoder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx != nil {
		C.mr_h264_close(e.ctx)
		e.ctx = nil
	}
	return nil
}
