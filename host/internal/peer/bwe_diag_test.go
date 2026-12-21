package peer

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"miniremote/host/internal/config"
)

func TestBWEDiag_SDPTWCCAndFeedbackArrival(t *testing.T) {
	cfg := config.DefaultConfig()
	// Host API (same as production, plus loopback for in-process test)
	hostAPI := NewAPIWithConfig(APIOptions{
		Config:       cfg,
		RegisterH264: true,
	})

	// Browser-like Controller API with default interceptors (includes TWCC feedback sender)
	ctrlME := &webrtc.MediaEngine{}
	if err := ctrlME.RegisterDefaultCodecs(); err != nil {
		t.Fatalf("ctrl register codecs: %v", err)
	}
	ctrlIR := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(ctrlME, ctrlIR); err != nil {
		t.Fatalf("ctrl register interceptors: %v", err)
	}
	var ctrlSE webrtc.SettingEngine
	ctrlSE.SetIncludeLoopbackCandidate(true)
	ctrlAPI := webrtc.NewAPI(
		webrtc.WithMediaEngine(ctrlME),
		webrtc.WithInterceptorRegistry(ctrlIR),
		webrtc.WithSettingEngine(ctrlSE),
	)

	ctrlPC, err := ctrlAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("ctrl pc: %v", err)
	}
	defer ctrlPC.Close()

	if _, err := ctrlPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatalf("add transceiver: %v", err)
	}

	var rtpRecv atomic.Int64
	ctrlPC.OnTrack(func(tr *webrtc.TrackRemote, rcv *webrtc.RTPReceiver) {
		t.Logf("ctrlPC OnTrack: codec=%s payloadType=%d", tr.Codec().MimeType, tr.PayloadType())
		go func() {
			for {
				pkt, _, rErr := tr.ReadRTP()
				if rErr != nil {
					return
				}
				c := rtpRecv.Add(1)
				if c <= 5 || c%30 == 0 {
					t.Logf("[ctrlPC RTP #%d] seq=%d ts=%d extIDs=%v", c, pkt.SequenceNumber, pkt.Timestamp, pkt.GetExtensionIDs())
				}
			}
		}()
	})

	var bweUpdates atomic.Int64
	var lastBWE atomic.Int64
	var twccCount atomic.Int64

	var hostSess *Session
	hostSess, err = NewSession(
		hostAPI,
		cfg,
		"bwe-diag-1",
		"ctrl-pub",
		nil,
		Callbacks{
			SendAnswer: func(_ string, sdp string) error {
				t.Logf("=== HOST SDP ANSWER ===\n%s", sdp)
				if !strings.Contains(sdp, "draft-holmer-rmcat-transport-wide-cc-extensions-01") {
					t.Errorf("Host SDP answer missing transport-wide-cc extmap!")
				}
				if !strings.Contains(sdp, "transport-cc") {
					t.Errorf("Host SDP answer missing rtcp-fb transport-cc!")
				}
				return ctrlPC.SetRemoteDescription(webrtc.SessionDescription{
					Type: webrtc.SDPTypeAnswer,
					SDP:  sdp,
				})
			},
			SendCandidate: func(_ string, cand webrtc.ICECandidateInit) error {
				return ctrlPC.AddICECandidate(cand)
			},
			OnBitrateEstimate: func(bps int) {
				bweUpdates.Add(1)
				lastBWE.Store(int64(bps))
				t.Logf("[BWE callback] bps=%d", bps)
			},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("new host session: %v", err)
	}
	defer hostSess.Close()

	track, err := webrtc.NewTrackLocalStaticSample(H264CodecCapability, "video", "miniremote")
	if err != nil {
		t.Fatalf("new track: %v", err)
	}
	sender, err := hostSess.pc.AddTrack(track)
	if err != nil {
		t.Fatalf("add track: %v", err)
	}

	go func() {
		buf := make([]byte, 1500)
		for {
			n, _, err := sender.Read(buf)
			if err != nil {
				return
			}
			pkts, err := rtcp.Unmarshal(buf[:n])
			if err != nil {
				continue
			}
			for _, p := range pkts {
				if tw, ok := p.(*rtcp.TransportLayerCC); ok {
					c := twccCount.Add(1)
					if c <= 3 {
						t.Logf("[RTCP TWCC #%d] baseSeq=%d count=%d refTime=%d", c, tw.BaseSequenceNumber, tw.PacketStatusCount, tw.ReferenceTime)
					}
				}
			}
		}
	}()

	ctrlPC.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		_ = hostSess.AddICECandidate(c.ToJSON())
	})

	ctlDC, err := ctrlPC.CreateDataChannel("ctl", nil)
	if err != nil {
		t.Fatalf("create ctl: %v", err)
	}
	ctlOpen := make(chan struct{})
	ctlDC.OnOpen(func() { close(ctlOpen) })

	offer, err := ctrlPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	if err := ctrlPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local offer: %v", err)
	}
	if err := hostSess.HandleOffer(offer.SDP); err != nil {
		t.Fatalf("handle offer: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	select {
	case <-ctlOpen:
	case <-ctx.Done():
		t.Fatal("timeout waiting for ctl open")
	}

	// Send fake H.264 Annex-B IDR + P frames at 30fps for 2 seconds
	idr := append([]byte{0, 0, 0, 1, 0x65}, make([]byte, 12000)...)
	pframe := append([]byte{0, 0, 0, 1, 0x41}, make([]byte, 3000)...)
	for i := 0; i < 60; i++ {
		data := pframe
		if i%30 == 0 {
			data = idr
		}
		if wErr := track.WriteSample(media.Sample{Data: data, Duration: 33 * time.Millisecond}); wErr != nil {
			t.Logf("WriteSample[%d] err: %v", i, wErr)
		}
		time.Sleep(33 * time.Millisecond)
	}

	t.Logf("RTP received by ctrlPC: %d, TWCC feedbacks received in 2s: %d, BWE updates: %d, lastBWE: %d",
		rtpRecv.Load(), twccCount.Load(), bweUpdates.Load(), lastBWE.Load())
	if hostSess.bwe == nil {
		t.Fatalf("expected hostSess.bwe to be bound to PeerConnection")
	}
	if twccCount.Load() == 0 {
		t.Fatalf("expected >0 RTCP TWCC feedbacks, got 0")
	}
}

