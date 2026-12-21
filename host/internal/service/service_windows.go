//go:build windows

package service

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"miniremote/host/internal/capture"
	"miniremote/host/internal/config"
	"miniremote/host/internal/encode"
	"miniremote/host/internal/files"
	"miniremote/host/internal/identity"
	"miniremote/host/internal/ipc"
	"miniremote/host/internal/lnaprobe"
	"miniremote/host/internal/localui"
	"miniremote/host/internal/logrot"
	"miniremote/host/internal/netmap"
	"miniremote/host/internal/peer"
	mrsig "miniremote/host/internal/signal"
	"miniremote/host/internal/updater"
	"miniremote/host/internal/webui"
	"miniremote/host/internal/winutil"
)

var currentAppVersion = "1.0.0"

// SetAppVersion sets the Host version string injected at build time.
func SetAppVersion(v string) {
	if strings.TrimSpace(v) != "" {
		currentAppVersion = strings.TrimSpace(v)
	}
}

const (
	wtsConsoleConnect    = 1
	wtsConsoleDisconnect = 2
	wtsSessionLogon      = 5
	wtsSessionLogoff     = 6
	wtsSessionLock       = 7
	wtsSessionUnlock     = 8

	pbtAPMResumeSuspend   = 7
	pbtAPMResumeAutomatic = 18

	errNeedWindowsLogin = "Cần đăng nhập Windows để dùng tính năng này"
)

type wtsSessionNotification struct {
	Size      uint32
	SessionID uint32
}

// RunEntrypoint runs MiniRemote as a Windows Service under SCM (or foreground if invoked interactively).
func RunEntrypoint(dataDir string) error {
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}
	isSvc, err := svc.IsWindowsService()
	if err == nil && isSvc {
		return svc.Run(ServiceName, &windowsServiceHandler{dataDir: dataDir})
	}
	// Interactive fallback for debugging `mrhost.exe service` directly.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt, err := newRuntime(dataDir)
	if err != nil {
		return err
	}
	return rt.Run(ctx)
}

type windowsServiceHandler struct {
	dataDir string
}

func (h *windowsServiceHandler) Execute(args []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPreShutdown | svc.AcceptSessionChange | svc.AcceptPowerEvent
	status <- svc.Status{State: svc.StartPending}

	rt, err := newRuntime(h.dataDir)
	if err != nil {
		status <- svc.Status{State: svc.Stopped}
		return false, 1
	}

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- rt.Run(ctx)
	}()

	status <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case err := <-doneCh:
			cancel()
			status <- svc.Status{State: svc.Stopped}
			if err != nil {
				return false, 1
			}
			return false, 0

		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown, svc.PreShutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				<-doneCh
				status <- svc.Status{State: svc.Stopped}
				return false, 0
			case svc.SessionChange:
				sid := winutil.ActiveConsoleSessionID()
				if c.EventData != 0 {
					n := (*wtsSessionNotification)(unsafe.Pointer(c.EventData))
					sid = n.SessionID
				}
				rt.HandleWTSSessionEvent(c.EventType, sid)
			case svc.PowerEvent:
				if c.EventType == pbtAPMResumeAutomatic || c.EventType == pbtAPMResumeSuspend {
					rt.HandlePowerResume()
				}
			}
		}
	}
}

type serviceRuntime struct {
	dataDir string
	selfExe string
	logger  *slog.Logger
	rotLog  *logrot.Writer

	cfgMu        sync.RWMutex
	cfg          *config.Config
	id           *identity.Identity
	trustedStore *config.TrustedStore
	uiSrv        *localui.Server
	upd          *updater.Updater

	sessMu     sync.Mutex
	sessions   map[string]*peer.Session
	tracks     map[string]*webrtc.TrackLocalStaticSample
	activeMeta map[string]sessionMeta
	lastPreset string

	sup        *AgentSupervisor
	videoSlot  *ipc.LatestVideoSlot
	agentMu    sync.Mutex
	agentConn  *ipc.FrameConn
	agentProc  windows.Handle
	agentPipe  *ipc.PipeListener
	agentSID   uint32
	trayProc   windows.Handle

	trayMu         sync.Mutex
	trayClients    map[*ipc.FrameConn]struct{}
	selftestClipCh chan ipc.ControlPayload

	netMu       sync.Mutex
	portMapping *netmap.Mapping
	udpConn     net.PacketConn
	mux         *mrsig.Multiplexer
	udpMuxStat  atomic.Pointer[peer.UDPMuxStatus]

	paused         atomic.Bool
	publishPresFn  func(state string)
	eventCh        chan func()
}

type sessionMeta struct {
	peerPub   string
	device    string
	connType  string
	startedAt time.Time
}

func newRuntime(dataDir string) (*serviceRuntime, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, "logs"), 0700); err != nil {
		return nil, err
	}
	rot, err := logrot.Open(filepath.Join(dataDir, "logs", "service.log"), 5*1024*1024, 5)
	var logger *slog.Logger
	if err == nil {
		logger = slog.New(slog.NewTextHandler(rot, &slog.HandlerOptions{Level: slog.LevelInfo}))
	} else {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}

	selfExe, err := os.Executable()
	if err != nil {
		return nil, err
	}

	return &serviceRuntime{
		dataDir:     dataDir,
		selfExe:     selfExe,
		logger:      logger,
		rotLog:      rot,
		sessions:    make(map[string]*peer.Session),
		tracks:      make(map[string]*webrtc.TrackLocalStaticSample),
		activeMeta:  make(map[string]sessionMeta),
		lastPreset:  "fast",
		videoSlot:      ipc.NewLatestVideoSlot(),
		trayClients:    make(map[*ipc.FrameConn]struct{}),
		selftestClipCh: make(chan ipc.ControlPayload, 1),
		eventCh:        make(chan func(), 32),
	}, nil
}

