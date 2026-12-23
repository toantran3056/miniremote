package peer

import (
	"container/list"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/stun/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/webrtc/v4"

	"miniremote/host/internal/capture"
	"miniremote/host/internal/config"
	"miniremote/host/internal/files"
	"miniremote/host/internal/input"
)

// H264CodecCapability is the Constrained Baseline H.264 codec registered for iOS Safari & Android Chrome compatibility.
var H264CodecCapability = webrtc.RTPCodecCapability{
	MimeType:     webrtc.MimeTypeH264,
	ClockRate:    90000,
	SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	RTCPFeedback: []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}},
}

// NewAPI creates a Pion WebRTC API with default SettingEngine options.
func NewAPI(cfg *config.Config) *webrtc.API {
	return NewAPIWithOptions(cfg, nil, "", true)
}

const (
	bweInitialBitrate  = 2_000_000
	bweMinBitrate      = 300_000
	bweMaxBitrate      = 12_000_000
	bweLANFloorBps     = 1_500_000
	pacerMaxPacketAge  = 200 * time.Millisecond
	pacerMaxQueueItems = 512
	pacerBurstFactor   = 1.25
	// A single large frame (scroll, window switch) is spread over about pacerDrainTarget instead of
	// being held to the average bitrate, but never faster than pacerMaxBurst times that rate.
	pacerDrainTarget = 60 * time.Millisecond
	pacerMaxBurst    = 4
	// How long a session may stay in the Failed state (ICE restart still possible) before it is closed.
	failedSessionGrace = 20 * time.Second
	// A session that never connects at all is closed after this long.
	neverConnectedLimit = 5 * time.Minute
)

type pacerItem struct {
	header     *rtp.Header
	payload    *[]byte
	attributes interceptor.Attributes
	enqueuedAt time.Time
}

// adaptivePacer implements gcc.Pacer with:
// 1. An adjustable minimum bitrate floor so pacer never paces slower than the encoder (1.25x headroom).
// 2. Bounded queue size (pacerMaxQueueItems) and max packet age (200ms) so stale packets are dropped instead of accumulating delay.
type adaptivePacer struct {
	minBitrate atomic.Int64
	lastTarget atomic.Int64
	dropped    atomic.Uint64

	pacingInterval time.Duration
	maxAge         time.Duration
	maxQueue       int
	nowFn          func() time.Time

	qLock sync.Mutex
	queue *list.List
	// queuedBytes is the payload size waiting in queue (guarded by qLock).
	queuedBytes int
	done        chan struct{}

	writerLock   sync.RWMutex
	ssrcToWriter map[uint32]interceptor.RTPWriter

	pool *sync.Pool
}

func newAdaptivePacer(initialBps int) *adaptivePacer {
	p := &adaptivePacer{
		pacingInterval: 5 * time.Millisecond,
		maxAge:         pacerMaxPacketAge,
		maxQueue:       pacerMaxQueueItems,
		nowFn:          time.Now,
		queue:          list.New(),
		done:           make(chan struct{}),
		ssrcToWriter:   make(map[uint32]interceptor.RTPWriter),
		pool: &sync.Pool{
			New: func() any {
				b := make([]byte, 1460)
				return &b
			},
		},
	}
	p.minBitrate.Store(bweMinBitrate)
	p.lastTarget.Store(int64(initialBps))
	go p.run()
	return p
}

func (p *adaptivePacer) AddStream(ssrc uint32, writer interceptor.RTPWriter) {
	p.writerLock.Lock()
	p.ssrcToWriter[ssrc] = writer
	p.writerLock.Unlock()
}

func (p *adaptivePacer) Write(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
	if header == nil {
		return 0, errors.New("pacer: nil rtp header")
	}
	p.qLock.Lock()
	defer p.qLock.Unlock()
	select {
	case <-p.done:
		return 0, io.ErrClosedPipe
	default:
	}

	for p.queue.Len() >= p.maxQueue {
		front := p.queue.Front()
		if front == nil {
			break
		}
		p.queue.Remove(front)
		if old, ok := front.Value.(*pacerItem); ok {
			p.queuedBytes -= len(*old.payload)
			p.pool.Put(old.payload)
		}
		p.dropped.Add(1)
	}

	buf, _ := p.pool.Get().(*[]byte)
	*buf = append((*buf)[:0], payload...)
	hdr := header.Clone()
	p.queuedBytes += len(payload)
	p.queue.PushBack(&pacerItem{
		header:     &hdr,
		payload:    buf,
		attributes: maps.Clone(attributes),
		enqueuedAt: p.nowFn(),
	})
	return header.MarshalSize() + len(payload), nil
}

func (p *adaptivePacer) SetTargetBitrate(bps int) {
	p.lastTarget.Store(int64(bps))
}

func (p *adaptivePacer) SetMinBitrate(minBps int) {
	p.minBitrate.Store(int64(minBps))
}

// EffectiveBitrate returns the active pacing rate (always >= max(lastTarget, minBitrate)).
func (p *adaptivePacer) EffectiveBitrate() int {
	t := int(p.lastTarget.Load())
	m := int(p.minBitrate.Load())
	if t < m {
		return m
	}
	return t
}

// sendRate returns the momentary sending rate for the given backlog.
func (p *adaptivePacer) sendRate(queuedBytes int) int {
	base := p.EffectiveBitrate()
	drain := int(float64(queuedBytes*8) / pacerDrainTarget.Seconds())
	return min(max(base, drain), base*pacerMaxBurst)
}

// DroppedCount returns the number of packets dropped due to exceeding maxPacketAge or maxQueue.
func (p *adaptivePacer) DroppedCount() uint64 {
	return p.dropped.Load()
}

func (p *adaptivePacer) run() {
	ticker := time.NewTicker(p.pacingInterval)
	defer ticker.Stop()

	lastSent := p.nowFn()
	rate := 0 // kept for the whole backlog, so the tail of a frame is not slowed down again
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			now := p.nowFn()
			elapsedMs := now.Sub(lastSent).Milliseconds()
			if elapsedMs <= 0 {
				elapsedMs = p.pacingInterval.Milliseconds()
			}
			if elapsedMs > 50 {
				elapsedMs = 50
			}
			p.qLock.Lock()
			if p.queue.Len() == 0 {
				rate = 0
			}
			rate = max(rate, p.sendRate(p.queuedBytes))
			p.qLock.Unlock()
			budget := int(float64(elapsedMs) * float64(rate) / 8000.0)
			if budget <= 0 && rate > 0 {
				budget = int(float64(p.pacingInterval.Milliseconds()) * float64(rate) / 8000.0)
			}
			lastSent = now // budget is per elapsed tick, also while idle

			p.qLock.Lock()
			for p.queue.Len() > 0 {
				front := p.queue.Front()
				it, ok := front.Value.(*pacerItem)
				if !ok {
					p.queue.Remove(front)
					continue
				}
				if now.Sub(it.enqueuedAt) > p.maxAge {
					p.queue.Remove(front)
					p.queuedBytes -= len(*it.payload)
					p.pool.Put(it.payload)
					p.dropped.Add(1)
					continue
				}
				if budget <= 0 {
					break
				}
				p.queue.Remove(front)
				p.queuedBytes -= len(*it.payload)
				p.qLock.Unlock()

				n := p.writeItem(it)
				p.pool.Put(it.payload)
				if n > 0 {
					budget -= n
				}

				p.qLock.Lock()
			}
			p.qLock.Unlock()
		}
	}
}

func (p *adaptivePacer) writeItem(it *pacerItem) int {
	p.writerLock.RLock()
	writer, ok := p.ssrcToWriter[it.header.SSRC]
	p.writerLock.RUnlock()
	if !ok {
		return 0
	}
	n, err := writer.Write(it.header, *it.payload, it.attributes)
	if err != nil {
		return 0
	}
	return n
}

func (p *adaptivePacer) Close() error {
	p.qLock.Lock()
	select {
	case <-p.done:
	default:
		close(p.done)
	}
	q := p.queue
	p.queue = list.New()
	p.queuedBytes = 0
	p.qLock.Unlock()

	for elem := q.Front(); elem != nil; elem = elem.Next() {
		if it, ok := elem.Value.(*pacerItem); ok {
			p.pool.Put(it.payload)
		}
	}
	return nil
}

type trackedBWE struct {
	cc.BandwidthEstimator
	pacer *adaptivePacer
}

type bweBinding struct {
	est    cc.BandwidthEstimator
	pacer  *adaptivePacer
	rawBWE atomic.Int64
	onRaw  func(bps int)
}

// Global BWE listener registry so TWCC+GCC target bitrate updates can be routed to active sessions.
var (
	bweSubMu    sync.RWMutex
	bweSubFns   = map[uint64]func(bps int){}
	bweNextID   atomic.Uint64
	bweBindings = map[string]*bweBinding{}
)

func subscribeBWE(fn func(bps int)) func() {
	id := bweNextID.Add(1)
	bweSubMu.Lock()
	bweSubFns[id] = fn
	bweSubMu.Unlock()
	return func() {
		bweSubMu.Lock()
		delete(bweSubFns, id)
		bweSubMu.Unlock()
	}
}

func notifyBWE(bps int) {
	bweSubMu.RLock()
	fns := make([]func(int), 0, len(bweSubFns))
	for _, fn := range bweSubFns {
		fns = append(fns, fn)
	}
	bweSubMu.RUnlock()
	for _, fn := range fns {
		fn(bps)
	}
}

func registerBWEBinding(pcID string, b *bweBinding) {
	bweSubMu.Lock()
	bweBindings[pcID] = b
	bweSubMu.Unlock()
}

func getBWEBinding(pcID string) *bweBinding {
	bweSubMu.RLock()
	b := bweBindings[pcID]
	bweSubMu.RUnlock()
	return b
}

