//go:build windows

package encode

/*
#cgo CFLAGS: -O2
#include <stdint.h>

void mr_bgra_scale_to_i420(const uint8_t* bgra, int src_w, int src_h,
                           int dst_w, int dst_h,
                           uint8_t* dst_y, uint8_t* dst_u, uint8_t* dst_v);
*/
import "C"
import (
	"fmt"
	"sync"
	"unsafe"
)

// I420Size returns the exact byte length of an I420 frame of even dimensions w x h.
func I420Size(w, h int) int {
	return (w * h * 3) / 2
}

// I420Pool reuses I420 frame buffers to avoid per-frame allocations.
type I420Pool struct {
	mu   sync.Mutex
	size int
	pool sync.Pool
}

// Get returns a buffer of length >= I420Size(w, h).
func (p *I420Pool) Get(w, h int) []byte {
	need := I420Size(w, h)
	p.mu.Lock()
	if p.size != need {
		p.size = need
		p.pool = sync.Pool{
			New: func() any {
				return make([]byte, need)
			},
		}
	}
	p.mu.Unlock()
	buf := p.pool.Get().([]byte)
	if len(buf) < need {
		return make([]byte, need)
	}
	return buf[:need]
}

// Put returns a buffer to the pool.
func (p *I420Pool) Put(buf []byte) {
	p.mu.Lock()
	ok := len(buf) == p.size
	p.mu.Unlock()
	if ok {
		p.pool.Put(buf)
	}
}

// BGRAtoI420 converts (and optionally scales) a BGRA buffer into a pre-allocated I420 buffer.
// dstW and dstH must be even.
func BGRAtoI420(bgra []byte, srcW, srcH int, dstI420 []byte, dstW, dstH int) error {
	if dstW%2 != 0 || dstH%2 != 0 || dstW <= 0 || dstH <= 0 {
		return fmt.Errorf("dst dimensions must be positive even integers: %dx%d", dstW, dstH)
	}
	if len(bgra) < srcW*srcH*4 {
		return fmt.Errorf("bgra buffer too small: got %d, need %d", len(bgra), srcW*srcH*4)
	}
	need := I420Size(dstW, dstH)
	if len(dstI420) < need {
		return fmt.Errorf("i420 buffer too small: got %d, need %d", len(dstI420), need)
	}

	ySize := dstW * dstH
	uSize := ySize / 4
	C.mr_bgra_scale_to_i420(
		(*C.uint8_t)(unsafe.Pointer(&bgra[0])),
		C.int(srcW), C.int(srcH),
		C.int(dstW), C.int(dstH),
		(*C.uint8_t)(unsafe.Pointer(&dstI420[0])),
		(*C.uint8_t)(unsafe.Pointer(&dstI420[ySize])),
		(*C.uint8_t)(unsafe.Pointer(&dstI420[ySize+uSize])),
	)
	return nil
}
