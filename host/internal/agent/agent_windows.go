//go:build windows

package agent

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"miniremote/host/internal/capture"
	"miniremote/host/internal/clipboard"
	"miniremote/host/internal/config"
	"miniremote/host/internal/encode"
	"miniremote/host/internal/input"
	"miniremote/host/internal/ipc"
	"miniremote/host/internal/logrot"
	"miniremote/host/internal/peer"
	"miniremote/host/internal/winutil"
)

// Run connects to the service's per-session named pipe and serves desktop capture,
// encoding, Win32 input injection, and clipboard sync inside the target session.
func Run(ctx context.Context, sessionID uint32, dataDir string) error {
	logPath := filepath.Join(dataDir, "logs", fmt.Sprintf("agent-%d.log", sessionID))
	rot, err := logrot.Open(logPath, 5*1024*1024, 3)
	var logger *slog.Logger
	if err == nil {
		defer rot.Close()
		logger = slog.New(slog.NewTextHandler(rot, &slog.HandlerOptions{Level: slog.LevelInfo}))
	} else {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}

	logrot.CaptureCrashes(filepath.Join(dataDir, "logs", fmt.Sprintf("crash-agent-%d.log", sessionID)))

	pipeName := ipc.AgentPipeName(sessionID)
	logger.Info("agent starting", "session", sessionID, "pipe", pipeName, "pid", os.Getpid())

	conn, err := ipc.DialPipe(pipeName, 15*time.Second)
	if err != nil {
		logger.Error("dial agent pipe failed", "err", err)
		return err
	}
	defer conn.Close()
	fc := ipc.NewFrameConn(conn)
	logger.Info("connected to service agent pipe", "session", sessionID)

	cfg, _ := config.LoadConfig(dataDir)
	cachedEnc := encode.EncoderChoice{}
	if cfg != nil {
		cachedEnc = encode.EncoderChoice{
			Preferred: cfg.Encoder.Preferred,
			Reason:    cfg.Encoder.Reason,
			BenchMs:   cfg.Encoder.BenchMs,
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 1. Dedicated OS-locked input goroutine that follows the active input desktop
	// (Default, Winlogon, Screen-saver) so mouse/keyboard work on UAC & lock screen.
	inputCh := make(chan ipc.InputPayload, 256)
	var inputWG sync.WaitGroup
	inputWG.Add(1)
	go func() {
		defer inputWG.Done()
		runInputLoop(runCtx, inputCh, logger)
	}()

	// 2. Clipboard watcher inside this session: ONLY created when a remote session is active
	// (set_active=true) and destroyed immediately when the last session disconnects (set_active=false).
	// When no session is connected, agent NEVER registers AddClipboardFormatListener or opens clipboard.
	var activeMu sync.Mutex
	active := false
	var clipWatcher *clipboard.Watcher

	startClipWatcher := func() {
		activeMu.Lock()
		defer activeMu.Unlock()
		if clipWatcher != nil {
			return
		}
		clipWatcher = clipboard.StartWatcher(func(text string) {
			activeMu.Lock()
			isAct := active
			activeMu.Unlock()
			if !isAct {
				return
			}
			_ = fc.SendJSON(ipc.MsgClipboard, ipc.ClipboardPayload{Text: text})
		})
	}
	stopClipWatcher := func() {
		activeMu.Lock()
		w := clipWatcher
		clipWatcher = nil
		activeMu.Unlock()
		if w != nil {
			w.Close()
		}
	}
	defer stopClipWatcher()

	// 3. VideoStreamer lifecycle controlled by service ("set_active").
	var (
		streamMu   sync.Mutex
		streamer   *peer.VideoStreamer
		lastPreset = "fast"
	)

	stopStreamer := func() {
		streamMu.Lock()
		st := streamer
		streamer = nil
		streamMu.Unlock()
		if st != nil {
			st.Stop()
		}
	}
	defer stopStreamer()

	startStreamer := func() {
		streamMu.Lock()
		if streamer != nil {
			streamMu.Unlock()
			return
		}
		st, err := peer.NewVideoStreamer(
			cachedEnc,
			func(ch encode.EncoderChoice) {
				cachedEnc = ch
				_ = config.SaveEncoderChoice(dataDir, config.EncoderConfig{
					Preferred: ch.Preferred,
					Reason:    ch.Reason,
					BenchMs:   ch.BenchMs,
				})
			},
			func(stats peer.HostPipelineStats) {
				_ = fc.SendJSON(ipc.MsgHostStats, stats)
			},
			logger,
		)
		if err != nil {
			streamMu.Unlock()
			logger.Error("create video streamer failed", "err", err)
			return
		}
		st.SetQualityPreset(lastPreset)
		st.SetFrameSink(func(captureTime time.Time, isKey bool, annexB []byte) {
			payload := ipc.EncodeVideoPayload(captureTime.UnixNano(), isKey, annexB)
			if err := fc.Send(ipc.MsgVideoFrame, payload); err != nil {
				logger.Debug("send video frame over pipe failed", "err", err)
			}
		})
		st.SetCursorCallbacks(
			func(x, y uint16) {
				var buf [4]byte
				binary.BigEndian.PutUint16(buf[0:2], x)
				binary.BigEndian.PutUint16(buf[2:4], y)
				_ = fc.Send(ipc.MsgCursorPos, buf[:])
			},
			func(sh capture.CursorShape) {
				_ = fc.SendJSON(ipc.MsgCursorShape, sh)
			},
		)
		st.EnableDesktopFollowing(func(name string, switching bool) {
			_ = fc.SendJSON(ipc.MsgDesktop, ipc.DesktopStatePayload{
				Name:      name,
				Switching: switching,
			})
		})
		streamer = st
		streamMu.Unlock()
		st.Start(runCtx)
		logger.Info("agent video streamer started", "preset", lastPreset)
	}

	// 4. Main pipe receive loop
	for {
		mt, payload, err := fc.Recv()
		if err != nil {
			logger.Info("agent pipe closed", "err", err)
			break
		}
		switch mt {
		case ipc.MsgInput:
			var inp ipc.InputPayload
			if json.Unmarshal(payload, &inp) == nil {
				if inp.Kind == "mouse" {
					select {
					case inputCh <- inp:
					default: // saturated: a newer position follows anyway
					}
				} else {
					// Keys, buttons and text must never be lost.
					select {
					case inputCh <- inp:
					case <-runCtx.Done():
					}
				}
			}

		case ipc.MsgClipboard:
			var cp ipc.ClipboardPayload
			if json.Unmarshal(payload, &cp) == nil {
				activeMu.Lock()
				isAct := active
				w := clipWatcher
				activeMu.Unlock()
				if isAct && w != nil {
					_ = w.WriteFromRemote(cp.Text)
				}
			}

		case ipc.MsgControl:
			var ctrl ipc.ControlPayload
			if json.Unmarshal(payload, &ctrl) != nil {
				continue
			}
			switch ctrl.Cmd {
			case "set_active":
				activeMu.Lock()
				active = ctrl.Active
				activeMu.Unlock()
				if ctrl.Active {
					startStreamer()
					startClipWatcher()
				} else {
					stopClipWatcher()
					stopStreamer()
					select {
					case inputCh <- ipc.InputPayload{Kind: "release_all"}:
					default:
					}
				}
			case "set_preset":
				streamMu.Lock()
				lastPreset = ctrl.Preset
				st := streamer
				streamMu.Unlock()
				if st != nil {
					st.SetQualityPreset(ctrl.Preset)
				}
			case "set_bwe":
				streamMu.Lock()
				st := streamer
				streamMu.Unlock()
				if st != nil {
					if ctrl.BitrateBPS > 0 {
						st.SetEstimatedBitrate(ctrl.BitrateBPS)
					}
					if ctrl.TWCCCount > 0 {
						st.SetTWCCCount(ctrl.TWCCCount)
					}
				}
			case "request_keyframe":
				streamMu.Lock()
				st := streamer
				streamMu.Unlock()
				if st != nil {
					st.ForceKeyframe()
				}
			case "latency_marker":
				streamMu.Lock()
				st := streamer
				streamMu.Unlock()
				if st != nil {
					st.SetLatencyMarker(ctrl.MarkerTS)
				}
			case "ping":
				_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{Cmd: "pong"})
			case "selftest_clipboard":
				savedFormats := clipboard.SnapshotAllFormats()
				var writeErr error
				activeMu.Lock()
				w := clipWatcher
				activeMu.Unlock()
				if w != nil {
					writeErr = w.WriteFromRemote(ctrl.Text)
				} else {
					writeErr = clipboard.WriteText(ctrl.Text)
				}
				if writeErr != nil {
					_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{
						Cmd:   "selftest_clipboard_res",
						OK:    false,
						Error: "WriteText failed: " + writeErr.Error(),
					})
					continue
				}
				got, err := clipboard.ReadText()
				// Always restore ALL original clipboard formats cleanly (zero leftover state).
				_ = clipboard.RestoreAllFormats(savedFormats)
				if err != nil {
					_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{
						Cmd:   "selftest_clipboard_res",
						OK:    false,
						Error: "ReadText failed: " + err.Error(),
					})
				} else if got != ctrl.Text {
					_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{
						Cmd:   "selftest_clipboard_res",
						OK:    false,
						Text:  got,
						Error: "clipboard text mismatch",
					})
				} else {
					_ = fc.SendJSON(ipc.MsgControl, ipc.ControlPayload{
						Cmd:  "selftest_clipboard_res",
						OK:   true,
						Text: got,
					})
				}
			case "shutdown":
				logger.Info("agent received shutdown command")
				cancel()
				stopStreamer()
				inputWG.Wait()
				return nil
			}
		}
	}

	cancel()
	stopStreamer()
	inputWG.Wait()
	return nil
}

