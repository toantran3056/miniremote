//go:build windows

package winutil

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	HostMutexName = `Global\MiniRemoteHost`

	esContinuous      = 0x80000000
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002

	uoiName = 2

	desktopSwitchDesktop = 0x0100
	desktopReadObjects   = 0x0001
	desktopWriteObjects  = 0x0080
	genericAll           = 0x10000000

	createUnicodeEnvironment = 0x00000400
	createNoWindow           = 0x08000000
)

var (
	modKernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	modUser32                    = windows.NewLazySystemDLL("user32.dll")
	modAdvapi32                  = windows.NewLazySystemDLL("advapi32.dll")
	modWtsapi32                  = windows.NewLazySystemDLL("wtsapi32.dll")
	modUserenv                   = windows.NewLazySystemDLL("userenv.dll")
	modSas                       = windows.NewLazySystemDLL("sas.dll")
	modShell32                   = windows.NewLazySystemDLL("shell32.dll")

	procWTSGetActiveConsoleSessionId = modKernel32.NewProc("WTSGetActiveConsoleSessionId")
	procSetThreadExecutionState      = modKernel32.NewProc("SetThreadExecutionState")
	procOpenInputDesktop             = modUser32.NewProc("OpenInputDesktop")
	procSetThreadDesktop             = modUser32.NewProc("SetThreadDesktop")
	procCloseDesktop                 = modUser32.NewProc("CloseDesktop")
	procGetUserObjectInformationW    = modUser32.NewProc("GetUserObjectInformationW")
	procWTSQueryUserToken            = modWtsapi32.NewProc("WTSQueryUserToken")
	procWTSEnumerateSessionsW        = modWtsapi32.NewProc("WTSEnumerateSessionsW")
	procWTSQuerySessionInformationW  = modWtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory                = modWtsapi32.NewProc("WTSFreeMemory")
	procImpersonateLoggedOnUser      = modAdvapi32.NewProc("ImpersonateLoggedOnUser")
	procRevertToSelf                 = modAdvapi32.NewProc("RevertToSelf")
	procCreateEnvironmentBlock       = modUserenv.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlock      = modUserenv.NewProc("DestroyEnvironmentBlock")
	procGetUserProfileDirectoryW     = modUserenv.NewProc("GetUserProfileDirectoryW")
	procSendSAS                      = modSas.NewProc("SendSAS")
	procShellExecuteW                = modShell32.NewProc("ShellExecuteW")
)

var ErrHostAlreadyRunning = errors.New("MiniRemote host instance is already running (service or run-console)")

// AcquireHostMutex acquires Global\MiniRemoteHost so service and run-console never run concurrently.
func AcquireHostMutex() (windows.Handle, error) {
	return AcquireNamedMutex(HostMutexName)
}

// AcquireNamedMutex acquires a Windows named mutex and returns ErrHostAlreadyRunning if already held.
func AcquireNamedMutex(name string) (windows.Handle, error) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateMutex(nil, false, p)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
			return 0, ErrHostAlreadyRunning
		}
		return 0, err
	}
	return h, nil
}

func ReleaseMutex(h windows.Handle) {
	if h != 0 {
		_ = windows.CloseHandle(h)
	}
}

// SendSAS injects Ctrl+Alt+Del via sas.dll (requires LocalSystem service + SoftwareSASGeneration=3).
func SendSAS(asUser bool) error {
	if err := procSendSAS.Find(); err != nil {
		return fmt.Errorf("sas.dll SendSAS unavailable: %w", err)
	}
	var flag uintptr
	if asUser {
		flag = 1
	}
	procSendSAS.Call(flag)
	return nil
}

// SetAwake prevents Windows sleep & display turn-off while a remote session is active.
func SetAwake(active bool) {
	if active {
		procSetThreadExecutionState.Call(uintptr(esContinuous | esSystemRequired | esDisplayRequired))
	} else {
		procSetThreadExecutionState.Call(uintptr(esContinuous))
	}
}

// ActiveConsoleSessionID returns the currently active physical console session ID (or 0xFFFFFFFF if none).
func ActiveConsoleSessionID() uint32 {
	r, _, _ := procWTSGetActiveConsoleSessionId.Call()
	return uint32(r)
}

