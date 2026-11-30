package peer

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"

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
	// RFC 5389: top 2 bits of first byte must be 0, magic cookie at bytes 4..7 = 0x2112A442.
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

func (c *stunObservingPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(p)
	if err == nil && n >= 20 {
		switch classifySTUNPacket(p[:n]) {
		case 0x0001: // STUN Binding Request
			iceBindingsRecv.Add(1)
			if iceDebugEnabled.Load() && c.logger != nil {
				c.logger.Info("ICE STUN binding request received", "from", formatMaskedAddr(addr), "localPort", c.localPort)
			}
		case 0x0101: // STUN Binding Success Response
			iceRespsRecv.Add(1)
			if iceDebugEnabled.Load() && c.logger != nil {
				c.logger.Info("ICE STUN binding response received", "from", formatMaskedAddr(addr), "localPort", c.localPort)
			}
		}
	}
	return n, addr, err
}

func (c *stunObservingPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if len(p) >= 20 && classifySTUNPacket(p) == 0x0001 {
		iceChecksSent.Add(1)
		if iceDebugEnabled.Load() && c.logger != nil {
			c.logger.Info("ICE connectivity check sent", "localPort", c.localPort, "to", formatMaskedAddr(addr))
		}
	}
	return c.PacketConn.WriteTo(p, addr)
}

// DualStackUDPMux holds a properly isolated per-interface IPv4 + IPv6 MultiUDPMux on a fixed port.
// Unlike wrapping unspecified 0.0.0.0 and [::] UDPMuxDefault instances (where the [::] mux
// erroneously registers IPv4 listen addresses and clobbers the IPv4 mux on Windows IPV6_V6ONLY),
// binding each concrete interface IP guarantees IPv4 LAN host candidates use udp4 sockets and
// IPv6 global host candidates use udp6 sockets on the exact same fixed port.
type DualStackUDPMux struct {
	Mux       ice.UDPMux
	Port      int
	IPv4Conns []net.PacketConn
	IPv6Conns []net.PacketConn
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

// NewDualStackUDPMux binds each non-ignored concrete IPv4 and global IPv6 interface address
// on the specified UDP port and combines them into a single Pion ice.MultiUDPMuxDefault.
// When customNet is nil, standard OS networking is used; tests can pass a pion/transport/v5/vnet.Net.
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

	res := &DualStackUDPMux{Port: port}
	var muxes []ice.UDPMux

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

			var network string
			var isV6 bool
			if ip4 := ip.To4(); ip4 != nil {
				ip = ip4
				network = "udp4"
			} else {
				isV6 = true
				network = "udp6"
			}

			rawConn, lErr := tNet.ListenUDP(network, &net.UDPAddr{IP: ip, Port: port})
			if lErr != nil {
				if logger != nil {
					logger.Debug("skipping ICE UDPMux bind on address", "iface", iface.Name, "addr", maskCandidateIP(ip.String()), "port", port, "err", lErr)
				}
				continue
			}
			obs := &stunObservingPacketConn{
				PacketConn: rawConn,
				logger:     logger,
				localPort:  port,
			}
			m := ice.NewUDPMuxDefault(ice.UDPMuxParams{
				UDPConn: obs,
				Net:     tNet,
			})
			muxes = append(muxes, m)
			if isV6 {
				res.IPv6Conns = append(res.IPv6Conns, rawConn)
			} else {
				res.IPv4Conns = append(res.IPv4Conns, rawConn)
			}
			if logger != nil {
				logger.Info("ICE UDPMux bound", "net", network, "iface", iface.Name, "addr", maskCandidateIP(ip.String()), "port", port)
			}
		}
	}

	if len(muxes) == 0 {
		return nil, fmt.Errorf("no usable network interfaces bound on UDP port %d", port)
	}
	if len(muxes) == 1 {
		res.Mux = muxes[0]
	} else {
		res.Mux = ice.NewMultiUDPMuxDefault(muxes...)
	}
	return res, nil
}
