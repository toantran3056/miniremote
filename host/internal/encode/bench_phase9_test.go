//go:build windows

package encode

import (
	"fmt"
	"runtime"
	"testing"
	"time"
)

// TestPhase9PipelineBench measures real BGRA->I420 + OpenH264/MF encode speed,
// bitrate, allocs/frame, and heap MB across 720p60 office, 720p60 video, and 1080p30.
func TestPhase9PipelineBench(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Phase 9 pipeline benchmark in -short mode")
	}

	type scenario struct {
		name       string
		w, h       int
		fps        int
		bitrateBPS int
		motion     bool
		frames     int
	}
	scenarios := []scenario{
		{name: "Office 720p60 (static/light)", w: 1280, h: 720, fps: 60, bitrateBPS: 2_000_000, motion: false, frames: 30},
		{name: "Video 720p60 (full motion)", w: 1280, h: 720, fps: 60, bitrateBPS: 2_000_000, motion: true, frames: 60},
		{name: "Sharp 1080p30 (motion)", w: 1920, h: 1080, fps: 30, bitrateBPS: 4_000_000, motion: true, frames: 45},
	}

	srcW, srcH := 1920, 1080
	bgra := make([]byte, srcW*srcH*4)
	for i := 0; i < len(bgra); i += 4 {
		bgra[i] = byte((i / 4) & 0xff)
		bgra[i+1] = byte(((i / 4) >> 4) & 0xff)
		bgra[i+2] = 0x40
		bgra[i+3] = 0xff
	}

	var pool I420Pool
	for _, sc := range scenarios {
		enc, err := NewOpenH264Encoder(Config{
			Width:      sc.w,
			Height:     sc.h,
			FPS:        sc.fps,
			BitrateBPS: sc.bitrateBPS,
		})
		if err != nil {
			t.Fatalf("NewOpenH264Encoder(%s): %v", sc.name, err)
		}

		// Warmup 3 frames
		for i := 0; i < 3; i++ {
			i420 := pool.Get(sc.w, sc.h)
			_ = BGRAtoI420(bgra, srcW, srcH, i420, sc.w, sc.h)
			_, _, _ = enc.Encode(i420, int64(i*16))
			pool.Put(i420)
		}

		runtime.GC()
		var msBefore, msAfter runtime.MemStats
		runtime.ReadMemStats(&msBefore)

		var convSum, encSum time.Duration
		var bytesSum int64
		for i := 0; i < sc.frames; i++ {
			if sc.motion {
				// Mutate a moving horizontal band to simulate video motion
				bandY := (i * 17) % (srcH - 120)
				off := bandY * srcW * 4
				for j := 0; j < srcW*80*4; j += 16 {
					bgra[off+j] = byte((i*13 + j) & 0xff)
					bgra[off+j+1] = byte((i*7 + j) & 0xff)
				}
			}
			t0 := time.Now()
			i420 := pool.Get(sc.w, sc.h)
			_ = BGRAtoI420(bgra, srcW, srcH, i420, sc.w, sc.h)
			convSum += time.Since(t0)

			t1 := time.Now()
			out, _, err := enc.Encode(i420, int64((i+3)*1000/sc.fps))
			encSum += time.Since(t1)
			pool.Put(i420)
			if err != nil {
				enc.Close()
				t.Fatalf("Encode(%s): %v", sc.name, err)
			}
			bytesSum += int64(len(out))
		}
		runtime.ReadMemStats(&msAfter)
		_ = enc.Close()

		avgConv := float64(convSum.Microseconds()) / float64(sc.frames) / 1000.0
		avgEnc := float64(encSum.Microseconds()) / float64(sc.frames) / 1000.0
		maxFPS := 1000.0 / (avgConv + avgEnc)
		kbps := float64(bytesSum*8) / (float64(sc.frames) / float64(sc.fps)) / 1000.0
		allocsPerFrame := (msAfter.Mallocs - msBefore.Mallocs) / uint64(sc.frames)
		heapMB := float64(msAfter.HeapAlloc) / (1024 * 1024)

		t.Logf("%-30s | conv=%5.2fms | enc=%5.2fms | maxFPS=%5.1f | bitrate=%6.0f kbps | allocs/f=%d | heap=%.1fMB | %s",
			sc.name, avgConv, avgEnc, maxFPS, kbps, allocsPerFrame, heapMB, enc.Name())
		fmt.Printf("[BENCH] %-30s | conv=%5.2fms | enc=%5.2fms | maxFPS=%5.1f | bitrate=%6.0f kbps | allocs/f=%d | heap=%.1fMB | %s\n",
			sc.name, avgConv, avgEnc, maxFPS, kbps, allocsPerFrame, heapMB, enc.Name())

		// Also benchmark Media Foundation HW H.264 on the exact same scenario for B4 comparison
		if hwEnc, hwErr := NewMFHardwareEncoder(Config{
			Width:      sc.w,
			Height:     sc.h,
			FPS:        sc.fps,
			BitrateBPS: sc.bitrateBPS,
		}); hwErr == nil {
			var hwEncSum time.Duration
			var hwBytes int64
			for i := 0; i < 20; i++ {
				i420 := pool.Get(sc.w, sc.h)
				_ = BGRAtoI420(bgra, srcW, srcH, i420, sc.w, sc.h)
				t1 := time.Now()
				out, _, eErr := hwEnc.Encode(i420, int64(i*1000/sc.fps))
				hwEncSum += time.Since(t1)
				pool.Put(i420)
				if eErr == nil {
					hwBytes += int64(len(out))
				}
			}
			hwName := hwEnc.Name()
			_ = hwEnc.Close()
			avgHWEnc := float64(hwEncSum.Microseconds()) / 20.0 / 1000.0
			hwMaxFPS := 1000.0 / (avgConv + avgHWEnc)
			hwKbps := float64(hwBytes*8) / (20.0 / float64(sc.fps)) / 1000.0
			fmt.Printf("[BENCH] %-30s | conv=%5.2fms | enc=%5.2fms | maxFPS=%5.1f | bitrate=%6.0f kbps | %s\n",
				sc.name+" [MF-HW]", avgConv, avgHWEnc, hwMaxFPS, hwKbps, hwName)
		}
	}
}
