package netmap

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/huin/goupnp/dcps/internetgateway1"
	"github.com/huin/goupnp/dcps/internetgateway2"
	"github.com/jackpal/gateway"
	natpmp "github.com/jackpal/go-nat-pmp"
)

// Result describes the outcome of automatic UPnP / NAT-PMP port mapping.
type Result struct {
	OK           bool
	Method       string // "UPnP-IGDv2", "UPnP-IGDv1", "NAT-PMP", or "none"
	ExternalIP   string
	ExternalPort int
	InternalPort int
	Note         string
}

// IsPublicIPv4 returns true iff ip is a globally routable public IPv4 address
// (excludes RFC1918 10/8, 172.16/12, 192.168/16, CGNAT 100.64/10, loopback, link-local).
func IsPublicIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() || v4.IsMulticast() || v4.IsUnspecified() {
		return false
	}
	// 10.0.0.0/8
	if v4[0] == 10 {
		return false
	}
	// 172.16.0.0/12
	if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
		return false
	}
	// 192.168.0.0/16
	if v4[0] == 192 && v4[1] == 168 {
		return false
	}
	// 100.64.0.0/10 (CGNAT RFC 6598)
	if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}
	return true
}

// HasGlobalIPv6 returns true if the host has at least one global unicast IPv6 address.
func HasGlobalIPv6() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil || ip.To4() != nil {
			continue
		}
		if ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return true
		}
	}
	return false
}

// Mapping holds an active UPnP or NAT-PMP UDP port mapping with automatic renewal and cleanup.
type Mapping struct {
	Res    Result
	logger *slog.Logger

	mu     sync.Mutex
	renew  func(context.Context) error
	unmap  func(context.Context) error
	cancel context.CancelFunc
}

const leaseDurationSec = 1800 // 30 minutes

// MapUDP attempts to map the given UDP port via UPnP-IGD (v2, v1) then NAT-PMP.
// If unsupported, double-NAT, or CGNAT, it logs info and returns a non-OK Result without error.
func MapUDP(ctx context.Context, port int, logger *slog.Logger) *Mapping {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Mapping{
		Res: Result{
			Method:       "none",
			InternalPort: port,
			Note:         "router did not respond to UPnP/NAT-PMP",
		},
		logger: logger,
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	localIP := outboundLocalIPv4()

	// 1. Try UPnP IGDv2 (WANIPConnection2 -> WANIPConnection1 -> WANPPPConnection1)
	if localIP != "" {
		if ok := m.tryUPnPv2(probeCtx, localIP, port); ok {
			return m
		}
		// 2. Try UPnP IGDv1
		if ok := m.tryUPnPv1(probeCtx, localIP, port); ok {
			return m
		}
	}

	// 3. Try NAT-PMP
	if ok := m.tryNATPMP(port); ok {
		return m
	}

	logger.Info("UPnP/NAT-PMP not available; continuing with STUN/ICE", "note", m.Res.Note)
	return m
}

func (m *Mapping) StartRenew(parent context.Context) {
	if !m.Res.OK || m.renew == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()

	go func() {
		ticker := time.NewTicker(20 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				rCtx, rCancel := context.WithTimeout(ctx, 8*time.Second)
				if err := m.renew(rCtx); err != nil {
					m.logger.Debug("port mapping renew failed", "method", m.Res.Method, "err", err)
				} else {
					m.logger.Debug("port mapping renewed", "method", m.Res.Method, "port", m.Res.ExternalPort)
				}
				rCancel()
			}
		}
	}()
}

// Close stops renewal and removes the router port mapping cleanly.
func (m *Mapping) Close() {
	m.mu.Lock()
	cancel := m.cancel
	unmap := m.unmap
	m.cancel = nil
	m.unmap = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if unmap != nil && m.Res.OK {
		ctx, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		if err := unmap(ctx); err != nil {
			m.logger.Debug("port unmap failed", "method", m.Res.Method, "err", err)
		} else {
			m.logger.Info("port mapping removed", "method", m.Res.Method, "port", m.Res.ExternalPort)
		}
	}
}

type upnpClient interface {
	GetExternalIPAddressCtx(ctx context.Context) (string, error)
	AddPortMappingCtx(ctx context.Context, remoteHost string, externalPort uint16, protocol string, internalPort uint16, internalClient string, enabled bool, desc string, leaseDuration uint32) error
	DeletePortMappingCtx(ctx context.Context, remoteHost string, externalPort uint16, protocol string) error
}

