package peer

import (
	"testing"
	"time"
)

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
