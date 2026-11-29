package netmap

import (
	"log/slog"
	"net"
	"sync"
	"time"
)

// TracingPacketConn wraps a net.PacketConn and logs inbound STUN Binding Requests
// (when debug logging is enabled) so we can verify whether 5G peers reach the Host ICE port.
type TracingPacketConn struct {
	net.PacketConn
	localPort int
	logger    *slog.Logger

	mu       sync.Mutex
	lastSeen map[string]time.Time
}

func NewTracingPacketConn(pc net.PacketConn, localPort int, logger *slog.Logger) *TracingPacketConn {
	return &TracingPacketConn{
		PacketConn: pc,
		localPort:  localPort,
		logger:     logger,
		lastSeen:   make(map[string]time.Time),
	}
}

func (t *TracingPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := t.PacketConn.ReadFrom(p)
	if err == nil && n >= 20 && addr != nil && t.logger != nil {
		// STUN Binding Request: Type 0x0001 and Magic Cookie 0x2112A442 at bytes 4..7
		if p[0] == 0x00 && p[1] == 0x01 && p[4] == 0x21 && p[5] == 0x12 && p[6] == 0xA4 && p[7] == 0x42 {
			key := addr.String()
			now := time.Now()
			t.mu.Lock()
			prev, ok := t.lastSeen[key]
			shouldLog := !ok || now.Sub(prev) > 3*time.Second
			if shouldLog {
				t.lastSeen[key] = now
			}
			t.mu.Unlock()
			if shouldLog {
				t.logger.Debug("ICE inbound STUN Binding Request", "src", key, "localPort", t.localPort)
			}
		}
	}
	return n, addr, err
}