func TestBWEDiag_GCCLockInSimulation(t *testing.T) {
	// Directly test pion gcc.SendSideBWE behavior when:
	// Phase 1: Normal 2 Mbps stream -> brief 25ms Wi-Fi jitter / burst triggers overuse
	// Phase 2: Network is clean (0ms jitter, 0% loss) for 15 seconds, while stream sends at <=300 kbps (encoder capped or sparse screen)
	est, err := gcc.NewSendSideBWE(
		gcc.SendSideBWEInitialBitrate(2_000_000),
		gcc.SendSideBWEMinBitrate(300_000),
		gcc.SendSideBWEMaxBitrate(8_000_000),
	)
	if err != nil {
		t.Fatalf("NewSendSideBWE: %v", err)
	}
	defer est.Close()

	var curBWE atomic.Int64
	curBWE.Store(2_000_000)
	est.OnTargetBitrateChange(func(bps int) {
		curBWE.Store(int64(bps))
		t.Logf("[GCC TargetChange] bps=%d stats=%v", bps, est.GetStats())
	})

	const hdrExtID = uint8(3)
	var seq uint16
	writer := est.AddStream(&interceptor.StreamInfo{
		SSRC: 0x12345678,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{
			{ID: int(hdrExtID), URI: "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"},
		},
	}, interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
		return header.MarshalSize() + len(payload), nil
	}))

	// Wait: we want to build TWCC RTCP packets reflecting packet arrival times!
	// Even simpler: bypass pacer queuing delay and observe how pacer + feedback behaves
	// by capturing sent packets from the inner writer.
	var lastSentSeq atomic.Int32
	lastSentSeq.Store(-1)
	est2, err := gcc.NewSendSideBWE(
		gcc.SendSideBWEInitialBitrate(2_000_000),
		gcc.SendSideBWEMinBitrate(300_000),
		gcc.SendSideBWEMaxBitrate(8_000_000),
	)
	if err != nil {
		t.Fatalf("NewSendSideBWE 2: %v", err)
	}
	defer est2.Close()
	_ = writer

	var curBWE2 atomic.Int64
	curBWE2.Store(2_000_000)
	est2.OnTargetBitrateChange(func(bps int) {
		curBWE2.Store(int64(bps))
	})

	type sentPkt struct {
		seq  uint16
		sent time.Time
	}
	sentCh := make(chan sentPkt, 2000)
	w2 := est2.AddStream(&interceptor.StreamInfo{
		SSRC: 0x11223344,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{
			{ID: int(hdrExtID), URI: "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"},
		},
	}, interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
		raw := header.GetExtension(hdrExtID)
		var ext rtp.TransportCCExtension
		if err := ext.Unmarshal(raw); err == nil {
			select {
			case sentCh <- sentPkt{seq: ext.TransportSequence, sent: time.Now()}:
			default:
			}
		}
		return header.MarshalSize() + len(payload), nil
	}))

	sendRTP := func(nPkts int, pktSize int) {
		payload := make([]byte, pktSize)
		for i := 0; i < nPkts; i++ {
			hdr := &rtp.Header{
				Version:        2,
				PayloadType:    102,
				SequenceNumber: seq,
				Timestamp:      uint32(seq) * 3000,
				SSRC:           0x11223344,
			}
			extBytes, _ := (&rtp.TransportCCExtension{TransportSequence: seq}).Marshal()
			_ = hdr.SetExtension(hdrExtID, extBytes)
			seq++
			_, _ = w2.Write(hdr, payload, nil)
		}
	}

	// Drain sentCh and feed clean or jittered TWCC feedback every 50ms
	refBase := time.Now()
	prevArr := refBase
	var fbPktCount uint8
	cumDelay := time.Duration(0)
	feedFeedback := func(delayStepPerBatch time.Duration, lossEveryN int) int {
		var batch []sentPkt
		for {
			select {
			case p := <-sentCh:
				batch = append(batch, p)
			default:
				goto doneDrain
			}
		}
	doneDrain:
		if len(batch) == 0 {
			return 0
		}
		cumDelay += delayStepPerBatch
		if delayStepPerBatch == 0 && cumDelay > 0 {
			cumDelay = 0
		}
		baseSeq := batch[0].seq
		count := uint16(batch[len(batch)-1].seq - baseSeq + 1)
		bySeq := make(map[uint16]time.Time, len(batch))
		for _, p := range batch {
			bySeq[p.seq] = p.sent
		}
		firstArr := batch[0].sent.Add(10*time.Millisecond + cumDelay)
		refUnits := uint32(firstArr.Sub(refBase) / (64 * time.Millisecond))
		if refUnits == 0 {
			refUnits = 1
		}
		refTime := refBase.Add(time.Duration(refUnits) * 64 * time.Millisecond)
		prevArr = refTime

		var chunks []rtcp.PacketStatusChunk
		var deltas []*rtcp.RecvDelta
		var curSyms []uint16
		flushVec := func() {
			if len(curSyms) == 0 {
				return
			}
			for len(curSyms) < 7 {
				curSyms = append(curSyms, rtcp.TypeTCCPacketNotReceived)
			}
			chunks = append(chunks, &rtcp.StatusVectorChunk{
				Type:       rtcp.TypeTCCStatusVectorChunk,
				SymbolSize: rtcp.TypeTCCSymbolSizeTwoBit,
				SymbolList: curSyms,
			})
			curSyms = nil
		}

		for i := uint16(0); i < count; i++ {
			s := baseSeq + i
			st, ok := bySeq[s]
			if !ok || (lossEveryN > 0 && int(i)%lossEveryN == lossEveryN-1) {
				curSyms = append(curSyms, rtcp.TypeTCCPacketNotReceived)
			} else {
				arr := st.Add(10*time.Millisecond + cumDelay)
				delta := arr.Sub(prevArr)
				prevArr = arr
				units := int64(delta / (250 * time.Microsecond))
				if units < -32768 {
					units = -32768
				}
				if units > 32767 {
					units = 32767
				}
				curSyms = append(curSyms, rtcp.TypeTCCPacketReceivedLargeDelta)
				deltas = append(deltas, &rtcp.RecvDelta{
					Type:  rtcp.TypeTCCPacketReceivedLargeDelta,
					Delta: units * 250,
				})
			}
			if len(curSyms) == 7 {
				flushVec()
			}
		}
		flushVec()
		fbPktCount++

		fb := &rtcp.TransportLayerCC{
			Header:             rtcp.Header{Count: rtcp.FormatTCC, Type: rtcp.TypeTransportSpecificFeedback, Length: 0},
			SenderSSRC:         0x99887766,
			MediaSSRC:          0x11223344,
			BaseSequenceNumber: baseSeq,
			PacketStatusCount:  count,
			ReferenceTime:      refUnits,
			FbPktCount:         fbPktCount,
			PacketChunks:       chunks,
			RecvDeltas:         deltas,
		}
		if err := est2.WriteRTCP([]rtcp.Packet{fb}, nil); err != nil {
			t.Logf("WriteRTCP err: %v", err)
		}
		return len(batch)
	}

	// Phase 1: Send 1s of normal 30fps @ ~1.5 Mbps, clean LAN
	for i := 0; i < 20; i++ {
		sendRTP(3, 1200) // ~576 kbps -> 1.15 Mbps
		time.Sleep(50 * time.Millisecond)
		feedFeedback(0, 0)
	}
	t.Logf("After Phase 1 (clean): BWE=%d stats=%v", curBWE2.Load(), est2.GetStats())

	// Phase 2: Simulate brief Wi-Fi queuing / keyframe burst (delay ramps up +4ms every 50ms while rate is ~250kbps)
	for i := 0; i < 15; i++ {
		sendRTP(1, 1200) // ~192 kbps
		time.Sleep(50 * time.Millisecond)
		feedFeedback(4*time.Millisecond, 0)
	}
	t.Logf("After Phase 2 (jitter -> overuse): BWE=%d stats=%v", curBWE2.Load(), est2.GetStats())

	// Phase 3: Clean LAN again (0ms extra delay, 0% loss), encoder capped at 0.85 * BWE (as in streamer.go!)
	for sec := 1; sec <= 4; sec++ {
		for j := 0; j < 20; j++ {
			bwe := curBWE2.Load()
			pkts := 1
			if bwe > 1_000_000 {
				pkts = 4
			} else if bwe > 500_000 {
				pkts = 2
			}
			sendRTP(pkts, 1200)
			time.Sleep(50 * time.Millisecond)
			feedFeedback(0, 0)
		}
		t.Logf("Phase 3 clean LAN sec=%d: BWE=%d stats=%v", sec, curBWE2.Load(), est2.GetStats())
	}
	if curBWE2.Load() > 400_000 {
		t.Fatalf("expected raw Pion GCC to remain locked <400kbps, got %d", curBWE2.Load())
	}
	fmt.Println("DONE")
}

