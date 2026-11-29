//go:build windows

package files

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	ChunkHeaderSize      = 20              // 16B transfer ID + 4B uint32 BE seq
	DefaultChunkSize64K  = 64 * 1024       // 64 KB when SCTP maxMessageSize permits
	FallbackChunkSize16K = 16 * 1024       // 16 KB safe fallback
	HighWaterBytes       = 4 * 1024 * 1024 // Pause sending above 4 MB buffered
	LowWaterBytes        = 1 * 1024 * 1024 // Resume sending at 1 MB buffered
)

// ParseTransferID decodes a 32-char hex string into a 16-byte transfer ID.
func ParseTransferID(s string) ([16]byte, error) {
	var id [16]byte
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 16 {
		return id, fmt.Errorf("invalid transfer id %q", s)
	}
	copy(id[:], b)
	return id, nil
}

// EncodeChunkFrame builds a binary frame [16B id][u32 BE seq][data].
func EncodeChunkFrame(id [16]byte, seq uint32, data []byte) []byte {
	buf := make([]byte, ChunkHeaderSize+len(data))
	copy(buf[0:16], id[:])
	binary.BigEndian.PutUint32(buf[16:20], seq)
	copy(buf[20:], data)
	return buf
}

// DecodeChunkFrame splits a binary frame into (id, seq, payload).
func DecodeChunkFrame(frame []byte) ([16]byte, uint32, []byte, error) {
	var id [16]byte
	if len(frame) < ChunkHeaderSize {
		return id, 0, nil, errors.New("file chunk frame too short")
	}
	copy(id[:], frame[0:16])
	seq := binary.BigEndian.Uint32(frame[16:20])
	return id, seq, frame[20:], nil
}

// ChooseChunkSize picks 64 KB if maxMsgSize supports it, otherwise 16 KB.
func ChooseChunkSize(maxMsgSize uint32) int {
	if maxMsgSize == 0 || maxMsgSize >= DefaultChunkSize64K+ChunkHeaderSize {
		return DefaultChunkSize64K
	}
	if maxMsgSize > FallbackChunkSize16K+ChunkHeaderSize {
		return FallbackChunkSize16K
	}
	if maxMsgSize > ChunkHeaderSize+1024 {
		return int(maxMsgSize) - ChunkHeaderSize
	}
	return FallbackChunkSize16K
}

// Receiver streams incoming file chunks directly to a .part file while computing SHA-256.
type Receiver struct {
	ID        string
	IDBytes   [16]byte
	FinalName string
	FinalPath string
	PartPath  string
	Expected  int64

	mu       sync.Mutex
	f        *os.File
	h        hash.Hash
	nextSeq  uint32
	received int64
	closed   bool
	progress chan struct{}
}

// NewReceiver creates a streaming file receiver in downloadDir using a unique filename + .part temp file.
func NewReceiver(downloadDir, idHex, rawName string, expectedSize int64) (*Receiver, error) {
	idBytes, err := ParseTransferID(idHex)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(downloadDir, 0o755); err != nil {
		return nil, err
	}
	finalName, finalPath := UniqueFilename(downloadDir, rawName)
	partPath := finalPath + ".part"
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return &Receiver{
		ID:        idHex,
		IDBytes:   idBytes,
		FinalName: finalName,
		FinalPath: finalPath,
		PartPath:  partPath,
		Expected:  expectedSize,
		f:         f,
		h:         sha256.New(),
		progress:  make(chan struct{}, 1),
	}, nil
}

// WriteChunk validates seq and writes payload to disk + SHA-256 hash.
func (r *Receiver) WriteChunk(seq uint32, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.f == nil {
		return errors.New("receiver closed")
	}
	if seq != r.nextSeq {
		return fmt.Errorf("out-of-order chunk: got seq %d, want %d", seq, r.nextSeq)
	}
	if len(payload) > 0 {
		if _, err := r.f.Write(payload); err != nil {
			return err
		}
		_, _ = r.h.Write(payload)
		r.received += int64(len(payload))
	}
	r.nextSeq++
	select {
	case r.progress <- struct{}{}:
	default:
	}
	return nil
}