func (r *serviceRuntime) Run(ctx context.Context) error {
	if r.rotLog != nil {
		defer r.rotLog.Close()
	}

	// Acquire Global\MiniRemoteHost mutex so service and run-console never run concurrently.
	mutexH, err := winutil.AcquireHostMutex()
	if err != nil {
		r.logger.Error("another MiniRemote host instance is already running", "err", err)
		return err
	}
	defer winutil.ReleaseMutex(mutexH)

	r.logger.Info("MiniRemote Windows Service starting", "dataDir", r.dataDir, "exe", r.selfExe)
	// Clean up any leftover mrhost.exe.old from a previous in-place update.
	_ = os.Remove(r.selfExe + ".old")

	cfg, err := config.LoadConfig(r.dataDir)
	if err != nil {
		r.logger.Error("load config failed", "err", err)
		return err
	}
	id, _, err := config.LoadOrCreateIdentity(r.dataDir)
	if err != nil {
		r.logger.Error("load identity failed", "err", err)
		return err
	}
	trustedStore, err := config.LoadTrustedStore(r.dataDir)
	if err != nil {
		r.logger.Error("load trusted store failed", "err", err)
		return err
	}
	r.cfg = cfg
	r.id = id
	r.trustedStore = trustedStore

	// Initialize signed auto-updater
	r.upd = updater.New(updater.Options{
		CurrentVersion: currentAppVersion,
		Repo:           cfg.Update.Repo,
		DataDir:        r.dataDir,
		AutoUpdate:     cfg.Update.IsAutoUpdateEnabled(),
		ActiveSessions: r.activeSessionCount,
		Logger:         r.logger,
	})
	go r.upd.RunLoop(ctx)

	// Periodically retry downloading Cisco OpenH264 DLL if missing (e.g. installed while offline)
	go r.ensureOpenH264Loop(ctx)

	// Start Local Management UI (127.0.0.1 random port + bearer token)
	uiSrv, err := localui.Start(localui.Backend{
		HostName: r.getHostName,
		HostID:   func() string { return r.id.HostID() },
		Version:  func() string { return currentAppVersion },
		OpenH264Status: func() string {
			present, verified, _ := encode.OpenH264Status(InstallDir, filepath.Dir(r.selfExe))
			if present && verified {
				return "Sẵn sàng (đã xác minh SHA-256)"
			}
			if present {
				return "Sai SHA-256 (đang thử tải lại)"
			}
			return "Chưa tải (tạm dùng MF HW, sẽ tự tải lại)"
		},
		UDPMuxStatus: func() any {
			if st := r.udpMuxStat.Load(); st != nil {
				return *st
			}
			return nil
		},
		UpdateStatus: func() any {
			return r.upd.Status()
		},
		CheckUpdate: func() (any, error) {
			msg, err := r.triggerUpdateCheck(ctx)
			st := r.upd.Status()
			if err != nil {
				return st, err
			}
			if msg != "" && st.AvailableNotes == "" && st.AvailableVersion == "" {
				return st, nil
			}
			return st, nil
		},
		ActiveDevice: r.activeDeviceName,
		ListPeers:    func() []config.TrustedPeer { return r.trustedStore.List() },
		RecentLogs:   func() []string { return config.ReadRecentSessionLogs(r.dataDir, 40) },
		CreatePair:   func() (string, int64, error) { return r.mintPairCode("") },
		RevokePeer:   r.revokeAndDisconnect,
		RenamePeer: func(signPub, newName string) error {
			r.trustedStore.Rename(signPub, newName)
			return nil
		},
		RenameHost: func(newName string) error {
			if err := config.SaveHostName(r.dataDir, newName); err != nil {
				return err
			}
			r.cfgMu.Lock()
			r.cfg.HostName = newName
			r.cfgMu.Unlock()
			return nil
		},
		DisconnectNow: r.disconnectAll,
		ApplyUpdateNow: r.applyUpdateNow,
		IsPaused:  func() bool { return r.paused.Load() },
		SetPaused: r.setPaused,
	})
	var hostAPI http.Handler
	if err != nil {
		r.logger.Warn("local management UI failed to start", "err", err)
	} else {
		r.uiSrv = uiSrv
		hostAPI = uiSrv.APIHandler()
		defer uiSrv.Close()
		r.logger.Info("local management UI listening")
	}

	// Start the unified MiniRemote app (controller + "this computer" management) on fixed loopback port 127.0.0.1:48765/app/
	var ctrlSrv *webui.Server
	if cs, cErr := webui.Start(webui.DefaultControllerPort, r.id.SignPubB64(), hostAPI); cErr != nil {
		r.logger.Warn("embedded controller webui failed to start", "err", cErr)
	} else {
		ctrlSrv = cs
		defer ctrlSrv.Close()
		r.logger.Info("embedded controller webui listening", "url", ctrlSrv.URL())
	}

	// Start LAN-only LNA probe endpoint (GET/OPTIONS /lna-probe -> 204) on private LAN IPv4 / global IPv6.
	// Never bound to 0.0.0.0 and never mapped via UPnP.
	var lnaProbeURLs []string
	lnaPort := cfg.EffectiveLNAProbePort()
	if ps, pErr := lnaprobe.Start(lnaprobe.Options{
		Port:            lnaPort,
		IgnoreInterface: cfg.ShouldIgnoreInterface,
		TempIPv6:        peer.TempIPv6Set(),
		Logger:          r.logger,
	}); pErr != nil {
		r.logger.Warn("LAN lna-probe server failed to start", "port", lnaPort, "err", pErr)
	} else {
		defer ps.Close()
		lnaProbeURLs = ps.URLs()
		r.logger.Info("LAN lna-probe server listening", "port", ps.Port(), "endpoints", len(lnaProbeURLs))
	}

	// Sync dynamic ICE debug flag (<dataDir>/debug_ice.flag) without requiring service restart.
	peer.SyncICEDebugFlagFile(r.dataDir)
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				peer.SyncICEDebugFlagFile(r.dataDir)
			}
		}
	}()

	// Fixed UDP port: first run UPnP/NAT-PMP + STUN verification on a temporary udp4 socket,
	// close it cleanly, then bind per-interface dual-stack IPv4 + IPv6 MultiUDPMux on icePort
	// (avoids Pion's unspecified [::] UDPMux clobbering IPv4 addresses on Windows IPV6_V6ONLY).
	icePort, icePortErr := config.EnsureICEPort(r.dataDir, cfg)
	var udpMux ice.UDPMux
	var dualMux *peer.DualStackUDPMux
	var mappedPublicIP string
	upnpSummary := "unavailable"
	muxStatus := peer.UDPMuxStatus{Port: icePort}
	if icePortErr != nil {
		r.logger.Warn("could not persist icePort", "port", icePort, "err", icePortErr)
	}
	if icePort <= 0 {
		muxStatus.Error = fmt.Sprintf("không chọn được cổng UDP cố định (%v)", icePortErr)
		r.logger.Warn("fixed ICE UDPMux skipped: invalid icePort; falling back to ephemeral ports", "port", icePort, "err", icePortErr)
	} else {
		var probeErr error
		if probeConn, lErr := net.ListenPacket("udp4", fmt.Sprintf(":%d", icePort)); lErr == nil {
			stunVerify := netmap.MakeSTUNVerifier(probeConn, cfg.Network.STUNServers)
			pm := netmap.MapUDP(ctx, icePort, stunVerify, r.logger)
			_ = probeConn.Close()
			r.portMapping = pm
			if pm != nil {
				defer pm.Close()
				if pm.Res.OK {
					mappedPublicIP = pm.Res.ExternalIP
					upnpSummary = fmt.Sprintf("OK (%s, port %d)", pm.Res.Method, icePort)
					pm.StartRenew(ctx)
					r.logger.Info("UPnP/NAT-PMP mapped", "port", icePort)
				} else if pm.Res.Note != "" {
					upnpSummary = pm.Res.Note
				}
			}
		} else {
			probeErr = lErr
			r.logger.Warn("UPnP probe socket bind failed on ICE port", "port", icePort, "err", lErr)
		}
		dm, dmErr := peer.NewDualStackUDPMux(icePort, cfg, nil, r.logger)
		if dmErr != nil {
			if probeErr != nil {
				muxStatus.Error = fmt.Sprintf("%v (probe: %v)", dmErr, probeErr)
			} else {
				muxStatus.Error = dmErr.Error()
			}
			r.logger.Warn("dual-stack ICE UDPMux failed; falling back to ephemeral ports", "port", icePort, "err", muxStatus.Error)
		} else {
			dualMux = dm
			udpMux = dm.Mux
			defer dualMux.Close()
			muxStatus.Active = true
			muxStatus.IPv4Sockets = len(dm.IPv4Conns)
			muxStatus.IPv6Sockets = len(dm.IPv6Conns)
			muxStatus.PartialBindErrors = dm.PartialBindErrors
			if len(dm.PartialBindErrors) > 0 {
				r.logger.Warn("dual-stack ICE UDPMux partial bind warnings", "port", icePort, "errors", dm.PartialBindErrors)
			}
			r.logger.Info("dual-stack ICE UDPMux ready", "port", icePort, "ipv4Sockets", len(dm.IPv4Conns), "ipv6Sockets", len(dm.IPv6Conns))
		}
	}
	r.udpMuxStat.Store(&muxStatus)
	ctrlSrv.SetUDPMuxStatus(muxStatus)

	var allowedIPs map[string]bool
	mappedExtPort := icePort
	if dualMux != nil {
		allowedIPs = dualMux.AllowedIPMap
		if stIP, stPort := dualMux.DiscoverPublicIPv4(ctx, cfg.Network.STUNServers); stIP != "" && stPort > 0 {
			mappedPublicIP = stIP
			mappedExtPort = stPort
			r.logger.Info("STUN via fixed UDPMux port verified", "localPort", icePort, "extPort", stPort)
		}
	}

	buildSessionAPI := func(pubIP string, extPort int) *webrtc.API {
		return peer.NewAPIWithConfig(peer.APIOptions{
			Config:             cfg,
			UDPMux:             udpMux,
			MappedPublicIP:     pubIP,
			MappedExternalPort: extPort,
			LocalFixedPort:     icePort,
			AllowedIPs:         allowedIPs,
			RegisterH264:       true,
			Logger:             r.logger,
		})
	}
	rtcAPI := buildSessionAPI(mappedPublicIP, mappedExtPort)
	hostTopic := id.Topic()
	verifier := mrsig.NewVerifier(id, trustedStore.Lookup)
	invalidLimiter := mrsig.NewInvalidRateLimiter(30)

	var pairMu sync.Mutex
	var mux *mrsig.Multiplexer

	sendEncrypted := func(peerSignPub string, peerBox [32]byte, payload any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			return
		}
		env, err := mrsig.SealEnvelope(id, peerSignPub, peerBox, raw, nil)
		if err != nil {
			return
		}
		ctrlTopic := identity.TopicFromPubB64(peerSignPub)
		mqttReply := mrsig.MQTTTopicControllerIn(hostTopic, ctrlTopic)
		if mux != nil {
			_, _ = mux.Publish(ctx, ctrlTopic, mqttReply, env)
		}
	}

	buildSTUNList := func() []map[string]any {
		out := make([]map[string]any, 0, len(cfg.Network.STUNServers))
		for _, u := range cfg.Network.STUNServers {
			out = append(out, map[string]any{"urls": []string{u}})
		}
		return out
	}

	nostrRelays := mrsig.DefaultNostrRelays
	if len(cfg.Signal.NostrRelays) > 0 {
		nostrRelays = cfg.Signal.NostrRelays
	}
	mqttBrokers := mrsig.DefaultMQTTBrokers
	if len(cfg.Signal.MQTTBrokers) > 0 {
		mqttBrokers = cfg.Signal.MQTTBrokers
	}

	mux = mrsig.NewMultiplexer(mrsig.MuxConfig{
		NostrRelays:   nostrRelays,
		MQTTBrokers:   mqttBrokers,
		NostrSec:      id.NostrSec,
		NostrSubTopic: hostTopic,
		MQTTSubTopics: []string{mrsig.MQTTTopicHostIn(hostTopic)},
		Logger:        r.logger,
		OnMessage: func(d mrsig.Delivery) {
			plain, isTrusted, err := verifier.Open(d.Envelope)
			if err != nil {
				if invalidLimiter.Allow(time.Now()) {
					r.logger.Debug("dropped invalid envelope", "via", d.SourceKind, "err", err)
				}
				return
			}
			var msg struct {
				Type       string `json:"type"`
				PairToken  string `json:"pairToken"`
				DeviceName string `json:"deviceName"`
				CtrlBoxPub string `json:"ctrlBoxPub"`
				SentAt     int64  `json:"sentAt"`
				Seq        int    `json:"seq"`
				SessionID  string `json:"sessionId"`
				Caps       struct {
					Video []string `json:"video"`
				} `json:"caps"`
				SDP       string                  `json:"sdp"`
				Candidate webrtc.ICECandidateInit `json:"candidate"`
			}
			if err := json.Unmarshal(plain, &msg); err != nil {
				return
			}

			switch msg.Type {
			case "pair":
				pairMu.Lock()
				_, already := trustedStore.Lookup(d.Envelope.From)
				validTok, invitedBy := config.ConsumePairTokenWithActor(r.dataDir, msg.PairToken, time.Now().Unix())
				var peerBox [32]byte
				okPair := false
				if already || validTok {
					if pk, decErr := identity.DecodePubKey32(msg.CtrlBoxPub); decErr == nil {
						if err := trustedStore.Add(config.TrustedPeer{
							SignPub:    d.Envelope.From,
							BoxPub:     msg.CtrlBoxPub,
							DeviceName: msg.DeviceName,
							InvitedBy:  invitedBy,
						}); err == nil {
							peerBox = pk
							okPair = true
							if invitedBy != "" {
								config.LogInviteEvent(r.dataDir, invitedBy, msg.DeviceName)
							}
							r.logger.Info("controller paired", "device", msg.DeviceName)
						}
					}
				}
				pairMu.Unlock()
				if okPair {
					sendEncrypted(d.Envelope.From, peerBox, map[string]any{
						"type":     "paired",
						"ok":       true,
						"hostName": r.getHostName(),
					})
				}

			case "ping":
				if !isTrusted {
					return
				}
				if peerBox, ok := trustedStore.Lookup(d.Envelope.From); ok {
					sendEncrypted(d.Envelope.From, peerBox, map[string]any{
						"type":   "pong",
						"sentAt": msg.SentAt,
						"seq":    msg.Seq,
						"hostTs": time.Now().UnixMilli(),
						"rxKind": d.SourceKind,
						"rxUrl":  d.SourceURL,
					})
				}

			case "hello":
				if !isTrusted || msg.SessionID == "" {
					return
				}
				peerBox, ok := trustedStore.Lookup(d.Envelope.From)
				if !ok {
					return
				}
				if r.paused.Load() {
					sendEncrypted(d.Envelope.From, peerBox, map[string]any{
						"type":      "session_error",
						"sessionId": msg.SessionID,
						"error":     fmt.Sprintf("Máy %s đang tạm ngưng nhận kết nối.", r.getHostName()),
					})
					return
				}
				iceServers := buildSTUNList()

				r.sessMu.Lock()
				if existing, exists := r.sessions[msg.SessionID]; exists && existing.PeerPub == d.Envelope.From {
					r.sessMu.Unlock()
					welcome := map[string]any{
						"type":        "welcome",
						"sessionId":   msg.SessionID,
						"iceServers":  iceServers,
						"hostVersion": currentAppVersion,
						"screen":      map[string]int{"w": 0, "h": 0},
					}
					if len(lnaProbeURLs) > 0 {
						welcome["lnaProbeUrls"] = lnaProbeURLs
					}
					sendEncrypted(d.Envelope.From, peerBox, welcome)
					return
				}
				r.sessMu.Unlock()

				wantVideo := len(msg.Caps.Video) > 0
				var videoTrack *webrtc.TrackLocalStaticSample
				if wantVideo {
					videoTrack, _ = webrtc.NewTrackLocalStaticSample(peer.H264CodecCapability, "video", "miniremote")
				}

				// Refresh public IPv4 mapping directly from our fixed-port UniversalUDPMux (25s cache,
				// keeps NAT pinhole warm on icePort and avoids spawning random ephemeral srflx ports).
				sessAPI := rtcAPI
				sessSTUN := cfg.Network.STUNServers
				if dualMux != nil && icePort > 0 {
					pubIP, extPort := dualMux.DiscoverPublicIPv4(ctx, cfg.Network.STUNServers)
					if pubIP == "" && mappedPublicIP != "" {
						pubIP, extPort = mappedPublicIP, mappedExtPort
					}
					if pubIP != "" && extPort > 0 {
						if pubIP != mappedPublicIP || extPort != mappedExtPort {
							mappedPublicIP = pubIP
							mappedExtPort = extPort
							rtcAPI = buildSessionAPI(pubIP, extPort)
						}
						sessAPI = rtcAPI
						// v1.3.0: keep per-session STUN servers as well. The fixed-port candidate above can be
						// stale (it is a cached/startup mapping, and behind 2 layers of NAT the outer port may
						// differ); real srflx candidates give the controller a second, freshly discovered path.
					}
				}

				sess, err := peer.NewSession(
					sessAPI,
					cfg,
					msg.SessionID,
					d.Envelope.From,
					sessSTUN,
					peer.Callbacks{
						SendAnswer: func(sid, sdp string) error {
							sendEncrypted(d.Envelope.From, peerBox, map[string]any{
								"type":      "answer",
								"sessionId": sid,
								"sdp":       sdp,
							})
							return nil
						},
						SendCandidate: func(sid string, cand webrtc.ICECandidateInit) error {
							sendEncrypted(d.Envelope.From, peerBox, map[string]any{
								"type":      "ice",
								"sessionId": sid,
								"candidate": cand,
							})
							return nil
						},
						OnConnected: func(sid, pPub, connType string) {
							r.sessMu.Lock()
							sessRef := r.sessions[sid]
							r.sessMu.Unlock()
							remoteIP := ""
							if sessRef != nil {
								remoteIP = sessRef.RemoteIP()
							}
							trustedStore.TouchConnectedWithIP(pPub, remoteIP)
							devName := trustedStore.GetName(pPub)
							r.sessMu.Lock()
							r.activeMeta[sid] = sessionMeta{
								peerPub:   pPub,
								device:    devName,
								connType:  connType,
								startedAt: time.Now(),
							}
							r.sessMu.Unlock()
							r.logger.Info("session connected", "session", sid, "device", devName, "connType", connType, "remoteIP", remoteIP)
							config.LogSessionEvent(r.dataDir, "connected", devName, connType, 0)
							r.broadcastTrayEvent(ipc.TrayEvent{Event: "connected", PeerName: devName})
							r.sendAgentControl(ipc.ControlPayload{Cmd: "set_active", Active: true})
							r.sendAgentControl(ipc.ControlPayload{Cmd: "request_keyframe"})

							// Notify all OTHER paired devices that are online about this new connection.
							nowUnix := time.Now().Unix()
							hostName := r.getHostName()
							go func() {
								for _, other := range trustedStore.List() {
									if other.SignPub == pPub {
										continue
									}
									otherBox, ok := trustedStore.Lookup(other.SignPub)
									if !ok {
										continue
									}
									sendEncrypted(other.SignPub, otherBox, map[string]any{
										"type":     "peer_alert",
										"hostName": hostName,
										"device":   devName,
										"at":       nowUnix,
										"ip":       remoteIP,
									})
								}
							}()
						},
						OnPLI: func() {
							r.sendAgentControl(ipc.ControlPayload{Cmd: "request_keyframe"})
						},
						OnBitrateEstimate: func(bps int) {
							r.sendAgentControl(ipc.ControlPayload{Cmd: "set_bwe", BitrateBPS: bps})
						},
						OnTWCCFeedback: func(total uint64) {
							r.sendAgentControl(ipc.ControlPayload{Cmd: "set_bwe", TWCCCount: total})
						},
						OnLatencyMarker: func(ts uint32) {
							r.sendAgentControl(ipc.ControlPayload{Cmd: "latency_marker", MarkerTS: ts})
						},
						OnQuality: func(preset string) {
							r.sessMu.Lock()
							r.lastPreset = preset
							r.sessMu.Unlock()
							r.sendAgentControl(ipc.ControlPayload{Cmd: "set_preset", Preset: preset})
						},
						OnInvite: func(actorPub string) (string, int64, string, error) {
							actorName := trustedStore.GetName(actorPub)
							code, exp, err := r.mintPairCode(actorName)
							if err != nil {
								return "", 0, "", err
							}
							qrSvg, _ := localui.RenderQRSVG(code)
							return code, exp, qrSvg, nil
						},
						OnPeersList: func() []config.TrustedPeer { return trustedStore.List() },
						OnPeerRevoke: func(actorPub, targetPub string) error {
							if actorPub == targetPub {
								return errors.New("không thể tự thu hồi thiết bị đang dùng")
							}
							return r.revokeAndDisconnect(targetPub)
						},
						OnPeerRename: func(targetPub, newName string) error {
							trustedStore.Rename(targetPub, newName)
							return nil
						},
						OnClipboardFromRemote: func(text string) {
							if _, err := winutil.FindActiveUserSession(); err != nil {
								r.logger.Warn("clipboard from remote skipped (no active user session)", "err", err)
								return
							}
							r.sendAgentClipboard(text)
						},
						OnFileReceived: func(savedName, fullPath string) {
							r.logger.Info("file received", "file", savedName)
							r.broadcastTrayEvent(ipc.TrayEvent{Event: "file_received", FileName: savedName})
						},
						OnRemoteInput: func(kind string, payload []byte) {
							r.sendAgentInput(kind, payload)
						},
						OnSAS: func() error {
							r.logger.Info("sending SAS (Ctrl+Alt+Del)")
							return winutil.SendSAS(false)
						},
						FileOpWrapper: func(fn func(profileDir string) error) error {
							sid, err := winutil.FindActiveUserSession()
							if err != nil {
								r.logger.Warn("file op rejected: no active user session", "err", err)
								return errors.New(errNeedWindowsLogin)
							}
							return winutil.WithSessionUserImpersonation(sid, fn)
						},
						OnUpdateNow: func() (string, error) {
							return r.triggerUpdateCheck(ctx)
						},
						OnApplyUpdateNow: r.applyUpdateNow,
						HasPendingUpdate: func() bool { return r.upd != nil && r.upd.HasPending() },
						OnKeyRotate: func(oldSignPub, newSignPub, newBoxPub string) error {
							devName, err := trustedStore.RotatePeer(oldSignPub, newSignPub, newBoxPub)
							if err != nil {
								return err
							}
							r.logger.Info("rotated controller key to non-extractable WebCrypto", "device", devName)
							config.LogSessionEvent(r.dataDir, "key_rotated", devName, "webcrypto-non-extractable", 0)
							return nil
						},
						OnICEFailed: func(sid string, diag map[string]any) {
							diag["upnp"] = upnpSummary
							diag["stunServers"] = cfg.Network.STUNServers
							hasSrflx, _ := diag["hasSrflx"].(bool)
							diag["udpBlocked"] = !hasSrflx
							diag["udpMuxActive"] = muxStatus.Active
							diag["udpMuxPort"] = muxStatus.Port
							diag["ephemeralFallback"] = !muxStatus.Active
							if muxStatus.Error != "" {
								diag["udpMuxError"] = muxStatus.Error
							}
							r.logger.Warn("ICE failed; sending host diagnostics to controller", "session", sid, "diag", diag)
							sendEncrypted(d.Envelope.From, peerBox, map[string]any{
								"type":      "host_ice_diag",
								"sessionId": sid,
								"diag":      diag,
							})
						},
						OnClosed: func(sid string) {
							r.sessMu.Lock()
							delete(r.sessions, sid)
							delete(r.tracks, sid)
							meta, hadMeta := r.activeMeta[sid]
							delete(r.activeMeta, sid)
							remaining := len(r.sessions)
							r.sessMu.Unlock()

							if hadMeta {
								dur := time.Since(meta.startedAt)
								config.LogSessionEvent(r.dataDir, "disconnected", meta.device, meta.connType, dur)
								r.broadcastTrayEvent(ipc.TrayEvent{Event: "disconnected", PeerName: meta.device})
							}
							if remaining == 0 {
								r.sendAgentControl(ipc.ControlPayload{Cmd: "set_active", Active: false})
								winutil.SetAwake(false)
								if r.upd != nil {
									r.upd.OnSessionEnded()
								}
							}
							r.logger.Info("session closed", "session", sid, "remaining", remaining)
						},
					},
					r.logger,
				)
				if err != nil {
					r.logger.Error("create session failed", "err", err)
					sendEncrypted(d.Envelope.From, peerBox, map[string]any{
						"type":      "session_error",
						"sessionId": msg.SessionID,
						"error":     fmt.Sprintf("Host không tạo được phiên WebRTC: %v", err),
					})
					return
				}
				if videoTrack != nil {
					_ = sess.AttachVideoTrack(videoTrack)
				}

				r.sessMu.Lock()
				r.sessions[msg.SessionID] = sess
				if videoTrack != nil {
					r.tracks[msg.SessionID] = videoTrack
				}
				r.sessMu.Unlock()

				welcome := map[string]any{
					"type":        "welcome",
					"sessionId":   msg.SessionID,
					"iceServers":  iceServers,
					"hostVersion": currentAppVersion,
					"screen":      map[string]int{"w": 0, "h": 0},
				}
				if len(lnaProbeURLs) > 0 {
					welcome["lnaProbeUrls"] = lnaProbeURLs
				}
				sendEncrypted(d.Envelope.From, peerBox, welcome)

			case "offer":
				if !isTrusted || msg.SessionID == "" || msg.SDP == "" {
					return
				}
				r.sessMu.Lock()
				sess := r.sessions[msg.SessionID]
				r.sessMu.Unlock()
				if sess != nil && sess.PeerPub == d.Envelope.From {
					go func() {
						if err := sess.HandleOffer(msg.SDP); err != nil {
							r.logger.Error("handle offer failed", "session", msg.SessionID, "err", err)
							if pBox, ok := trustedStore.Lookup(d.Envelope.From); ok {
								sendEncrypted(d.Envelope.From, pBox, map[string]any{
									"type":      "session_error",
									"sessionId": msg.SessionID,
									"error":     fmt.Sprintf("Host không tạo được SDP answer: %v", err),
								})
							}
						}
					}()
				}

			case "ice":
				if !isTrusted || msg.SessionID == "" {
					return
				}
				r.sessMu.Lock()
				sess := r.sessions[msg.SessionID]
				r.sessMu.Unlock()
				if sess != nil && sess.PeerPub == d.Envelope.From {
					_ = sess.AddICECandidate(msg.Candidate)
				}

			case "bye":
				if !isTrusted || msg.SessionID == "" {
					return
				}
				r.sessMu.Lock()
				sess := r.sessions[msg.SessionID]
				delete(r.sessions, msg.SessionID)
				delete(r.tracks, msg.SessionID)
				r.sessMu.Unlock()
				if sess != nil && sess.PeerPub == d.Envelope.From {
					sess.Close()
					r.logger.Info("session closed by remote bye", "session", msg.SessionID)
				}
			}
		},
	})
	r.netMu.Lock()
	r.mux = mux
	r.netMu.Unlock()

	// Use a dedicated context for mux so on Stop/Shutdown/Preshutdown we can publish
	// the signed "offline" presence BEFORE closing Nostr/MQTT connections!
	muxCtx, muxCancel := context.WithCancel(context.Background())
	mux.Start(muxCtx)
	defer func() {
		muxCancel()
		mux.Stop()
	}()

	// Presence heartbeat every 30s (Ed25519-signed; includes Host version in `to` field)
	publishPresenceState := func(state string) {
		toField := "presence:online:v" + currentAppVersion
		if state == "offline" {
			toField = "presence:offline:v" + currentAppVersion
		} else if state == "paused" {
			toField = "presence:paused:v" + currentAppVersion
		}
		presEnv, err := mrsig.SealEnvelope(id, toField, id.BoxPub, []byte(`{"type":"presence","state":"`+state+`","version":"`+currentAppVersion+`"}`), nil)
		if err != nil {
			return
		}
		pubCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = mux.Publish(pubCtx, hostTopic, mrsig.MQTTTopicPresence(hostTopic), presEnv)
	}
	r.publishPresFn = publishPresenceState
	publishCurrentPresence := func() {
		if r.paused.Load() {
			publishPresenceState("paused")
		} else {
			publishPresenceState("online")
		}
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		publishCurrentPresence()
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				publishCurrentPresence()
			}
		}
	}()

	// Keep machine awake while any remote session is connected
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				winutil.SetAwake(false)
				return
			case <-t.C:
				if r.hasActiveSessions() {
					winutil.SetAwake(true)
				} else {
					winutil.SetAwake(false)
				}
			}
		}
	}()

	// Start video slot -> WebRTC Track writer goroutine
	go r.videoWriterLoop(ctx)

	// Start tray named pipe server
	go r.runTrayPipeServer(ctx)

	// Initialize AgentSupervisor for the current active console session
	initSID := winutil.ActiveConsoleSessionID()
	r.sup = NewAgentSupervisor(initSID, winutil.HasLoggedInUser(initSID))
	r.applySupervisorAction(ctx, r.sup.InitialActions())

	// Process WTS session & power events serialized on eventCh
	for {
		select {
		case <-ctx.Done():
			r.logger.Info("MiniRemote Windows Service stopping — publishing offline presence")
			publishPresenceState("offline")
			r.disconnectAll()
			r.stopAgent()
			r.stopTray()
			r.videoSlot.Close()
			return nil
		case fn := <-r.eventCh:
			fn()
		}
	}
}