func runInputLoop(ctx context.Context, ch <-chan ipc.InputPayload, logger *slog.Logger) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ctrl := input.NewController(nil)
	defer ctrl.ReleaseAll()

	_, _ = winutil.SwitchThreadToInputDesktop()
	lastSwitch := time.Now()

	for {
		select {
		case <-ctx.Done():
			return
		case inp := <-ch:
			if time.Since(lastSwitch) >= 200*time.Millisecond {
				_, _ = winutil.SwitchThreadToInputDesktop()
				lastSwitch = time.Now()
			}
			switch inp.Kind {
			case "release_all":
				ctrl.ReleaseAll()
			case "mouse":
				var m struct {
					X uint16 `json:"x"`
					Y uint16 `json:"y"`
				}
				if json.Unmarshal(inp.Payload, &m) == nil {
					ctrl.MoveAbs(m.X, m.Y)
				}
			case "ctl":
				var msg struct {
					T    string   `json:"t"`
					B    int      `json:"b"`
					D    bool     `json:"d"`
					X    *uint16  `json:"x"`
					Y    *uint16  `json:"y"`
					Dx   float64  `json:"dx"`
					Dy   float64  `json:"dy"`
					Code string   `json:"code"`
					S    string   `json:"s"`
					Keys []string `json:"keys"`
				}
				if json.Unmarshal(inp.Payload, &msg) != nil {
					continue
				}
				switch msg.T {
				case "mb":
					ctrl.MouseButtonAt(msg.B, msg.D, msg.X, msg.Y)
				case "wh":
					ctrl.MouseWheel(msg.Dx, msg.Dy)
				case "key":
					ctrl.Key(msg.Code, msg.D)
				case "text":
					ctrl.Text(msg.S)
				case "combo":
					ctrl.Combo(msg.Keys)
				case "release":
					ctrl.ReleaseAll()
				}
			}
		}
	}
}
