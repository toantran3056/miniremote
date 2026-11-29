//go:build windows

package ipc

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// SDDLSystemOnly restricts the agent pipe exclusively to NT AUTHORITY\SYSTEM.
	SDDLSystemOnly = "D:P(A;;GA;;;SY)"

	// SDDLTrayPipe allows SYSTEM, Administrators, and Interactive Users (logged-in console user).
	SDDLTrayPipe = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;IU)"

	// TrayPipeName is the fixed named pipe path for the local tray UI client.
	TrayPipeName = `\\.\pipe\MiniRemote-tray`

	pipeBufferSize = 512 * 1024
)

// AgentPipeName returns the per-session named pipe path for the desktop agent.
func AgentPipeName(sessionID uint32) string {
	return fmt.Sprintf(`\\.\pipe\MiniRemote-agent-%d`, sessionID)
}

var (
	modKernel32IPC               = windows.NewLazySystemDLL("kernel32.dll")
	procCreateNamedPipeW         = modKernel32IPC.NewProc("CreateNamedPipeW")
	procConnectNamedPipe         = modKernel32IPC.NewProc("ConnectNamedPipe")
	procWaitNamedPipeW           = modKernel32IPC.NewProc("WaitNamedPipeW")
	procGetNamedPipeClientProcID = modKernel32IPC.NewProc("GetNamedPipeClientProcessId")
	procCancelIoEx               = modKernel32IPC.NewProc("CancelIoEx")
	procDisconnectNamedPipe      = modKernel32IPC.NewProc("DisconnectNamedPipe")
)

const (
	pipeAccessDuplex       = 0x00000003
	fileFlagOverlapped     = 0x40000000
	pipeTypeByte           = 0x00000000
	pipeReadmodeByte       = 0x00000000
	pipeWait               = 0x00000000
	pipeUnlimitedInstances = 255
	pipeRejectRemoteClient = 0x00000008

	errPipeConnected syscall.Errno = 535
	errIOPending     syscall.Errno = 997
	errPipeBusy      syscall.Errno = 231
	errBrokenPipe    syscall.Errno = 109
	errNoData        syscall.Errno = 232
)

// PipeListener accepts client connections on a Windows named pipe with an explicit SDDL.
type PipeListener struct {
	name      string
	sddl      string
	stopEvent windows.Handle
	mu        sync.Mutex
	closed    bool
}

// ListenPipe creates a named pipe listener. The first pipe instance is created
// immediately to validate the name and SDDL.
func ListenPipe(pipeName, sddl string) (*PipeListener, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("create stop event: %w", err)
	}
	l := &PipeListener{
		name:      pipeName,
		sddl:      sddl,
		stopEvent: ev,
	}
	return l, nil
}

func (l *PipeListener) createInstance() (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(l.name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	var sa *windows.SecurityAttributes
	if l.sddl != "" {
		sd, err := windows.SecurityDescriptorFromString(l.sddl)
		if err != nil {
			return windows.InvalidHandle, fmt.Errorf("parse sddl: %w", err)
		}
		sa = &windows.SecurityAttributes{
			Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			SecurityDescriptor: sd,
		}
	}
	openMode := uint32(pipeAccessDuplex | fileFlagOverlapped)
	pipeMode := uint32(pipeTypeByte | pipeReadmodeByte | pipeWait | pipeRejectRemoteClient)
	r1, _, e1 := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(openMode),
		uintptr(pipeMode),
		uintptr(pipeUnlimitedInstances),
		uintptr(pipeBufferSize),
		uintptr(pipeBufferSize),
		0,
		uintptr(unsafe.Pointer(sa)),
	)
	h := windows.Handle(r1)
	if h == windows.InvalidHandle {
		return windows.InvalidHandle, fmt.Errorf("CreateNamedPipeW(%s): %w", l.name, e1)
	}
	return h, nil
}

// Accept waits for the next client to connect to the named pipe.
func (l *PipeListener) Accept() (*PipeConn, error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, errors.New("pipe listener closed")
	}
	l.mu.Unlock()

	h, err := l.createInstance()
	if err != nil {
		return nil, err
	}

	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("create overlapped event: %w", err)
	}
	defer windows.CloseHandle(ev)

	var ov windows.Overlapped
	ov.HEvent = ev

	r1, _, e1 := procConnectNamedPipe.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)))
	if r1 == 0 {
		switch e1 {
		case errPipeConnected:
			// Client already connected before ConnectNamedPipe ran.
		case errIOPending:
			handles := [2]windows.Handle{ev, l.stopEvent}
			idx, waitErr := windows.WaitForMultipleObjects(handles[:], false, windows.INFINITE)
			if waitErr != nil {
				procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)))
				windows.CloseHandle(h)
				return nil, fmt.Errorf("WaitForMultipleObjects: %w", waitErr)
			}
			if idx == windows.WAIT_OBJECT_0+1 {
				procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)))
				windows.CloseHandle(h)
				return nil, errors.New("pipe listener closed")
			}
			var transferred uint32
			if err := windows.GetOverlappedResult(h, &ov, &transferred, false); err != nil {
				windows.CloseHandle(h)
				return nil, fmt.Errorf("GetOverlappedResult(connect): %w", err)
			}
		default:
			windows.CloseHandle(h)
			return nil, fmt.Errorf("ConnectNamedPipe: %w", e1)
		}
	}

	return &PipeConn{handle: h, server: true}, nil
}

