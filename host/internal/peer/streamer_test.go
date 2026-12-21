package peer

import (
	"context"
	"sync"
	"testing"
	"time"

	"miniremote/host/internal/encode"
)

type mockEncoder struct {
	mu       sync.Mutex
	w, h     int
	fps      int
	bitrates []int
}

func (m *mockEncoder) Name() string { return "mock-h264" }
func (m *mockEncoder) Encode(i420 []byte, ptsMs int64) ([]byte, bool, error) {
	return []byte{0, 0, 0, 1, 0x41, 0x01}, false, nil
}
func (m *mockEncoder) ForceKeyframe() {}
func (m *mockEncoder) SetBitrate(bps int) error {
	m.mu.Lock()
	m.bitrates = append(m.bitrates, bps)
	m.mu.Unlock()
	return nil
}
func (m *mockEncoder) Close() error { return nil }

func pushFakeFrame(vs *VideoStreamer, w, h int) {
	need := w * h * 4
	vs.slotMu.Lock()
	if cap(vs.slotBuf) < need {
		vs.slotBuf = make([]byte, need)
	}
	vs.slotBuf = vs.slotBuf[:need]
	vs.slotW = w
	vs.slotH = h
	vs.slotCapturedAt = time.Now()
	vs.slotReady = true
	vs.slotMu.Unlock()
	select {
	case vs.wakeCh <- struct{}{}:
	default:
	}
}