func (r *serviceRuntime) HandleWTSSessionEvent(eventType uint32, sessionID uint32) {
	var ev SessionEvent
	switch eventType {
	case wtsConsoleConnect:
		ev = EvConsoleConnect
	case wtsConsoleDisconnect:
		ev = EvConsoleDisconnect
	case wtsSessionLogon:
		ev = EvSessionLogon
	case wtsSessionLogoff:
		ev = EvSessionLogoff
	case wtsSessionLock:
		ev = EvSessionLock
	case wtsSessionUnlock:
		ev = EvSessionUnlock
	default:
		return
	}
	select {
	case r.eventCh <- func() {
		if r.sup == nil {
			return
		}
		r.logger.Info("WTS session event", "event", eventType, "session", sessionID)
		act := r.sup.HandleSessionEvent(ev, sessionID)
		r.applySupervisorAction(context.Background(), act)
	}:
	default:
	}
}

func (r *serviceRuntime) HandlePowerResume() {
	select {
	case r.eventCh <- func() {
		if r.sup == nil {
			return
		}
		r.logger.Info("system power resume detected")
		act := r.sup.HandleSessionEvent(EvPowerResume, winutil.ActiveConsoleSessionID())
		r.applySupervisorAction(context.Background(), act)
	}:
	default:
	}
}

