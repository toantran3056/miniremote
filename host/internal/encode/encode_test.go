//go:build windows

package encode

import (
	"testing"
)

func refBGRAtoI420Pixel(b, g, r int) (byte, byte, byte) {
	y := byte(((66*r + 129*g + 25*b + 128) >> 8) + 16)
	u := ((-38*r - 74*g + 112*b + 128) >> 8) + 128
	v := ((112*r - 94*g - 18*b + 128) >> 8) + 128
	if u < 0 {
		u = 0
	} else if u > 255 {
		u = 255
	}
	if v < 0 {
		v = 0
	} else if v > 255 {
		v = 255
	}
	return y, byte(u), byte(v)
}

func TestBGRAtoI420Accuracy(t *testing.T) {
	const w, h = 16, 16
	bgra := make([]byte, w*h*4)
	// Fill solid color (B=40, G=120, R=210)
	for i := 0; i < w*h; i++ {
		bgra[i*4+0] = 40
		bgra[i*4+1] = 120
		bgra[i*4+2] = 210
		bgra[i*4+3] = 255
	}
	i420 := make([]byte, I420Size(w, h))
	if err := BGRAtoI420(bgra, w, h, i420, w, h); err != nil {
		t.Fatalf("BGRAtoI420 1:1 failed: %v", err)
	}
	wantY, wantU, wantV := refBGRAtoI420Pixel(40, 120, 210)
	if i420[0] != wantY || i420[w*h] != wantU || i420[w*h+(w*h)/4] != wantV {
		t.Fatalf("1:1 mismatch: got YUV=(%d,%d,%d) want (%d,%d,%d)",
			i420[0], i420[w*h], i420[w*h+(w*h)/4], wantY, wantU, wantV)
	}

	// Scaled 16x16 -> 8x8
	scaled := make([]byte, I420Size(8, 8))
	if err := BGRAtoI420(bgra, w, h, scaled, 8, 8); err != nil {
		t.Fatalf("BGRAtoI420 scaled failed: %v", err)
	}
	if scaled[0] != wantY || scaled[64] != wantU || scaled[80] != wantV {
		t.Fatalf("scaled mismatch: got YUV=(%d,%d,%d) want (%d,%d,%d)",
			scaled[0], scaled[64], scaled[80], wantY, wantU, wantV)
	}
}

func parseNALTypes(annexB []byte) []byte {
	var types []byte
	n := len(annexB)
	for i := 0; i+4 < n; i++ {
		if annexB[i] == 0 && annexB[i+1] == 0 {
			if annexB[i+2] == 1 {
				types = append(types, annexB[i+3]&0x1F)
				i += 3
			} else if annexB[i+2] == 0 && annexB[i+3] == 1 && i+4 < n {
				types = append(types, annexB[i+4]&0x1F)
				i += 4
			}
		}
	}
	return types
}

func TestOpenH264EncodeSyntheticFrames(t *testing.T) {
	const w, h = 640, 360
	enc, err := NewOpenH264Encoder(Config{
		Width:      w,
		Height:     h,
		FPS:        30,
		BitrateBPS: 1_000_000,
	})
	if err != nil {
		t.Fatalf("NewOpenH264Encoder: %v", err)
	}
	defer enc.Close()

	i420 := make([]byte, I420Size(w, h))
	hasSPS, hasPPS, hasIDR := false, false, false

	for f := 0; f < 5; f++ {
		// Synthetic moving gradient
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i420[y*w+x] = byte((x + y + f*17) & 0xFF)
			}
		}
		for i := w * h; i < len(i420); i++ {
			i420[i] = 128
		}

		bs, isKey, err := enc.Encode(i420, int64(f*33))
		if err != nil {
			t.Fatalf("frame %d encode failed: %v", f, err)
		}
		if len(bs) == 0 {
			t.Fatalf("frame %d returned empty bitstream", f)
		}
		nals := parseNALTypes(bs)
		t.Logf("frame %d: %d bytes, isKey=%v, NAL types=%v", f, len(bs), isKey, nals)
		if f == 0 {
			if !isKey {
				t.Fatalf("frame 0 must be keyframe")
			}
			for _, nt := range nals {
				if nt == 7 {
					hasSPS = true
				}
				if nt == 8 {
					hasPPS = true
				}
				if nt == 5 {
					hasIDR = true
				}
			}
		}
	}

	if !hasSPS || !hasPPS || !hasIDR {
		t.Fatalf("frame 0 missing SPS/PPS/IDR: SPS=%v PPS=%v IDR=%v", hasSPS, hasPPS, hasIDR)
	}

	if err := enc.SetBitrate(600_000); err != nil {
		t.Fatalf("SetBitrate: %v", err)
	}
}

func BenchmarkColorConv1080p(b *testing.B) {
	const w, h = 1920, 1080
	bgra := make([]byte, w*h*4)
	for i := range bgra {
		bgra[i] = byte(i & 0xFF)
	}
	i420 := make([]byte, I420Size(w, h))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = BGRAtoI420(bgra, w, h, i420, w, h)
	}
}

