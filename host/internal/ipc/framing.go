package ipc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	// MaxFrameSize limits a single IPC frame payload to 16 MiB.
	MaxFrameSize = 16 * 1024 * 1024

	// Message types for the service <-> agent and service <-> tray pipes.
	MsgVideoFrame byte = 1
	MsgHostStats  byte = 2
	MsgDesktop    byte = 3
	MsgClipboard  byte = 4
	MsgInput      byte = 5
	MsgControl    byte = 6
	MsgTrayReq     byte = 7
	MsgTrayResp    byte = 8
	MsgTrayEvent   byte = 9
	MsgCursorPos   byte = 10
	MsgCursorShape byte = 11
)

var (
	ErrFrameTooLarge = errors.New("ipc: frame exceeds max size")
	ErrBadPayload    = errors.New("ipc: invalid payload")
)

// DesktopStatePayload reports the active input desktop name and transition state.
type DesktopStatePayload struct {
	Name      string `json:"name"`
	Switching bool   `json:"switching"`
}

// ClipboardPayload carries UTF-8 clipboard text across the agent pipe.
type ClipboardPayload struct {
	Text string `json:"text"`
}

// InputPayload wraps a remote input message forwarded from service to agent.
type InputPayload struct {
	Kind    string          `json:"kind"` // "ctl", "mouse", "release_all"
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ControlPayload carries control commands between service and agent.
type ControlPayload struct {
	Cmd        string `json:"cmd"` // "set_active", "set_preset", "set_bwe", "request_keyframe", "latency_marker", "selftest_clipboard", "selftest_clipboard_res", "ping", "pong", "shutdown"
	Active     bool   `json:"active,omitempty"`
	Preset     string `json:"preset,omitempty"`
	BitrateBPS int    `json:"bitrate_bps,omitempty"`
	TWCCCount  uint64 `json:"twcc_count,omitempty"`
	MarkerTS   uint32 `json:"marker_ts,omitempty"`
	Text       string `json:"text,omitempty"`
	OK         bool   `json:"ok,omitempty"`
	Error      string `json:"err,omitempty"`
}

// TrayRequest is sent from `mrhost.exe tray`, `selftest`, or `sendto` to `mrhost.exe service`.
type TrayRequest struct {
	ID    uint64   `json:"id"`
	Cmd   string   `json:"cmd"` // "get_status", "get_localui_url", "disconnect", "selftest_files", "selftest_clipboard", "sendto"
	Paths []string `json:"paths,omitempty"`
}

// TrayResponse is returned from `mrhost.exe service` to `mrhost.exe tray` / `selftest`.
type TrayResponse struct {
	ID        uint64 `json:"id"`
	OK        bool   `json:"ok"`
	URL       string `json:"url,omitempty"`
	Connected bool   `json:"connected,omitempty"`
	Paused    bool   `json:"paused,omitempty"`
	PeerName  string `json:"peer_name,omitempty"`
	HostName  string `json:"host_name,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Error     string `json:"err,omitempty"`
}

// TrayEvent is pushed from `mrhost.exe service` to connected tray clients.
type TrayEvent struct {
	Event    string `json:"event"` // "status", "connected", "disconnected", "file_received", "paused"
	PeerName string `json:"peer_name,omitempty"`
	FileName string `json:"file_name,omitempty"`
	HostName string `json:"host_name,omitempty"`
	Paused   bool   `json:"paused,omitempty"`
}

// WriteFrame writes a single framed message: [1B type][4B u32 BE len][payload].
func WriteFrame(w io.Writer, msgType byte, payload []byte) error {
	if len(payload) > MaxFrameSize {
		return ErrFrameTooLarge
	}
	var hdr [5]byte
	hdr[0] = msgType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if err := writeFull(w, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if err := writeFull(w, payload); err != nil {
			return err
		}
	}
	return nil
}

// ReadFrame reads a single framed message from r.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	msgType := hdr[0]
	n := binary.BigEndian.Uint32(hdr[1:5])
	if n > MaxFrameSize {
		return 0, nil, ErrFrameTooLarge
	}
	if n == 0 {
		return msgType, nil, nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return msgType, buf, nil
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// EncodeVideoPayload packs capture timestamp, keyframe flag, and Annex-B bytes.
func EncodeVideoPayload(captureUnixNano int64, isKey bool, annexB []byte) []byte {
	out := make([]byte, 9+len(annexB))
	binary.BigEndian.PutUint64(out[0:8], uint64(captureUnixNano))
	if isKey {
		out[8] = 1
	}
	copy(out[9:], annexB)
	return out
}

// DecodeVideoPayload unpacks a MsgVideoFrame payload.
func DecodeVideoPayload(payload []byte) (captureUnixNano int64, isKey bool, annexB []byte, err error) {
	if len(payload) < 9 {
		return 0, false, nil, ErrBadPayload
	}
	captureUnixNano = int64(binary.BigEndian.Uint64(payload[0:8]))
	isKey = payload[8] != 0
	annexB = payload[9:]
	return captureUnixNano, isKey, annexB, nil
}

// FrameConn wraps an io.ReadWriteCloser with thread-safe frame writes.
type FrameConn struct {
	rwc     io.ReadWriteCloser
	writeMu sync.Mutex
}

// NewFrameConn wraps rwc in a FrameConn.
func NewFrameConn(rwc io.ReadWriteCloser) *FrameConn {
	return &FrameConn{rwc: rwc}
}

// Send writes a raw framed message.
func (c *FrameConn) Send(msgType byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return WriteFrame(c.rwc, msgType, payload)
}

// SendJSON marshals v as JSON and sends it as msgType.
func (c *FrameConn) SendJSON(msgType byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("ipc marshal: %w", err)
	}
	return c.Send(msgType, data)
}

// Recv reads the next framed message.
func (c *FrameConn) Recv() (byte, []byte, error) {
	return ReadFrame(c.rwc)
}

// Close closes the underlying connection.
func (c *FrameConn) Close() error {
	return c.rwc.Close()
}

// VideoFrame represents an encoded H.264 frame transported from agent to service.
type VideoFrame struct {
	CaptureUnixNano int64
	IsKey           bool
	Data            []byte
}

// LatestVideoSlot is a 1-slot latest-frame-wins queue between the IPC reader
// and the WebRTC WriteSample goroutine. It never blocks producers and preserves
// pending keyframes over subsequent P-frames.
type LatestVideoSlot struct {
	mu      sync.Mutex
	frame   VideoFrame
	has     bool
	closed  bool
	dropped uint64
	notify  chan struct{}
}

// NewLatestVideoSlot creates a new LatestVideoSlot.
func NewLatestVideoSlot() *LatestVideoSlot {
	return &LatestVideoSlot{
		notify: make(chan struct{}, 1),
	}
}

// Push inserts frame into the slot, dropping any older unconsumed frame.
// If the slot currently holds an unconsumed keyframe and the incoming frame is
// a P-frame, the incoming P-frame is dropped instead so the keyframe is not lost.
func (s *LatestVideoSlot) Push(frame VideoFrame) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.has {
		s.dropped++
		if s.frame.IsKey && !frame.IsKey {
			s.mu.Unlock()
			return
		}
	}
	s.frame = frame
	s.has = true
	s.mu.Unlock()

	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// Pop waits until a frame is available, ctx is cancelled, or the slot is closed.
func (s *LatestVideoSlot) Pop(ctx context.Context) (VideoFrame, bool) {
	for {
		s.mu.Lock()
		if s.has {
			f := s.frame
			s.frame = VideoFrame{}
			s.has = false
			s.mu.Unlock()
			return f, true
		}
		if s.closed {
			s.mu.Unlock()
			return VideoFrame{}, false
		}
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return VideoFrame{}, false
		case <-s.notify:
		}
	}
}

// Dropped returns the total number of overwritten/dropped frames.
func (s *LatestVideoSlot) Dropped() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// Close wakes any waiting Pop calls and prevents further pushes.
func (s *LatestVideoSlot) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.notify)
	}
	s.mu.Unlock()
}
