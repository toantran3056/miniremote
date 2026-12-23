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
	"miniremote/host/internal/winutil"
)

// VideoPreset controls target resolution ceiling, FPS, and bitrate.
type VideoPreset struct {
	Name       string
	MaxW       int
	MaxH       int
	FPS        int
	BitrateBPS int
}

var (
	PresetUltra540p60 = VideoPreset{
		Name:       "ultra-540p60",
		MaxW:       960,
		MaxH:       540,
		FPS:        60,
		BitrateBPS: 1_200_000,
	}
	PresetFast720p60 = VideoPreset{
		Name:       "fast-720p60",
		MaxW:       1280,
		MaxH:       720,
		FPS:        60,
		BitrateBPS: 2_000_000,
	}
	PresetBalanced900p = VideoPreset{
		Name:       "balanced-900p45",
		MaxW:       1600,
		MaxH:       900,
		FPS:        45,
		BitrateBPS: 3_000_000,
	}
	PresetSharp1080p = VideoPreset{
		Name:       "sharp-1080p30",
		MaxW:       1920,
		MaxH:       1080,
		FPS:        30,
		BitrateBPS: 4_000_000,
	}
)

var resLadder = [][2]int{
	{1920, 1080},
	{1600, 900},
	{1280, 720},
	{960, 540},
}

// ComputeSampleDuration calculates the true wall-clock Duration to pass to Pion's
// TrackLocalStaticSample.WriteSample so RTP timestamps stay locked to wall clock even
// across sparse frames (1 fps, 0.2 fps, 5s idle gaps). No upper clamp is applied!
func ComputeSampleDuration(prevCap, curCap time.Time, targetFPS int) time.Duration {
	if prevCap.IsZero() {
		if targetFPS <= 0 {
			targetFPS = 30
		}
		return time.Second / time.Duration(targetFPS)
	}
	d := curCap.Sub(prevCap)
	if d < time.Millisecond {
		return time.Millisecond
	}
	return d
}

// WriteVideoSample writes one H.264 frame captured sincePrev after the previous frame.
//
// Pion stamps a sample with the CURRENT RTP clock and only then advances it by Duration, so passing
// the elapsed time as Duration gives every frame its predecessor's timestamp. After an idle gap the
// second frame then looks hundreds of ms early and the browser holds it (and those after it) back.
// Advancing the clock first keeps RTP timestamps equal to capture times.
func WriteVideoSample(track *webrtc.TrackLocalStaticSample, annexB []byte, sincePrev time.Duration) error {
	if err := track.WriteSample(media.Sample{Duration: sincePrev}); err != nil {
		return err
	}
	return track.WriteSample(media.Sample{Data: annexB})
}

// HostPipelineStats is sent to Controller every second over the ctl DataChannel.
type HostPipelineStats struct {
	CapMs              float64 `json:"capMs"`
	ConvMs             float64 `json:"convMs"`
	EncMs              float64 `json:"encMs"`
	WriteMs            float64 `json:"writeMs"`
	AvgBytes           int     `json:"avgBytes"`
	CapFPS             int     `json:"capFps"`
	EncFPS             int     `json:"encFps"`
	Dropped            int     `json:"dropped"`
	Backend            string  `json:"backend"`
	Encoder            string  `json:"encoder"`
	EncReason          string  `json:"encReason,omitempty"`
	Width              int     `json:"width"`
	Height             int     `json:"height"`
	Desktop            string  `json:"desktop,omitempty"`
	EstBitrateKbps     int     `json:"estKbps,omitempty"`
	AppliedBitrateKbps int     `json:"appliedKbps,omitempty"`
	Preset             string  `json:"preset,omitempty"`
	LadderIdx          int     `json:"ladderIdx"`
	CapTargetFPS       int     `json:"capTargetFps,omitempty"`
}