func removeBWEBinding(pcID string) {
	if pcID == "" {
		return
	}
	bweSubMu.Lock()
	delete(bweBindings, pcID)
	bweSubMu.Unlock()
}

// APIOptions configures a Pion WebRTC API for both production Host and virtual-network (vnet) tests.
type APIOptions struct {
	Config             *config.Config
	UDPMux             ice.UDPMux
	MappedPublicIP     string
	MappedExternalPort int
	LocalFixedPort     int
	AllowedIPs         map[string]bool
	RegisterH264       bool
	Net                transport.Net
	Logger             *slog.Logger
}

// NewAPIWithOptions creates a Pion WebRTC API configured with:
// - mDNS query-only (resolves browser .local mDNS candidates while keeping real LAN host IPs)
// - UDP4 + UDP6 enabled
// - Virtual network interface filter from config
// - Optional fixed UDP port dual-stack ICEUDPMux and UPnP/NAT-PMP mapped public IP
// - H.264 Constrained Baseline (profile-level-id=42e01f) codec registration
// - TWCC + GCC send-side bandwidth estimation (pion/interceptor)
func NewAPIWithOptions(cfg *config.Config, udpMux ice.UDPMux, mappedPublicIP string, registerH264 bool) *webrtc.API {
	return NewAPIWithConfig(APIOptions{
		Config:         cfg,
		UDPMux:         udpMux,
		MappedPublicIP: mappedPublicIP,
		RegisterH264:   registerH264,
	})
}

// NewAPIWithConfig creates a Pion WebRTC API from full APIOptions (shared between real Host and vnet tests).
func NewAPIWithConfig(optsCfg APIOptions) *webrtc.API {
	var se webrtc.SettingEngine
	// QueryOnly: still resolves browser .local mDNS candidates, while advertising Host's real LAN IPv4
	// and global IPv6 host candidates so LAN/mesh/IPv6 peers can connect directly.
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly)
	se.SetNetworkTypes([]webrtc.NetworkType{
		webrtc.NetworkTypeUDP4,
		webrtc.NetworkTypeUDP6,
	})
	// Host must NEVER give up before Controller (Controller waits 30s on attempt 1):
	// 15s disconnected + 25s failed (~40s) keeps ICE alive until Controller nominates or sends bye.
	se.SetICETimeouts(15*time.Second, 25*time.Second, 2*time.Second)

	if observedNet, nErr := NewStunObservingNet(optsCfg.Net, optsCfg.Logger); nErr == nil {
		se.SetNet(observedNet)
	} else if optsCfg.Net != nil {
		se.SetNet(optsCfg.Net)
	}
	if optsCfg.Config != nil {
		se.SetInterfaceFilter(func(iface string) bool {
			return !optsCfg.Config.ShouldIgnoreInterface(iface)
		})
	}
	if len(optsCfg.AllowedIPs) > 0 {
		allowed := optsCfg.AllowedIPs
		mapped := optsCfg.MappedPublicIP
		se.SetIPFilter(func(ip net.IP) bool {
			if ip == nil {
				return false
			}
			s := ip.String()
			return allowed[s] || (mapped != "" && s == mapped)
		})
	}
	if optsCfg.UDPMux != nil {
		se.SetICEUDPMux(optsCfg.UDPMux)
	}
	// When UPnP/NAT-PMP or STUN-on-UDPMux discovered a public IPv4 mapped to our fixed UDPMux port,
	// append it directly on the UDPMux socket (exact same fixed port across all attempts!) without
	// replacing LAN IPv4 or our 1 stable global IPv6 candidate.
	if optsCfg.MappedPublicIP != "" && optsCfg.UDPMux != nil {
		rule := webrtc.ICEAddressRewriteRule{
			External:        []string{optsCfg.MappedPublicIP},
			AsCandidateType: webrtc.ICECandidateTypeHost,
			Mode:            webrtc.ICEAddressRewriteAppend,
			Networks:        []webrtc.NetworkType{webrtc.NetworkTypeUDP4},
		}
		if optsCfg.LocalFixedPort > 0 && optsCfg.MappedExternalPort > 0 && optsCfg.MappedExternalPort != optsCfg.LocalFixedPort {
			rule.OriginalPort = optsCfg.LocalFixedPort
			rule.NewPort = optsCfg.MappedExternalPort
		}
		_ = se.SetICEAddressRewriteRules(rule)
	}
	se.SetICEBindingRequestHandler(func(_ *stun.Message, local, remote ice.Candidate, _ *ice.CandidatePair) bool {
		if IsICEDebugEnabled() && optsCfg.Logger != nil {
			lStr, rStr := "-", "-"
			if local != nil {
				lStr = fmt.Sprintf("%s:%d", maskCandidateIP(local.Address()), local.Port())
			}
			if remote != nil {
				rStr = fmt.Sprintf("%s:%d", maskCandidateIP(remote.Address()), remote.Port())
			}
			optsCfg.Logger.Info("ICE agent received STUN binding request", "local", lStr, "remote", rStr)
		}
		return false // Let Pion handle the Binding Response normally.
	})

	opts := []func(*webrtc.API){webrtc.WithSettingEngine(se)}
	if optsCfg.RegisterH264 {
		me := &webrtc.MediaEngine{}
		_ = me.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: H264CodecCapability,
			PayloadType:        102,
		}, webrtc.RTPCodecTypeVideo)

		ir := &interceptor.Registry{}
		if bweFactory, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
			pacer := newAdaptivePacer(bweInitialBitrate)
			est, err := gcc.NewSendSideBWE(
				gcc.SendSideBWEInitialBitrate(bweInitialBitrate),
				gcc.SendSideBWEMinBitrate(bweMinBitrate),
				gcc.SendSideBWEMaxBitrate(bweMaxBitrate),
				gcc.SendSideBWEPacer(pacer),
			)
			if err != nil {
				_ = pacer.Close()
				return nil, err
			}
			return &trackedBWE{BandwidthEstimator: est, pacer: pacer}, nil
		}); err == nil {
			bweFactory.OnNewPeerConnection(func(pcID string, est cc.BandwidthEstimator) {
				var pacer *adaptivePacer
				innerEst := est
				if tb, ok := est.(*trackedBWE); ok {
					pacer = tb.pacer
					innerEst = tb.BandwidthEstimator
				}
				binding := &bweBinding{est: innerEst, pacer: pacer}
				binding.rawBWE.Store(bweInitialBitrate)
				registerBWEBinding(pcID, binding)
				innerEst.OnTargetBitrateChange(func(bps int) {
					binding.rawBWE.Store(int64(bps))
					bweSubMu.RLock()
					fn := binding.onRaw
					bweSubMu.RUnlock()
					if fn != nil {
						fn(bps)
						return
					}
					notifyBWE(bps)
				})
			})
			ir.Add(bweFactory)
			if twccFactory, tErr := twcc.NewHeaderExtensionInterceptor(); tErr == nil {
				ir.Add(twccFactory)
			}
		}
		_ = webrtc.RegisterDefaultInterceptors(me, ir)
		opts = append(opts, webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir))
	}
	return webrtc.NewAPI(opts...)
}

// Callbacks connects a Host WebRTC Session to the outer encrypted signaling layer.
type Callbacks struct {
	SendAnswer      func(sessionID, sdp string) error
	SendCandidate   func(sessionID string, cand webrtc.ICECandidateInit) error
	OnConnected     func(sessionID, peerPub, connType string)
	OnPLI             func() // called when Controller requests keyframe via RTCP PLI/FIR or ctl {"t":"kf"}
	OnBitrateEstimate func(bps int)
	OnTWCCFeedback    func(total uint64)
	OnLatencyMarker   func(ts uint32)
	OnQuality       func(preset string)
	OnInvite        func(peerPub string) (code string, exp int64, qrSvg string, err error)
	OnPeersList     func() []config.TrustedPeer
	OnPeerRevoke          func(actorPub, targetPub string) error
	OnPeerRename          func(targetPub, newName string) error
	OnClipboardFromRemote func(text string)
	OnFileReceived        func(savedName, fullPath string)
	FileDownloadDir       string
	OnClosed              func(sessionID string)

	// Phase 8/10 service-mode hooks (nil in run-console mode)
	OnRemoteInput func(kind string, payload []byte)
	OnSAS         func() error
	FileOpWrapper func(fn func(profileDir string) error) error
	OnUpdateNow   func() (msg string, err error)
	// OnApplyUpdateNow installs an already-downloaded update immediately (sessions drop).
	OnApplyUpdateNow func() error
	// HasPendingUpdate reports a downloaded update waiting for sessions to end.
	HasPendingUpdate func() bool
	OnKeyRotate   func(oldSignPub, newSignPub, newBoxPub string) error
	OnICEFailed   func(sessionID string, diag map[string]any)
}

// Session manages one active Host Pion WebRTC PeerConnection.
type Session struct {
	ID      string
	PeerPub string

	pc        *webrtc.PeerConnection
	cfg       *config.Config
	inputCtrl *input.Controller
	cb        Callbacks
	logger    *slog.Logger

	mu                sync.Mutex
	ctlDC             *webrtc.DataChannel
	mouseDC           *webrtc.DataChannel
	remoteDescSet      bool
	pendingCandidates  []webrtc.ICECandidateInit
	answerSent         bool
	bufferedLocalCands []webrtc.ICECandidateInit
	localHostReady     chan struct{}
	localHostOnce      sync.Once
	lastOfferSDP       string
	lastAnswerSDP     string
	expectedFPs       map[string]bool
	dtlsVerified      bool
	connectedNotified bool
	closed            atomic.Bool
	localCandSummary  []string
	hasSrflxCand      bool
	remoteCandCount   int
	receivedBinding   bool
	iceConnected      atomic.Bool
	diagSent          atomic.Bool
	baseChecksSent    int64
	baseBindingsRecv  int64
	baseRespsRecv     int64

	// Bandwidth test state (upload from Controller -> Host)
	bwUpID       string
	bwUpTarget   int64
	bwUpReceived int64
	bwUpStart    time.Time

	// Backpressure wake channel for Host -> Controller download test
	bufLowCh chan struct{}

	// Phase 7 file transfer state
	fileMu           sync.Mutex
	fileReceivers    map[string]*files.Receiver
	fileCancels      map[string]context.CancelFunc
	fileDownChans    map[string]*webrtc.DataChannel
	fileDownPending  map[string]string // id -> validated file path waiting for fget-<id> DC
	sendtoAllowed    map[string]bool   // lowercase cleaned paths explicitly pushed via Windows SendTo
	filePriority     atomic.Bool
	videoUnderTarget atomic.Bool

	stopStats        chan struct{}
	unsubBWE         func()
	pcID             string
	bwe              *bweBinding
	twccRecvTotal    atomic.Uint64
	bweFloorBps      atomic.Int64
	lastNotifiedBWE  atomic.Int64
	manualMode       atomic.Bool
	presetBitrateBps atomic.Int64
	encoderBitrateBps atomic.Int64
	cleanBWESec      int
	boostedBWE       int
}