func (r *serviceRuntime) applySupervisorAction(ctx context.Context, act SupervisorAction) {
	if act.NotifySwitching {
		r.broadcastDesktopState("", true)
	}
	if act.DesktopHint != "" {
		r.broadcastDesktopState(act.DesktopHint, false)
	}
	if act.StopAgent {
		r.stopAgent()
	}
	if act.StartAgentSID != NoSession {
		r.startAgent(ctx, act.StartAgentSID)
	}
	if act.StopTray {
		r.stopTray()
	}
	if act.StartTraySID != NoSession {
		r.startTray(act.StartTraySID)
	}
	if act.RenewNetwork {
		r.logger.Info("power resume: requesting keyframe & network refresh")
		r.sendAgentControl(ipc.ControlPayload{Cmd: "request_keyframe"})
	}
}

func (r *serviceRuntime) startAgent(ctx context.Context, sessionID uint32) {
	r.stopAgent()

	pipeName := ipc.AgentPipeName(sessionID)
	ln, err := ipc.ListenPipe(pipeName, ipc.SDDLSystemOnly)
	if err != nil {
		r.logger.Error("ListenPipe(agent) failed", "pipe", pipeName, "err", err)
		return
	}

	args := fmt.Sprintf(`agent --session %d --data-dir "%s"`, sessionID, r.dataDir)
	pid, procH, err := winutil.SpawnAsSystemInSession(sessionID, r.selfExe, args)
	if err != nil {
		r.logger.Error("SpawnAsSystemInSession(agent) failed", "session", sessionID, "err", err)
		_ = ln.Close()
		return
	}
	startedAt := time.Now()
	r.logger.Info("spawned session agent", "session", sessionID, "pid", pid, "pipe", pipeName)

	r.agentMu.Lock()
	r.agentPipe = ln
	r.agentProc = procH
	r.agentSID = sessionID
	r.agentMu.Unlock()

	// Accept agent pipe connection
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if err := conn.VerifyClientExecutable(r.selfExe); err != nil {
			r.logger.Warn("rejected unauthorized agent pipe client", "err", err)
			_ = conn.Close()
			return
		}
		fc := ipc.NewFrameConn(conn)
		r.agentMu.Lock()
		r.agentConn = fc
		r.agentMu.Unlock()

		r.logger.Info("agent connected on pipe", "session", sessionID)

		// If a WebRTC session is already connected, immediately activate capture + preset + keyframe
		if r.hasActiveSessions() {
			r.sessMu.Lock()
			preset := r.lastPreset
			r.sessMu.Unlock()
			_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{Cmd: "set_preset", Preset: preset})
			_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{Cmd: "set_active", Active: true})
			_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{Cmd: "request_keyframe"})
		}

		r.readAgentLoop(fc)
	}()

	// Watch agent process exit and trigger backoff restart if unexpected
	go func() {
		_, _ = windows.WaitForSingleObject(procH, windows.INFINITE)
		ranFor := time.Since(startedAt)
		r.logger.Warn("session agent exited", "session", sessionID, "pid", pid, "ranFor", ranFor.Round(time.Millisecond))

		select {
		case r.eventCh <- func() {
			if r.sup == nil {
				return
			}
			restart, delay := r.sup.HandleAgentExit(sessionID, ranFor, time.Now())
			if !restart {
				r.logger.Warn("agent not restarted (session changed or rate cap reached)", "session", sessionID)
				return
			}
			r.broadcastDesktopState("", true)
			r.logger.Info("scheduling agent restart", "session", sessionID, "delay", delay)
			time.AfterFunc(delay, func() {
				select {
				case r.eventCh <- func() {
					r.startAgent(ctx, sessionID)
				}:
				default:
				}
			})
		}:
		default:
		}
	}()
}

