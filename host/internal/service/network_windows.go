//go:build windows

package service

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"miniremote/host/internal/config"
	"miniremote/host/internal/lnaprobe"
	"miniremote/host/internal/netmap"
	"miniremote/host/internal/peer"
)

const (
	netPollInterval    = 5 * time.Second
	netRetryMin        = 30 * time.Second
	netRetryMax        = 10 * time.Minute
	netMaxPartialRetry = 3
)

// hostNetwork owns everything bound to this PC's current addresses: the fixed UDP port, its router
// mapping and the LAN probe. Windows often starts the service before Wi-Fi is up, and laptops move
// between networks, so all of it is reopened whenever the usable addresses change.
type hostNetwork struct {
	cfg      *config.Config
	icePort  int
	portErr  error
	logger   *slog.Logger
	onStatus func(peer.UDPMuxStatus)
	poll     time.Duration
	mapPort  func(context.Context, int, netmap.STUNProbeFunc, *slog.Logger) *netmap.Mapping

	mu      sync.Mutex
	dual    *peer.DualStackUDPMux
	mapping *netmap.Mapping
	probe   *lnaprobe.Server
	api     *webrtc.API
	pubIP   string
	extPort int
	upnp    string
	status  peer.UDPMuxStatus
	wanted  []string // addresses that were usable when the port was opened
}

func newHostNetwork(cfg *config.Config, icePort int, portErr error, logger *slog.Logger, onStatus func(peer.UDPMuxStatus)) *hostNetwork {
	return &hostNetwork{cfg: cfg, icePort: icePort, portErr: portErr, logger: logger, onStatus: onStatus,
		poll: netPollInterval, mapPort: netmap.MapUDP}
}

func (n *hostNetwork) buildAPI(dual *peer.DualStackUDPMux, pubIP string, extPort int) *webrtc.API {
	var mux ice.UDPMux
	var allowed map[string]bool
	if dual != nil {
		mux, allowed = dual.Mux, dual.AllowedIPMap
	}
	return peer.NewAPIWithConfig(peer.APIOptions{
		Config:             n.cfg,
		UDPMux:             mux,
		MappedPublicIP:     pubIP,
		MappedExternalPort: extPort,
		LocalFixedPort:     n.icePort,
		AllowedIPs:         allowed,
		RegisterH264:       true,
		Logger:             n.logger,
	})
}

// open binds the fixed port, LAN probe and router mapping on the current addresses.
func (n *hostNetwork) open(ctx context.Context) {
	wanted := peer.UsableLocalIPs(n.cfg)
	n.mu.Lock()
	n.wanted = wanted
	n.api = n.buildAPI(nil, "", n.icePort) // random ports until the fixed one is ready
	n.mu.Unlock()

	// LAN-only probe endpoint (GET/OPTIONS /lna-probe -> 204) on private LAN IPv4 / global IPv6.
	// Never bound to 0.0.0.0 and never mapped via UPnP.
	lnaPort := n.cfg.EffectiveLNAProbePort()
	probe, err := lnaprobe.Start(lnaprobe.Options{
		Port:            lnaPort,
		IgnoreInterface: n.cfg.ShouldIgnoreInterface,
		TempIPv6:        peer.TempIPv6Set(),
		Logger:          n.logger,
	})
	if err != nil {
		n.logger.Warn("LAN lna-probe server failed to start", "port", lnaPort, "err", err)
		probe = nil
	} else {
		n.logger.Info("LAN lna-probe server listening", "port", probe.Port(), "endpoints", len(probe.URLs()))
	}

	status := peer.UDPMuxStatus{Port: n.icePort}
	upnp := "unavailable"
	pubIP, extPort := "", n.icePort
	var mapping *netmap.Mapping
	var dual *peer.DualStackUDPMux
	if n.icePort <= 0 {
		status.Error = fmt.Sprintf("không chọn được cổng UDP cố định (%v)", n.portErr)
		n.logger.Warn("fixed ICE UDPMux skipped: invalid icePort; falling back to ephemeral ports", "port", n.icePort, "err", n.portErr)
	} else {
		// Map the port with a throwaway probe socket first and close it, then bind per interface
		// (avoids Pion's unspecified [::] UDPMux clobbering IPv4 addresses on Windows IPV6_V6ONLY).
		var probeErr error
		if len(wanted) > 0 {
			if conn, lErr := net.ListenPacket("udp4", fmt.Sprintf(":%d", n.icePort)); lErr == nil {
				mapping = n.mapPort(ctx, n.icePort, netmap.MakeSTUNVerifier(conn, n.cfg.Network.STUNServers), n.logger)
				_ = conn.Close()
				if mapping != nil && mapping.Res.OK {
					pubIP = mapping.Res.ExternalIP
					upnp = fmt.Sprintf("OK (%s, port %d)", mapping.Res.Method, n.icePort)
					mapping.StartRenew(ctx)
					n.logger.Info("UPnP/NAT-PMP mapped", "port", n.icePort)
				} else if mapping != nil && mapping.Res.Note != "" {
					upnp = mapping.Res.Note
				}
			} else {
				probeErr = lErr
				n.logger.Warn("UPnP probe socket bind failed on ICE port", "port", n.icePort, "err", lErr)
			}
		}
		dm, dmErr := peer.NewDualStackUDPMux(n.icePort, n.cfg, nil, n.logger)
		if dmErr != nil {
			status.Error = dmErr.Error()
			if probeErr != nil {
				status.Error = fmt.Sprintf("%v (probe: %v)", dmErr, probeErr)
			}
			n.logger.Warn("dual-stack ICE UDPMux failed; falling back to ephemeral ports", "port", n.icePort, "err", status.Error)
		} else {
			dual = dm
			status.Active = true
			status.IPv4Sockets = len(dm.IPv4Conns)
			status.IPv6Sockets = len(dm.IPv6Conns)
			status.PartialBindErrors = dm.PartialBindErrors
			if len(dm.PartialBindErrors) > 0 {
				n.logger.Warn("dual-stack ICE UDPMux partial bind warnings", "port", n.icePort, "errors", dm.PartialBindErrors)
			}
			n.logger.Info("dual-stack ICE UDPMux ready", "port", n.icePort, "ipv4Sockets", len(dm.IPv4Conns), "ipv6Sockets", len(dm.IPv6Conns))
			if ip, port := dm.DiscoverPublicIPv4(ctx, n.cfg.Network.STUNServers); ip != "" && port > 0 {
				pubIP, extPort = ip, port
				n.logger.Info("STUN via fixed UDPMux port verified", "localPort", n.icePort, "extPort", port)
			}
		}
	}

	n.mu.Lock()
	n.dual, n.mapping, n.probe = dual, mapping, probe
	n.pubIP, n.extPort, n.upnp, n.status = pubIP, extPort, upnp, status
	n.api = n.buildAPI(dual, pubIP, extPort)
	n.mu.Unlock()
	n.onStatus(status)
}

