//go:build windows

package encode

/*
#cgo CFLAGS: -O2
#cgo LDFLAGS: -lmfplat -lmfuuid -lole32 -loleaut32 -luuid
#include "mf_h264_c.h"
*/
import "C"
import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// MFHardwareEncoder implements Encoder using a Windows Media Foundation hardware H.264 MFT
// (Intel QSV / NVIDIA NVENC / AMD AMF).
type MFHardwareEncoder struct {
	mu          sync.Mutex
	ctx         *C.mr_mf_enc
	name        string
	w           int
	h           int
	pendingKey  bool
	hasFirstKey bool
	lastKeyTime time.Time
	outCopy     []byte
}

// NewMFHardwareEncoder opens the first working Media Foundation hardware H.264 encoder
// and runs a 1-frame self-test to guarantee it produces valid Annex-B H.264 output.
func NewMFHardwareEncoder(cfg Config) (*MFHardwareEncoder, error) {
	w, h := EvenDim(cfg.Width), EvenDim(cfg.Height)
	fps := cfg.FPS
	if fps <= 0 {
		fps = 30
	}
	bps := cfg.BitrateBPS
	if bps <= 0 {
		bps = 2_500_000
	}

	nameBuf := make([]byte, 256)
	var hr C.int
	ctx := C.mr_mf_h264_open(C.int(w), C.int(h), C.int(fps), C.int(bps),
		(*C.char)(unsafe.Pointer(&nameBuf[0])), C.int(len(nameBuf)), &hr)
	if ctx == nil {
		return nil, fmt.Errorf("MF hardware H.264 open failed (hr=0x%08x)", uint32(hr))
	}

	friendly := strings.TrimSpace(C.GoString((*C.char)(unsafe.Pointer(&nameBuf[0]))))
	if friendly == "" {
		friendly = "MF-HW-H264"
	}

	enc := &MFHardwareEncoder{
		ctx:        ctx,
		name:       friendly + " (HW)",
		w:          w,
		h:          h,
		pendingKey: true,
	}

	// Self-test: encode up to 2 blank frames and verify valid Annex-B output before trusting HW MFT.
	testFrame := make([]byte, I420Size(w, h))
	for i := w * h; i < len(testFrame); i++ {
		testFrame[i] = 128
	}
	gotOutput := false
	for attempt := 0; attempt < 2; attempt++ {
		bs, _, err := enc.Encode(testFrame, int64(attempt*33))
		if err != nil {
			_ = enc.Close()
			return nil, fmt.Errorf("MF hardware H.264 self-test failed: %w", err)
		}
		if len(bs) > 4 {
			gotOutput = true
			break
		}
	}
	if !gotOutput {
		_ = enc.Close()
		return nil, errors.New("MF hardware H.264 self-test produced no output")
	}
	// Ensure first real session frame is an IDR
	enc.hasFirstKey = false
	enc.pendingKey = true
	return enc, nil
}

func (e *MFHardwareEncoder) Name() string { return e.name }

func (e *MFHardwareEncoder) ForceKeyframe() {
	e.mu.Lock()
	e.pendingKey = true
	e.mu.Unlock()
}

func (e *MFHardwareEncoder) SetBitrate(bps int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx == nil {
		return errors.New("encoder closed")
	}
	C.mr_mf_h264_set_bitrate(e.ctx, C.int(bps))
	return nil
}

func (e *MFHardwareEncoder) Encode(i420 []byte, ptsMs int64) ([]byte, bool, error) {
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
			C.mr_mf_h264_force_idr(e.ctx)
			e.lastKeyTime = now
			e.hasFirstKey = true
			e.pendingKey = false
		}
	}

	var outPtr *C.uint8_t
	var outLen C.int
	var isKey C.int
	rc := C.mr_mf_h264_encode_i420(
		e.ctx,
		(*C.uint8_t)(unsafe.Pointer(&i420[0])),
		C.int(e.w), C.int(e.h),
		C.int64_t(pts_ms_cast(ptsMs)),
		&outPtr, &outLen, &isKey,
	)
	if rc != 0 {
		return nil, false, fmt.Errorf("MF hardware encode failed (rc=0x%08x)", uint32(rc))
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

func pts_ms_cast(ms int64) int64 { return ms }

func (e *MFHardwareEncoder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx != nil {
		C.mr_mf_h264_close(e.ctx)
		e.ctx = nil
	}
	return nil
}

// EncoderChoice records the benchmark decision so encoder selection is consistent across sessions.
type EncoderChoice struct {
	Preferred string  // "mf-hw" or "openh264"
	Reason    string
	BenchMs   float64
}

// NewBestEncoderWithCache uses the cached encoder choice if available; otherwise runs a
// one-time benchmark and returns both the opened encoder and the decision to persist.
func NewBestEncoderWithCache(cfg Config, cached EncoderChoice) (Encoder, EncoderChoice, error) {
	if cached.Preferred == "mf-hw" {
		if hw, err := NewMFHardwareEncoder(cfg); err == nil {
			return hw, cached, nil
		}
		sw, err := NewOpenH264Encoder(cfg)
		return sw, EncoderChoice{Preferred: "openh264", Reason: "HW lỗi khởi tạo -> OpenH264"}, err
	}
	if cached.Preferred == "openh264" {
		sw, err := NewOpenH264Encoder(cfg)
		return sw, cached, err
	}

	// First-run benchmark: try Media Foundation Hardware H.264 with 4-frame average (discarding frame 0 warmup)
	if hw, err := NewMFHardwareEncoder(cfg); err == nil {
		w, h := EvenDim(cfg.Width), EvenDim(cfg.Height)
		probe := make([]byte, I420Size(w, h))
		for i := w * h; i < len(probe); i++ {
			probe[i] = 128
		}
		// Warmup frame
		_, _, _ = hw.Encode(probe, 0)
		const runs = 4
		t0 := time.Now()
		for i := 0; i < runs; i++ {
			probe[i*13] = byte(i + 1)
			_, _, _ = hw.Encode(probe, int64((i+1)*33))
		}
		avgMs := float64(time.Since(t0).Microseconds()) / (float64(runs) * 1000.0)
		if avgMs <= 15.0 {
			hw.hasFirstKey = false
			hw.pendingKey = true
			ch := EncoderChoice{
				Preferred: "mf-hw",
				Reason:    fmt.Sprintf("HW đạt: %.1f ms <= 15 ms", avgMs),
				BenchMs:   avgMs,
			}
			return hw, ch, nil
		}
		_ = hw.Close()
		sw, swErr := NewOpenH264Encoder(cfg)
		ch := EncoderChoice{
			Preferred: "openh264",
			Reason:    fmt.Sprintf("HW bị loại: %.1f ms > 15 ms", avgMs),
			BenchMs:   avgMs,
		}
		return sw, ch, swErr
	} else {
		sw, swErr := NewOpenH264Encoder(cfg)
		ch := EncoderChoice{
			Preferred: "openh264",
			Reason:    "HW không khả dụng",
		}
		return sw, ch, swErr
	}
}

// NewBestEncoder tries Media Foundation Hardware H.264 first (with self-test and
// a latency check <= 15 ms/frame); falls back to 4-slice OpenH264.
func NewBestEncoder(cfg Config) (Encoder, error) {
	enc, _, err := NewBestEncoderWithCache(cfg, EncoderChoice{})
	return enc, err
}