func BenchmarkConvertAndEncode1080p(b *testing.B) {
	const w, h = 1920, 1080
	bgra := make([]byte, w*h*4)
	for i := range bgra {
		bgra[i] = byte(i & 0xFF)
	}
	i420 := make([]byte, I420Size(w, h))
	enc, err := NewOpenH264Encoder(Config{
		Width:      w,
		Height:     h,
		FPS:        30,
		BitrateBPS: 2_500_000,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer enc.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bgra[(i*131)%len(bgra)] = byte(i)
		_ = BGRAtoI420(bgra, w, h, i420, w, h)
		_, _, err := enc.Encode(i420, int64(i*33))
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestDetectHardware(t *testing.T) {
	hw := DetectHardware()
	t.Logf("CPU: %s (%d logical cores)", hw.CPUName, hw.CPUCores)
	t.Logf("GPUs (%d): %v", len(hw.GPUs), hw.GPUs)
	t.Logf("MF H.264 HW Encoders (%d): %v", len(hw.MFH264HWEncs), hw.MFH264HWEncs)
}

func benchOpenH264Mode(b *testing.B, screenMode bool, highMotion bool) {
	const w, h = 1920, 1080
	enc, err := NewOpenH264Encoder(Config{
		Width:      w,
		Height:     h,
		FPS:        30,
		BitrateBPS: 2_500_000,
		ScreenMode: screenMode,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer enc.Close()

	i420 := make([]byte, I420Size(w, h))
	// Pre-fill a realistic pattern (text-like stripes vs full-frame motion)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if highMotion {
				i420[y*w+x] = byte((x*3 + y*5) & 0xFF)
			} else {
				// White page with dark text-like horizontal bars
				if (y%24) < 12 && (x%12) < 8 {
					i420[y*w+x] = 30
				} else {
					i420[y*w+x] = 235
				}
			}
		}
	}
	for i := w * h; i < len(i420); i++ {
		i420[i] = 128
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if highMotion {
			// Shift pixels across the whole frame to simulate 1080p video playback
			off := (i * 19) & 0xFF
			for y := 0; y < h; y += 2 {
				row := y * w
				for x := 0; x < w; x += 4 {
					i420[row+x] = byte((x + y + off) & 0xFF)
				}
			}
		} else {
			// Simulate typing/scrolling a small region
			row := ((i * 24) % (h - 24)) * w
			for x := 100; x < 400; x++ {
				i420[row+x] = byte(30 + (i & 31))
			}
		}
		_, _, err := enc.Encode(i420, int64(i*33))
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOpenH264_CameraMode_Motion1080p(b *testing.B) { benchOpenH264Mode(b, false, true) }
func BenchmarkOpenH264_ScreenMode_Motion1080p(b *testing.B) { benchOpenH264Mode(b, true, true) }
func BenchmarkOpenH264_CameraMode_Office1080p(b *testing.B) { benchOpenH264Mode(b, false, false) }
func BenchmarkOpenH264_ScreenMode_Office1080p(b *testing.B) { benchOpenH264Mode(b, true, false) }

func TestMFHardwareEncoder(t *testing.T) {
	enc, err := NewMFHardwareEncoder(Config{
		Width:      1280,
		Height:     720,
		FPS:        30,
		BitrateBPS: 2_000_000,
	})
	if err != nil {
		t.Skipf("MF hardware H.264 encoder unavailable: %v", err)
	}
	defer enc.Close()
	t.Logf("Activated hardware encoder: %s", enc.Name())

	i420 := make([]byte, I420Size(1280, 720))
	for i := 1280 * 720; i < len(i420); i++ {
		i420[i] = 128
	}
	gotKey := false
	for f := 0; f < 5; f++ {
		for x := 0; x < 1280; x++ {
			i420[f*1280+x] = byte((x + f*31) & 0xFF)
		}
		bs, isKey, err := enc.Encode(i420, int64(f*33))
		if err != nil {
			t.Fatalf("HW encode frame %d failed: %v", f, err)
		}
		nals := parseNALTypes(bs)
		t.Logf("HW frame %d: %d bytes, isKey=%v, NALs=%v", f, len(bs), isKey, nals)
		if isKey {
			gotKey = true
		}
	}
	if !gotKey {
		t.Fatalf("expected at least one IDR keyframe from HW encoder")
	}
}

func BenchmarkMFHardware1080p(b *testing.B) {
	const w, h = 1920, 1080
	enc, err := NewMFHardwareEncoder(Config{
		Width:      w,
		Height:     h,
		FPS:        30,
		BitrateBPS: 2_500_000,
	})
	if err != nil {
		b.Skipf("MF hardware H.264 unavailable: %v", err)
	}
	defer enc.Close()

	i420 := make([]byte, I420Size(w, h))
	for i := w * h; i < len(i420); i++ {
		i420[i] = 128
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		i420[(i*97)%(w*h)] = byte(i)
		_, _, err := enc.Encode(i420, int64(i*33))
		if err != nil {
			b.Fatal(err)
		}
	}
}

// Auto mode starts low and raises the bitrate as bandwidth is discovered.
func TestOpenH264BitrateCanBeRaisedAndNoFrameIsSkipped(t *testing.T) {
	enc, err := NewOpenH264Encoder(Config{Width: 1280, Height: 720, FPS: 30, BitrateBPS: 600_000})
	if err != nil {
		t.Skipf("OpenH264 unavailable: %v", err)
	}
	defer enc.Close()
	for _, bps := range []int{900_000, 4_000_000, 500_000, 2_000_000} {
		if err := enc.SetBitrate(bps); err != nil {
			t.Fatalf("SetBitrate(%d): %v", bps, err)
		}
	}
	buf := make([]byte, I420Size(1280, 720))
	for i := range 30 {
		for j := range 1280 * 720 {
			buf[j] = byte((j*7 + i*31) ^ (j >> 9))
		}
		out, _, err := enc.Encode(buf, int64(i*33))
		if err != nil {
			t.Fatal(err)
		}
		if len(out) == 0 {
			t.Fatalf("frame %d was skipped", i)
		}
	}
}