// NewSession creates a new Pion PeerConnection as Answerer for the given sessionID.
func NewSession(
	api *webrtc.API,
	cfg *config.Config,
	sessionID, peerPub string,
	stunURLs []string,
	cb Callbacks,
	logger *slog.Logger,
) (*Session, error) {
	if logger == nil {
		logger = slog.Default()
	}
	var iceServers []webrtc.ICEServer
	if len(stunURLs) > 0 {
		iceServers = append(iceServers, webrtc.ICEServer{URLs: stunURLs})
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{
		ICEServers: iceServers,
	})
	if err != nil {
		return nil, fmt.Errorf("new peer connection: %w", err)
	}

	cSent, bRecv, rRecv := ICEPacketCounters()
	s := &Session{
		ID:               sessionID,
		PeerPub:          peerPub,
		pc:               pc,
		cfg:              cfg,
		inputCtrl:        input.NewController(nil),
		cb:               cb,
		logger:           logger,
		expectedFPs:      make(map[string]bool),
		bufLowCh:         make(chan struct{}, 1),
		fileReceivers:    make(map[string]*files.Receiver),
		fileCancels:      make(map[string]context.CancelFunc),
		fileDownChans:    make(map[string]*webrtc.DataChannel),
		fileDownPending:  make(map[string]string),
		sendtoAllowed:    make(map[string]bool),
		stopStats:        make(chan struct{}),
		localHostReady:   make(chan struct{}),
		baseChecksSent:   cSent,
		baseBindingsRecv: bRecv,
		baseRespsRecv:    rRecv,
	}

	s.wireHandlers()
	go s.iceDiagWatchdog()

	// Bind per-PeerConnection GCC BandwidthEstimator + adaptivePacer
	for _, st := range pc.GetStats() {
		if pcs, ok := st.(webrtc.PeerConnectionStats); ok && pcs.ID != "" {
			s.pcID = pcs.ID
			s.bwe = getBWEBinding(pcs.ID)
			break
		}
	}
	s.bweFloorBps.Store(bweMinBitrate)
	if s.bwe != nil {
		bweSubMu.Lock()
		s.bwe.onRaw = func(rawBps int) {
			if !s.closed.Load() {
				s.emitEffectiveBWE(s.applyBWEFloorAndBoost(rawBps))
			}
		}
		bweSubMu.Unlock()
	} else if cb.OnBitrateEstimate != nil {
		s.unsubBWE = subscribeBWE(func(bps int) {
			if !s.closed.Load() {
				s.emitEffectiveBWE(s.applyBWEFloorAndBoost(bps))
			}
		})
	}
	go s.statsLoop()
	return s, nil
}

	// Remove IsRelay; P2P-only transport.

func (s *Session) wireHandlers() {
	s.pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil || s.closed.Load() {
			return
		}
		summary := fmt.Sprintf("%s/%s %s:%d", c.Typ.String(), c.Protocol.String(), maskCandidateIP(c.Address), c.Port)
		candJSON := c.ToJSON()
		s.mu.Lock()
		s.localCandSummary = append(s.localCandSummary, summary)
		if c.Typ == webrtc.ICECandidateTypeSrflx {
			s.hasSrflxCand = true
		}
		if c.Typ == webrtc.ICECandidateTypeHost {
			s.localHostOnce.Do(func() { close(s.localHostReady) })
		}
		alreadySentAnswer := s.answerSent
		if !alreadySentAnswer {
			s.bufferedLocalCands = append(s.bufferedLocalCands, candJSON)
		}
		s.mu.Unlock()
		s.logger.Info("gathered local ICE candidate", "session", s.ID, "type", c.Typ.String(),
			"proto", c.Protocol.String(), "addr", fmt.Sprintf("%s:%d", maskCandidateIP(c.Address), c.Port))
		if alreadySentAnswer && s.cb.SendCandidate != nil {
			if err := s.cb.SendCandidate(s.ID, candJSON); err != nil {
				s.logger.Debug("send ice candidate failed", "session", s.ID, "err", err)
			}
		}
	})

	s.pc.OnICEConnectionStateChange(func(st webrtc.ICEConnectionState) {
		s.logger.Info("ICE state changed", "session", s.ID, "state", st.String())
		if st == webrtc.ICEConnectionStateConnected || st == webrtc.ICEConnectionStateCompleted {
			s.iceConnected.Store(true)
			s.mu.Lock()
			s.receivedBinding = true
			s.mu.Unlock()
			s.checkSelectedPairAndNotify()
		} else if st == webrtc.ICEConnectionStateFailed {
			s.sendICEFailedDiagOnce("ice_state_failed")
		}
	})

	s.pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		s.logger.Info("PeerConnection state changed", "session", s.ID, "state", st.String())
		if st == webrtc.PeerConnectionStateConnected {
			s.verifyDTLSFingerprint()
			s.checkSelectedPairAndNotify()
		} else if st == webrtc.PeerConnectionStateFailed {
			// Pion never closes a failed connection by itself. Without this, a controller that vanished
			// (no "bye") would keep screen capture running and block updates forever.
			time.AfterFunc(failedSessionGrace, func() {
				if s.pc.ConnectionState() == webrtc.PeerConnectionStateFailed {
					s.logger.Info("closing session: connection lost and not restored", "session", s.ID)
					s.Close()
				}
			})
		} else if st == webrtc.PeerConnectionStateClosed {
			s.Close()
		}
	})

	s.pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		label := dc.Label()
		s.logger.Info("DataChannel received", "session", s.ID, "label", label)
		switch {
		case label == "ctl":
			s.setupCtlChannel(dc)
		case label == "mouse":
			s.setupMouseChannel(dc)
		case strings.HasPrefix(label, "file-"):
			s.setupFileUploadChannel(strings.TrimPrefix(label, "file-"), dc)
		case strings.HasPrefix(label, "fget-"):
			s.setupFileDownloadChannel(strings.TrimPrefix(label, "fget-"), dc)
		}
	})
}

func (s *Session) setupCtlChannel(dc *webrtc.DataChannel) {
	dc.SetBufferedAmountLowThreshold(1024 * 1024) // 1 MB resume threshold
	dc.OnBufferedAmountLow(func() {
		select {
		case s.bufLowCh <- struct{}{}:
		default:
		}
	})

	s.mu.Lock()
	s.ctlDC = dc
	s.mu.Unlock()

	dc.OnOpen(func() {
		s.logger.Info("ctl DataChannel open", "session", s.ID)
		s.verifyDTLSFingerprint()
		s.checkSelectedPairAndNotify()
	})
	dc.OnClose(func() {
		if s.cb.OnRemoteInput != nil {
			s.cb.OnRemoteInput("release_all", nil)
		} else if s.inputCtrl != nil {
			s.inputCtrl.ReleaseAll()
		}
	})

	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !msg.IsString {
			s.handleCtlBinary(msg.Data)
			return
		}
		s.handleCtlText(msg.Data)
	})
}

func (s *Session) setupMouseChannel(dc *webrtc.DataChannel) {
	s.mu.Lock()
	s.mouseDC = dc
	s.mu.Unlock()

	dc.OnOpen(func() {
		s.logger.Info("mouse DataChannel open", "session", s.ID)
	})
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if len(msg.Data) < 5 || msg.Data[0] != 1 {
			return
		}
		x := binary.BigEndian.Uint16(msg.Data[1:3])
		y := binary.BigEndian.Uint16(msg.Data[3:5])
		if s.cb.OnRemoteInput != nil {
			payload, _ := json.Marshal(struct {
				X uint16 `json:"x"`
				Y uint16 `json:"y"`
			}{X: x, Y: y})
			s.cb.OnRemoteInput("mouse", payload)
			return
		}
		if s.inputCtrl != nil {
			s.inputCtrl.MoveAbs(x, y)
		}
	})
}

func (s *Session) handleCtlBinary(data []byte) {
	s.mu.Lock()
	if s.bwUpTarget <= 0 {
		s.mu.Unlock()
		return
	}
	s.bwUpReceived += int64(len(data))
	done := s.bwUpReceived >= s.bwUpTarget
	id := s.bwUpID
	recvd := s.bwUpReceived
	elapsed := time.Since(s.bwUpStart).Milliseconds()
	if done {
		s.bwUpTarget = 0
	}
	s.mu.Unlock()

	if done {
		s.sendCtlJSON(map[string]any{
			"t":         "bw_up_done",
			"id":        id,
			"bytes":     recvd,
			"elapsedMs": elapsed,
		})
	}
}

