//go:build windows

package encode

import "testing"

func grayBGRA(w, h int, at func(x, y int) byte) []byte {
	b := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := at(x, y)
			i := (y*w + x) * 4
			b[i], b[i+1], b[i+2], b[i+3] = v, v, v, 255
		}
	}
	return b
}

// Thin text strokes must survive downscaling wherever they land: nearest-neighbour used to drop
// every 3rd column/row at 1080p -> 720p, erasing 1px strokes completely.
func TestScaleKeepsOnePixelStrokes(t *testing.T) {
	const sw, sh, dw, dh = 192, 108, 128, 72
	out := make([]byte, I420Size(dw, dh))
	for pos := 30; pos < 36; pos++ {
		for _, vertical := range []bool{true, false} {
			src := grayBGRA(sw, sh, func(x, y int) byte {
				if (vertical && x == pos) || (!vertical && y == pos) {
					return 0
				}
				return 255
			})
			if err := BGRAtoI420(src, sw, sh, out, dw, dh); err != nil {
				t.Fatal(err)
			}
			darkest := byte(255)
			for i := 0; i < dw; i++ {
				v := out[(dh/2)*dw+i]
				if !vertical && i < dh {
					v = out[i*dw+dw/2]
				}
				darkest = min(darkest, v)
			}
			if darkest > 160 { // white is 235
				t.Errorf("stroke at %d (vertical=%v) nearly vanished: darkest luma %d", pos, vertical, darkest)
			}
		}
	}
}

// A flat colour must stay exactly flat (weights sum to 1, borders included) at every preset size,
// for 1080p, 1440p, 4K, 16:10 and odd-ratio sources.
func TestScaleFlatColorAllSizes(t *testing.T) {
	for _, s := range [][2]int{{1920, 1080}, {2560, 1440}, {3840, 2160}, {1920, 1200}, {1366, 768}} {
		src := make([]byte, s[0]*s[1]*4)
		for i := 0; i < len(src); i += 4 {
			src[i], src[i+1], src[i+2], src[i+3] = 40, 120, 210, 255
		}
		wy, wu, wv := refBGRAtoI420Pixel(40, 120, 210)
		for _, p := range [][2]int{{1920, 1080}, {1600, 900}, {1280, 720}, {960, 540}} {
			dw, dh := TargetSize(s[0], s[1], p[0], p[1])
			out := make([]byte, I420Size(dw, dh))
			if err := BGRAtoI420(src, s[0], s[1], out, dw, dh); err != nil {
				t.Fatal(err)
			}
			y := dw * dh
			for i, v := range out {
				want := wy
				if i >= y+y/4 {
					want = wv
				} else if i >= y {
					want = wu
				}
				if v != want {
					t.Fatalf("%v -> %dx%d: byte %d = %d, want %d", s, dw, dh, i, v, want)
				}
			}
		}
	}
}

func benchScale(b *testing.B, sw, sh, dw, dh int) {
	src := grayBGRA(sw, sh, func(x, y int) byte { return byte(x*7 + y*13) })
	out := make([]byte, I420Size(dw, dh))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = BGRAtoI420(src, sw, sh, out, dw, dh)
	}
}

func BenchmarkScale1080to720(b *testing.B) { benchScale(b, 1920, 1080, 1280, 720) }
func BenchmarkScale1080to900(b *testing.B) { benchScale(b, 1920, 1080, 1600, 900) }
func BenchmarkScale1080to540(b *testing.B) { benchScale(b, 1920, 1080, 960, 540) }
func BenchmarkScale4Kto1080(b *testing.B)  { benchScale(b, 3840, 2160, 1920, 1080) }
func BenchmarkScale4Kto720(b *testing.B)   { benchScale(b, 3840, 2160, 1280, 720) }
