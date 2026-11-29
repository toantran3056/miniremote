package netmap

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/huin/goupnp/dcps/internetgateway1"
	"github.com/huin/goupnp/dcps/internetgateway2"
	"github.com/jackpal/gateway"
	natpmp "github.com/jackpal/go-nat-pmp"
	"github.com/pion/stun/v3"
)

// ExternalIPKind classifies the external IP reported by UPnP/NAT-PMP.
type ExternalIPKind int

const (
	ExtIPEmptyOrErr ExternalIPKind = iota // (a) empty string or error
	ExtIPPrivate                          // (b) RFC1918 / CGNAT / non-public (real double-NAT)
	ExtIPPublic                           // (c) valid public IPv4
)

// ClassifyExternalIP classifies a raw external IP string from a router.
func ClassifyExternalIP(raw string, err error) (ExternalIPKind, net.IP) {
	if err != nil {
		return ExtIPEmptyOrErr, nil
	}
	s := strings.TrimSpace(raw)
	if s == "" || s == "0.0.0.0" {
		return ExtIPEmptyOrErr, nil
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return ExtIPEmptyOrErr, nil
	}
	if IsPublicIPv4(ip) {
		return ExtIPPublic, ip
	}
	return ExtIPPrivate, ip
}

// STUNProbeFunc queries a STUN server from the bound UDP socket and returns (publicIP, publicPort, err).
type STUNProbeFunc func(ctx context.Context) (string, int, error)

// Result describes the outcome of automatic UPnP / NAT-PMP port mapping.
type Result struct {
	OK             bool
	Method         string
	ExternalIP     string
	RawRouterIP    string
	ExternalIPKind ExternalIPKind
	ExternalPort   int
	InternalPort   int
	STUNVerified   bool
	Note           string
}

// IsPublicIPv4 returns true iff ip is a globally routable public IPv4 address.
func IsPublicIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() || v4.IsMulticast() || v4.IsUnspecified() {
		return false
	}
	if v4[0] == 10 {
		return false
	}
	if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
		return false
	}
	if v4[0] == 192 && v4[1] == 168 {
		return false
	}
	if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}
	return true
}

// DefaultGatewayIP returns the host's default IPv4 gateway address, or "" if unavailable.
func DefaultGatewayIP() string {
	gw, err := gateway.DiscoverGateway()
	if err != nil || gw == nil {
		return ""
	}
	return gw.String()
}

// LocalLANIPv4s returns non-loopback, non-link-local IPv4 addresses on active physical interfaces
// (excluding interfaces whose name matches any case-insensitive prefix in ignorePrefixes).
func LocalLANIPv4s(ignorePrefixes []string) []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		lowerName := strings.ToLower(iface.Name)
		ignored := false
		for _, p := range ignorePrefixes {
			p = strings.ToLower(strings.TrimSpace(p))
			if p != "" && (strings.HasPrefix(lowerName, p) || strings.Contains(lowerName, p)) {
				ignored = true
				break
			}
		}
		if ignored {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			v4 := ip.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsUnspecified() {
				continue
			}
			out = append(out, fmt.Sprintf("%s (%s)", v4.String(), iface.Name))
		}
	}
	return out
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

const leaseDurationSec = 1800

// MapUDP attempts UPnP-IGD (v2, v1) then NAT-PMP for the given port.
// If verifySTUN is provided, case (a) (router returns empty/error external IP) will still
// create the mapping and verify via STUN from the exact mapped UDP port.
func MapUDP(ctx context.Context, port int, verifySTUN STUNProbeFunc, logger *slog.Logger) *Mapping {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Mapping{
		Res: Result{
			Method:       "none",
			InternalPort: port,
			Note:         "router không phản hồi UPnP / NAT-PMP",
		},
		logger: logger,
	}

	probeCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()

	localIP := outboundLocalIPv4()
	if localIP != "" {
		if m.tryUPnPv2(probeCtx, localIP, port, verifySTUN) {
			return m
		}
		if m.tryUPnPv1(probeCtx, localIP, port, verifySTUN) {
			return m
		}
	}
	if m.tryNATPMP(probeCtx, port, verifySTUN) {
		return m
	}

	logger.Info("UPnP/NAT-PMP unavailable; continuing with STUN/ICE", "method", m.Res.Method, "note", m.Res.Note)
	return m
}

