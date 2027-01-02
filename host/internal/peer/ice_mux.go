package peer

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"

	"miniremote/host/internal/config"
)

const stunMagicCookie uint32 = 0x2112A442

var (
	iceDebugEnabled atomic.Bool
	iceChecksSent   atomic.Int64
	iceBindingsRecv atomic.Int64
	iceRespsRecv    atomic.Int64
)

// UDPMuxStatus reports whether the fixed-port DualStackUDPMux initialized cleanly or fell back to ephemeral ports.
type UDPMuxStatus struct {
	Active            bool     `json:"active"`
	Port              int      `json:"port"`
	Error             string   `json:"error,omitempty"`
	IPv4Sockets       int      `json:"ipv4Sockets,omitempty"`
	IPv6Sockets       int      `json:"ipv6Sockets,omitempty"`
	PartialBindErrors []string `json:"partialBindErrors,omitempty"`
}

// SetICEDebug dynamically enables or disables verbose ICE packet/candidate logging without restart.
func SetICEDebug(enabled bool) {
	iceDebugEnabled.Store(enabled)
}

// IsICEDebugEnabled reports whether dynamic ICE debugging is currently enabled.
func IsICEDebugEnabled() bool {
	return iceDebugEnabled.Load()
}

// ICEDebugFlagPath returns the path of the flag file controlling dynamic ICE debugging.
func ICEDebugFlagPath(dataDir string) string {
	return filepath.Join(dataDir, "debug_ice.flag")
}

// SyncICEDebugFlagFile checks whether <dataDir>/debug_ice.flag exists and updates the atomic toggle.
func SyncICEDebugFlagFile(dataDir string) bool {
	if dataDir == "" {
		return iceDebugEnabled.Load()
	}
	_, err := os.Stat(ICEDebugFlagPath(dataDir))
	enabled := err == nil
	iceDebugEnabled.Store(enabled)
	return enabled
}

// ICEPacketCounters returns cumulative wire-level STUN counters observed on Host UDPMux sockets.
func ICEPacketCounters() (checksSent, bindingsRecv, respsRecv int64) {
	return iceChecksSent.Load(), iceBindingsRecv.Load(), iceRespsRecv.Load()
}

// stunObservingPacketConn wraps a net.PacketConn to count and optionally log
// outgoing STUN Binding Requests and incoming STUN Binding Requests/Responses.
type stunObservingPacketConn struct {
	net.PacketConn
	logger    *slog.Logger
	localPort int
}

func classifySTUNPacket(b []byte) uint16 {
	if len(b) < 20 {
		return 0
	}
	if b[0]&0xC0 != 0 {
		return 0
	}
	if binary.BigEndian.Uint32(b[4:8]) != stunMagicCookie {
		return 0
	}
	return binary.BigEndian.Uint16(b[0:2])
}

func formatMaskedAddr(addr net.Addr) string {
	if addr == nil {
		return "-"
	}
	if ua, ok := addr.(*net.UDPAddr); ok && ua != nil {
		return fmt.Sprintf("%s:%d", maskCandidateIP(ua.IP.String()), ua.Port)
	}
	host, port, err := net.SplitHostPort(addr.String())
	if err == nil {
		return fmt.Sprintf("%s:%s", maskCandidateIP(host), port)
	}
	return addr.String()
}

func observeIncomingSTUN(b []byte, addr net.Addr, logger *slog.Logger, localPort int) {
	if len(b) < 20 {
		return
	}
	switch classifySTUNPacket(b) {
	case 0x0001: // STUN Binding Request
		iceBindingsRecv.Add(1)
		if iceDebugEnabled.Load() && logger != nil {
			logger.Info("ICE STUN binding request received", "from", formatMaskedAddr(addr), "localPort", localPort)
		}
	case 0x0101: // STUN Binding Success Response
		iceRespsRecv.Add(1)
		if iceDebugEnabled.Load() && logger != nil {
			logger.Info("ICE STUN binding response received", "from", formatMaskedAddr(addr), "localPort", localPort)
		}
	}
}

func observeOutgoingSTUN(b []byte, addr net.Addr, logger *slog.Logger, localPort int) {
	if len(b) >= 20 && classifySTUNPacket(b) == 0x0001 {
		iceChecksSent.Add(1)
		if iceDebugEnabled.Load() && logger != nil {
			logger.Info("ICE connectivity check sent", "localPort", localPort, "to", formatMaskedAddr(addr))
		}
	}
}