func TestSessionBWELANFloorAndRecovery(t *testing.T) {
	var lastNotified atomic.Int64
	s := &Session{
		cb: Callbacks{
			OnBitrateEstimate: func(bps int) {
				lastNotified.Store(int64(bps))
			},
		},
	}

	// 1. On LAN (RTT=22ms < 30ms, loss=0% < 1%), even if raw GCC drops to 300 kbps with overuse,
	// effective BWE must stay >= 1.5 Mbps!
	eff, isLAN := s.computeBWEStep(300_000, "overuse", 0.0, 22.0, true, 10)
	if !isLAN {
		t.Fatal("expected isLAN=true for RTT=22ms and loss=0%")
	}
	if eff < bweLANFloorBps {
		t.Fatalf("expected LAN floor >= %d bps, got %d", bweLANFloorBps, eff)
	}

	// 2. When congestion clears (usage=normal, loss=0%, TWCC arriving) even while raw GCC is stuck at 300 kbps,
	// supervisor ramps effective BWE back above 4 Mbps within <= 6 seconds!
	recoveredAt := -1
	for sec := 1; sec <= 6; sec++ {
		eff, _ = s.computeBWEStep(320_000, "normal", 0.0, 22.0, true, 10)
		if eff >= 4_000_000 && recoveredAt < 0 {
			recoveredAt = sec
		}
	}
	if recoveredAt < 0 {
		t.Fatalf("expected BWE supervisor to recover >= 4 Mbps within 6s, got %d", eff)
	}
	if lastNotified.Load() != int64(eff) {
		t.Fatalf("expected OnBitrateEstimate=%d, got %d", eff, lastNotified.Load())
	}

	// 3. Outside LAN (RTT=60ms), raw 300 kbps with overuse drops down to 300 kbps (not forced to 1.5 Mbps)
	effWAN, isLANWAN := s.computeBWEStep(300_000, "overuse", 0.0, 60.0, true, 10)
	if isLANWAN {
		t.Fatal("expected isLAN=false for RTT=60ms")
	}
	if effWAN != 300_000 {
		t.Fatalf("expected WAN overuse floor 300000, got %d", effWAN)
	}
}