func (r *serviceRuntime) stopAgent() {
	r.agentMu.Lock()
	fc := r.agentConn
	r.agentConn = nil
	ln := r.agentPipe
	r.agentPipe = nil
	proc := r.agentProc
	r.agentProc = 0
	r.agentSID = NoSession
	r.agentMu.Unlock()

	if fc != nil {
		_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{Cmd: "shutdown"})
		_ = fc.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if proc != 0 {
		// Give agent 1.5s to exit gracefully, then terminate
		st, _ := windows.WaitForSingleObject(proc, 1500)
		if st != windows.WAIT_OBJECT_0 {
			_ = windows.TerminateProcess(proc, 1)
		}
		_ = windows.CloseHandle(proc)
	}
}

func (r *serviceRuntime) startTray(sessionID uint32) {
	r.stopTray()
	args := fmt.Sprintf(`tray --data-dir "%s"`, r.dataDir)
	pid, procH, err := winutil.SpawnAsUserInSession(sessionID, r.selfExe, args)
	if err != nil {
		r.logger.Debug("SpawnAsUserInSession(tray) skipped/failed", "session", sessionID, "err", err)
		return
	}
	r.agentMu.Lock()
	r.trayProc = procH
	r.agentMu.Unlock()
	r.logger.Info("spawned tray client in user session", "session", sessionID, "pid", pid)
}