// VideoStreamer runs capture and encode on 2 separate goroutines connected by a
// single-slot latest-frame-wins handoff (zero queueing).
type VideoStreamer struct {
	Track           *webrtc.TrackLocalStaticSample
	onStats         func(HostPipelineStats)
	onEncoderChoice func(encode.EncoderChoice)
	onFrame         func(captureTime time.Time, isKey bool, annexB []byte)
	onCursorPos     func(x, y uint16)
	onCursorShape   func(sh capture.CursorShape)
	followDesktop   bool
	onDesktopChange func(name string, switching bool)
	encChoice       encode.EncoderChoice
	logger          *slog.Logger

	// Control state
	ctrlMu            sync.Mutex
	preset            VideoPreset
	userQuality       string // "auto", "ultra", "fast", "balanced", "sharp"
	baseLadderIdx     int
	presetChanged     bool
	forceKey          bool
	markerActive      bool
	markerTS          uint32
	capTargetFPS      atomic.Int32
	estBitrateBPS     atomic.Int64 // TWCC+GCC estimated bandwidth (bps); 0 = not yet reported
	twccTotal         atomic.Uint64
	curLadderIdx      atomic.Int32
	curAppliedBitrate atomic.Int64
	statsInterval     time.Duration
	encoderFactory    func(encode.Config, encode.EncoderChoice) (encode.Encoder, encode.EncoderChoice, error)

	// Single-slot latest-frame-wins handoff between capture and encode
	slotMu         sync.Mutex
	slotBuf        []byte
	slotW          int
	slotH          int
	slotCapturedAt time.Time
	slotForceKey   bool
	slotReady      bool
	wakeCh         chan struct{}

	// Per-second telemetry accumulators (protected by statMu)
	statMu      sync.Mutex
	capBackend  string
	desktopName string
	capCount    int
	capSumUs   int64
	encCount   int
	convSumUs  int64
	encSumUs   int64
	writeSumUs int64
	bytesSum   int64
	dropCount  int

	cancel context.CancelFunc
	wg     sync.WaitGroup
	closed atomic.Bool
}

// NewVideoStreamer creates a VideoStreamer with an H.264 TrackLocalStaticSample.
func NewVideoStreamer(
	cachedChoice encode.EncoderChoice,
	onEncoderChoice func(encode.EncoderChoice),
	onStats func(HostPipelineStats),
	logger *slog.Logger,
) (*VideoStreamer, error) {
	if logger == nil {
		logger = slog.Default()
	}
	track, err := webrtc.NewTrackLocalStaticSample(H264CodecCapability, "video", "miniremote")
	if err != nil {
		return nil, err
	}
	preset := PresetFast720p60
	vs := &VideoStreamer{
		Track:           track,
		onStats:         onStats,
		onEncoderChoice: onEncoderChoice,
		encChoice:       cachedChoice,
		logger:          logger,
		preset:          preset,
		userQuality:     "fast",
		baseLadderIdx:   2,
		forceKey:        true,
		wakeCh:          make(chan struct{}, 1),
		statsInterval:   time.Second,
		encoderFactory:  encode.NewBestEncoderWithCache,
	}
	vs.capTargetFPS.Store(int32(preset.FPS))
	vs.curLadderIdx.Store(2)
	vs.curAppliedBitrate.Store(int64(preset.BitrateBPS))
	return vs, nil
}

// SetFrameSink redirects encoded H.264 frames to fn instead of writing directly to Track.
// Used by `mrhost.exe agent` to stream frames over the named pipe to `mrhost.exe service`.
func (vs *VideoStreamer) SetFrameSink(fn func(captureTime time.Time, isKey bool, annexB []byte)) {
	vs.onFrame = fn
}

// EnableDesktopFollowing makes the capture thread follow the active Windows input desktop
// (Default, Winlogon, Screen-saver) and recreate the capturer on desktop transitions.
func (vs *VideoStreamer) EnableDesktopFollowing(onChange func(name string, switching bool)) {
	vs.followDesktop = true
	vs.onDesktopChange = onChange
}

// SetCursorCallbacks enables separate mouse cursor transmission (B3):
// omits baking cursor into video on the Default desktop and emits position/shape updates instead.
func (vs *VideoStreamer) SetCursorCallbacks(onPos func(x, y uint16), onShape func(sh capture.CursorShape)) {
	vs.onCursorPos = onPos
	vs.onCursorShape = onShape
}