func portFromAddr(addr net.Addr) int {
	if ua, ok := addr.(*net.UDPAddr); ok && ua != nil {
		return ua.Port
	}
	return 0
}

func (c *stunObservingPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(p)
	if err == nil && n >= 20 {
		observeIncomingSTUN(p[:n], addr, c.logger, c.localPort)
	}
	return n, addr, err
}

func (c *stunObservingPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	observeOutgoingSTUN(p, addr, c.logger, c.localPort)
	return c.PacketConn.WriteTo(p, addr)
}

// stunObservingUDPConn wraps transport.UDPConn so ephemeral (non-UDPMux) UDP sockets
// also record wire-level STUN checks/bindings/responses across ReadFrom*/WriteTo*.
type stunObservingUDPConn struct {
	transport.UDPConn
	logger    *slog.Logger
	localPort int
}

func (c *stunObservingUDPConn) Read(b []byte) (int, error) {
	n, err := c.UDPConn.Read(b)
	if err == nil && n >= 20 {
		observeIncomingSTUN(b[:n], c.UDPConn.RemoteAddr(), c.logger, c.localPort)
	}
	return n, err
}

func (c *stunObservingUDPConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := c.UDPConn.ReadFrom(p)
	if err == nil && n >= 20 {
		observeIncomingSTUN(p[:n], addr, c.logger, c.localPort)
	}
	return n, addr, err
}

func (c *stunObservingUDPConn) ReadFromUDP(b []byte) (int, *net.UDPAddr, error) {
	n, addr, err := c.UDPConn.ReadFromUDP(b)
	if err == nil && n >= 20 {
		observeIncomingSTUN(b[:n], addr, c.logger, c.localPort)
	}
	return n, addr, err
}

func (c *stunObservingUDPConn) ReadMsgUDP(b, oob []byte) (int, int, int, *net.UDPAddr, error) {
	n, oobn, flags, addr, err := c.UDPConn.ReadMsgUDP(b, oob)
	if err == nil && n >= 20 {
		observeIncomingSTUN(b[:n], addr, c.logger, c.localPort)
	}
	return n, oobn, flags, addr, err
}

func (c *stunObservingUDPConn) Write(b []byte) (int, error) {
	observeOutgoingSTUN(b, c.UDPConn.RemoteAddr(), c.logger, c.localPort)
	return c.UDPConn.Write(b)
}

func (c *stunObservingUDPConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	observeOutgoingSTUN(p, addr, c.logger, c.localPort)
	return c.UDPConn.WriteTo(p, addr)
}

func (c *stunObservingUDPConn) WriteToUDP(b []byte, addr *net.UDPAddr) (int, error) {
	observeOutgoingSTUN(b, addr, c.logger, c.localPort)
	return c.UDPConn.WriteToUDP(b, addr)
}

func (c *stunObservingUDPConn) WriteMsgUDP(b, oob []byte, addr *net.UDPAddr) (int, int, error) {
	observeOutgoingSTUN(b, addr, c.logger, c.localPort)
	return c.UDPConn.WriteMsgUDP(b, oob, addr)
}

// stunObservingNet wraps transport.Net so all Pion ICE UDP sockets (including ephemeral fallback sockets)
// are wrapped with wire-level STUN counters.
type stunObservingNet struct {
	transport.Net
	logger *slog.Logger
}

// NewStunObservingNet wraps inner (or stdnet.NewNet() when nil) to count STUN checks on all UDP sockets.
func NewStunObservingNet(inner transport.Net, logger *slog.Logger) (transport.Net, error) {
	if inner == nil {
		var err error
		inner, err = stdnet.NewNet()
		if err != nil {
			return nil, err
		}
	}
	return &stunObservingNet{Net: inner, logger: logger}, nil
}

func (n *stunObservingNet) ListenPacket(network, address string) (net.PacketConn, error) {
	pc, err := n.Net.ListenPacket(network, address)
	if err != nil {
		return nil, err
	}
	return &stunObservingPacketConn{
		PacketConn: pc,
		logger:     n.logger,
		localPort:  portFromAddr(pc.LocalAddr()),
	}, nil
}