// Close stops accepting new connections and unblocks any pending Accept.
func (l *PipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	l.mu.Unlock()

	_ = windows.SetEvent(l.stopEvent)
	return windows.CloseHandle(l.stopEvent)
}

// DialPipe connects to an existing Windows named pipe, retrying until timeout.
func DialPipe(pipeName string, timeout time.Duration) (*PipeConn, error) {
	deadline := time.Now().Add(timeout)
	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	for {
		h, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			fileFlagOverlapped,
			0,
		)
		if err == nil {
			return &PipeConn{handle: h, server: false}, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("DialPipe(%s): %w", pipeName, err)
		}
		if errors.Is(err, errPipeBusy) {
			remMs := uint32(time.Until(deadline).Milliseconds())
			if remMs > 500 {
				remMs = 500
			}
			if remMs == 0 {
				remMs = 1
			}
			procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(remMs))
			continue
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// PipeConn is a full-duplex overlapped Windows named pipe connection.
type PipeConn struct {
	handle  windows.Handle
	server  bool
	closeMu sync.Mutex
	closed  bool
}

// Read performs an overlapped ReadFile on the pipe handle.
func (c *PipeConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	var ov windows.Overlapped
	ov.HEvent = ev
	var n uint32

	err = windows.ReadFile(c.handle, p, &n, &ov)
	if err != nil {
		if errors.Is(err, errIOPending) {
			if err2 := windows.GetOverlappedResult(c.handle, &ov, &n, true); err2 != nil {
				if isPipeEOF(err2) {
					return int(n), io.EOF
				}
				return int(n), err2
			}
		} else {
			if isPipeEOF(err) {
				return int(n), io.EOF
			}
			return int(n), err
		}
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

// Write performs an overlapped WriteFile on the pipe handle.
func (c *PipeConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	var ov windows.Overlapped
	ov.HEvent = ev
	var n uint32

	err = windows.WriteFile(c.handle, p, &n, &ov)
	if err != nil {
		if errors.Is(err, errIOPending) {
			if err2 := windows.GetOverlappedResult(c.handle, &ov, &n, true); err2 != nil {
				return int(n), err2
			}
		} else {
			return int(n), err
		}
	}
	return int(n), nil
}

// Close cancels pending I/O and closes the pipe handle.
func (c *PipeConn) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	h := c.handle
	c.closeMu.Unlock()

	procCancelIoEx.Call(uintptr(h), 0)
	if c.server {
		_ = windows.FlushFileBuffers(h)
	}
	return windows.CloseHandle(h)
}

// ClientPID returns the process ID of the connected named-pipe client.
func (c *PipeConn) ClientPID() (uint32, error) {
	var pid uint32
	r1, _, e1 := procGetNamedPipeClientProcID.Call(uintptr(c.handle), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return 0, fmt.Errorf("GetNamedPipeClientProcessId: %w", e1)
	}
	return pid, nil
}

// ClientExecutablePath returns the full executable path of the connected pipe client.
func (c *PipeConn) ClientExecutablePath() (string, error) {
	pid, err := c.ClientPID()
	if err != nil {
		return "", err
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", fmt.Errorf("OpenProcess(pid=%d): %w", pid, err)
	}
	defer windows.CloseHandle(proc)

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(proc, 0, &buf[0], &size); err != nil {
		return "", fmt.Errorf("QueryFullProcessImageName(pid=%d): %w", pid, err)
	}
	return windows.UTF16ToString(buf[:size]), nil
}

// VerifyClientExecutable verifies that the connected pipe client's full executable
// path matches expectedExePath (case-insensitive).
func (c *PipeConn) VerifyClientExecutable(expectedExePath string) error {
	actual, err := c.ClientExecutablePath()
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(actual), filepath.Clean(expectedExePath)) {
		return fmt.Errorf("unexpected pipe client exe: got %q, want %q", actual, expectedExePath)
	}
	return nil
}

func isPipeEOF(err error) bool {
	return errors.Is(err, errBrokenPipe) || errors.Is(err, errNoData) || errors.Is(err, windows.ERROR_OPERATION_ABORTED)
}