type wtsSessionInfoW struct {
	SessionID         uint32
	WinStationNamePtr *uint16
	State             uint32
}

const wtsActive = 0

// FindActiveUserSession returns the active console session ID that has a logged-in
// interactive user token. Checks WTSGetActiveConsoleSessionId first, then falls back
// to WTSEnumerateSessionsW for any active non-zero session.
func FindActiveUserSession() (uint32, error) {
	sid := ActiveConsoleSessionID()
	if sid != 0xFFFFFFFF && sid != 0 {
		var tok windows.Token
		r, _, err := procWTSQueryUserToken.Call(uintptr(sid), uintptr(unsafe.Pointer(&tok)))
		if r != 0 && tok != 0 {
			_ = tok.Close()
			return sid, nil
		}
		// Fall through to enumerate sessions in case console session switched
		if altSID, ok := findActiveEnumeratedSession(); ok {
			return altSID, nil
		}
		return 0xFFFFFFFF, fmt.Errorf("WTSQueryUserToken(session=%d): %w", sid, err)
	}
	if altSID, ok := findActiveEnumeratedSession(); ok {
		return altSID, nil
	}
	return 0xFFFFFFFF, fmt.Errorf("no active user session (console=%d)", sid)
}

func findActiveEnumeratedSession() (uint32, bool) {
	var pInfo uintptr
	var count uint32
	r, _, _ := procWTSEnumerateSessionsW.Call(0, 0, 1, uintptr(unsafe.Pointer(&pInfo)), uintptr(unsafe.Pointer(&count)))
	if r == 0 || pInfo == 0 {
		return 0xFFFFFFFF, false
	}
	defer procWTSFreeMemory.Call(pInfo)

	elemSize := unsafe.Sizeof(wtsSessionInfoW{})
	for i := uint32(0); i < count; i++ {
		info := (*wtsSessionInfoW)(unsafe.Pointer(pInfo + uintptr(i)*elemSize))
		if info.SessionID == 0 || info.State != wtsActive {
			continue
		}
		var tok windows.Token
		r2, _, _ := procWTSQueryUserToken.Call(uintptr(info.SessionID), uintptr(unsafe.Pointer(&tok)))
		if r2 != 0 && tok != 0 {
			_ = tok.Close()
			return info.SessionID, true
		}
	}
	return 0xFFFFFFFF, false
}

const (
	wtsInfoUserName     = 5
	wtsInfoConnectState = 8
)

// HasLoggedInUser returns true if sessionID currently has a logged-in user.
// Uses WTSQuerySessionInformationW(WTSUserName + WTSConnectState), which works from
// both LocalSystem (Service) and Administrator/regular user processes (unlike WTSQueryUserToken).
func HasLoggedInUser(sessionID uint32) bool {
	if sessionID == 0xFFFFFFFF || sessionID == 0 {
		return false
	}
	var pBuf uintptr
	var bytesReturned uint32
	r, _, _ := procWTSQuerySessionInformationW.Call(
		0, // WTS_CURRENT_SERVER_HANDLE
		uintptr(sessionID),
		uintptr(wtsInfoUserName),
		uintptr(unsafe.Pointer(&pBuf)),
		uintptr(unsafe.Pointer(&bytesReturned)),
	)
	if r != 0 && pBuf != 0 {
		user := windows.UTF16PtrToString((*uint16)(unsafe.Pointer(pBuf)))
		procWTSFreeMemory.Call(pBuf)
		if user != "" {
			// Also confirm the session is Active or Connected (not a stale disconnected/logged-off slot).
			var pState uintptr
			var stBytes uint32
			r2, _, _ := procWTSQuerySessionInformationW.Call(
				0,
				uintptr(sessionID),
				uintptr(wtsInfoConnectState),
				uintptr(unsafe.Pointer(&pState)),
				uintptr(unsafe.Pointer(&stBytes)),
			)
			if r2 != 0 && pState != 0 {
				state := *(*uint32)(unsafe.Pointer(pState))
				procWTSFreeMemory.Call(pState)
				return state == wtsActive || state == 1 // WTSActive(0) or WTSConnected(1)
			}
			return true
		}
		return false
	}
	// Fallback to WTSQueryUserToken when running as SYSTEM if WTSQuerySessionInformationW fails.
	var tok windows.Token
	r3, _, _ := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&tok)))
	if r3 == 0 || tok == 0 {
		return false
	}
	_ = tok.Close()
	return true
}