func (n *stunObservingNet) ListenUDP(network string, locAddr *net.UDPAddr) (transport.UDPConn, error) {
	uc, err := n.Net.ListenUDP(network, locAddr)
	if err != nil {
		return nil, err
	}
	return &stunObservingUDPConn{
		UDPConn:   uc,
		logger:    n.logger,
		localPort: portFromAddr(uc.LocalAddr()),
	}, nil
}

// DualStackUDPMux holds a per-interface IPv4 + 1-stable-IPv6 MultiUDPMux on a fixed port.
// IPv4 sockets use UniversalUDPMuxDefault so STUN reflexive discovery (DiscoverPublicIPv4)
// runs directly over the EXACT SAME fixed UDP port socket used for ICE traffic.
type DualStackUDPMux struct {
	Mux               ice.UDPMux
	Port              int
	IPv4Conns         []net.PacketConn
	IPv6Conns         []net.PacketConn
	IPv4UnivMuxes     []*ice.UniversalUDPMuxDefault
	SelectedIPv6      string
	AllowedIPMap      map[string]bool
	PartialBindErrors []string
	tNet              transport.Net
}

// Close closes the underlying MultiUDPMux and all bound sockets.
func (d *DualStackUDPMux) Close() error {
	if d == nil {
		return nil
	}
	var firstErr error
	if d.Mux != nil {
		firstErr = d.Mux.Close()
	}
	for _, c := range d.IPv4Conns {
		_ = c.Close()
	}
	for _, c := range d.IPv6Conns {
		_ = c.Close()
	}
	return firstErr
}

// DiscoverPublicIPv4 sends a real STUN Binding Request from the fixed-port IPv4 UniversalUDPMux
// socket and returns the exact NAT-mapped (publicIP, externalPort) for THIS socket.
// Because UniversalUDPMuxDefault caches XOR-MAPPED-ADDRESS for 25s, repeated calls are instant
// and keep the NAT mapping warm on the exact same port across retries.
func (d *DualStackUDPMux) DiscoverPublicIPv4(ctx context.Context, stunURLs []string) (string, int) {
	if d == nil || len(d.IPv4UnivMuxes) == 0 || len(stunURLs) == 0 {
		return "", 0
	}
	for _, rawURL := range stunURLs {
		hostPort := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(rawURL), "stun:"), "stuns:")
		if hostPort == "" {
			continue
		}
		if !strings.Contains(hostPort, ":") {
			hostPort += ":3478"
		}
		srvAddr, err := d.tNet.ResolveUDPAddr("udp4", hostPort)
		if err != nil {
			continue
		}
		for _, um := range d.IPv4UnivMuxes {
			if ctx.Err() != nil {
				return "", 0
			}
			xorAddr, err := um.GetXORMappedAddr(srvAddr, 2*time.Second)
			if err == nil && xorAddr != nil && xorAddr.IP != nil && xorAddr.Port > 0 {
				return xorAddr.IP.String(), xorAddr.Port
			}
		}
	}
	return "", 0
}

type addrEntry struct {
	iface string
	ip    net.IP
	isV6  bool
	isTmp bool
}

// selectLocalAddrs returns the addresses the fixed UDP port should be bound to.
func selectLocalAddrs(ifaces []*transport.Interface, cfg *config.Config) []addrEntry {
	tempV6 := detectTemporaryIPv6Set()
	var v4List []addrEntry
	var v6Stable []addrEntry
	var v6Fallback []addrEntry

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if cfg != nil && cfg.ShouldIgnoreInterface(iface.Name) {
			continue
		}
		addrs, aErr := iface.Addrs()
		if aErr != nil {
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
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				v4List = append(v4List, addrEntry{iface: iface.Name, ip: ip4, isV6: false})
			} else if ip.IsGlobalUnicast() && !ip.IsPrivate() {
				isTmp := tempV6[ip.String()]
				entry := addrEntry{iface: iface.Name, ip: ip, isV6: true, isTmp: isTmp}
				if !isTmp {
					v6Stable = append(v6Stable, entry)
				} else {
					v6Fallback = append(v6Fallback, entry)
				}
			}
		}
	}

	// Pick all concrete IPv4 + at most ONE stable global IPv6 address (avoid 4-10 privacy IPv6 candidates).
	selected := make([]addrEntry, 0, len(v4List)+1)
	selected = append(selected, v4List...)
	if len(v6Stable) > 0 {
		selected = append(selected, v6Stable[0])
	} else if len(v6Fallback) > 0 {
		selected = append(selected, v6Fallback[0])
	}
	return selected
}