func TestManualPresetIgnoresLowBWE(t *testing.T) {
	statsCh := make(chan HostPipelineStats, 64)
	vs, err := NewVideoStreamer(encode.EncoderChoice{}, nil, func(st HostPipelineStats) {
		select {
		case statsCh <- st:
		default:
		}
	}, nil)
	if err != nil {
		t.Fatalf("NewVideoStreamer: %v", err)
	}
	vs.statsInterval = 20 * time.Millisecond

	var mu sync.Mutex
	var opened []*mockEncoder
	vs.encoderFactory = func(cfg encode.Config, ch encode.EncoderChoice) (encode.Encoder, encode.EncoderChoice, error) {
		m := &mockEncoder{w: cfg.Width, h: cfg.Height, fps: cfg.FPS, bitrates: []int{cfg.BitrateBPS}}
		mu.Lock()
		opened = append(opened, m)
		mu.Unlock()
		return m, encode.EncoderChoice{Preferred: "mock", Reason: "test"}, nil
	}

	// Manual preset: Sharp 1080p30 @ 4 Mbps
	vs.SetQualityPreset("sharp")
	// Fake severe BWE drop to 300 kbps BEFORE and DURING streaming
	vs.SetEstimatedBitrate(300_000)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vs.wg.Add(1)
	go func() {
		defer vs.wg.Done()
		vs.encodeLoop(ctx)
	}()

	// Push 1920x1080 frames across 8 stats ticks while BWE stays at 300 kbps
	for i := 0; i < 8; i++ {
		pushFakeFrame(vs, 1920, 1080)
		time.Sleep(25 * time.Millisecond)
	}

	cancel()
	vs.wg.Wait()

	// Drain stats and verify resolution, FPS, and bitrate NEVER degraded from 1080p30 / 4 Mbps
	var gotStats []HostPipelineStats
	for {
		select {
		case st := <-statsCh:
			gotStats = append(gotStats, st)
		default:
			goto doneDrain
		}
	}
doneDrain:
	if len(gotStats) < 4 {
		t.Fatalf("expected >=4 stats ticks, got %d", len(gotStats))
	}
	for i, st := range gotStats {
		if st.Width != 1920 || st.Height != 1080 {
			t.Fatalf("tick %d: manual sharp resolution changed to %dx%d, want 1920x1080", i, st.Width, st.Height)
		}
		if st.CapTargetFPS != PresetSharp1080p.FPS {
			t.Fatalf("tick %d: manual sharp capTargetFPS changed to %d, want %d", i, st.CapTargetFPS, PresetSharp1080p.FPS)
		}
		if st.AppliedBitrateKbps != PresetSharp1080p.BitrateBPS/1000 {
			t.Fatalf("tick %d: manual sharp appliedBitrate changed to %d kbps, want %d kbps", i, st.AppliedBitrateKbps, PresetSharp1080p.BitrateBPS/1000)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, m := range opened {
		for _, b := range m.bitrates {
			if b != PresetSharp1080p.BitrateBPS {
				t.Fatalf("manual sharp called SetBitrate(%d), want fixed %d", b, PresetSharp1080p.BitrateBPS)
			}
		}
	}
}

func TestAutoPresetDegradesAndRecoversWithin10Ticks(t *testing.T) {
	statsCh := make(chan HostPipelineStats, 128)
	vs, err := NewVideoStreamer(encode.EncoderChoice{}, nil, func(st HostPipelineStats) {
		select {
		case statsCh <- st:
		default:
		}
	}, nil)
	if err != nil {
		t.Fatalf("NewVideoStreamer: %v", err)
	}
	vs.statsInterval = 25 * time.Millisecond

	vs.encoderFactory = func(cfg encode.Config, ch encode.EncoderChoice) (encode.Encoder, encode.EncoderChoice, error) {
		return &mockEncoder{w: cfg.Width, h: cfg.Height, fps: cfg.FPS, bitrates: []int{cfg.BitrateBPS}},
			encode.EncoderChoice{Preferred: "mock", Reason: "test"}, nil
	}

	// Auto mode (default ceiling 1080p30 @ 4 Mbps)
	vs.SetQualityPreset("auto")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vs.wg.Add(1)
	go func() {
		defer vs.wg.Done()
		vs.encodeLoop(ctx)
	}()

	// Initial frame at 1920x1080
	pushFakeFrame(vs, 1920, 1080)
	time.Sleep(35 * time.Millisecond)

	// Phase 1: BWE drops to 300 kbps -> must step down resolution & FPS
	vs.SetEstimatedBitrate(300_000)
	degraded := false
	for i := 0; i < 10; i++ {
		pushFakeFrame(vs, 1920, 1080)
		select {
		case st := <-statsCh:
			if st.Width > 0 && st.Width < 1920 && st.CapTargetFPS < PresetSharp1080p.FPS {
				degraded = true
			}
		case <-time.After(200 * time.Millisecond):
			t.Fatal("timeout waiting for degrade stats tick")
		}
	}
	if !degraded {
		t.Fatal("expected Auto preset to step down resolution and FPS under 300 kbps BWE")
	}

	// Drain any queued stats ticks before starting recovery timer
	for len(statsCh) > 0 {
		<-statsCh
	}

	// Phase 2: BWE jumps to 20 Mbps -> must recover back to 1920x1080@30fps within <= 10 stats ticks
	vs.SetEstimatedBitrate(20_000_000)
	recoveredAtTick := -1
	for tick := 1; tick <= 10; tick++ {
		pushFakeFrame(vs, 1920, 1080)
		select {
		case st := <-statsCh:
			if st.Width == 1920 && st.Height == 1080 &&
				st.CapTargetFPS == PresetSharp1080p.FPS &&
				st.AppliedBitrateKbps == PresetSharp1080p.BitrateBPS/1000 &&
				st.LadderIdx == 0 {
				recoveredAtTick = tick
			}
		case <-time.After(200 * time.Millisecond):
			t.Fatal("timeout waiting for recovery stats tick")
		}
		if recoveredAtTick > 0 {
			break
		}
	}
	cancel()
	vs.wg.Wait()

	if recoveredAtTick <= 0 {
		t.Fatalf("Auto preset failed to recover to ceiling (1920x1080, 30fps, 4000kbps, ladderIdx=0) within 10 stats ticks")
	}
	t.Logf("Auto preset recovered to ceiling in %d stats ticks (<= 10)", recoveredAtTick)
}

func TestSparseFrameRTPTimestampDuration(t *testing.T) {
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	// First frame uses targetFPS interval
	d0 := ComputeSampleDuration(time.Time{}, base, 60)
	if d0 != time.Second/60 {
		t.Fatalf("first frame duration = %v, want %v", d0, time.Second/60)
	}

	// Simulate sparse sequence: 1 fps (1s), 0.2 fps (5s), active burst (16ms), sub-ms (0.2ms)
	t1 := base.Add(1 * time.Second)
	d1 := ComputeSampleDuration(base, t1, 60)
	if d1 != 1*time.Second {
		t.Fatalf("1 fps gap duration = %v, want 1s (no upper clamp)", d1)
	}

	t2 := t1.Add(5 * time.Second)
	d2 := ComputeSampleDuration(t1, t2, 60)
	if d2 != 5*time.Second {
		t.Fatalf("5s idle gap duration = %v, want 5s (no upper clamp)", d2)
	}

	t3 := t2.Add(16 * time.Millisecond)
	d3 := ComputeSampleDuration(t2, t3, 60)
	if d3 != 16*time.Millisecond {
		t.Fatalf("60fps frame duration = %v, want 16ms", d3)
	}

	// Floor check: sub-ms clamped to 1ms so RTP timestamp stays strictly monotonic
	t4 := t3.Add(200 * time.Microsecond)
	d4 := ComputeSampleDuration(t3, t4, 60)
	if d4 != time.Millisecond {
		t.Fatalf("sub-ms floor duration = %v, want 1ms", d4)
	}

	// Cumulative RTP timestamp advance matches wall-clock delta across sparse gaps
	totalRTP := d1 + d2 + d3
	wantWall := t3.Sub(base)
	if totalRTP != wantWall {
		t.Fatalf("cumulative RTP duration %v != wall clock %v", totalRTP, wantWall)
	}
}