func userProfileDirFromToken(tok windows.Token) (string, error) {
	var size uint32 = 512
	buf := make([]uint16, size)
	r2, _, err2 := procGetUserProfileDirectoryW.Call(uintptr(tok), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r2 == 0 {
		return "", fmt.Errorf("GetUserProfileDirectoryW: %w", err2)
	}
	return syscall.UTF16ToString(buf), nil
}

// ActiveUserProfileDir returns the profile directory (e.g. C:\Users\Alice) for sessionID.
func ActiveUserProfileDir(sessionID uint32) (string, error) {
	if sessionID == 0xFFFFFFFF || sessionID == 0 {
		return "", errors.New("no active console session")
	}
	var tok windows.Token
	r, _, err := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&tok)))
	if r == 0 || tok == 0 {
		return "", fmt.Errorf("WTSQueryUserToken(%d): %w", sessionID, err)
	}
	defer tok.Close()
	return userProfileDirFromToken(tok)
}

// WithSessionUserImpersonation queries the user token and profile directory while still
// running as LocalSystem (SE_TCB_NAME), then locks the OS thread, impersonates the user,
// invokes fn(profileDir), and always reverts to self before unlocking the OS thread.
func WithSessionUserImpersonation(sessionID uint32, fn func(profileDir string) error) error {
	if sessionID == 0xFFFFFFFF || sessionID == 0 {
		return errors.New("no active console session")
	}
	var tok windows.Token
	r, _, err := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&tok)))
	if r == 0 || tok == 0 {
		return fmt.Errorf("WTSQueryUserToken(%d): %w", sessionID, err)
	}
	defer tok.Close()

	profileDir, err := userProfileDirFromToken(tok)
	if err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	r2, _, err2 := procImpersonateLoggedOnUser.Call(uintptr(tok))
	if r2 == 0 {
		return fmt.Errorf("ImpersonateLoggedOnUser: %w", err2)
	}
	defer procRevertToSelf.Call()
	return fn(profileDir)
}

