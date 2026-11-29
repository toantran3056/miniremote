package encode

// Config specifies video encoder parameters.
type Config struct {
	Width      int
	Height     int
	FPS        int
	BitrateBPS int
	Threads    int  // 0 = auto based on CPU cores (up to 4)
	ScreenMode bool // false = CAMERA_VIDEO_REAL_TIME (fast), true = SCREEN_CONTENT_REAL_TIME
}

// Encoder is the codec-agnostic video encoder interface (Media Foundation HW / OpenH264).
type Encoder interface {
	Name() string
	// Encode encodes one I420 frame (len == w*h*3/2) into H.264 Annex-B NAL units.
	// Returns (nil, false, nil) if the encoder skipped the frame.
	Encode(i420 []byte, ptsMs int64) (annexB []byte, isKey bool, err error)
	ForceKeyframe()
	SetBitrate(bps int) error
	Close() error
}

// EvenDim rounds n down to an even positive integer (minimum 2).
func EvenDim(n int) int {
	n &^= 1
	if n < 2 {
		return 2
	}
	return n
}

// TargetSize computes an even target resolution fitting within maxW x maxH while preserving aspect ratio.
func TargetSize(srcW, srcH, maxW, maxH int) (int, int) {
	if srcW <= 0 || srcH <= 0 {
		return 2, 2
	}
	w, h := srcW, srcH
	if maxW > 0 && w > maxW {
		h = (h * maxW) / w
		w = maxW
	}
	if maxH > 0 && h > maxH {
		w = (w * maxH) / h
		h = maxH
	}
	return EvenDim(w), EvenDim(h)
}
