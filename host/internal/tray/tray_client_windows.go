//go:build windows

package tray

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"miniremote/host/internal/files"
	"miniremote/host/internal/ipc"
)

// RunTrayClient runs `mrhost.exe tray` inside the logged-in user's desktop session.
// It connects to the MiniRemote Windows Service over \\.\pipe\MiniRemote-tray,
// displays the system tray icon/notifications, and exits cleanly on "Thoát"
// WITHOUT stopping the background Windows Service.
func RunTrayClient(ctx context.Context, dataDir string) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		stateMu    sync.RWMutex
		activePeer string
		isPaused   bool

		connMu  sync.Mutex
		curConn *ipc.FrameConn

		reqID   atomic.Uint64
		waitMu  sync.Mutex
		waiters = map[uint64]chan ipc.TrayResponse{}
	)

	sendReq := func(cmd string) (ipc.TrayResponse, bool) {
		connMu.Lock()
		fc := curConn
		connMu.Unlock()
		if fc == nil {
			return ipc.TrayResponse{}, false
		}
		id := reqID.Add(1)
		ch := make(chan ipc.TrayResponse, 1)
		waitMu.Lock()
		waiters[id] = ch
		waitMu.Unlock()
		defer func() {
			waitMu.Lock()
			delete(waiters, id)
			waitMu.Unlock()
		}()

		if err := fc.SendJSON(ipc.MsgTrayReq, ipc.TrayRequest{ID: id, Cmd: cmd}); err != nil {
			return ipc.TrayResponse{}, false
		}
		select {
		case resp := <-ch:
			return resp, true
		case <-time.After(2 * time.Second):
			return ipc.TrayResponse{}, false
		case <-runCtx.Done():
			return ipc.TrayResponse{}, false
		}
	}

	closeOtherTrays()
	tr := Start(Callbacks{
		LocalUIURL: func() string {
			if resp, ok := sendReq("get_localui_url"); ok && resp.OK && resp.URL != "" {
				return resp.URL
			}
			return ""
		},
		OpenApp: func(tab string) {
			// Delegate to "mrhost.exe open-app <tab>" so the window logic lives in one place.
			if exe, err := os.Executable(); err == nil {
				cmd := exec.Command(exe, "open-app", tab)
				cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
				_ = cmd.Start()
			}
		},
		DownloadsDir: func() string {
			return files.DefaultDownloadDir()
		},
		LogsDir: func() string {
			logsDir := filepath.Join(dataDir, "logs")
			if st, err := os.Stat(logsDir); err == nil && st.IsDir() {
				return logsDir
			}
			return dataDir
		},
		ActiveDevice: func() string {
			stateMu.RLock()
			defer stateMu.RUnlock()
			return activePeer
		},
		IsPaused: func() bool {
			stateMu.RLock()
			defer stateMu.RUnlock()
			return isPaused
		},
		OnTogglePause: func() bool {
			if resp, ok := sendReq("toggle_pause"); ok && resp.OK {
				stateMu.Lock()
				isPaused = resp.Paused
				stateMu.Unlock()
				return resp.Paused
			}
			stateMu.RLock()
			defer stateMu.RUnlock()
			return isPaused
		},
		OnDisconnect: func() {
			_, _ = sendReq("disconnect")
		},
		OnCheckUpdate: func() string {
			resp, ok := sendReq("check_update")
			if !ok {
				return "Không kết nối được tới dịch vụ MiniRemote."
			}
			if !resp.OK && resp.Error != "" {
				return "Kiểm tra cập nhật lỗi: " + resp.Error
			}
			if resp.Detail != "" {
				return resp.Detail
			}
			return "Đã kiểm tra cập nhật."
		},
		OnQuit: func() {
			// Exiting tray NEVER stops the Windows Service.
			cancel()
		},
	})
	defer tr.Close()

	// Reconnect loop to service tray pipe
	go func() {
		for runCtx.Err() == nil {
			conn, err := ipc.DialPipe(ipc.TrayPipeName, 3*time.Second)
			if err != nil {
				select {
				case <-runCtx.Done():
					return
				case <-time.After(2 * time.Second):
				}
				continue
			}

			fc := ipc.NewFrameConn(conn)
			connMu.Lock()
			curConn = fc
			connMu.Unlock()

			// Query initial status
			go func() {
				if resp, ok := sendReq("get_status"); ok && resp.OK {
					stateMu.Lock()
					isPaused = resp.Paused
					if resp.Connected {
						activePeer = resp.PeerName
					} else {
						activePeer = ""
					}
					stateMu.Unlock()
					if resp.Connected && resp.PeerName != "" {
						tr.SetConnected(resp.PeerName)
					} else {
						tr.SetIdle("")
					}
				}
			}()

			for runCtx.Err() == nil {
				mt, payload, err := fc.Recv()
				if err != nil {
					break
				}
				switch mt {
				case ipc.MsgTrayResp:
					var resp ipc.TrayResponse
					if json.Unmarshal(payload, &resp) == nil {
						waitMu.Lock()
						ch := waiters[resp.ID]
						waitMu.Unlock()
						if ch != nil {
							select {
							case ch <- resp:
							default:
							}
						}
					}
				case ipc.MsgTrayEvent:
					var ev ipc.TrayEvent
					if json.Unmarshal(payload, &ev) != nil {
						continue
					}
					switch ev.Event {
					case "connected":
						stateMu.Lock()
						activePeer = ev.PeerName
						stateMu.Unlock()
						tr.SetConnected(ev.PeerName)
					case "disconnected":
						stateMu.Lock()
						prev := activePeer
						activePeer = ""
						stateMu.Unlock()
						name := ev.PeerName
						if name == "" {
							name = prev
						}
						tr.SetIdle(name)
					case "file_received":
						if ev.FileName != "" {
							tr.NotifyFileReceived(ev.FileName)
						}
					case "paused":
						stateMu.Lock()
						isPaused = ev.Paused
						stateMu.Unlock()
						tr.SetIdle("")
					}
				}
			}

			connMu.Lock()
			if curConn == fc {
				curConn = nil
			}
			connMu.Unlock()
			_ = fc.Close()

			select {
			case <-runCtx.Done():
				return
			case <-time.After(1500 * time.Millisecond):
			}
		}
	}()

	select {
	case <-runCtx.Done():
	case <-tr.done: // replaced by a newer tray
	}
	return nil
}