// Start launches the capture goroutine and encode goroutine.
func (vs *VideoStreamer) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	vs.cancel = cancel
	vs.wg.Add(2)
	go func() {
		defer vs.wg.Done()
		vs.captureLoop(ctx)
	}()
	go func() {
		defer vs.wg.Done()
		vs.encodeLoop(ctx)
	}()
}

// Stop stops both goroutines and waits for clean resource release.
func (vs *VideoStreamer) Stop() {
	if !vs.closed.CompareAndSwap(false, true) {
		return
	}
	if vs.cancel != nil {
		vs.cancel()
		vs.wg.Wait()
	}
}

func parseQualityMode(mode string) (userQuality string, want VideoPreset, baseIdx int) {
	switch mode {
	case "ultra":
		return "ultra", PresetUltra540p60, 3
	case "fast", "smooth":
		return "fast", PresetFast720p60, 2
	case "balanced":
		return "balanced", PresetBalanced900p, 1
	case "sharp":
		return "sharp", PresetSharp1080p, 0
	case "auto", "auto:sharp":
		return "auto", PresetSharp1080p, 0
	case "auto:balanced":
		return "auto", PresetBalanced900p, 1
	case "auto:fast", "auto:smooth":
		return "auto", PresetFast720p60, 2
	case "auto:ultra":
		return "auto", PresetUltra540p60, 3
	default:
		return "fast", PresetFast720p60, 2
	}
}

func (vs *VideoStreamer) applyPresetLocked(rawMode string) {
	uq, want, baseIdx := parseQualityMode(rawMode)
	prevQuality := vs.userQuality
	vs.userQuality = uq
	vs.baseLadderIdx = baseIdx
	if vs.preset.Name != want.Name || prevQuality != uq {
		vs.preset = want
		vs.presetChanged = true
		vs.forceKey = true
		vs.capTargetFPS.Store(int32(want.FPS))
		if uq != "auto" {
			vs.curLadderIdx.Store(int32(baseIdx))
		}
		vs.logger.Info("switching video preset", "mode", uq, "preset", want.Name, "maxW", want.MaxW, "fps", want.FPS, "bitrate", want.BitrateBPS)
	}
}

// SetQualityPreset switches the target quality mode ("ultra", "fast", "balanced", "sharp", "auto", or "auto:<ceiling>").
func (vs *VideoStreamer) SetQualityPreset(mode string) {
	vs.ctrlMu.Lock()
	vs.applyPresetLocked(mode)
	vs.ctrlMu.Unlock()
}

// SetTWCCCount records the cumulative number of RTCP TWCC feedback packets received by the session.
func (vs *VideoStreamer) SetTWCCCount(total uint64) {
	vs.twccTotal.Store(total)
}

func (vs *VideoStreamer) ForceKeyframe() {
	vs.ctrlMu.Lock()
	vs.forceKey = true
	vs.ctrlMu.Unlock()
}

// SetEstimatedBitrate updates the TWCC+GCC send-side bandwidth estimate (bps).
// Preset remains the ceiling; when BWE drops, encoder bitrate adapts first, then FPS, then resolution.
func (vs *VideoStreamer) SetEstimatedBitrate(bps int) {
	if bps < 300_000 {
		bps = 300_000
	}
	if bps > 12_000_000 {
		bps = 12_000_000
	}
	vs.estBitrateBPS.Store(int64(bps))
}

func (vs *VideoStreamer) SetLatencyMarker(ts uint32) {
	vs.ctrlMu.Lock()
	vs.markerActive = ts != 0
	vs.markerTS = ts
	vs.forceKey = true
	vs.ctrlMu.Unlock()
}