// WaitUntilReceived blocks until the receiver has received at least wantBytes and wantChunks
// (eliminating the race where `fend` on the `ctl` DataChannel overtakes trailing chunks on `file-<id>`).
func (r *Receiver) WaitUntilReceived(wantBytes int64, wantChunks uint32, timeout time.Duration) (gotBytes int64, gotChunks uint32) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		gotBytes = r.received
		gotChunks = r.nextSeq
		closed := r.closed
		r.mu.Unlock()
		if closed || (gotBytes >= wantBytes && gotChunks >= wantChunks) {
			return gotBytes, gotChunks
		}
		select {
		case <-r.progress:
		case <-deadline.C:
			r.mu.Lock()
			gotBytes = r.received
			gotChunks = r.nextSeq
			r.mu.Unlock()
			return gotBytes, gotChunks
		}
	}
}

// Stats returns the current received byte count and chunk count.
func (r *Receiver) Stats() (received int64, chunks uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.received, r.nextSeq
}

// Finish closes the .part file, verifies SHA-256, and atomically renames .part -> FinalPath.
// On SHA-256 mismatch, deletes the .part file and returns an error.
func (r *Receiver) Finish(expectedSHA256 string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("receiver already closed")
	}
	r.closed = true
	if r.f != nil {
		_ = r.f.Sync()
		_ = r.f.Close()
		r.f = nil
	}
	gotHash := hex.EncodeToString(r.h.Sum(nil))
	if !strings.EqualFold(gotHash, strings.TrimSpace(expectedSHA256)) {
		_ = os.Remove(r.PartPath)
		return fmt.Errorf("sha256 mismatch: got %s, want %s", gotHash, expectedSHA256)
	}
	if err := os.Rename(r.PartPath, r.FinalPath); err != nil {
		_ = os.Remove(r.PartPath)
		return err
	}
	return nil
}

// Abort closes and deletes the incomplete .part file cleanly.
func (r *Receiver) Abort() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	if r.f != nil {
		_ = r.f.Close()
		r.f = nil
	}
	_ = os.Remove(r.PartPath)
}

// SendFileOverDataChannel streams filePath over dc with backpressure (4 MB high / 1 MB low)
// and optional dynamic video-priority pacing, returning the computed SHA-256 hex digest.
func SendFileOverDataChannel(
	ctx context.Context,
	dc *webrtc.DataChannel,
	filePath string,
	idHex string,
	chunkSize int,
	paceDelay func() time.Duration,
) (string, error) {
	idBytes, err := ParseTransferID(idHex)
	if err != nil {
		return "", err
	}
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize64K
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	dc.SetBufferedAmountLowThreshold(LowWaterBytes)
	lowCh := make(chan struct{}, 1)
	dc.OnBufferedAmountLow(func() {
		select {
		case lowCh <- struct{}{}:
		default:
		}
	})

	h := sha256.New()
	rawBuf := make([]byte, chunkSize)
	frameBuf := make([]byte, ChunkHeaderSize+chunkSize)
	copy(frameBuf[0:16], idBytes[:])

	var seq uint32
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if dc.ReadyState() != webrtc.DataChannelStateOpen {
			return "", errors.New("file datachannel closed")
		}
		for dc.BufferedAmount() > HighWaterBytes {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-lowCh:
			case <-time.After(50 * time.Millisecond):
				if dc.ReadyState() != webrtc.DataChannelStateOpen {
					return "", errors.New("file datachannel closed while waiting backpressure")
				}
			}
		}
		if paceDelay != nil {
			if d := paceDelay(); d > 0 {
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(d):
				}
			}
		}

		n, rErr := f.Read(rawBuf)
		if n > 0 {
			_, _ = h.Write(rawBuf[:n])
			binary.BigEndian.PutUint32(frameBuf[16:20], seq)
			copy(frameBuf[20:20+n], rawBuf[:n])
			if err := dc.Send(frameBuf[:ChunkHeaderSize+n]); err != nil {
				return "", err
			}
			seq++
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return "", rErr
		}
	}

	// Wait for buffered bytes to drain before signaling fend
	for dc.BufferedAmount() > 0 {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if dc.ReadyState() != webrtc.DataChannelStateOpen {
			return "", errors.New("file datachannel closed during drain")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-lowCh:
		case <-time.After(10 * time.Millisecond):
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