func (n *hostNetwork) close() {
	n.mu.Lock()
	dual, mapping, probe := n.dual, n.mapping, n.probe
	n.dual, n.mapping, n.probe = nil, nil, nil
	n.api = n.buildAPI(nil, "", n.icePort)
	n.mu.Unlock()
	probe.Close()
	if mapping != nil {
		mapping.Close()
	}
	if dual != nil {
		_ = dual.Close()
	}
}

// sessionAPI returns the WebRTC API for a new session. It refreshes the public address through the
// fixed port itself (25s cache), which also keeps the router's mapping for that port warm.
func (n *hostNetwork) sessionAPI(ctx context.Context) *webrtc.API {
	n.mu.Lock()
	dual := n.dual
	n.mu.Unlock()
	if dual == nil {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.api
	}
	ip, port := dual.DiscoverPublicIPv4(ctx, n.cfg.Network.STUNServers)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.dual == dual && ip != "" && port > 0 && (ip != n.pubIP || port != n.extPort) {
		n.pubIP, n.extPort = ip, port
		n.api = n.buildAPI(dual, ip, port)
	}
	return n.api
}

func (n *hostNetwork) probeURLs() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.probe.URLs()
}

func (n *hostNetwork) addDiag(diag map[string]any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	diag["upnp"] = n.upnp
	diag["udpMuxActive"] = n.status.Active
	diag["udpMuxPort"] = n.status.Port
	diag["ephemeralFallback"] = !n.status.Active
	if n.status.Error != "" {
		diag["udpMuxError"] = n.status.Error
	}
}

// shouldReopen decides whether the port must be reopened. retryDue allows another try on unchanged
// addresses after a failure. Live sessions are left alone unless all the addresses they use are gone.
func shouldReopen(wanted, current []string, healthy, retryDue, hasSessions bool) bool {
	if len(current) == 0 {
		return false // offline: nothing to bind to yet
	}
	if slices.Equal(wanted, current) && (healthy || !retryDue) {
		return false
	}
	if !hasSessions {
		return true
	}
	return len(wanted) > 0 && !slices.ContainsFunc(wanted, func(ip string) bool { return slices.Contains(current, ip) })
}

// watch reopens the network when the PC's addresses change, until ctx ends.
func (n *hostNetwork) watch(ctx context.Context, hasSessions func() bool) {
	t := time.NewTicker(n.poll)
	defer t.Stop()
	var previous []string
	retries := 0
	nextRetry := time.Now().Add(netRetryMin)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		current := peer.UsableLocalIPs(n.cfg)
		settled := slices.Equal(previous, current) // an address may come and go while Wi-Fi is joining
		previous = current
		n.mu.Lock()
		wanted, st := n.wanted, n.status
		n.mu.Unlock()
		healthy := st.Active && (len(st.PartialBindErrors) == 0 || retries >= netMaxPartialRetry)
		if !settled || !shouldReopen(wanted, current, healthy, time.Now().After(nextRetry), hasSessions()) {
			continue
		}
		if slices.Equal(wanted, current) {
			retries++
		} else {
			retries = 0
		}
		n.logger.Info("network addresses changed or port unavailable; reopening the fixed UDP port", "port", n.icePort, "retry", retries)
		n.close()
		n.open(ctx)
		nextRetry = time.Now().Add(min(netRetryMin<<min(retries, 5), netRetryMax))
	}
}