func (s *Session) handleCtlText(raw []byte) {
	var msg struct {
		T     string   `json:"t"`
		ID    any      `json:"id"`
		Ts    int64    `json:"ts"`
		Bytes int64    `json:"bytes"`
		B     int      `json:"b"`
		D     bool     `json:"d"`
		X     *uint16  `json:"x"`
		Y     *uint16  `json:"y"`
		Dx    float64  `json:"dx"`
		Dy    float64  `json:"dy"`
		Code   string   `json:"code"`
		S      string   `json:"s"`
		Keys   []string `json:"keys"`
		Preset     string   `json:"preset"`
		Ceiling    string   `json:"ceiling"`
		Pub        string   `json:"pub"`
		Name    string   `json:"name"`
		Text    string   `json:"text"`
		Path    string   `json:"path"`
		ReqID   string   `json:"reqId"`
		Size    int64    `json:"size"`
		Chunks  uint32   `json:"chunks"`
		SHA256     string   `json:"sha256"`
		Enabled    bool     `json:"enabled"`
		NewSignPub string   `json:"newSignPub"`
		NewBoxPub  string   `json:"newBoxPub"`
		ProofSig   string   `json:"proofSig"`
		Force      bool     `json:"force"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}

	switch msg.T {
	case "ping":
		s.sendCtlJSON(map[string]any{
			"t":      "pong",
			"id":     msg.ID,
			"ts":     msg.Ts,
			"hostTs": time.Now().UnixMilli(),
		})
	case "mb":
		if s.cb.OnRemoteInput != nil {
			s.cb.OnRemoteInput("ctl", raw)
		} else if s.inputCtrl != nil {
			s.inputCtrl.MouseButtonAt(msg.B, msg.D, msg.X, msg.Y)
		}
	case "wh":
		if s.cb.OnRemoteInput != nil {
			s.cb.OnRemoteInput("ctl", raw)
		} else if s.inputCtrl != nil {
			s.inputCtrl.MouseWheel(msg.Dx, msg.Dy)
		}
	case "key":
		if s.cb.OnRemoteInput != nil {
			s.cb.OnRemoteInput("ctl", raw)
		} else if s.inputCtrl != nil {
			s.inputCtrl.Key(msg.Code, msg.D)
		}
	case "text":
		if s.cb.OnRemoteInput != nil {
			s.cb.OnRemoteInput("ctl", raw)
		} else if s.inputCtrl != nil {
			s.inputCtrl.Text(msg.S)
		}
	case "combo":
		if s.cb.OnRemoteInput != nil {
			s.cb.OnRemoteInput("ctl", raw)
		} else if s.inputCtrl != nil {
			s.inputCtrl.Combo(msg.Keys)
		}
	case "release":
		if s.cb.OnRemoteInput != nil {
			s.cb.OnRemoteInput("release_all", nil)
		} else if s.inputCtrl != nil {
			s.inputCtrl.ReleaseAll()
		}
	case "sas":
		if s.cb.OnSAS != nil {
			if err := s.cb.OnSAS(); err != nil {
				s.sendCtlJSON(map[string]any{
					"t":   "notice",
					"msg": "Không gửi được Ctrl+Alt+Del: " + err.Error(),
				})
			}
		} else {
			s.sendCtlJSON(map[string]any{
				"t":   "notice",
				"msg": "Ctrl+Alt+Del cần chế độ Windows Service (chạy mrhost.exe install).",
			})
		}
	case "quality":
		p := msg.Preset
		if p == "auto" && msg.Ceiling != "" {
			p = "auto:" + msg.Ceiling
		}
		s.SetQualityHint(p)
		if s.cb.OnQuality != nil {
			s.cb.OnQuality(p)
		}
	case "invite":
		if s.cb.OnInvite != nil {
			code, exp, qrSvg, err := s.cb.OnInvite(s.PeerPub)
			if err != nil {
				s.sendCtlJSON(map[string]any{"t": "invited", "ok": false, "error": err.Error()})
			} else {
				s.sendCtlJSON(map[string]any{"t": "invited", "ok": true, "code": code, "exp": exp, "qrSvg": qrSvg})
			}
		}
	case "peers_list":
		if s.cb.OnPeersList != nil {
			s.sendCtlJSON(map[string]any{
				"t":       "peers",
				"selfPub": s.PeerPub,
				"peers":   s.cb.OnPeersList(),
			})
		}
	case "peer_revoke":
		if s.cb.OnPeerRevoke != nil && msg.Pub != "" {
			if err := s.cb.OnPeerRevoke(s.PeerPub, msg.Pub); err != nil {
				s.sendCtlJSON(map[string]any{"t": "notice", "msg": err.Error()})
			} else if s.cb.OnPeersList != nil {
				s.sendCtlJSON(map[string]any{
					"t":       "peers",
					"selfPub": s.PeerPub,
					"peers":   s.cb.OnPeersList(),
				})
			}
		}
	case "peer_rename":
		if s.cb.OnPeerRename != nil && msg.Pub != "" && strings.TrimSpace(msg.Name) != "" {
			if err := s.cb.OnPeerRename(msg.Pub, strings.TrimSpace(msg.Name)); err == nil && s.cb.OnPeersList != nil {
				s.sendCtlJSON(map[string]any{
					"t":       "peers",
					"selfPub": s.PeerPub,
					"peers":   s.cb.OnPeersList(),
				})
			}
		}
	case "clip":
		if s.cb.OnClipboardFromRemote != nil && len(msg.Text) <= 1024*1024 {
			s.cb.OnClipboardFromRemote(msg.Text)
		}
	case "clip_paste":
		if s.cb.OnClipboardFromRemote != nil && len(msg.Text) > 0 && len(msg.Text) <= 1024*1024 {
			s.cb.OnClipboardFromRemote(msg.Text)
			go func() {
				time.Sleep(50 * time.Millisecond)
				if s.closed.Load() {
					return
				}
				if s.cb.OnRemoteInput != nil {
					rawCombo, _ := json.Marshal(map[string]any{"t": "combo", "keys": []string{"ControlLeft", "KeyV"}})
					s.cb.OnRemoteInput("ctl", rawCombo)
				} else if s.inputCtrl != nil {
					s.inputCtrl.Combo([]string{"ControlLeft", "KeyV"})
				}
			}()
		}
	case "ls":
		var entries []files.Entry
		err := s.withFileUser(func(profileDir string) error {
			roots := s.allowedRootsFor(profileDir)
			var lErr error
			entries, lErr = files.ListDir(msg.Path, roots)
			return lErr
		})
		if err != nil {
			s.logger.Warn("file ls failed", "path", msg.Path, "err", err)
			s.sendCtlJSON(map[string]any{"t": "ls_res", "reqId": msg.ReqID, "path": msg.Path, "error": err.Error()})
		} else {
			s.sendCtlJSON(map[string]any{"t": "ls_res", "reqId": msg.ReqID, "path": msg.Path, "entries": entries})
		}
	case "fstart":
		idStr, _ := msg.ID.(string)
		s.handleFileUploadStart(idStr, msg.Name, msg.Size)
	case "fend":
		idStr, _ := msg.ID.(string)
		go s.handleFileUploadEnd(idStr, msg.SHA256, msg.Bytes, msg.Chunks)
	case "fget":
		idStr, _ := msg.ID.(string)
		s.handleFileDownloadRequest(idStr, msg.Path)
	case "fcancel":
		idStr, _ := msg.ID.(string)
		s.handleFileCancel(idStr)
	case "fprio":
		s.filePriority.Store(msg.Enabled)
	case "bw_up_start":
		s.mu.Lock()
		s.bwUpID = fmt.Sprint(msg.ID)
		s.bwUpTarget = msg.Bytes
		s.bwUpReceived = 0
		s.bwUpStart = time.Now()
		s.mu.Unlock()
		s.sendCtlJSON(map[string]any{
			"t":  "bw_up_ready",
			"id": msg.ID,
		})
	case "bw_down_start":
		target := msg.Bytes
		if target <= 0 {
			target = 20 * 1024 * 1024
		}
		go s.runDownloadSpeedTest(fmt.Sprint(msg.ID), target)
	case "kf":
		if s.cb.OnPLI != nil {
			s.cb.OnPLI()
		}
	case "lmark":
		if s.cb.OnLatencyMarker != nil {
			s.cb.OnLatencyMarker(uint32(msg.Ts))
		}
	case "update_now":
		if msg.Force {
			// "Cập nhật ngay": install the already-downloaded update immediately, dropping sessions.
			go func() {
				if s.cb.OnApplyUpdateNow == nil {
					s.sendCtlJSON(map[string]any{"t": "update_res", "ok": false, "msg": "Host này chưa hỗ trợ cập nhật ngay."})
					return
				}
				s.sendCtlJSON(map[string]any{"t": "update_res", "ok": true, "applying": true,
					"msg": "Đang cài bản mới. Máy tính sẽ mất kết nối khoảng 1 phút rồi tự trở lại."})
				time.Sleep(1500 * time.Millisecond) // let the reply reach the controller first
				if err := s.cb.OnApplyUpdateNow(); err != nil {
					s.logger.Warn("apply update now failed", "err", err)
				}
			}()
			return
		}
		go func() {
			if s.cb.OnUpdateNow == nil {
				s.sendCtlJSON(map[string]any{"t": "update_res", "ok": false, "msg": "Host này chưa hỗ trợ cập nhật từ xa (chỉ khả dụng ở chế độ Service)."})
				return
			}
			resMsg, err := s.cb.OnUpdateNow()
			if err != nil {
				s.sendCtlJSON(map[string]any{"t": "update_res", "ok": false, "msg": err.Error()})
				return
			}
			pending := s.cb.HasPendingUpdate != nil && s.cb.HasPendingUpdate()
			s.sendCtlJSON(map[string]any{"t": "update_res", "ok": true, "msg": resMsg, "pending": pending})
		}()
	case "key_rotate":
		if s.cb.OnKeyRotate == nil || msg.NewSignPub == "" || msg.NewBoxPub == "" || msg.ProofSig == "" {
			s.sendCtlJSON(map[string]any{"t": "key_rotated", "ok": false, "error": "invalid key_rotate request"})
			return
		}
		newPubBytes, err1 := base64.RawURLEncoding.DecodeString(msg.NewSignPub)
		sigBytes, err2 := base64.RawURLEncoding.DecodeString(msg.ProofSig)
		if err1 != nil || err2 != nil || len(newPubBytes) != ed25519.PublicKeySize || len(sigBytes) != ed25519.SignatureSize {
			s.sendCtlJSON(map[string]any{"t": "key_rotated", "ok": false, "error": "malformed key or signature"})
			return
		}
		proofMsg := []byte("mr-rotate:" + s.PeerPub + ":" + msg.NewSignPub + ":" + msg.NewBoxPub)
		if !ed25519.Verify(ed25519.PublicKey(newPubBytes), proofMsg, sigBytes) {
			s.sendCtlJSON(map[string]any{"t": "key_rotated", "ok": false, "error": "proof signature invalid"})
			return
		}
		if err := s.cb.OnKeyRotate(s.PeerPub, msg.NewSignPub, msg.NewBoxPub); err != nil {
			s.sendCtlJSON(map[string]any{"t": "key_rotated", "ok": false, "error": err.Error()})
			return
		}
		s.PeerPub = msg.NewSignPub
		s.sendCtlJSON(map[string]any{"t": "key_rotated", "ok": true})
	}
}

func (s *Session) runDownloadSpeedTest(id string, totalBytes int64) {
	s.mu.Lock()
	dc := s.ctlDC
	s.mu.Unlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}

	const chunkSize = 64 * 1024
	const highWater = 4 * 1024 * 1024 // 4 MB backpressure pause
	chunk := make([]byte, chunkSize)
	for i := range chunk {
		chunk[i] = byte(i)
	}

	start := time.Now()
	var sent int64
	for sent < totalBytes {
		if s.closed.Load() || dc.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		for dc.BufferedAmount() > highWater {
			select {
			case <-s.bufLowCh:
			case <-time.After(50 * time.Millisecond):
			case <-s.stopStats:
				return
			}
			if s.closed.Load() {
				return
			}
		}
		n := int64(chunkSize)
		if totalBytes-sent < n {
			n = totalBytes - sent
		}
		if err := dc.Send(chunk[:n]); err != nil {
			s.logger.Warn("bw_down send failed", "err", err)
			return
		}
		sent += n
	}

	// Wait briefly for send buffer to drain before reporting completion.
	for dc.BufferedAmount() > 0 && !s.closed.Load() {
		select {
		case <-s.bufLowCh:
		case <-time.After(20 * time.Millisecond):
		case <-s.stopStats:
			return
		}
	}

	s.sendCtlJSON(map[string]any{
		"t":         "bw_down_done",
		"id":        id,
		"bytes":     sent,
		"elapsedMs": time.Since(start).Milliseconds(),
	})
}

func (s *Session) sendCtlJSON(v any) {
	s.mu.Lock()
	dc := s.ctlDC
	s.mu.Unlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	_ = dc.SendText(string(raw))
}

// RemoteIP returns the remote ICE candidate IP address for the active connection, if available.
func (s *Session) RemoteIP() string {
	if s.pc == nil || s.pc.SCTP() == nil || s.pc.SCTP().Transport() == nil {
		return ""
	}
	iceTr := s.pc.SCTP().Transport().ICETransport()
	if iceTr == nil {
		return ""
	}
	pair, err := iceTr.GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Remote == nil {
		return ""
	}
	return pair.Remote.Address
}

// BuildHostDiag builds a privacy-safe diagnostic summary of Host-side ICE gathering for failed sessions.
func (s *Session) BuildHostDiag() map[string]any {
	s.mu.Lock()
	cands := append([]string(nil), s.localCandSummary...)
	hasSrflx := s.hasSrflxCand
	remCnt := s.remoteCandCount
	gotBind := s.receivedBinding
	s.mu.Unlock()

	var statsChecksSent, statsBindingsRecv, statsRespsRecv int64
	if s.pc != nil {
		for _, stat := range s.pc.GetStats() {
			if cp, ok := stat.(webrtc.ICECandidatePairStats); ok {
				statsChecksSent += int64(cp.RequestsSent)
				statsBindingsRecv += int64(cp.RequestsReceived)
				statsRespsRecv += int64(cp.ResponsesReceived)
				if cp.RequestsReceived > 0 || cp.ResponsesReceived > 0 {
					gotBind = true
				}
			}
		}
	}
	cSent, bRecv, rRecv := ICEPacketCounters()
	checksSent := cSent - s.baseChecksSent
	if statsChecksSent > checksSent {
		checksSent = statsChecksSent
	}
	bindingsRecv := bRecv - s.baseBindingsRecv
	if statsBindingsRecv > bindingsRecv {
		bindingsRecv = statsBindingsRecv
	}
	respsRecv := rRecv - s.baseRespsRecv
	if statsRespsRecv > respsRecv {
		respsRecv = statsRespsRecv
	}
	if bindingsRecv > 0 || respsRecv > 0 {
		gotBind = true
	}
	return map[string]any{
		"localCandidates":     cands,
		"hasSrflx":            hasSrflx,
		"remoteCandCount":     remCnt,
		"receivedStunBinding": gotBind,
		"checksSent":          checksSent,
		"bindingsRecv":        bindingsRecv,
		"responsesRecv":       respsRecv,
	}
}

func (s *Session) sendICEFailedDiagOnce(reason string) {
	if s.iceConnected.Load() || !s.diagSent.CompareAndSwap(false, true) {
		return
	}
	if s.cb.OnICEFailed != nil {
		diag := s.BuildHostDiag()
		diag["reason"] = reason
		go s.cb.OnICEFailed(s.ID, diag)
	}
}

func (s *Session) iceDiagWatchdog() {
	// Wait 32s (> Controller's 30s attempt timeout) so Host NEVER abandons ICE before Controller.
	timer := time.NewTimer(32 * time.Second)
	defer timer.Stop()
	select {
	case <-s.stopStats:
		return
	case <-timer.C:
		if !s.iceConnected.Load() && !s.closed.Load() {
			s.sendICEFailedDiagOnce("ice_timeout_32s")
		}
	}
	timer.Reset(neverConnectedLimit)
	select {
	case <-s.stopStats:
	case <-timer.C:
		if !s.iceConnected.Load() {
			s.Close()
		}
	}
}

func maskCandidateIP(ip string) string {
	if strings.Contains(ip, ":") {
		parts := strings.Split(ip, ":")
		if len(parts) >= 2 {
			return parts[0] + ":" + parts[1] + "::xxxx"
		}
		return "ipv6:xxxx"
	}
	parts := strings.Split(ip, ".")
	if len(parts) == 4 {
		// Keep RFC1918 LAN prefixes readable; mask public IPv4 first two octets.
		if parts[0] == "10" || parts[0] == "192" || parts[0] == "172" {
			return ip
		}
		return "xxx.xxx." + parts[2] + "." + parts[3]
	}
	return ip
}

// HandleOffer processes an incoming WebRTC SDP Offer (initial or ICE restart) and sends Answer.
// If the exact same offer SDP is retransmitted (e.g. after 3s timeout on a slow relay),
// the cached Answer is re-sent idempotently without re-applying SetRemoteDescription.
func (s *Session) HandleOffer(sdp string) error {
	s.mu.Lock()
	if s.lastOfferSDP == sdp && s.lastAnswerSDP != "" {
		cached := s.lastAnswerSDP
		s.mu.Unlock()
		if s.cb.SendAnswer != nil {
			return s.cb.SendAnswer(s.ID, cached)
		}
		return nil
	}
	s.mu.Unlock()

	fps := extractSDPFingerprints(sdp)
	if len(fps) == 0 {
		return errors.New("offer SDP missing sha-256 DTLS fingerprint")
	}

	s.mu.Lock()
	for fp := range fps {
		s.expectedFPs[fp] = true
	}
	s.mu.Unlock()

	if err := s.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  sdp,
	}); err != nil {
		return fmt.Errorf("set remote offer: %w", err)
	}

	s.mu.Lock()
	s.remoteDescSet = true
	pending := s.pendingCandidates
	s.pendingCandidates = nil
	s.mu.Unlock()

	for _, c := range pending {
		if err := s.pc.AddICECandidate(c); err != nil {
			s.logger.Debug("add queued ice candidate failed", "err", err)
		}
	}

	answer, err := s.pc.CreateAnswer(nil)
	if err != nil {
		return fmt.Errorf("create answer: %w", err)
	}
	if err := s.pc.SetLocalDescription(answer); err != nil {
		return fmt.Errorf("set local answer: %w", err)
	}

	// Wait briefly (up to 90ms) so all fast local UDPMux host candidates (IPv4 LAN,
	// 1 stable IPv6 global, and UPnP/STUN mapped public IPv4) are gathered and embedded
	// directly inside LocalDescription().SDP — guaranteeing they arrive atomically with
	// the Answer instead of racing ahead of Answer over Nostr/MQTT relays.
	select {
	case <-s.localHostReady:
		time.Sleep(35 * time.Millisecond)
	case <-time.After(90 * time.Millisecond):
	}
	finalSDP := answer.SDP
	if ld := s.pc.LocalDescription(); ld != nil && ld.SDP != "" {
		finalSDP = ld.SDP
	}

	s.mu.Lock()
	s.lastOfferSDP = sdp
	s.lastAnswerSDP = finalSDP
	s.mu.Unlock()

	if s.cb.SendAnswer != nil {
		if err := s.cb.SendAnswer(s.ID, finalSDP); err != nil {
			return fmt.Errorf("send answer: %w", err)
		}
	}

	// Mark answerSent and trickle any candidates not already embedded in finalSDP.
	s.mu.Lock()
	s.answerSent = true
	buffered := s.bufferedLocalCands
	s.bufferedLocalCands = nil
	s.mu.Unlock()

	if s.cb.SendCandidate != nil {
		// v1.3.0: trickle EVERY local candidate, including those already embedded in the answer SDP.
		// Field logs showed browsers sometimes ended up with no usable remote candidates when we relied
		// on SDP-embedded ones only; duplicates are harmless (addIceCandidate ignores them).
		for _, c := range buffered {
			if c.Candidate == "" {
				continue
			}
			_ = s.cb.SendCandidate(s.ID, c)
		}
		// Re-send the full local set twice more in case a public relay dropped a message.
		go s.resendLocalCandidates([]time.Duration{3 * time.Second, 8 * time.Second})
	}
	return nil
}

// resendLocalCandidates re-trickles all gathered local candidates after the given delays,
// until ICE connects or the session closes.
func (s *Session) resendLocalCandidates(delays []time.Duration) {
	var waited time.Duration
	for _, d := range delays {
		time.Sleep(d - waited)
		waited = d
		if s.closed.Load() || s.iceConnected.Load() || s.cb.SendCandidate == nil {
			return
		}
		ld := s.pc.LocalDescription()
		if ld == nil || ld.SDP == "" {
			continue
		}
		cands := extractLocalCandidatesFromSDP(ld.SDP)
		seen := map[string]bool{}
		for _, c := range cands {
			if seen[c.Candidate] {
				continue
			}
			seen[c.Candidate] = true
			_ = s.cb.SendCandidate(s.ID, c)
		}
	}
}

// extractLocalCandidatesFromSDP parses m-sections, BUNDLE master mid, and per-section sdpMid/sdpMLineIndex
// so re-trickled candidates carry accurate sdpMid + sdpMLineIndex (and skip redundant component 2 under rtcp-mux).
func extractLocalCandidatesFromSDP(sdpText string) []webrtc.ICECandidateInit {
	type mSection struct {
		idx      uint16
		mid      string
		rtcpMux  bool
		rawCands []string
	}
	var bundleMasterMid string
	var sections []*mSection
	var cur *mSection

	for _, rawLine := range strings.Split(sdpText, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if cur == nil && strings.HasPrefix(line, "a=group:BUNDLE ") {
			fields := strings.Fields(strings.TrimPrefix(line, "a=group:BUNDLE "))
			if len(fields) > 0 {
				bundleMasterMid = fields[0]
			}
			continue
		}
		if strings.HasPrefix(line, "m=") {
			cur = &mSection{idx: uint16(len(sections))}
			sections = append(sections, cur)
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "a=mid:"):
			cur.mid = strings.TrimSpace(strings.TrimPrefix(line, "a=mid:"))
		case line == "a=rtcp-mux":
			cur.rtcpMux = true
		case strings.HasPrefix(line, "a=candidate:"):
			cur.rawCands = append(cur.rawCands, strings.TrimPrefix(line, "a="))
		}
	}

	var out []webrtc.ICECandidateInit
	for _, sec := range sections {
		mid := sec.mid
		if mid == "" && bundleMasterMid != "" {
			mid = bundleMasterMid
		}
		idx := sec.idx
		for _, cand := range sec.rawCands {
			if sec.rtcpMux {
				fields := strings.Fields(cand)
				if len(fields) >= 2 && fields[1] == "2" {
					continue
				}
			}
			init := webrtc.ICECandidateInit{
				Candidate:     cand,
				SDPMLineIndex: &idx,
			}
			if mid != "" {
				mCopy := mid
				init.SDPMid = &mCopy
			}
			out = append(out, init)
		}
	}
	return out
}

// AddICECandidate adds a trickle ICE candidate, queueing it if RemoteDescription is not set yet.
func (s *Session) AddICECandidate(cand webrtc.ICECandidateInit) error {
	s.mu.Lock()
	if cand.Candidate != "" {
		s.remoteCandCount++
	}
	cnt := s.remoteCandCount
	queued := !s.remoteDescSet
	if queued {
		s.pendingCandidates = append(s.pendingCandidates, cand)
		s.mu.Unlock()
		if IsICEDebugEnabled() && cand.Candidate != "" {
			s.logger.Info("remote ICE candidate queued (before remote SDP)", "session", s.ID, "count", cnt, "cand", maskCandidateLine(cand.Candidate))
		}
		return nil
	}
	s.mu.Unlock()
	err := s.pc.AddICECandidate(cand)
	if IsICEDebugEnabled() && cand.Candidate != "" {
		if err != nil {
			s.logger.Warn("remote ICE candidate add failed", "session", s.ID, "count", cnt, "cand", maskCandidateLine(cand.Candidate), "err", err)
		} else {
			s.logger.Info("remote ICE candidate added", "session", s.ID, "count", cnt, "cand", maskCandidateLine(cand.Candidate))
		}
	}
	return err
}

func maskCandidateLine(line string) string {
	fields := strings.Fields(line)
	if len(fields) >= 6 {
		// Standard SDP candidate format: candidate:<foundation> <comp> <proto> <prio> <ip> <port> typ <type> ...
		fields[4] = maskCandidateIP(fields[4])
		if len(fields) > 8 {
			return strings.Join(fields[:8], " ")
		}
		return strings.Join(fields, " ")
	}
	return line
}

func (s *Session) verifyDTLSFingerprint() {
	s.mu.Lock()
	if s.dtlsVerified {
		s.mu.Unlock()
		return
	}
	expected := make(map[string]bool, len(s.expectedFPs))
	for k, v := range s.expectedFPs {
		expected[k] = v
	}
	s.mu.Unlock()

	sctp := s.pc.SCTP()
	if sctp == nil || sctp.Transport() == nil {
		return
	}
	cert := sctp.Transport().GetRemoteCertificate()
	if len(cert) == 0 {
		return
	}
	sum := sha256.Sum256(cert)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	actualFP := strings.Join(parts, ":")

	if !expected[actualFP] {
		s.logger.Error("DTLS fingerprint mismatch against signed SDP! Closing session.",
			"session", s.ID, "actual", actualFP)
		s.Close()
		return
	}

	s.mu.Lock()
	s.dtlsVerified = true
	s.mu.Unlock()
	s.logger.Info("DTLS remote certificate fingerprint verified against signed SDP", "session", s.ID)
}

func (s *Session) applyBWEFloorAndBoost(rawBps int) int {
	eff := rawBps
	floor := int(s.bweFloorBps.Load())
	if floor < bweMinBitrate {
		floor = bweMinBitrate
	}
	if eff < floor {
		eff = floor
	}
	return eff
}

func (s *Session) emitEffectiveBWE(bps int) {
	if s.closed.Load() || s.cb.OnBitrateEstimate == nil {
		return
	}
	prev := int(s.lastNotifiedBWE.Swap(int64(bps)))
	if prev != bps {
		s.cb.OnBitrateEstimate(bps)
	}
}

func (s *Session) measureRTMsAndLink() (rttMs float64, hasRTT bool) {
	if s.pc == nil {
		return -1, false
	}
	for _, st := range s.pc.GetStats() {
		if cp, ok := st.(webrtc.ICECandidatePairStats); ok {
			if cp.Nominated && cp.State == webrtc.StatsICECandidatePairStateSucceeded && cp.ResponsesReceived > 0 && cp.CurrentRoundTripTime > 0 {
				return cp.CurrentRoundTripTime * 1000.0, true
			}
		}
	}
	for _, st := range s.pc.GetStats() {
		if ri, ok := st.(webrtc.RemoteInboundRTPStreamStats); ok && ri.RoundTripTime > 0 {
			return ri.RoundTripTime * 1000.0, true
		}
	}
	return -1, false
}

func (s *Session) statsLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var tickCount int
	var prevTWCC uint64
	var prevLogTWCC uint64
	for {
		select {
		case <-s.stopStats:
			return
		case <-ticker.C:
			tickCount++
			s.updateBWESupervisor(tickCount, &prevTWCC, &prevLogTWCC)
			if tickCount%2 == 0 {
				s.checkSelectedPairAndNotify()
			}
		}
	}
}

// SetQualityHint updates Session's awareness of manual vs auto quality mode and preset ceiling
// so the pacer floor immediately tracks presetBitrate * 1.25 in manual mode.
func (s *Session) SetQualityHint(mode string) {
	uq, want, _ := parseQualityMode(mode)
	isManual := uq != "auto"
	s.manualMode.Store(isManual)
	if isManual {
		s.presetBitrateBps.Store(int64(want.BitrateBPS))
		if int(s.encoderBitrateBps.Load()) < want.BitrateBPS {
			s.encoderBitrateBps.Store(int64(want.BitrateBPS))
		}
	} else {
		s.presetBitrateBps.Store(int64(want.BitrateBPS))
	}
	s.syncPacerMinBitrate()
}

// UpdateEncoderState updates the actual bitrate currently applied to the video encoder
// and refreshes the pacer floor invariant (pacer >= 1.25 * encoderBitrate).
func (s *Session) UpdateEncoderState(presetTag string, appliedBps int) {
	if presetTag != "" {
		uq, want, _ := parseQualityMode(strings.SplitN(presetTag, ":", 2)[0])
		s.manualMode.Store(uq != "auto")
		if uq != "auto" {
			s.presetBitrateBps.Store(int64(want.BitrateBPS))
		}
	}
	if appliedBps > 0 {
		s.encoderBitrateBps.Store(int64(appliedBps))
	}
	s.syncPacerMinBitrate()
}

func (s *Session) computePacerMinBitrate() int {
	linkFloor := int(s.bweFloorBps.Load())
	if linkFloor < bweMinBitrate {
		linkFloor = bweMinBitrate
	}
	encBps := int(s.encoderBitrateBps.Load())
	if s.manualMode.Load() {
		presetBps := int(s.presetBitrateBps.Load())
		base := max(presetBps, encBps)
		if base <= 0 {
			base = bweInitialBitrate
		}
		return int(math.Ceil(float64(base) * pacerBurstFactor))
	}
	encFloor := 0
	if encBps > 0 {
		encFloor = int(math.Ceil(float64(encBps) * pacerBurstFactor))
	}
	return max(linkFloor, encFloor)
}

func (s *Session) syncPacerMinBitrate() {
	if s.bwe != nil && s.bwe.pacer != nil {
		s.bwe.pacer.SetMinBitrate(s.computePacerMinBitrate())
	}
}

func (s *Session) computeBWEStep(rawBWE int, usageStr string, avgLoss, rttMs float64, hasRTT bool, twcc1s uint64) (eff int, isLAN bool) {
	// LAN rule: RTT < 30 ms and loss < 1% -> bitrate floor >= 1.5 Mbps
	isLAN = hasRTT && rttMs < 30.0 && avgLoss < 0.01
	floor := bweMinBitrate
	if isLAN {
		floor = bweLANFloorBps
	}
	s.bweFloorBps.Store(int64(floor))

	// Escape GCC's 1.5*latestReceivedRate lock-in when network is clean (no overuse, loss < 1%).
	eff = max(rawBWE, floor)
	if usageStr == "overuse" || avgLoss >= 0.01 {
		s.cleanBWESec = 0
		s.boostedBWE = 0
	} else if twcc1s > 0 {
		s.cleanBWESec++
		if s.cleanBWESec >= 2 && eff < bweMaxBitrate {
			base := s.boostedBWE
			if base < eff {
				base = eff
			}
			next := int(float64(base) * 1.45)
			if next < base+400_000 {
				next = base + 400_000
			}
			if next > bweMaxBitrate {
				next = bweMaxBitrate
			}
			s.boostedBWE = next
			eff = next
		} else if s.boostedBWE > eff {
			eff = s.boostedBWE
		}
	} else if s.boostedBWE > eff {
		eff = s.boostedBWE
	}

	if s.bwe != nil && s.bwe.pacer != nil {
		s.bwe.pacer.SetMinBitrate(s.computePacerMinBitrate())
		if s.boostedBWE > rawBWE {
			s.bwe.pacer.SetTargetBitrate(eff)
		}
	}
	s.emitEffectiveBWE(eff)
	return eff, isLAN
}

func (s *Session) updateBWESupervisor(tickCount int, prevTWCC, prevLogTWCC *uint64) {
	curTWCC := s.twccRecvTotal.Load()
	twcc1s := curTWCC - *prevTWCC
	*prevTWCC = curTWCC
	if s.cb.OnTWCCFeedback != nil && twcc1s > 0 {
		s.cb.OnTWCCFeedback(curTWCC)
	}

	rttMs, hasRTT := s.measureRTMsAndLink()
	rawBWE := bweInitialBitrate
	avgLoss := 0.0
	usageStr := "normal"
	if s.bwe != nil {
		rawBWE = int(s.bwe.rawBWE.Load())
		if s.bwe.est != nil {
			stats := s.bwe.est.GetStats()
			if l, ok := stats["averageLoss"].(float64); ok {
				avgLoss = l
			}
			if u, ok := stats["usage"]; ok {
				usageStr = fmt.Sprint(u)
			}
		}
	}

	eff, isLAN := s.computeBWEStep(rawBWE, usageStr, avgLoss, rttMs, hasRTT, twcc1s)

	if tickCount%5 == 0 {
		twcc5s := curTWCC - *prevLogTWCC
		*prevLogTWCC = curTWCC
		s.logger.Info("session BWE status (5s)",
			"session", s.ID,
			"rawBweBps", rawBWE,
			"effBweBps", eff,
			"rttMs", fmt.Sprintf("%.1f", rttMs),
			"lossPct", fmt.Sprintf("%.2f", avgLoss*100),
			"usage", usageStr,
			"isLAN", isLAN,
			"twcc5s", twcc5s,
		)
	}
}

func (s *Session) checkSelectedPairAndNotify() {
	if s.closed.Load() {
		return
	}
	sctp := s.pc.SCTP()
	if sctp == nil || sctp.Transport() == nil || sctp.Transport().ICETransport() == nil {
		return
	}
	pair, err := sctp.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		return
	}

	connType := fmt.Sprintf("P2P (%s<->%s)", pair.Local.Typ.String(), pair.Remote.Typ.String())
	s.mu.Lock()
	shouldNotify := !s.connectedNotified
	if shouldNotify {
		s.connectedNotified = true
	}
	s.mu.Unlock()
	if shouldNotify && s.cb.OnConnected != nil {
		s.cb.OnConnected(s.ID, s.PeerPub, connType)
	}

	s.sendCtlJSON(map[string]any{
		"t":          "net",
		"localType":  pair.Local.Typ.String(),
		"remoteType": pair.Remote.Typ.String(),
		"localAddr":  fmt.Sprintf("%s:%d", pair.Local.Address, pair.Local.Port),
		"remoteAddr": fmt.Sprintf("%s:%d", pair.Remote.Address, pair.Remote.Port),
	})
}

// Close shuts down the PeerConnection and background stats loop cleanly.
func (s *Session) Close() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	if !s.iceConnected.Load() {
		s.sendICEFailedDiagOnce("session_closed_before_ice_connected")
	}
	if s.cb.OnRemoteInput != nil {
		s.cb.OnRemoteInput("release_all", nil)
	} else if s.inputCtrl != nil {
		s.inputCtrl.ReleaseAll()
	}
	s.abortAllFileTransfers()
	if s.unsubBWE != nil {
		s.unsubBWE()
	}
	removeBWEBinding(s.pcID)
	close(s.stopStats)
	_ = s.pc.Close()
	if s.cb.OnClosed != nil {
		s.cb.OnClosed(s.ID)
	}
}

// extractSDPFingerprints parses all "a=fingerprint:sha-256 XX:YY:..." lines from an SDP.
func extractSDPFingerprints(sdp string) map[string]bool {
	out := make(map[string]bool)
	for _, line := range strings.Split(sdp, "\n") {
		line = strings.TrimSpace(line)
		const prefix = "a=fingerprint:sha-256 "
		if strings.HasPrefix(strings.ToLower(line), prefix) {
			fp := strings.ToUpper(strings.TrimSpace(line[len(prefix):]))
			if fp != "" {
				out[fp] = true
			}
		}
	}
	return out
}

// WaitReady blocks until the ctl DataChannel opens or ctx expires (helper for tests).
func (s *Session) WaitReady(ctx context.Context) error {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		s.mu.Lock()
		dc := s.ctlDC
		s.mu.Unlock()
		if dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// AttachVideoTrack adds a TrackLocalStaticSample (H.264) to the PeerConnection
// and starts an RTCP reader goroutine to trigger OnPLI on PLI/FIR packets.
func (s *Session) AttachVideoTrack(track *webrtc.TrackLocalStaticSample) error {
	sender, err := s.pc.AddTrack(track)
	if err != nil {
		return fmt.Errorf("add video track: %w", err)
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
			for _, pkt := range pkts {
				switch pkt.(type) {
				case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
					if s.cb.OnPLI != nil {
						s.cb.OnPLI()
					}
				case *rtcp.TransportLayerCC:
					s.twccRecvTotal.Add(1)
				}
			}
		}
	}()
	return nil
}

// SendHostStats sends per-second Host capture/convert/encode telemetry over the ctl DataChannel.
func (s *Session) SendHostStats(st HostPipelineStats) {
	if st.AppliedBitrateKbps > 0 || st.Preset != "" {
		s.UpdateEncoderState(st.Preset, st.AppliedBitrateKbps*1000)
	}
	s.sendCtlJSON(map[string]any{
		"t":        "hstats",
		"capMs":    st.CapMs,
		"convMs":   st.ConvMs,
		"encMs":    st.EncMs,
		"writeMs":  st.WriteMs,
		"avgBytes": st.AvgBytes,
		"capFps":   st.CapFPS,
		"encFps":   st.EncFPS,
		"dropped":  st.Dropped,
		"backend":   st.Backend,
		"encoder":   st.Encoder,
		"encReason": st.EncReason,
		"width":     st.Width,
		"height":    st.Height,
		"desktop":      st.Desktop,
		"estKbps":      st.EstBitrateKbps,
		"appliedKbps":  st.AppliedBitrateKbps,
		"preset":       st.Preset,
		"ladderIdx":    st.LadderIdx,
		"capTargetFps": st.CapTargetFPS,
	})
}

// SendCursorPos sends normalized Host cursor position (0..65535) over the unordered `mouse` DataChannel.
func (s *Session) SendCursorPos(x, y uint16) {
	s.mu.Lock()
	dc := s.mouseDC
	s.mu.Unlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	var pkt [5]byte
	pkt[0] = 2
	binary.BigEndian.PutUint16(pkt[1:3], x)
	binary.BigEndian.PutUint16(pkt[3:5], y)
	_ = dc.Send(pkt[:])
}

// SendCursorShape sends a cached cursor bitmap+hotspot over the `ctl` DataChannel when cursor shape changes.
func (s *Session) SendCursorShape(sh capture.CursorShape) {
	s.sendCtlJSON(map[string]any{
		"t":   "cur",
		"id":  sh.ID,
		"vis": sh.Visible,
		"w":   sh.Width,
		"h":   sh.Height,
		"hx":  sh.HotX,
		"hy":  sh.HotY,
		"png": sh.PNG,
	})
}

// SendDesktopState notifies the Controller of the active Windows desktop name
// and whether a desktop transition or agent restart is currently in progress.
func (s *Session) SendDesktopState(name string, switching bool) {
	s.sendCtlJSON(map[string]any{
		"t":         "desktop",
		"name":      name,
		"switching": switching,
	})
}

// SendClipboard forwards a Host clipboard text update to the connected Controller.
func (s *Session) SendClipboard(text string) {
	if len(text) == 0 || len(text) > 1024*1024 {
		return
	}
	s.sendCtlJSON(map[string]any{
		"t":    "clip",
		"text": text,
	})
}

// SetVideoCongested informs the file sender when video FPS has dropped >30% below target.
func (s *Session) SetVideoCongested(congested bool) {
	s.videoUnderTarget.Store(congested)
}

func (s *Session) withFileUser(fn func(profileDir string) error) error {
	if s.cb.FileOpWrapper != nil {
		return s.cb.FileOpWrapper(fn)
	}
	return fn("")
}

func (s *Session) allowedRootsFor(profileDir string) []files.RootEntry {
	if profileDir != "" {
		return files.AllowedRootsForProfile(profileDir)
	}
	return files.AllowedRoots()
}

func (s *Session) downloadDirFor(profileDir string) string {
	if s.cb.FileDownloadDir != "" {
		return s.cb.FileDownloadDir
	}
	if profileDir != "" {
		return files.DownloadDirForProfile(profileDir)
	}
	return files.DefaultDownloadDir()
}

func (s *Session) sendFileError(idHex, reason string) {
	s.sendCtlJSON(map[string]any{
		"t":      "ferror",
		"id":     idHex,
		"msg":    reason,
		"reason": reason,
	})
}

func (s *Session) handleFileUploadStart(idHex, name string, size int64) {
	if idHex == "" || name == "" || size < 0 {
		s.sendFileError(idHex, "tham số fstart không hợp lệ")
		return
	}
	var rec *files.Receiver
	err := s.withFileUser(func(profileDir string) error {
		dir := s.downloadDirFor(profileDir)
		var rErr error
		rec, rErr = files.NewReceiver(dir, idHex, name, size)
		return rErr
	})
	if err != nil {
		s.logger.Warn("fstart failed", "id", idHex, "name", name, "err", err)
		s.sendFileError(idHex, err.Error())
		return
	}
	s.fileMu.Lock()
	if old, ok := s.fileReceivers[idHex]; ok {
		old.Abort()
	}
	s.fileReceivers[idHex] = rec
	s.fileMu.Unlock()
	s.sendCtlJSON(map[string]any{"t": "fready", "id": idHex, "ok": true})
}

func (s *Session) setupFileUploadChannel(idHex string, dc *webrtc.DataChannel) {
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if msg.IsString {
			return
		}
		_, seq, payload, err := files.DecodeChunkFrame(msg.Data)
		if err != nil {
			s.handleFileCancel(idHex)
			s.sendCtlJSON(map[string]any{"t": "ferror", "id": idHex, "msg": err.Error()})
			return
		}
		s.fileMu.Lock()
		rec := s.fileReceivers[idHex]
		s.fileMu.Unlock()
		if rec == nil {
			return
		}
		if err := rec.WriteChunk(seq, payload); err != nil {
			s.handleFileCancel(idHex)
			s.sendCtlJSON(map[string]any{"t": "ferror", "id": idHex, "msg": err.Error()})
		}
	})
	dc.OnClose(func() {
		// If channel closes before fend finished, delete incomplete .part file
		s.fileMu.Lock()
		rec, exists := s.fileReceivers[idHex]
		if exists {
			delete(s.fileReceivers, idHex)
		}
		s.fileMu.Unlock()
		if exists && rec != nil {
			rec.Abort()
		}
	})
}

func (s *Session) handleFileUploadEnd(idHex, expectedSHA256 string, wantBytes int64, wantChunks uint32) {
	s.fileMu.Lock()
	rec, ok := s.fileReceivers[idHex]
	s.fileMu.Unlock()
	if !ok || rec == nil {
		s.sendFileError(idHex, "không tìm thấy phiên truyền tệp")
		return
	}

	// Wait for any trailing chunks on `file-<id>` to arrive before finalizing,
	// since `fend` travels on `ctl` (a separate SCTP stream).
	targetBytes := rec.Expected
	if wantBytes > 0 {
		targetBytes = wantBytes
	}
	gotBytes, gotChunks := rec.WaitUntilReceived(targetBytes, wantChunks, 15*time.Second)

	s.fileMu.Lock()
	delete(s.fileReceivers, idHex)
	s.fileMu.Unlock()

	err := s.withFileUser(func(_ string) error {
		return rec.Finish(expectedSHA256)
	})
	if err != nil {
		s.logger.Warn("fend finish failed",
			"id", idHex,
			"file", rec.FinalName,
			"expectedBytes", targetBytes,
			"receivedBytes", gotBytes,
			"expectedChunks", wantChunks,
			"receivedChunks", gotChunks,
			"err", err,
		)
		if strings.Contains(err.Error(), "sha256 mismatch") {
			s.sendFileError(idHex, "Tệp bị lỗi khi truyền, hãy thử lại")
		} else {
			s.sendFileError(idHex, err.Error())
		}
		return
	}
	s.sendCtlJSON(map[string]any{"t": "fack", "id": idHex, "ok": true, "savedName": rec.FinalName})
	if s.cb.OnFileReceived != nil {
		s.cb.OnFileReceived(rec.FinalName, rec.FinalPath)
	}
}

// SendFilePush notifies the connected Controller that the Host user right-clicked
// files via Windows "Send to -> MiniRemote" and offers them for download.
func (s *Session) SendFilePush(entries []files.Entry) {
	if len(entries) == 0 {
		return
	}
	s.fileMu.Lock()
	for _, e := range entries {
		s.sendtoAllowed[strings.ToLower(e.Path)] = true
	}
	s.fileMu.Unlock()
	s.sendCtlJSON(map[string]any{
		"t":     "fpush",
		"files": entries,
	})
}

func (s *Session) handleFileDownloadRequest(idHex, rawPath string) {
	var (
		validPath string
		info      os.FileInfo
	)
	s.fileMu.Lock()
	isSendTo := s.sendtoAllowed[strings.ToLower(rawPath)]
	s.fileMu.Unlock()

	err := s.withFileUser(func(profileDir string) error {
		var vp string
		if isSendTo {
			vp = rawPath
		} else {
			roots := s.allowedRootsFor(profileDir)
			var vErr error
			vp, vErr = files.ValidatePath(rawPath, roots)
			if vErr != nil {
				return vErr
			}
		}
		fi, sErr := os.Stat(vp)
		if sErr != nil || fi.IsDir() {
			return errors.New("không đọc được tệp")
		}
		validPath = vp
		info = fi
		return nil
	})
	if err != nil {
		s.logger.Warn("fget failed", "id", idHex, "path", rawPath, "err", err)
		s.sendFileError(idHex, err.Error())
		return
	}

	s.sendCtlJSON(map[string]any{
		"t":    "fstart",
		"id":   idHex,
		"name": info.Name(),
		"size": info.Size(),
		"dir":  "down",
	})

	s.fileMu.Lock()
	dc, hasDC := s.fileDownChans[idHex]
	if !hasDC {
		s.fileDownPending[idHex] = validPath
		s.fileMu.Unlock()
		return
	}
	delete(s.fileDownChans, idHex)
	s.fileMu.Unlock()

	go s.streamFileDownload(idHex, validPath, dc)
}

func (s *Session) setupFileDownloadChannel(idHex string, dc *webrtc.DataChannel) {
	dc.OnOpen(func() {
		s.fileMu.Lock()
		pendingPath, hasPath := s.fileDownPending[idHex]
		if hasPath {
			delete(s.fileDownPending, idHex)
			s.fileMu.Unlock()
			go s.streamFileDownload(idHex, pendingPath, dc)
			return
		}
		s.fileDownChans[idHex] = dc
		s.fileMu.Unlock()
	})
	dc.OnClose(func() {
		s.handleFileCancel(idHex)
	})
}

func (s *Session) streamFileDownload(idHex, filePath string, dc *webrtc.DataChannel) {
	ctx, cancel := context.WithCancel(context.Background())
	s.fileMu.Lock()
	s.fileCancels[idHex] = cancel
	s.fileMu.Unlock()
	defer func() {
		cancel()
		s.fileMu.Lock()
		delete(s.fileCancels, idHex)
		s.fileMu.Unlock()
	}()

	var maxMsg uint32
	if sctp := s.pc.SCTP(); sctp != nil {
		maxMsg = sctp.GetCapabilities().MaxMessageSize
	}
	chunkSize := files.ChooseChunkSize(maxMsg)

	paceFn := func() time.Duration {
		if s.videoUnderTarget.Load() && !s.filePriority.Load() {
			return 8 * time.Millisecond
		}
		return 0
	}

	var shaHex string
	err := s.withFileUser(func(_ string) error {
		var sErr error
		shaHex, sErr = files.SendFileOverDataChannel(ctx, dc, filePath, idHex, chunkSize, paceFn)
		return sErr
	})
	if err != nil {
		if ctx.Err() == nil {
			s.sendFileError(idHex, err.Error())
		}
		return
	}
	s.sendCtlJSON(map[string]any{"t": "fend", "id": idHex, "sha256": shaHex})
}

func (s *Session) handleFileCancel(idHex string) {
	s.fileMu.Lock()
	if rec, ok := s.fileReceivers[idHex]; ok {
		delete(s.fileReceivers, idHex)
		rec.Abort()
	}
	if cancel, ok := s.fileCancels[idHex]; ok {
		delete(s.fileCancels, idHex)
		cancel()
	}
	delete(s.fileDownPending, idHex)
	delete(s.fileDownChans, idHex)
	s.fileMu.Unlock()
}

func (s *Session) abortAllFileTransfers() {
	s.fileMu.Lock()
	for id, rec := range s.fileReceivers {
		rec.Abort()
		delete(s.fileReceivers, id)
	}
	for id, cancel := range s.fileCancels {
		cancel()
		delete(s.fileCancels, id)
	}
	s.fileDownPending = make(map[string]string)
	s.fileDownChans = make(map[string]*webrtc.DataChannel)
	s.fileMu.Unlock()
}
