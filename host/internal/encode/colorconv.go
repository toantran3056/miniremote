//go:build windows

package encode

/*
#cgo CFLAGS: -O2
#include <stdint.h>

void mr_bgra_to_i420(const uint8_t* bgra, int stride, int w, int h,
                     uint8_t* dst_y, uint8_t* dst_u, uint8_t* dst_v);
int mr_scale_plane(const uint8_t* src, int src_w, int src_h, uint8_t* dst, int dst_w, int dst_h, int y0, int y1);
void mr_bgra_scale_nearest_to_i420(const uint8_t* bgra, int src_w, int src_h,
                                   int dst_w, int dst_h,
                                   uint8_t* dst_y, uint8_t* dst_u, uint8_t* dst_v);
*/
import "C"
import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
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

	if srcW == dstW && srcH == dstH {
		convertBands(bgra, srcW*4, dstW, dstH, dstI420)
		return nil
	}

	// Convert at full resolution first, then filter each 8-bit plane: far cheaper than filtering BGRA.
	fullW, fullH := srcW&^1, srcH&^1
	full := scalePool.Get(fullW, fullH)
	defer scalePool.Put(full)
	convertBands(bgra, srcW*4, fullW, fullH, full)
	if !scaleI420(full, fullW, fullH, dstI420, dstW, dstH) {
		y, u, v := planes(dstI420, dstW, dstH)
		C.mr_bgra_scale_nearest_to_i420(bytePtr(bgra), C.int(srcW), C.int(srcH), C.int(dstW), C.int(dstH),
			bytePtr(y), bytePtr(u), bytePtr(v))
	}
	return nil
}

// scalePool holds the full-resolution I420 intermediate used when downscaling.
var scalePool I420Pool

// scaleWorkers bounds the threads used per frame: enough for 60 fps without hogging the PC.
var scaleWorkers = max(1, min(4, runtime.NumCPU()/2))

func bytePtr(b []byte) *C.uint8_t { return (*C.uint8_t)(unsafe.Pointer(&b[0])) }

func planes(i420 []byte, w, h int) (y, u, v []byte) {
	n := w * h
	return i420[:n], i420[n : n+n/4], i420[n+n/4 : n+n/2]
}

// inBands runs fn over [0, n) split into scaleWorkers ranges whose bounds are multiples of 2.
func inBands(n int, fn func(from, to int)) {
	step := (n/scaleWorkers + 1 + 1) &^ 1
	var wg sync.WaitGroup
	for from := step; from < n; from += step {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(from, min(from+step, n))
		}()
	}
	fn(0, min(step, n))
	wg.Wait()
}

func convertBands(bgra []byte, stride, w, h int, dst []byte) {
	y, u, v := planes(dst, w, h)
	inBands(h, func(from, to int) {
		c := from / 2 * (w / 2)
		C.mr_bgra_to_i420(bytePtr(bgra[from*stride:]), C.int(stride), C.int(w), C.int(to-from),
			bytePtr(y[from*w:]), bytePtr(u[c:]), bytePtr(v[c:]))
	})
}

func scaleI420(src []byte, srcW, srcH int, dst []byte, dstW, dstH int) bool {
	sy, su, sv := planes(src, srcW, srcH)
	dy, du, dv := planes(dst, dstW, dstH)
	var failed atomic.Bool
	plane := func(s []byte, sw, sh int, d []byte, dw, dh, from, to int) {
		if C.mr_scale_plane(bytePtr(s), C.int(sw), C.int(sh), bytePtr(d), C.int(dw), C.int(dh), C.int(from), C.int(to)) == 0 {
			failed.Store(true)
		}
	}
	inBands(dstH, func(from, to int) {
		plane(sy, srcW, srcH, dy, dstW, dstH, from, to)
		plane(su, srcW/2, srcH/2, du, dstW/2, dstH/2, from/2, to/2)
		plane(sv, srcW/2, srcH/2, dv, dstW/2, dstH/2, from/2, to/2)
	})
	return !failed.Load()
}