func (vs *VideoStreamer) captureLoop(ctx context.Context) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	curDesktop := "Default"
	if vs.followDesktop {
		if name, err := winutil.SwitchThreadToInputDesktop(); err == nil && name != "" {
			curDesktop = name
		}
		vs.statMu.Lock()
		vs.desktopName = curDesktop
		vs.statMu.Unlock()
		if vs.onDesktopChange != nil {
			vs.onDesktopChange(curDesktop, false)
		}
	}

	openCapturer := func() *capture.Capturer {
		c, err := capture.NewCapturer()
		if err != nil {
			vs.logger.Warn("capture init failed (will retry)", "desktop", curDesktop, "err", err)
			return nil
		}
		vs.statMu.Lock()
		vs.capBackend = c.Backend()
		vs.desktopName = curDesktop
		vs.statMu.Unlock()
		if c.Backend() == "dxgi" {
			vs.logger.Info("screen capture started", "backend", "dxgi", "desktop", curDesktop, "adapter", c.AdapterName())
		} else {
			vs.logger.Info("screen capture started (GDI)", "backend", "gdi", "desktop", curDesktop, "dxgiErr", c.LastDXGIError())
		}
		return c
	}

	capInst := openCapturer()
	defer func() {
		if capInst != nil {
			capInst.Close()
		}
	}()

	lastGrab := time.Now()
	lastDesktopCheck := time.Now()
	hasCapturedOnce := false
	consecErrors := 0
	refineLeft := 0
	cursorTracker := capture.NewCursorTracker()

	rebindDesktop := func(forceReopen bool) {
		if !vs.followDesktop {
			return
		}
		newName, err := winutil.SwitchThreadToInputDesktop()
		if err != nil {
			vs.logger.Debug("SwitchThreadToInputDesktop failed", "err", err)
			if !forceReopen {
				return
			}
		}
		if newName == "" {
			newName = curDesktop
		}
		if newName != curDesktop || forceReopen || capInst == nil {
			if newName != curDesktop {
				vs.logger.Info("input desktop changed", "from", curDesktop, "to", newName)
			}
			curDesktop = newName
			vs.statMu.Lock()
			vs.desktopName = curDesktop
			vs.statMu.Unlock()
			if vs.onDesktopChange != nil {
				vs.onDesktopChange(curDesktop, true)
			}
			if capInst != nil {
				capInst.Close()
				capInst = nil
			}
			capInst = openCapturer()
			vs.ForceKeyframe()
			if vs.onDesktopChange != nil {
				vs.onDesktopChange(curDesktop, false)
			}
		}
	}

	for ctx.Err() == nil {
		if vs.followDesktop && time.Since(lastDesktopCheck) >= 500*time.Millisecond {
			lastDesktopCheck = time.Now()
			rebindDesktop(false)
		}
		if capInst == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
			}
			rebindDesktop(true)
			continue
		}

		fps := int(vs.capTargetFPS.Load())
		if fps < 5 {
			fps = 5
		}
		minInterval := time.Second / time.Duration(fps)

		vs.ctrlMu.Lock()
		forceKey := vs.forceKey
		vs.forceKey = false
		vs.ctrlMu.Unlock()

		// Idle keep-alive: emit 1 tiny P-frame every 1s while screen is completely static
		// so the receiver decoder never freezes and jitter buffer stays < 40 ms.
		keepAlive := hasCapturedOnce && !forceKey && time.Since(lastGrab) >= time.Second
		// Right after the picture stops changing, re-send it a few times so the encoder can sharpen
		// text it had to compress hard while things were moving.
		refine := hasCapturedOnce && !forceKey && refineLeft > 0 && time.Since(lastGrab) >= refineInterval
		forceGrab := forceKey || keepAlive || refine

		if !forceGrab {
			if wait := minInterval - time.Since(lastGrab); wait > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		}

		// B3: Poll cursor position/shape separately on Default desktop (keep baked cursor on Winlogon/secure desktop)
		separateCursor := vs.onCursorPos != nil && curDesktop == "Default"
		if vs.onCursorPos != nil {
			posChg, cx, cy, shpChg, sh := cursorTracker.Poll()
			if shpChg && vs.onCursorShape != nil {
				vs.onCursorShape(sh)
			}
			if posChg {
				vs.onCursorPos(cx, cy)
			}
		}

		grabTimeout := 12
		if fps >= 45 {
			grabTimeout = 4
		}
		t0 := time.Now()
		bgra, w, h, changed, err := capInst.Grab(grabTimeout, !separateCursor, forceGrab)
		capDur := time.Since(t0)
		if err != nil {
			consecErrors++
			if forceKey {
				vs.ForceKeyframe() // nothing was captured: keep the request pending
			}
			vs.logger.Debug("capture grab error (retrying)", "err", err, "consec", consecErrors)
			if vs.followDesktop && consecErrors >= 2 {
				consecErrors = 0
				rebindDesktop(true)
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		consecErrors = 0
		if !changed || bgra == nil || w <= 0 || h <= 0 {
			if forceKey {
				vs.ForceKeyframe()
			}
			continue
		}
		hasCapturedOnce = true
		if forceKey || capInst.ScreenChanged() {
			refineLeft = refineFrames
		} else if refine {
			refineLeft--
		}
		capturedAt := time.Now()
		lastGrab = capturedAt

		vs.statMu.Lock()
		vs.capBackend = capInst.Backend()
		vs.capCount++
		vs.capSumUs += capDur.Microseconds()
		vs.statMu.Unlock()

		// Latest-frame-wins: overwrite unconsumed frame instead of queueing!
		need := w * h * 4
		vs.slotMu.Lock()
		if vs.slotReady {
			vs.statMu.Lock()
			vs.dropCount++
			vs.statMu.Unlock()
		}
		if cap(vs.slotBuf) < need {
			vs.slotBuf = make([]byte, need)
		}
		vs.slotBuf = vs.slotBuf[:need]
		copy(vs.slotBuf, bgra[:need])
		vs.slotW = w
		vs.slotH = h
		vs.slotCapturedAt = capturedAt
		if forceKey {
			vs.slotForceKey = true
		}
		vs.slotReady = true
		vs.slotMu.Unlock()

		select {
		case vs.wakeCh <- struct{}{}:
		default:
		}
	}
}