func (m *Mapping) mapWithUPnPClient(ctx context.Context, method string, c upnpClient, localIP string, port int) bool {
	extIPStr, err := c.GetExternalIPAddressCtx(ctx)
	if err != nil {
		return false
	}
	extIP := net.ParseIP(extIPStr)
	if !IsPublicIPv4(extIP) {
		m.Res = Result{
			OK:           false,
			Method:       method,
			ExternalIP:   extIPStr,
			InternalPort: port,
			Note:         fmt.Sprintf("external IP %s is private/CGNAT (double-NAT); skipped", extIPStr),
		}
		return false
	}
	if err := c.AddPortMappingCtx(ctx, "", uint16(port), "UDP", uint16(port), localIP, true, "MiniRemote ICE", leaseDurationSec); err != nil {
		m.Res = Result{
			OK:           false,
			Method:       method,
			ExternalIP:   extIPStr,
			InternalPort: port,
			Note:         fmt.Sprintf("AddPortMapping failed: %v", err),
		}
		return false
	}
	m.Res = Result{
		OK:           true,
		Method:       method,
		ExternalIP:   extIPStr,
		ExternalPort: port,
		InternalPort: port,
		Note:         "mapped",
	}
	m.renew = func(rCtx context.Context) error {
		return c.AddPortMappingCtx(rCtx, "", uint16(port), "UDP", uint16(port), localIP, true, "MiniRemote ICE", leaseDurationSec)
	}
	m.unmap = func(uCtx context.Context) error {
		return c.DeletePortMappingCtx(uCtx, "", uint16(port), "UDP")
	}
	m.logger.Info("UPnP port mapping active", "method", method, "external", fmt.Sprintf("%s:%d", extIPStr, port))
	return true
}

func (m *Mapping) tryUPnPv2(ctx context.Context, localIP string, port int) bool {
	if clients, _, err := internetgateway2.NewWANIPConnection2ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv2 (WANIP2)", c, localIP, port) {
				return true
			}
		}
	}
	if clients, _, err := internetgateway2.NewWANIPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv2 (WANIP1)", c, localIP, port) {
				return true
			}
		}
	}
	if clients, _, err := internetgateway2.NewWANPPPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv2 (WANPPP1)", c, localIP, port) {
				return true
			}
		}
	}
	return false
}

func (m *Mapping) tryUPnPv1(ctx context.Context, localIP string, port int) bool {
	if clients, _, err := internetgateway1.NewWANIPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv1 (WANIP1)", c, localIP, port) {
				return true
			}
		}
	}
	if clients, _, err := internetgateway1.NewWANPPPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv1 (WANPPP1)", c, localIP, port) {
				return true
			}
		}
	}
	return false
}

func (m *Mapping) tryNATPMP(port int) bool {
	gwIP, err := gateway.DiscoverGateway()
	if err != nil || gwIP == nil {
		return false
	}
	client := natpmp.NewClientWithTimeout(gwIP, 2*time.Second)
	extResp, err := client.GetExternalAddress()
	if err != nil {
		return false
	}
	extIP := net.IPv4(extResp.ExternalIPAddress[0], extResp.ExternalIPAddress[1], extResp.ExternalIPAddress[2], extResp.ExternalIPAddress[3])
	if !IsPublicIPv4(extIP) {
		m.Res = Result{
			OK:           false,
			Method:       "NAT-PMP",
			ExternalIP:   extIP.String(),
			InternalPort: port,
			Note:         fmt.Sprintf("external IP %s is private/CGNAT; skipped", extIP.String()),
		}
		return false
	}
	mapResp, err := client.AddPortMapping("udp", port, port, leaseDurationSec)
	if err != nil {
		m.Res = Result{
			OK:           false,
			Method:       "NAT-PMP",
			ExternalIP:   extIP.String(),
			InternalPort: port,
			Note:         fmt.Sprintf("AddPortMapping failed: %v", err),
		}
		return false
	}
	extPort := int(mapResp.MappedExternalPort)
	m.Res = Result{
		OK:           true,
		Method:       "NAT-PMP",
		ExternalIP:   extIP.String(),
		ExternalPort: extPort,
		InternalPort: port,
		Note:         "mapped",
	}
	m.renew = func(_ context.Context) error {
		_, err := client.AddPortMapping("udp", port, extPort, leaseDurationSec)
		return err
	}
	m.unmap = func(_ context.Context) error {
		_, err := client.AddPortMapping("udp", port, 0, 0)
		return err
	}
	m.logger.Info("NAT-PMP port mapping active", "external", fmt.Sprintf("%s:%d", extIP.String(), extPort))
	return true
}

func outboundLocalIPv4() string {
	conn, err := net.DialTimeout("udp4", "1.1.1.1:80", 2*time.Second)
	if err != nil {
		return ""
	}
	defer conn.Close()
	if la, ok := conn.LocalAddr().(*net.UDPAddr); ok && la.IP != nil {
		return la.IP.String()
	}
	return ""
}
