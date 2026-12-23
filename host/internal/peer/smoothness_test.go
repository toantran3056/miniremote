//go:build windows

package peer

import (
	"sync"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"miniremote/host/internal/encode"
)

type captureTrackContext struct {
	webrtc.TrackLocalContext
	stamps *[]uint32
}

func (c captureTrackContext) ID() string { return "t" }
func (c captureTrackContext) CodecParameters() []webrtc.RTPCodecParameters {
	return []webrtc.RTPCodecParameters{{RTPCodecCapability: H264CodecCapability, PayloadType: 102}}
}
func (c captureTrackContext) HeaderExtensions() []webrtc.RTPHeaderExtensionParameter { return nil }
func (c captureTrackContext) SSRCRetransmission() webrtc.SSRC                        { return 0 }
func (c captureTrackContext) SSRCForwardErrorCorrection() webrtc.SSRC                { return 0 }
func (c captureTrackContext) SSRC() webrtc.SSRC                                      { return 1 }
func (c captureTrackContext) WriteStream() webrtc.TrackLocalWriter                   { return c }
func (c captureTrackContext) Write(b []byte) (int, error)                            { return len(b), nil }
func (c captureTrackContext) WriteRTP(h *rtp.Header, p []byte) (int, error) {
	*c.stamps = append(*c.stamps, h.Timestamp)
	return len(p), nil
}

// The RTP gap in front of each frame must equal the time since the previous capture.
func TestVideoTimestampsFollowCaptureTime(t *testing.T) {
	track, err := webrtc.NewTrackLocalStaticSample(H264CodecCapability, "video", "t")
	if err != nil {
		t.Fatal(err)
	}
	var stamps []uint32
	if _, err := track.Bind(captureTrackContext{stamps: &stamps}); err != nil {
		t.Fatal(err)
	}
	gaps := []time.Duration{16 * time.Millisecond, time.Second, 700 * time.Millisecond, 16 * time.Millisecond, 130 * time.Millisecond}
	for _, g := range gaps {
		if err := WriteVideoSample(track, []byte{0, 0, 0, 1, 0x41, 1, 2, 3}, g); err != nil {
			t.Fatal(err)
		}
	}
	if len(stamps) != len(gaps) {
		t.Fatalf("got %d packets, want %d", len(stamps), len(gaps))
	}
	for i := 1; i < len(gaps); i++ {
		got := int(stamps[i] - stamps[i-1])
		want := int(gaps[i].Milliseconds() * 90)
		if got < want-2 || got > want+2 {
			t.Errorf("frame %d: RTP gap = %d ticks, want %d", i, got, want)
		}
	}
}

func TestPacerSendsLargeFrameQuickly(t *testing.T) {
	p := newAdaptivePacer(300_000)
	defer p.Close()
	p.SetMinBitrate(2_500_000) // manual 720p preset
	var mu sync.Mutex
	var last time.Time
	sent := 0
	p.AddStream(1, interceptor.RTPWriterFunc(func(_ *rtp.Header, b []byte, _ interceptor.Attributes) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		sent++
		last = time.Now()
		return len(b) + 12, nil
	}))
	const n = 100 // ~119 KB
	t0 := time.Now()
	for i := range n {
		if _, err := p.Write(&rtp.Header{SSRC: 1, SequenceNumber: uint16(i)}, make([]byte, 1188), nil); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	t.Logf("sent %d/%d, last packet after %v", sent, n, last.Sub(t0))
	if sent != n || p.DroppedCount() != 0 {
		t.Fatalf("sent=%d dropped=%d, want all %d packets sent", sent, p.DroppedCount(), n)
	}
	if got, limit := p.sendRate(10<<20), 2_500_000*pacerMaxBurst; got != limit {
		t.Fatalf("burst rate = %d, want cap %d", got, limit)
	}
}

func TestAutoLowersResolutionOnSlowEncoderDespiteGoodNetwork(t *testing.T) {
	vs, err := NewVideoStreamer(encode.EncoderChoice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	vs.SetQualityPreset("auto:sharp")
	vs.SetEstimatedBitrate(8_000_000)
	st := &adaptState{appliedBitrate: 4_000_000}
	now := time.Now()
	var seq []int
	cost := []float64{45, 34, 20, 12} // ms per frame at each resolution; budget is 33 ms
	for i := range 20 {
		vs.stepAdaptation(st, &mockEncoder{}, 3, cost[st.ladderIdx], 20, 0, now.Add(time.Duration(i)*time.Second))
		seq = append(seq, st.ladderIdx)
	}
	t.Logf("ladder: %v", seq)
	for _, idx := range seq[8:] {
		if idx != 2 {
			t.Fatalf("resolution must settle at 720p and not flap, got %v", seq)
		}
	}
}
