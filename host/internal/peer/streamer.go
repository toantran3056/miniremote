//go:build windows

package peer

import (
	"context"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"miniremote/host/internal/capture"
	"miniremote/host/internal/encode"
)

// VideoPreset controls target resolution, FPS, and bitrate.
type VideoPreset struct {
	Name       string
	MaxW       int
	MaxH       int
	FPS        int
	BitrateBPS int
}

var (
	PresetDirectP2P = VideoPreset{
		Name:       "p2p-1080p",
		MaxW:       1920,
		MaxH:       1080,
		FPS:        30,
		BitrateBPS: 2_500_000,
	}
	PresetRelaySaver = VideoPreset{
		Name:       "relay-saver-720p",
		MaxW:       1280,
		MaxH:       720,
		FPS:        20,
		BitrateBPS: 600_000,
	}
)

// VideoStreamer captures the primary desktop, converts BGRA->I420, encodes H.264 via OpenH264,
// and writes samples into a Pion TrackLocalStaticSample.
type VideoStreamer struct {
	Track  *webrtc.TrackLocalStaticSample
	logger *slog.Logger

	mu             sync.Mutex
	preset         VideoPreset
	presetChanged  bool
	forceEmit      bool
	markerActive   bool
	markerTS       uint32
	markerDirty    bool

	cancel context.CancelFunc
	done   chan struct{}
	closed atomic.Bool
}

// NewVideoStreamer creates a VideoStreamer with a ready H.264 TrackLocalStaticSample.
func NewVideoStreamer(initialRelay bool, logger *slog.Logger) (*VideoStreamer, error) {
	if logger == nil {
		logger = slog.Default()
	}
	track, err := webrtc.NewTrackLocalStaticSample(H264CodecCapability, "video", "miniremote")
	if err != nil {
		return nil, err
	}
	preset := PresetDirectP2P
	if initialRelay {
		preset = PresetRelaySaver
	}
	return &VideoStreamer{
		Track:     track,
		logger:    logger,
		preset:    preset,
		forceEmit: true,
		done:      make(chan struct{}),
	}, nil
}

// Start launches the capture+encode loop on an OS-locked thread.
func (vs *VideoStreamer) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	vs.cancel = cancel
	go vs.loop(ctx)
}

// Stop stops the capture+encode loop and waits for clean resource release.
func (vs *VideoStreamer) Stop() {
	if !vs.closed.CompareAndSwap(false, true) {
		return
	}
	if vs.cancel != nil {
		vs.cancel()
		<-vs.done
	}
}

// SetRelayMode switches between P2P (1080p30 2.5Mbps) and Relay Saver (720p20 600kbps).
func (vs *VideoStreamer) SetRelayMode(isRelay bool) {
	vs.mu.Lock()
	want := PresetDirectP2P
	if isRelay {
		want = PresetRelaySaver
	}
	if vs.preset.Name != want.Name {
		vs.preset = want
		vs.presetChanged = true
		vs.forceEmit = true
		vs.logger.Info("switching video preset", "preset", want.Name, "maxW", want.MaxW, "fps", want.FPS, "bitrate", want.BitrateBPS)
	}
	vs.mu.Unlock()
}

// ForceKeyframe requests an immediate IDR frame (even if desktop is currently idle).
func (vs *VideoStreamer) ForceKeyframe() {
	vs.mu.Lock()
	vs.forceEmit = true
	vs.mu.Unlock()
}

// SetLatencyMarker updates the 32-bit timestamp drawn into the corner of the next frame (Phase 3 B6).
func (vs *VideoStreamer) SetLatencyMarker(ts uint32) {
	vs.mu.Lock()
	vs.markerActive = ts != 0
	vs.markerTS = ts
	vs.markerDirty = true
	vs.forceEmit = true
	vs.mu.Unlock()
}

func (vs *VideoStreamer) loop(ctx context.Context) {
	defer close(vs.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	capInst, err := capture.NewCapturer()
	if err != nil {
		vs.logger.Error("capture init failed", "err", err)
		return
	}
	defer capInst.Close()
	vs.logger.Info("screen capture started", "backend", capInst.Backend())

	var (
		enc     encode.Encoder
		encW    int
		encH    int
		pool    encode.I420Pool
		lastTx  = time.Now()
		ptsBase = time.Now()
	)
	defer func() {
		if enc != nil {
			_ = enc.Close()
		}
	}()

	for ctx.Err() == nil {
		vs.mu.Lock()
		preset := vs.preset
		reconfig := vs.presetChanged
		vs.presetChanged = false
		forceEmit := vs.forceEmit
		vs.forceEmit = false
		markerOn := vs.markerActive
		markerTS := vs.markerTS
		vs.markerDirty = false
		vs.mu.Unlock()

		minInterval := time.Second / time.Duration(preset.FPS)
		bgra, srcW, srcH, changed, err := capInst.Grab(16, true, forceEmit)
		if err != nil {
			vs.logger.Debug("capture grab error (retrying)", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if !changed || bgra == nil || srcW <= 0 || srcH <= 0 {
			// Screen idle: do not encode or send (bitrate ~0).
			continue
		}

		// Rate limit to max target FPS (unless forced keyframe/marker)
		if !forceEmit {
			if wait := minInterval - time.Since(lastTx); wait > 0 {
				time.Sleep(wait)
			}
		}

		dstW, dstH := encode.TargetSize(srcW, srcH, preset.MaxW, preset.MaxH)
		if enc == nil || encW != dstW || encH != dstH || reconfig {
			if enc != nil {
				_ = enc.Close()
				enc = nil
			}
			newEnc, err := encode.NewOpenH264Encoder(encode.Config{
				Width:      dstW,
				Height:     dstH,
				FPS:        preset.FPS,
				BitrateBPS: preset.BitrateBPS,
			})
			if err != nil {
				vs.logger.Error("openh264 init failed", "err", err)
				time.Sleep(500 * time.Millisecond)
				continue
			}
			enc = newEnc
			encW, encH = dstW, dstH
			vs.logger.Info("video encoder configured", "src", [2]int{srcW, srcH}, "dst", [2]int{dstW, dstH},
				"fps", preset.FPS, "bitrate", preset.BitrateBPS, "preset", preset.Name)
		}

		if forceEmit {
			enc.ForceKeyframe()
		}

		i420 := pool.Get(dstW, dstH)
		if err := encode.BGRAtoI420(bgra, srcW, srcH, i420, dstW, dstH); err != nil {
			pool.Put(i420)
			continue
		}
		if markerOn {
			capture.DrawLatencyMarkerI420(i420, dstW, dstH, markerTS)
		}

		ptsMs := time.Since(ptsBase).Milliseconds()
		annexB, _, err := enc.Encode(i420, ptsMs)
		pool.Put(i420)
		if err != nil {
			vs.logger.Debug("encode frame error", "err", err)
			continue
		}
		if len(annexB) == 0 {
			continue
		}

		now := time.Now()
		dur := now.Sub(lastTx)
		if dur <= 0 || dur > 500*time.Millisecond {
			dur = minInterval
		}
		lastTx = now

		if err := vs.Track.WriteSample(media.Sample{
			Data:     annexB,
			Duration: dur,
		}); err != nil {
			vs.logger.Debug("write video sample failed", "err", err)
		}
	}
}