// GetFileOwner returns the Windows account name ("DOMAIN\User") owning path.
func GetFileOwner(path string) (string, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", fmt.Errorf("GetNamedSecurityInfo: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return "", fmt.Errorf("SD.Owner: %w", err)
	}
	acct, domain, _, err := owner.LookupAccount("")
	if err != nil {
		return owner.String(), nil
	}
	if domain != "" {
		return domain + `\` + acct, nil
	}
	return acct, nil
}

// SwitchThreadToInputDesktop attaches the calling OS-locked thread to the currently active
// input desktop (Default, Winlogon, Screen-saver, etc.) and returns its name.
func SwitchThreadToInputDesktop() (string, error) {
	hDesk, _, err := procOpenInputDesktop.Call(0, 0, uintptr(genericAll))
	if hDesk == 0 {
		hDesk, _, err = procOpenInputDesktop.Call(0, 0, uintptr(desktopReadObjects|desktopWriteObjects|desktopSwitchDesktop))
	}
	if hDesk == 0 {
		return "", fmt.Errorf("OpenInputDesktop: %w", err)
	}
	defer procCloseDesktop.Call(hDesk)

	name := readDesktopName(hDesk)
	r, _, setErr := procSetThreadDesktop.Call(hDesk)
	if r == 0 {
		return name, fmt.Errorf("SetThreadDesktop(%s): %w", name, setErr)
	}
	return name, nil
}

func readDesktopName(hDesk uintptr) string {
	var needed uint32
	buf := make([]uint16, 128)
	r, _, _ := procGetUserObjectInformationW.Call(
		hDesk,
		uoiName,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)),
	)
	if r == 0 {
		return "Default"
	}
	s := syscall.UTF16ToString(buf)
	if s == "" {
		return "Default"
	}
	return s
}

// SpawnAsSystemInSession launches exePath+args under LocalSystem token assigned to sessionID.
func SpawnAsSystemInSession(sessionID uint32, exePath, args string) (uint32, windows.Handle, error) {
	var selfTok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY, &selfTok); err != nil {
		return 0, 0, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer selfTok.Close()

	var dupTok windows.Token
	if err := windows.DuplicateTokenEx(selfTok, windows.MAXIMUM_ALLOWED, nil, windows.SecurityIdentification, windows.TokenPrimary, &dupTok); err != nil {
		return 0, 0, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	defer dupTok.Close()

	sid := sessionID
	if err := windows.SetTokenInformation(dupTok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sid)), uint32(unsafe.Sizeof(sid))); err != nil {
		return 0, 0, fmt.Errorf("SetTokenInformation(TokenSessionId=%d): %w", sessionID, err)
	}
	return createProcessWithToken(dupTok, exePath, args)
}

// SpawnAsUserInSession launches exePath+args under the interactive logged-in user's token in sessionID.
func SpawnAsUserInSession(sessionID uint32, exePath, args string) (uint32, windows.Handle, error) {
	var userTok windows.Token
	r, _, err := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&userTok)))
	if r == 0 || userTok == 0 {
		return 0, 0, fmt.Errorf("WTSQueryUserToken(%d): %w", sessionID, err)
	}
	defer userTok.Close()

	var dupTok windows.Token
	if err := windows.DuplicateTokenEx(userTok, windows.MAXIMUM_ALLOWED, nil, windows.SecurityIdentification, windows.TokenPrimary, &dupTok); err != nil {
		return 0, 0, fmt.Errorf("DuplicateTokenEx(user): %w", err)
	}
	defer dupTok.Close()

	return createProcessWithToken(dupTok, exePath, args)
}

func createProcessWithToken(tok windows.Token, exePath, args string) (uint32, windows.Handle, error) {
	cmdLine := fmt.Sprintf(`"%s" %s`, exePath, strings.TrimSpace(args))
	cmdPtr, err := syscall.UTF16PtrFromString(cmdLine)
	if err != nil {
		return 0, 0, err
	}
	deskPtr, _ := syscall.UTF16PtrFromString(`winsta0\default`)

	var envBlock uintptr
	flags := uint32(createNoWindow)
	if r, _, _ := procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&envBlock)), uintptr(tok), 0); r != 0 && envBlock != 0 {
		defer procDestroyEnvironmentBlock.Call(envBlock)
		flags |= createUnicodeEnvironment
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = deskPtr
	var pi windows.ProcessInformation

	err = windows.CreateProcessAsUser(
		tok,
		nil,
		cmdPtr,
		nil,
		nil,
		false,
		flags,
		(*uint16)(unsafe.Pointer(envBlock)),
		nil,
		&si,
		&pi,
	)
	if err != nil {
		return 0, 0, fmt.Errorf("CreateProcessAsUser: %w", err)
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.ProcessId, pi.Process, nil
}

// IsAdmin returns true if the current process has Administrator privileges.
func IsAdmin() bool {
	var sid *windows.SID
	if err := windows.AllocateAndInitializeSid(
		&windows.SECURITY_NT_AUTHORITY, 2,
		windows.SECURITY_BUILTIN_DOMAIN_RID, windows.DOMAIN_ALIAS_RID_ADMINS,
		0, 0, 0, 0, 0, 0, &sid,
	); err != nil {
		return false
	}
	defer windows.FreeSid(sid)
	member, err := windows.Token(0).IsMember(sid)
	return err == nil && member
}

// RelaunchElevated prompts UAC to relaunch the current executable with the same arguments as Administrator.
func RelaunchElevated() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	params, _ := syscall.UTF16PtrFromString(strings.Join(os.Args[1:], " "))
	r, _, callErr := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(params)), 0, 1)
	if r <= 32 {
		return fmt.Errorf("UAC elevation failed (code=%d): %w", r, callErr)
	}
	return nil
}

// ApplyServiceOnlyACL tightens path ACL to SYSTEM and Administrators only (removes regular user ACE).
func ApplyServiceOnlyACL(path string) error {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
}