const (
	refineFrames   = 10
	refineInterval = 80 * time.Millisecond
)

type adaptState struct {
	appliedBitrate int
	lowBweSec      int
	highBweSec     int
	lastBitrateSet time.Time
	ladderIdx      int
	overBudgetS    int
	underBudgetS   int
	tickCount      int
	lastLoggedTWCC uint64
}

func clampAutoTargetBitrate(estBps, maxBitrateBPS int) int {
	targetBps := int(float64(estBps) * 0.85)
	if targetBps > maxBitrateBPS {
		targetBps = maxBitrateBPS
	}
	if targetBps < 300_000 {
		targetBps = 300_000
	}
	return targetBps
}

func (vs *VideoStreamer) stepAdaptation(st *adaptState, enc encode.Encoder, avgConv, avgEnc float64, encC, drops int, now time.Time) (preset VideoPreset, userQuality string, estBps int) {
	vs.ctrlMu.Lock()
	preset = vs.preset
	userQuality = vs.userQuality
	baseIdx := vs.baseLadderIdx
	vs.ctrlMu.Unlock()

	isAuto := userQuality == "auto"
	estBps = int(vs.estBitrateBPS.Load())

	if !isAuto {
		// Manual preset: resolution, FPS, and bitrate stay strictly fixed to the chosen preset.
		// If the encoder falls behind, latest-frame-wins naturally drops unconsumed frames without changing resolution.
		st.ladderIdx = baseIdx
		st.overBudgetS = 0
		st.underBudgetS = 0
		st.lowBweSec = 0
		st.highBweSec = 0
		vs.capTargetFPS.Store(int32(preset.FPS))
		if st.appliedBitrate != preset.BitrateBPS {
			if enc != nil {
				if err := enc.SetBitrate(preset.BitrateBPS); err == nil {
					st.appliedBitrate = preset.BitrateBPS
					st.lastBitrateSet = now
				}
			} else {
				st.appliedBitrate = preset.BitrateBPS
				st.lastBitrateSet = now
			}
		}
	} else {
		if st.ladderIdx < baseIdx {
			st.ladderIdx = baseIdx
		}
		if st.ladderIdx >= len(resLadder) {
			st.ladderIdx = len(resLadder) - 1
		}

		targetBps := preset.BitrateBPS
		if estBps > 0 {
			targetBps = clampAutoTargetBitrate(estBps, preset.BitrateBPS)
		}

		// 1. Adaptive resolution & capture FPS throttling when encoder cannot keep up
		budgetMs := 1000.0 / float64(preset.FPS)
		// Good bandwidth must not undo a step-down made because the encoder is too slow.
		cpuHeadroom := encC < 3 || (avgEnc+avgConv < budgetMs*0.55 && drops == 0)
		steppedUp := false
		if encC >= 3 {
			if avgEnc+avgConv > budgetMs || drops >= 3 {
				st.overBudgetS++
				st.underBudgetS = 0
				if st.overBudgetS >= 2 {
					st.overBudgetS = 0
					if st.ladderIdx < len(resLadder)-1 {
						st.ladderIdx++
						vs.logger.Info("auto-stepping down resolution due to encode load",
							"encMs", avgEnc, "convMs", avgConv, "drops", drops, "target", resLadder[st.ladderIdx])
					} else {
						cur := int(vs.capTargetFPS.Load())
						if cur > 15 {
							vs.capTargetFPS.Store(int32(cur - 5))
						}
					}
				}
			} else if avgEnc+avgConv < budgetMs*0.55 && drops == 0 && (estBps == 0 || targetBps > 1_200_000) {
				st.underBudgetS++
				st.overBudgetS = 0
				if st.underBudgetS >= 3 {
					st.underBudgetS = 0
					if int(vs.capTargetFPS.Load()) < preset.FPS {
						vs.capTargetFPS.Store(int32(preset.FPS))
					} else if st.ladderIdx > baseIdx {
						st.ladderIdx--
						steppedUp = true
						vs.logger.Info("auto-stepping up resolution (encode headroom available)",
							"encMs", avgEnc, "target", resLadder[st.ladderIdx])
					}
				}
			} else {
				st.overBudgetS = 0
				st.underBudgetS = 0
			}
		}

		// 2. Adaptive bitrate (TWCC+GCC) + FPS + resolution degradation/recovery ladder (Auto mode only)
		if estBps > 0 {
			diff := targetBps - st.appliedBitrate
			if diff < 0 {
				diff = -diff
			}
			cooldown := 500 * time.Millisecond
			if vs.statsInterval > 0 && vs.statsInterval/2 < cooldown {
				cooldown = vs.statsInterval / 2
			}
			if st.appliedBitrate == 0 || (now.Sub(st.lastBitrateSet) >= cooldown && diff*10 >= st.appliedBitrate) {
				if enc != nil {
					if err := enc.SetBitrate(targetBps); err == nil {
						st.appliedBitrate = targetBps
						st.lastBitrateSet = now
					}
				} else {
					st.appliedBitrate = targetBps
					st.lastBitrateSet = now
				}
			}
			if targetBps < 700_000 {
				st.lowBweSec++
				st.highBweSec = 0
				if st.lowBweSec >= 2 {
					cur := int(vs.capTargetFPS.Load())
					if cur > 15 {
						nextFPS := cur / 2
						if nextFPS < 15 {
							nextFPS = 15
						}
						vs.capTargetFPS.Store(int32(nextFPS))
					}
					if targetBps < 450_000 && st.ladderIdx < len(resLadder)-1 {
						st.ladderIdx++
					}
				}
			} else if targetBps > 1_200_000 {
				st.highBweSec++
				st.lowBweSec = 0
				stepTicks := 2
				if targetBps >= preset.BitrateBPS*3/4 {
					stepTicks = 1
				}
				if !cpuHeadroom {
					st.highBweSec = 0
				} else if st.highBweSec >= stepTicks {
					st.highBweSec = 0
					if int(vs.capTargetFPS.Load()) < preset.FPS {
						vs.capTargetFPS.Store(int32(preset.FPS))
					}
					if st.ladderIdx > baseIdx && !steppedUp {
						st.ladderIdx--
					}
				}
			} else {
				st.lowBweSec = 0
				st.highBweSec = 0
			}
		}
	}

	vs.curLadderIdx.Store(int32(st.ladderIdx))
	vs.curAppliedBitrate.Store(int64(st.appliedBitrate))

	st.tickCount++
	if st.tickCount%5 == 0 {
		curTWCC := vs.twccTotal.Load()
		twccDelta := curTWCC - st.lastLoggedTWCC
		st.lastLoggedTWCC = curTWCC
		vs.logger.Info("video streamer 5s stats",
			"estBps", estBps,
			"appliedBitrate", st.appliedBitrate,
			"preset", userQuality+":"+preset.Name,
			"ladderIdx", st.ladderIdx,
			"capTargetFPS", int(vs.capTargetFPS.Load()),
			"twccFeedbacks", twccDelta,
		)
	}
	return preset, userQuality, estBps
}

