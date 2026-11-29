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