// MakeSTUNVerifier builds a STUNProbeFunc that sends a STUN Binding Request from
// the exact bound UDP PacketConn (must be called BEFORE Pion ICEUDPMux starts reading it).
func MakeSTUNVerifier(pc net.PacketConn, stunServers []string) STUNProbeFunc {
	return func(ctx context.Context) (string, int, error) {
		if pc == nil {
			return "", 0, fmt.Errorf("no UDP socket provided for STUN verification")
		}
		for _, raw := range stunServers {
			hostPort := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "stun:"), "stuns:")
			if idx := strings.Index(hostPort, "?"); idx >= 0 {
				hostPort = hostPort[:idx]
			}
			if !strings.Contains(hostPort, ":") {
				hostPort += ":3478"
			}
			raddr, err := net.ResolveUDPAddr("udp4", hostPort)
			if err != nil {
				continue
			}
			msg := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
			_ = pc.SetDeadline(time.Now().Add(3 * time.Second))
			if _, err := pc.WriteTo(msg.Raw, raddr); err != nil {
				continue
			}
			buf := make([]byte, 1500)
			for {
				if ctx.Err() != nil {
					_ = pc.SetDeadline(time.Time{})
					return "", 0, ctx.Err()
				}
				n, _, err := pc.ReadFrom(buf)
				if err != nil {
					break
				}
				var resp stun.Message
				resp.Raw = append([]byte(nil), buf[:n]...)
				if err := resp.Decode(); err != nil || resp.TransactionID != msg.TransactionID {
					continue
				}
				var xorAddr stun.XORMappedAddress
				if err := xorAddr.GetFrom(&resp); err == nil {
					_ = pc.SetDeadline(time.Time{})
					return xorAddr.IP.String(), xorAddr.Port, nil
				}
			}
			_ = pc.SetDeadline(time.Time{})
		}
		return "", 0, fmt.Errorf("STUN verification failed across all STUN servers")
	}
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
				_ = m.renew(rCtx)
				rCancel()
			}
		}
	}()
}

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
		_ = unmap(ctx)
	}
}

type upnpClient interface {
	GetExternalIPAddressCtx(ctx context.Context) (string, error)
	AddPortMappingCtx(ctx context.Context, remoteHost string, externalPort uint16, protocol string, internalPort uint16, internalClient string, enabled bool, desc string, leaseDuration uint32) error
	DeletePortMappingCtx(ctx context.Context, remoteHost string, externalPort uint16, protocol string) error
}