func (vs *VideoStreamer) encodeLoop(ctx context.Context) {
	var (
		enc         encode.Encoder
		encName     = "none"
		encW, encH  int
		pool        encode.I420Pool
		workBGRA    []byte
		ptsBase     = time.Now()
		prevCapTime time.Time
		adapt       adaptState
	)
	vs.ctrlMu.Lock()
	adapt.ladderIdx = vs.baseLadderIdx
	adapt.appliedBitrate = vs.preset.BitrateBPS
	vs.ctrlMu.Unlock()

	defer func() {
		if enc != nil {
			_ = enc.Close()
		}
	}()

	interval := vs.statsInterval
	if interval <= 0 {
		interval = time.Second
	}
	statsTicker := time.NewTicker(interval)
	defer statsTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case now := <-statsTicker.C:
			vs.statMu.Lock()
			capBackend := vs.capBackend
			deskName := vs.desktopName
			capC := vs.capCount
			capUs := vs.capSumUs
			encC := vs.encCount
			convUs := vs.convSumUs
			encUs := vs.encSumUs
			wrUs := vs.writeSumUs
			bSum := vs.bytesSum
			drops := vs.dropCount
			vs.capCount, vs.capSumUs = 0, 0
			vs.encCount, vs.convSumUs, vs.encSumUs, vs.writeSumUs, vs.bytesSum = 0, 0, 0, 0, 0
			vs.dropCount = 0
			vs.statMu.Unlock()

			avgCap := 0.0
			if capC > 0 {
				avgCap = float64(capUs) / float64(capC) / 1000.0
			}
			avgConv, avgEnc, avgWrite := 0.0, 0.0, 0.0
			avgBytes := 0
			if encC > 0 {
				avgConv = float64(convUs) / float64(encC) / 1000.0
				avgEnc = float64(encUs) / float64(encC) / 1000.0
				avgWrite = float64(wrUs) / float64(encC) / 1000.0
				avgBytes = int(bSum / int64(encC))
			}

			preset, userQuality, estBps := vs.stepAdaptation(&adapt, enc, avgConv, avgEnc, encC, drops, now)

			if vs.onStats != nil {
				vs.onStats(HostPipelineStats{
					CapMs:              round1(avgCap),
					ConvMs:             round1(avgConv),
					EncMs:              round1(avgEnc),
					WriteMs:            round1(avgWrite),
					AvgBytes:           avgBytes,
					CapFPS:             capC,
					EncFPS:             encC,
					Dropped:            drops,
					Backend:            capBackend,
					Encoder:            encName,
					EncReason:          vs.encChoice.Reason,
					Width:              encW,
					Height:             encH,
					Desktop:            deskName,
					EstBitrateKbps:     estBps / 1000,
					AppliedBitrateKbps: adapt.appliedBitrate / 1000,
					Preset:             userQuality + ":" + preset.Name,
					LadderIdx:          adapt.ladderIdx,
					CapTargetFPS:       int(vs.capTargetFPS.Load()),
				})
			}

		case <-vs.wakeCh:
			// Swap latest frame out of single slot immediately
			vs.slotMu.Lock()
			if !vs.slotReady {
				vs.slotMu.Unlock()
				continue
			}
			srcW, srcH := vs.slotW, vs.slotH
			capturedAt := vs.slotCapturedAt
			forceKey := vs.slotForceKey
			vs.slotForceKey = false
			vs.slotReady = false
			// Zero-copy pointer swap between slotBuf and workBGRA
			workBGRA, vs.slotBuf = vs.slotBuf, workBGRA
			vs.slotMu.Unlock()

			vs.ctrlMu.Lock()
			preset := vs.preset
			userQuality := vs.userQuality
			baseIdx := vs.baseLadderIdx
			reconfig := vs.presetChanged
			vs.presetChanged = false
			markerOn := vs.markerActive
			markerTS := vs.markerTS
			vs.ctrlMu.Unlock()

			if userQuality != "auto" {
				adapt.ladderIdx = baseIdx
			} else if adapt.ladderIdx < baseIdx {
				adapt.ladderIdx = baseIdx
			}
			if adapt.ladderIdx >= len(resLadder) {
				adapt.ladderIdx = len(resLadder) - 1
			}
			vs.curLadderIdx.Store(int32(adapt.ladderIdx))

			maxW := min(preset.MaxW, resLadder[adapt.ladderIdx][0])
			maxH := min(preset.MaxH, resLadder[adapt.ladderIdx][1])
			dstW, dstH := encode.TargetSize(srcW, srcH, maxW, maxH)

			if enc == nil || encW != dstW || encH != dstH || reconfig {
				initBps := preset.BitrateBPS
				if userQuality == "auto" {
					if eb := int(vs.estBitrateBPS.Load()); eb > 0 {
						initBps = clampAutoTargetBitrate(eb, preset.BitrateBPS)
					}
				}
				if enc != nil {
					_ = enc.Close()
					enc = nil
				}
				factory := vs.encoderFactory
				if factory == nil {
					factory = encode.NewBestEncoderWithCache
				}
				newEnc, choice, err := factory(encode.Config{
					Width:      dstW,
					Height:     dstH,
					FPS:        preset.FPS,
					BitrateBPS: initBps,
				}, vs.encChoice)
				if err != nil {
					vs.logger.Error("video encoder init failed", "err", err)
					time.Sleep(300 * time.Millisecond)
					continue
				}
				if vs.encChoice.Preferred == "" && choice.Preferred != "" {
					vs.encChoice = choice
					if vs.onEncoderChoice != nil {
						vs.onEncoderChoice(choice)
					}
				} else if choice.Reason != "" {
					vs.encChoice = choice
				}
				enc = newEnc
				encName = enc.Name()
				encW, encH = dstW, dstH
				adapt.appliedBitrate = initBps
				adapt.lastBitrateSet = time.Now()
				vs.curAppliedBitrate.Store(int64(initBps))
				vs.logger.Info("video encoder ready", "encoder", encName, "reason", vs.encChoice.Reason,
					"mode", userQuality, "src", [2]int{srcW, srcH}, "dst", [2]int{dstW, dstH}, "fps", preset.FPS, "bitrate", initBps)
			}

			if forceKey {
				enc.ForceKeyframe()
			}

			// 1. Convert BGRA -> I420 (+ optional scale)
			tConv := time.Now()
			i420 := pool.Get(dstW, dstH)
			if err := encode.BGRAtoI420(workBGRA, srcW, srcH, i420, dstW, dstH); err != nil {
				pool.Put(i420)
				continue
			}
			if markerOn {
				capture.DrawLatencyMarkerI420(i420, dstW, dstH, markerTS)
			}
			convDur := time.Since(tConv)

			// 2. Encode H.264
			tEnc := time.Now()
			ptsMs := capturedAt.Sub(ptsBase).Milliseconds()
			annexB, isKey, err := enc.Encode(i420, ptsMs)
			encDur := time.Since(tEnc)
			pool.Put(i420)
			if err != nil {
				vs.logger.Debug("encode error", "err", err)
				continue
			}
			if len(annexB) == 0 {
				continue
			}

			// 3. True wall-clock sample Duration (NO upper clamp) so RTP timestamps stay
			// locked to wall clock across sparse/idle frames and never inflate receiver jitter buffer.
			sampleDur := ComputeSampleDuration(prevCapTime, capturedAt, preset.FPS)
			prevCapTime = capturedAt

			tWrite := time.Now()
			if vs.onFrame != nil {
				vs.onFrame(capturedAt, isKey, annexB)
			} else if vs.Track != nil {
				if err := WriteVideoSample(vs.Track, annexB, sampleDur); err != nil {
					vs.logger.Debug("write video sample failed", "err", err)
				}
			}
			writeDur := time.Since(tWrite)

			vs.statMu.Lock()
			vs.encCount++
			vs.convSumUs += convDur.Microseconds()
			vs.encSumUs += encDur.Microseconds()
			vs.writeSumUs += writeDur.Microseconds()
			vs.bytesSum += int64(len(annexB))
			vs.statMu.Unlock()
		}
	}
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10.0
}