func (r *serviceRuntime) stopTray() {
	r.agentMu.Lock()
	proc := r.trayProc
	r.trayProc = 0
	r.agentMu.Unlock()
	if proc != 0 {
		_ = windows.TerminateProcess(proc, 0)
		_ = windows.CloseHandle(proc)
	}
}

func (r *serviceRuntime) readAgentLoop(fc *ipc.FrameConn) {
	defer fc.Close()
	for {
		mt, payload, err := fc.Recv()
		if err != nil {
			return
		}
		switch mt {
		case ipc.MsgVideoFrame:
			ts, isKey, annexB, err := ipc.DecodeVideoPayload(payload)
			if err == nil && len(annexB) > 0 {
				r.videoSlot.Push(ipc.VideoFrame{
					CaptureUnixNano: ts,
					IsKey:           isKey,
					Data:            annexB,
				})
			}

		case ipc.MsgHostStats:
			var st peer.HostPipelineStats
			if json.Unmarshal(payload, &st) == nil {
				r.sessMu.Lock()
				for _, s := range r.sessions {
					s.SendHostStats(st)
					s.SetVideoCongested(st.CapFPS >= 15 && st.EncFPS < int(float64(st.CapFPS)*0.7))
				}
				r.sessMu.Unlock()
			}

		case ipc.MsgDesktop:
			var ds ipc.DesktopStatePayload
			if json.Unmarshal(payload, &ds) == nil {
				r.broadcastDesktopState(ds.Name, ds.Switching)
			}

		case ipc.MsgClipboard:
			var cp ipc.ClipboardPayload
			if json.Unmarshal(payload, &cp) == nil && cp.Text != "" {
				r.sessMu.Lock()
				for _, s := range r.sessions {
					s.SendClipboard(cp.Text)
				}
				r.sessMu.Unlock()
			}

		case ipc.MsgCursorPos:
			if len(payload) >= 4 {
				x := binary.BigEndian.Uint16(payload[0:2])
				y := binary.BigEndian.Uint16(payload[2:4])
				r.sessMu.Lock()
				for _, s := range r.sessions {
					s.SendCursorPos(x, y)
				}
				r.sessMu.Unlock()
			}

		case ipc.MsgCursorShape:
			var sh capture.CursorShape
			if json.Unmarshal(payload, &sh) == nil {
				r.sessMu.Lock()
				for _, s := range r.sessions {
					s.SendCursorShape(sh)
				}
				r.sessMu.Unlock()
			}

		case ipc.MsgControl:
			var ctrl ipc.ControlPayload
			if json.Unmarshal(payload, &ctrl) == nil && ctrl.Cmd == "selftest_clipboard_res" {
				select {
				case r.selftestClipCh <- ctrl:
				default:
				}
			}
		}
	}
}

func (r *serviceRuntime) videoWriterLoop(ctx context.Context) {
	var prevCap time.Time
	for {
		f, ok := r.videoSlot.Pop(ctx)
		if !ok {
			return
		}
		capTime := time.Unix(0, f.CaptureUnixNano)
		dur := peer.ComputeSampleDuration(prevCap, capTime, 30)
		prevCap = capTime

		r.sessMu.Lock()
		tracks := make([]*webrtc.TrackLocalStaticSample, 0, len(r.tracks))
		for _, tr := range r.tracks {
			tracks = append(tracks, tr)
		}
		r.sessMu.Unlock()

		for _, tr := range tracks {
			_ = tr.WriteSample(media.Sample{
				Data:     f.Data,
				Duration: dur,
			})
		}
	}
}