// UsableLocalIPs lists (sorted) the addresses NewDualStackUDPMux would bind right now.
func UsableLocalIPs(cfg *config.Config) []string {
	tNet, err := stdnet.NewNet()
	if err != nil {
		return nil
	}
	ifaces, err := tNet.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range selectLocalAddrs(ifaces, cfg) {
		out = append(out, e.ip.String())
	}
	slices.Sort(out)
	return out
}

// NewDualStackUDPMux binds each non-ignored concrete IPv4 address (via UniversalUDPMuxDefault)
// and at most ONE stable global unicast IPv6 address (skipping RFC 4941 temporary/privacy IPv6)
// on the specified fixed UDP port.
func NewDualStackUDPMux(port int, cfg *config.Config, customNet transport.Net, logger *slog.Logger) (*DualStackUDPMux, error) {
	if port <= 0 {
		return nil, fmt.Errorf("invalid ICE UDP port %d", port)
	}
	tNet := customNet
	if tNet == nil {
		var err error
		tNet, err = stdnet.NewNet()
		if err != nil {
			return nil, fmt.Errorf("init stdnet: %w", err)
		}
	}

	ifaces, err := tNet.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list interfaces: %w", err)
	}
	selected := selectLocalAddrs(ifaces, cfg)

	res := &DualStackUDPMux{
		Port:         port,
		AllowedIPMap: make(map[string]bool),
		tNet:         tNet,
	}
	var muxes []ice.UDPMux
	var bindErrs []string

	if len(selected) == 0 {
		return nil, fmt.Errorf("no usable non-ignored IPv4/IPv6 addresses found across %d interface(s) for UDP port %d", len(ifaces), port)
	}

	for _, e := range selected {
		network := "udp4"
		if e.isV6 {
			network = "udp6"
		}
		rawConn, lErr := tNet.ListenUDP(network, &net.UDPAddr{IP: e.ip, Port: port})
		if lErr != nil {
			errDesc := fmt.Sprintf("%s %s (%s): %v", network, maskCandidateIP(e.ip.String()), e.iface, lErr)
			bindErrs = append(bindErrs, errDesc)
			if logger != nil {
				logger.Warn("ICE UDPMux bind failed on address", "net", network, "iface", e.iface, "addr", maskCandidateIP(e.ip.String()), "port", port, "err", lErr)
			}
			continue
		}
		obs := &stunObservingPacketConn{
			PacketConn: rawConn,
			logger:     logger,
			localPort:  port,
		}
		if !e.isV6 {
			// Use UniversalUDPMuxDefault for IPv4 so STUN reflexive discovery uses the EXACT SAME fixed port socket!
			um := ice.NewUniversalUDPMuxDefault(ice.UniversalUDPMuxParams{
				UDPConn:               obs,
				Net:                   tNet,
				XORMappedAddrCacheTTL: 25 * time.Second,
			})
			muxes = append(muxes, um)
			res.IPv4UnivMuxes = append(res.IPv4UnivMuxes, um)
			res.IPv4Conns = append(res.IPv4Conns, rawConn)
		} else {
			m := ice.NewUDPMuxDefault(ice.UDPMuxParams{
				UDPConn: obs,
				Net:     tNet,
			})
			muxes = append(muxes, m)
			res.IPv6Conns = append(res.IPv6Conns, rawConn)
			res.SelectedIPv6 = e.ip.String()
		}
		res.AllowedIPMap[e.ip.String()] = true
		if logger != nil {
			logger.Info("ICE UDPMux bound", "net", network, "iface", e.iface, "addr", maskCandidateIP(e.ip.String()), "port", port, "tempV6", e.isTmp)
		}
	}

	res.PartialBindErrors = bindErrs
	if len(muxes) == 0 {
		return nil, fmt.Errorf("bind UDP port %d failed on all %d selected address(es): %s", port, len(selected), strings.Join(bindErrs, "; "))
	}
	if len(muxes) == 1 {
		res.Mux = muxes[0]
	} else {
		res.Mux = ice.NewMultiUDPMuxDefault(muxes...)
	}
	return res, nil
}