// mapWithUPnPClient implements the 3-way external IP classification (a)/(b)/(c) + STUN verification.
func (m *Mapping) mapWithUPnPClient(ctx context.Context, method string, c upnpClient, localIP string, port int, verifySTUN STUNProbeFunc) bool {
	extIPStr, extErr := c.GetExternalIPAddressCtx(ctx)
	kind, _ := ClassifyExternalIP(extIPStr, extErr)

	switch kind {
	case ExtIPPrivate:
		// (b) Real double-NAT: do not leave any mapping; report clearly.
		m.Res = Result{
			OK:             false,
			Method:         method,
			RawRouterIP:    extIPStr,
			ExternalIPKind: ExtIPPrivate,
			InternalPort:   port,
			Note:           fmt.Sprintf("Mạng có 2 lớp NAT (modem + router, IP router=%q): UPnP chỉ mở được ở router trong, không giúp kết nối từ 4G/5G", extIPStr),
		}
		return false

	case ExtIPPublic:
		// (c) Router reported a real public IPv4.
		if err := c.AddPortMappingCtx(ctx, "", uint16(port), "UDP", uint16(port), localIP, true, "MiniRemote ICE", leaseDurationSec); err != nil {
			m.Res = Result{
				OK:             false,
				Method:         method,
				RawRouterIP:    extIPStr,
				ExternalIPKind: ExtIPPublic,
				InternalPort:   port,
				Note:           fmt.Sprintf("AddPortMapping thất bại (router IP=%s): %v", extIPStr, err),
			}
			return false
		}
		m.Res = Result{
			OK:             true,
			Method:         method,
			ExternalIP:     extIPStr,
			RawRouterIP:    extIPStr,
			ExternalIPKind: ExtIPPublic,
			ExternalPort:   port,
			InternalPort:   port,
			Note:           "mapped (router public IP)",
		}
		m.renew = func(rCtx context.Context) error {
			return c.AddPortMappingCtx(rCtx, "", uint16(port), "UDP", uint16(port), localIP, true, "MiniRemote ICE", leaseDurationSec)
		}
		m.unmap = func(uCtx context.Context) error {
			return c.DeletePortMappingCtx(uCtx, "", uint16(port), "UDP")
		}
		m.logger.Info("UPnP port mapping active", "method", method, "external", fmt.Sprintf("%s:%d", extIPStr, port))
		return true

	default:
		// (a) Router returned empty string or error for GetExternalIPAddress:
		// still create the mapping, then verify via STUN from the exact mapped UDP port!
		if err := c.AddPortMappingCtx(ctx, "", uint16(port), "UDP", uint16(port), localIP, true, "MiniRemote ICE", leaseDurationSec); err != nil {
			m.Res = Result{
				OK:             false,
				Method:         method,
				RawRouterIP:    extIPStr,
				ExternalIPKind: ExtIPEmptyOrErr,
				InternalPort:   port,
				Note:           fmt.Sprintf("Router trả external IP rỗng/lỗi (%q / %v) và AddPortMapping thất bại: %v", extIPStr, extErr, err),
			}
			return false
		}

		if verifySTUN == nil {
			_ = c.DeletePortMappingCtx(ctx, "", uint16(port), "UDP")
			m.Res = Result{
				OK:             false,
				Method:         method,
				RawRouterIP:    extIPStr,
				ExternalIPKind: ExtIPEmptyOrErr,
				InternalPort:   port,
				Note:           "Router trả external IP rỗng và không có STUN verifier; đã gỡ mapping",
			}
			return false
		}

		stunIP, stunPort, sErr := verifySTUN(ctx)
		if sErr != nil || !IsPublicIPv4(net.ParseIP(stunIP)) || stunPort != port {
			_ = c.DeletePortMappingCtx(ctx, "", uint16(port), "UDP")
			m.Res = Result{
				OK:             false,
				Method:         method,
				RawRouterIP:    extIPStr,
				ExternalIPKind: ExtIPEmptyOrErr,
				InternalPort:   port,
				Note: fmt.Sprintf("Router trả external IP rỗng; kiểm chứng STUN không khớp (STUN=%s:%d, mapped=%d, err=%v) -> đã gỡ mapping",
					stunIP, stunPort, port, sErr),
			}
			return false
		}

		m.Res = Result{
			OK:             true,
			Method:         method,
			ExternalIP:     stunIP,
			RawRouterIP:    extIPStr,
			ExternalIPKind: ExtIPEmptyOrErr,
			ExternalPort:   port,
			InternalPort:   port,
			STUNVerified:   true,
			Note:           fmt.Sprintf("mapped + kiểm chứng STUN khớp (%s:%d)", stunIP, port),
		}
		m.renew = func(rCtx context.Context) error {
			return c.AddPortMappingCtx(rCtx, "", uint16(port), "UDP", uint16(port), localIP, true, "MiniRemote ICE", leaseDurationSec)
		}
		m.unmap = func(uCtx context.Context) error {
			return c.DeletePortMappingCtx(uCtx, "", uint16(port), "UDP")
		}
		m.logger.Info("UPnP port mapping verified via STUN", "method", method, "external", fmt.Sprintf("%s:%d", stunIP, port))
		return true
	}
}