func TestPacerManualPresetFloor4MbpsWithGCC300kbps(t *testing.T) {
	pacer := newAdaptivePacer(bweInitialBitrate)
	defer pacer.Close()

	s := &Session{
		bwe: &bweBinding{pacer: pacer},
	}

	// Manual preset "sharp" = 4 Mbps; GCC drops and sets pacer target to 300 kbps (even on WAN RTT=60ms).
	s.SetQualityHint("sharp")
	pacer.SetTargetBitrate(300_000)
	s.computeBWEStep(300_000, "overuse", 0.0, 60.0, true, 10)

	got := pacer.EffectiveBitrate()
	const wantMin = 5_000_000 // 4 Mbps * 1.25
	if got < wantMin {
		t.Fatalf("manual 4 Mbps + GCC 300 kbps: pacer EffectiveBitrate = %d, want >= %d", got, wantMin)
	}
	t.Logf("Manual 4 Mbps + GCC 300 kbps -> pacer EffectiveBitrate=%d (>= 5 Mbps)", got)
}

func TestPacerAutoPresetTracksAppliedBitrate125Pct(t *testing.T) {
	pacer := newAdaptivePacer(bweInitialBitrate)
	defer pacer.Close()

	s := &Session{
		bwe: &bweBinding{pacer: pacer},
	}
	s.SetQualityHint("auto")

	cases := []int{600_000, 1_600_000, 3_200_000}
	for _, x := range cases {
		s.UpdateEncoderState("auto:sharp-1080p30", x)
		pacer.SetTargetBitrate(300_000)
		s.computeBWEStep(300_000, "overuse", 0.0, 60.0, true, 10)

		got := pacer.EffectiveBitrate()
		wantMin := int(float64(x)*1.25 + 0.5)
		if got < wantMin || got < x {
			t.Fatalf("auto appliedBitrate=%d: pacer EffectiveBitrate = %d, want >= %d (1.25x)", x, got, wantMin)
		}
		t.Logf("Auto appliedBitrate=%d -> pacer EffectiveBitrate=%d (>= 1.25x=%d)", x, got, wantMin)
	}
}