func (r *serviceRuntime) runTrayPipeServer(ctx context.Context) {
	ln, err := ipc.ListenPipe(ipc.TrayPipeName, ipc.SDDLTrayPipe)
	if err != nil {
		r.logger.Warn("ListenPipe(tray) failed", "err", err)
		return
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for ctx.Err() == nil {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		exePath, err := conn.ClientExecutablePath()
		if err != nil || !strings.EqualFold(filepath.Base(exePath), "mrhost.exe") {
			r.logger.Warn("rejected unauthorized tray pipe client", "exe", exePath, "err", err)
			_ = conn.Close()
			continue
		}
		go r.handleTrayClient(conn)
	}
}

func (r *serviceRuntime) handleTrayClient(conn *ipc.PipeConn) {
	fc := ipc.NewFrameConn(conn)
	r.trayMu.Lock()
	r.trayClients[fc] = struct{}{}
	r.trayMu.Unlock()
	defer func() {
		r.trayMu.Lock()
		delete(r.trayClients, fc)
		r.trayMu.Unlock()
		_ = fc.Close()
	}()

	for {
		mt, payload, err := fc.Recv()
		if err != nil {
			return
		}
		if mt != ipc.MsgTrayReq {
			continue
		}
		var req ipc.TrayRequest
		if json.Unmarshal(payload, &req) != nil {
			continue
		}
		resp := ipc.TrayResponse{ID: req.ID, OK: true}
		switch req.Cmd {
		case "get_status":
			dev := r.activeDeviceName()
			resp.Connected = dev != ""
			resp.Paused = r.paused.Load()
			resp.PeerName = dev
			resp.HostName = r.getHostName()
		case "toggle_pause":
			next := !r.paused.Load()
			r.setPaused(next)
			resp.Paused = next
		case "get_localui_url":
			if r.uiSrv != nil {
				resp.URL = r.uiSrv.URL()
			} else {
				resp.OK = false
				resp.Error = "Local UI unavailable"
			}
		case "disconnect":
			r.disconnectAll()
		case "selftest_files":
			detail, err := r.runSelftestFiles()
			resp.Detail = detail
			if err != nil {
				resp.OK = false
				resp.Error = err.Error()
			}
		case "selftest_clipboard":
			detail, err := r.runSelftestClipboard()
			resp.Detail = detail
			if err != nil {
				resp.OK = false
				resp.Error = err.Error()
			}
		case "sendto":
			if err := r.handleSendTo(req.Paths); err != nil {
				resp.OK = false
				resp.Error = err.Error()
			}
		case "check_update":
			msg, err := r.triggerUpdateCheck(context.Background())
			resp.Detail = msg
			if err != nil {
				resp.OK = false
				resp.Error = err.Error()
			}
		default:
			resp.OK = false
			resp.Error = "unknown cmd"
		}
		_ = fc.SendJSON(ipc.MsgTrayResp, resp)
	}
}

func (r *serviceRuntime) runSelftestFiles() (string, error) {
	var b strings.Builder
	sid, err := winutil.FindActiveUserSession()
	if err != nil {
		fmt.Fprintf(&b, "[FAIL] Tìm session user đang đăng nhập: %v\n", err)
		return b.String(), err
	}
	fmt.Fprintf(&b, "[OK]   Session user đang đăng nhập: %d\n", sid)

	testData := []byte("MiniRemote selftest files — tiếng Việt UTF-8: ăâđêôơư ĂÂĐÊÔƠƯ 1234567890\n")
	wantSum := sha256.Sum256(testData)
	wantHex := hex.EncodeToString(wantSum[:])

	err = winutil.WithSessionUserImpersonation(sid, func(profileDir string) error {
		fmt.Fprintf(&b, "[OK]   Impersonate user thành công, profile: %s\n", profileDir)
		dir := files.DownloadDirForProfile(profileDir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(&b, "[FAIL] Tạo thư mục %s: %v\n", dir, err)
			return err
		}
		testPath := filepath.Join(dir, fmt.Sprintf(".miniremote-selftest-%d.tmp", time.Now().UnixNano()))
		if err := os.WriteFile(testPath, testData, 0o644); err != nil {
			fmt.Fprintf(&b, "[FAIL] Ghi tệp thử %s: %v\n", testPath, err)
			return err
		}
		defer os.Remove(testPath)
		fmt.Fprintf(&b, "[OK]   Đã ghi tệp thử (%d byte): %s\n", len(testData), testPath)

		owner, oErr := winutil.GetFileOwner(testPath)
		if oErr != nil {
			fmt.Fprintf(&b, "[WARN] Không đọc được chủ sở hữu tệp: %v\n", oErr)
		} else {
			fmt.Fprintf(&b, "[OK]   Chủ sở hữu tệp (NTFS Owner): %s\n", owner)
		}

		got, err := os.ReadFile(testPath)
		if err != nil {
			fmt.Fprintf(&b, "[FAIL] Đọc lại tệp thử: %v\n", err)
			return err
		}
		gotSum := sha256.Sum256(got)
		gotHex := hex.EncodeToString(gotSum[:])
		if gotHex != wantHex {
			fmt.Fprintf(&b, "[FAIL] SHA-256 không khớp: got=%s want=%s\n", gotHex, wantHex)
			return errors.New("sha256 mismatch")
		}
		fmt.Fprintf(&b, "[OK]   Đọc lại & kiểm tra SHA-256 khớp (%s...)\n", gotHex[:16])

		if err := os.Remove(testPath); err != nil {
			fmt.Fprintf(&b, "[FAIL] Xoá tệp thử: %v\n", err)
			return err
		}
		fmt.Fprintf(&b, "[OK]   Đã xoá tệp thử gọn gàng.\n")
		return nil
	})
	return b.String(), err
}

func (r *serviceRuntime) runSelftestClipboard() (string, error) {
	var b strings.Builder
	sid, err := winutil.FindActiveUserSession()
	if err != nil {
		fmt.Fprintf(&b, "[FAIL] Tìm session user đang đăng nhập: %v\n", err)
		return b.String(), err
	}
	fmt.Fprintf(&b, "[OK]   Session user đang đăng nhập: %d\n", sid)

	r.agentMu.Lock()
	fc := r.agentConn
	r.agentMu.Unlock()
	if fc == nil {
		fmt.Fprintf(&b, "[FAIL] Agent của session chưa kết nối về Service.\n")
		return b.String(), errors.New("agent not connected")
	}
	fmt.Fprintf(&b, "[OK]   Agent đã kết nối pipe.\n")

	// Drain stale responses
	select {
	case <-r.selftestClipCh:
	default:
	}

	sample := "MiniRemote kiểm tra clipboard tiếng Việt: ăâđêôơư ĂÂĐÊÔƠƯ ✓"
	if err := fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{
		Cmd:  "selftest_clipboard",
		Text: sample,
	}); err != nil {
		fmt.Fprintf(&b, "[FAIL] Gửi lệnh tới agent: %v\n", err)
		return b.String(), err
	}

	select {
	case res := <-r.selftestClipCh:
		if !res.OK {
			fmt.Fprintf(&b, "[FAIL] Agent báo lỗi: %s\n", res.Error)
			return b.String(), errors.New(res.Error)
		}
		fmt.Fprintf(&b, "[OK]   Đặt và đọc lại clipboard UTF-8 tiếng Việt khớp 100%% (đã khôi phục clipboard cũ).\n")
		return b.String(), nil
	case <-time.After(5 * time.Second):
		fmt.Fprintf(&b, "[FAIL] Hết thời gian chờ agent phản hồi clipboard.\n")
		return b.String(), errors.New("clipboard selftest timeout")
	}
}