func (m *Mapping) tryUPnPv2(ctx context.Context, localIP string, port int, verifySTUN STUNProbeFunc) bool {
	if clients, _, err := internetgateway2.NewWANIPConnection2ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv2 (WANIP2)", c, localIP, port, verifySTUN) {
				return true
			}
		}
	}
	if clients, _, err := internetgateway2.NewWANIPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv2 (WANIP1)", c, localIP, port, verifySTUN) {
				return true
			}
		}
	}
	if clients, _, err := internetgateway2.NewWANPPPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv2 (WANPPP1)", c, localIP, port, verifySTUN) {
				return true
			}
		}
	}
	return false
}

func (m *Mapping) tryUPnPv1(ctx context.Context, localIP string, port int, verifySTUN STUNProbeFunc) bool {
	if clients, _, err := internetgateway1.NewWANIPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv1 (WANIP1)", c, localIP, port, verifySTUN) {
				return true
			}
		}
	}
	if clients, _, err := internetgateway1.NewWANPPPConnection1ClientsCtx(ctx); err == nil {
		for _, c := range clients {
			if m.mapWithUPnPClient(ctx, "UPnP-IGDv1 (WANPPP1)", c, localIP, port, verifySTUN) {
				return true
			}
		}
	}
	return false
}

func (m *Mapping) tryNATPMP(ctx context.Context, port int, verifySTUN STUNProbeFunc) bool {
	gwIP, err := gateway.DiscoverGateway()
	if err != nil || gwIP == nil {
		return false
	}
	client := natpmp.NewClientWithTimeout(gwIP, 2*time.Second)
	extResp, extErr := client.GetExternalAddress()
	extStr := ""
	if extErr == nil {
		extStr = net.IPv4(extResp.ExternalIPAddress[0], extResp.ExternalIPAddress[1], extResp.ExternalIPAddress[2], extResp.ExternalIPAddress[3]).String()
	}
	kind, _ := ClassifyExternalIP(extStr, extErr)
	if kind == ExtIPPrivate {
		m.Res = Result{
			OK:             false,
			Method:         "NAT-PMP",
			RawRouterIP:    extStr,
			ExternalIPKind: ExtIPPrivate,
			InternalPort:   port,
			Note:           fmt.Sprintf("Mạng có 2 lớp NAT (modem + router, IP router=%q): NAT-PMP chỉ mở được ở router trong", extStr),
		}
		return false
	}
	mapResp, err := client.AddPortMapping("udp", port, port, leaseDurationSec)
	if err != nil {
		return false
	}
	extPort := int(mapResp.MappedExternalPort)
	if kind == ExtIPEmptyOrErr {
		if verifySTUN == nil {
			_, _ = client.AddPortMapping("udp", port, 0, 0)
			return false
		}
		stunIP, stunPort, sErr := verifySTUN(ctx)
		if sErr != nil || !IsPublicIPv4(net.ParseIP(stunIP)) || stunPort != extPort {
			_, _ = client.AddPortMapping("udp", port, 0, 0)
			return false
		}
		extStr = stunIP
	}
	m.Res = Result{
		OK:             true,
		Method:         "NAT-PMP",
		ExternalIP:     extStr,
		ExternalPort:   extPort,
		InternalPort:   port,
		STUNVerified:   kind == ExtIPEmptyOrErr,
		Note:           "mapped",
	}
	m.renew = func(_ context.Context) error {
		_, err := client.AddPortMapping("udp", port, extPort, leaseDurationSec)
		return err
	}
	m.unmap = func(_ context.Context) error {
		_, err := client.AddPortMapping("udp", port, 0, 0)
		return err
	}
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