func TestAdaptivePacerDropsPacketsOlderThan200ms(t *testing.T) {
	p := newAdaptivePacer(300_000)
	defer p.Close()

	var sentCount atomic.Int64
	p.AddStream(0xCAFEBABE, interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		sentCount.Add(1)
		return header.MarshalSize() + len(payload), nil
	}))

	// Enqueue 250 packets (250 * 1200B = 300 KB) while pacing rate is 300 kbps (37.5 KB/s -> ~8 seconds to drain!).
	// Because maxAge is 200ms, packets still queued after 200ms MUST be dropped instead of sitting in queue.
	payload := make([]byte, 1200)
	for i := uint16(0); i < 250; i++ {
		hdr := &rtp.Header{
			Version:        2,
			PayloadType:    102,
			SequenceNumber: i,
			Timestamp:      uint32(i) * 3000,
			SSRC:           0xCAFEBABE,
		}
		if _, err := p.Write(hdr, payload, nil); err != nil {
			t.Fatalf("pacer.Write(%d): %v", i, err)
		}
	}

	time.Sleep(350 * time.Millisecond)

	dropped := p.DroppedCount()
	sent := sentCount.Load()
	if dropped == 0 {
		t.Fatalf("expected pacer to drop stale packets > 200ms, got dropped=0 (sent=%d)", sent)
	}
	if sent+int64(dropped) != 250 {
		t.Fatalf("expected sent(%d) + dropped(%d) == 250", sent, dropped)
	}
	t.Logf("AdaptivePacer bounded queue: sent=%d, dropped_stale(>200ms)=%d", sent, dropped)
}