func (r *serviceRuntime) handleSendTo(paths []string) error {
	if len(paths) == 0 {
		return errors.New("không có tệp nào được chọn")
	}
	r.sessMu.Lock()
	var activeSess *peer.Session
	for _, s := range r.sessions {
		activeSess = s
		break
	}
	r.sessMu.Unlock()
	if activeSess == nil {
		return errors.New("Chưa có thiết bị nào đang kết nối")
	}

	sid, err := winutil.FindActiveUserSession()
	if err != nil {
		return errors.New(errNeedWindowsLogin)
	}

	var entries []files.Entry
	err = winutil.WithSessionUserImpersonation(sid, func(_ string) error {
		for _, p := range paths {
			clean := filepath.Clean(p)
			fi, sErr := os.Stat(clean)
			if sErr != nil || fi.IsDir() {
				continue
			}
			entries = append(entries, files.Entry{
				Name:    fi.Name(),
				Path:    clean,
				IsDir:   false,
				Size:    fi.Size(),
				ModTime: fi.ModTime().Unix(),
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("không tìm thấy tệp hợp lệ (chỉ hỗ trợ gửi tệp, chưa hỗ trợ thư mục)")
	}
	activeSess.SendFilePush(entries)
	r.logger.Info("pushed files to controller via SendTo", "count", len(entries))
	return nil
}

func (r *serviceRuntime) broadcastTrayEvent(ev ipc.TrayEvent) {
	r.trayMu.Lock()
	clients := make([]*ipc.FrameConn, 0, len(r.trayClients))
	for c := range r.trayClients {
		clients = append(clients, c)
	}
	r.trayMu.Unlock()
	for _, c := range clients {
		_ = c.SendJSON(ipc.MsgTrayEvent, ev)
	}
}

func (r *serviceRuntime) broadcastDesktopState(name string, switching bool) {
	r.sessMu.Lock()
	for _, s := range r.sessions {
		s.SendDesktopState(name, switching)
	}
	r.sessMu.Unlock()
}

func (r *serviceRuntime) sendAgentControl(ctrl ipc.ControlPayload) {
	r.agentMu.Lock()
	fc := r.agentConn
	r.agentMu.Unlock()
	if fc != nil {
		_ = fc.SendJSON(ipc.MsgControl, ctrl)
	}
}

func (r *serviceRuntime) sendAgentInput(kind string, payload []byte) {
	r.agentMu.Lock()
	fc := r.agentConn
	r.agentMu.Unlock()
	if fc != nil {
		_ = fc.SendJSON(ipc.MsgInput, ipc.InputPayload{Kind: kind, Payload: payload})
	}
}

func (r *serviceRuntime) sendAgentClipboard(text string) {
	r.agentMu.Lock()
	fc := r.agentConn
	r.agentMu.Unlock()
	if fc != nil {
		_ = fc.SendJSON(ipc.MsgClipboard, ipc.ClipboardPayload{Text: text})
	}
}

func (r *serviceRuntime) hasActiveSessions() bool {
	r.sessMu.Lock()
	defer r.sessMu.Unlock()
	return len(r.sessions) > 0
}

func (r *serviceRuntime) getHostName() string {
	r.cfgMu.RLock()
	defer r.cfgMu.RUnlock()
	return r.cfg.HostName
}

func (r *serviceRuntime) activeDeviceName() string {
	r.sessMu.Lock()
	defer r.sessMu.Unlock()
	for _, m := range r.activeMeta {
		if m.device != "" {
			return m.device
		}
	}
	return ""
}

func (r *serviceRuntime) mintPairCode(invitedBy string) (string, int64, error) {
	tok, err := identity.RandomToken16()
	if err != nil {
		return "", 0, err
	}
	exp := time.Now().Add(10 * time.Minute).Unix()
	if err := config.WritePairTokenWithActor(r.dataDir, tok, exp, invitedBy); err != nil {
		return "", 0, err
	}
	code, err := identity.EncodePairingCode(identity.PairingCode{
		V:           1,
		Name:        r.getHostName(),
		HostSignPub: r.id.SignPubB64(),
		HostBoxPub:  r.id.BoxPubB64(),
		PairToken:   tok,
		Exp:         exp,
	})
	return code, exp, err
}

func (r *serviceRuntime) disconnectAll() {
	r.sessMu.Lock()
	list := make([]*peer.Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		list = append(list, s)
	}
	r.sessMu.Unlock()
	for _, s := range list {
		s.Close()
	}
}

func (r *serviceRuntime) revokeAndDisconnect(targetPub string) error {
	r.trustedStore.Revoke(targetPub)
	r.sessMu.Lock()
	var toClose []*peer.Session
	for _, s := range r.sessions {
		if s.PeerPub == targetPub {
			toClose = append(toClose, s)
		}
	}
	r.sessMu.Unlock()
	for _, s := range toClose {
		s.Close()
	}
	return nil
}

// applyUpdateNow installs the downloaded, verified update right away (closing active sessions).
func (r *serviceRuntime) applyUpdateNow() error {
	if r.upd == nil || !r.upd.HasPending() {
		return errors.New("chưa có bản cập nhật nào được tải sẵn")
	}
	r.logger.Info("user requested immediate update install; closing active sessions")
	r.disconnectAll()
	_, err := r.upd.ApplyPendingNow()
	return err
}

// setPaused turns "accept remote connections" off (paused=true) or on, notifying presence and tray.
func (r *serviceRuntime) setPaused(paused bool) {
	if r.paused.Swap(paused) == paused {
		return
	}
	if paused {
		r.disconnectAll()
		if r.publishPresFn != nil {
			go r.publishPresFn("paused")
		}
	} else if r.publishPresFn != nil {
		go r.publishPresFn("online")
	}
	r.broadcastTrayEvent(ipc.TrayEvent{Event: "paused", Paused: paused})
}

func (r *serviceRuntime) activeSessionCount() int {
	r.sessMu.Lock()
	defer r.sessMu.Unlock()
	return len(r.sessions)
}

func (r *serviceRuntime) triggerUpdateCheck(ctx context.Context) (string, error) {
	if r.upd == nil {
		return "", errors.New("trình cập nhật chưa sẵn sàng")
	}
	checkCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	applied, deferred, err := r.upd.CheckAndApply(checkCtx, true)
	if err != nil {
		return "", err
	}
	st := r.upd.Status()
	if applied {
		return fmt.Sprintf("Đang cài đặt bản mới v%s...", st.AvailableVersion), nil
	}
	if deferred {
		return fmt.Sprintf("Đã tải bản mới v%s, sẽ cập nhật sau khi phiên này kết thúc.", st.AvailableVersion), nil
	}
	return fmt.Sprintf("Đang ở phiên bản mới nhất (v%s).", currentAppVersion), nil
}

func (r *serviceRuntime) ensureOpenH264Loop(ctx context.Context) {
	targetDir := InstallDir
	if exeDir := filepath.Dir(r.selfExe); exeDir != "" {
		targetDir = exeDir
	}
	if encode.VerifyOpenH264DLL(filepath.Join(targetDir, encode.OpenH264DLLName)) {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(15 * time.Second):
	}
	for ctx.Err() == nil {
		dlCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		p, err := encode.EnsureOpenH264DLL(dlCtx, targetDir)
		cancel()
		if err == nil {
			r.logger.Info("downloaded and verified Cisco OpenH264 DLL", "path", p)
			return
		}
		r.logger.Warn("Cisco OpenH264 DLL retry failed (will retry in 30m)", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Minute):
		}
	}
}
