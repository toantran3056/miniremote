//go:build windows

package service

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"miniremote/host/internal/config"
	"miniremote/host/internal/encode"
	"miniremote/host/internal/ipc"
	"miniremote/host/internal/logrot"
	"miniremote/host/internal/winutil"
)

const (
	ServiceName        = "MiniRemote"
	ServiceDisplayName = "MiniRemote Host Service"
	ServiceDescription = "MiniRemote serverless remote desktop host service (P2P WebRTC)."
	InstallDir         = `C:\Program Files\MiniRemote`
	FirewallRuleName   = "MiniRemote Host (UDP)"

	sasRegPath  = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	sasRegValue = "SoftwareSASGeneration"
)

type InstallOptions struct {
	DataDir string
	DryRun  bool
}

type UninstallOptions struct {
	DataDir string
	Purge   bool
	DryRun  bool
}

// PlanInstall returns the ordered human-readable steps that Install will perform.
func PlanInstall(srcExe, dataDir string) []string {
	dstExe := filepath.Join(InstallDir, "mrhost.exe")
	return []string{
		fmt.Sprintf("Sao chép %s (và openh264-*.dll nếu có) -> %s", srcExe, InstallDir),
		fmt.Sprintf("Tạo & khóa quyền thư mục dữ liệu %s (chỉ SYSTEM + Administrators)", dataDir),
		fmt.Sprintf("Bật Registry HKLM\\%s\\%s = 3 (hỗ trợ Ctrl+Alt+Del từ Service)", sasRegPath, sasRegValue),
		fmt.Sprintf("Thêm luật tường lửa Windows Firewall UDP (%s) cho %s", FirewallRuleName, dstExe),
		fmt.Sprintf("Đăng ký Windows Service %q (Automatic, LocalSystem, phục hồi 5s/10s/30s)", ServiceName),
		fmt.Sprintf("Khởi động Service %q", ServiceName),
	}
}

// PlanUninstall returns the ordered human-readable steps that Uninstall will perform.
func PlanUninstall(dataDir string, purge bool) []string {
	steps := []string{
		fmt.Sprintf("Dừng và gỡ Windows Service %q", ServiceName),
		fmt.Sprintf("Gỡ luật tường lửa Windows Firewall %q", FirewallRuleName),
		fmt.Sprintf("Khôi phục Registry %s (nếu do MiniRemote bật)", sasRegValue),
		fmt.Sprintf("Xoá thư mục chương trình %s", InstallDir),
	}
	if purge {
		steps = append(steps, fmt.Sprintf("Xoá toàn bộ dữ liệu và khoá tại %s (--purge)", dataDir))
	} else {
		steps = append(steps, fmt.Sprintf("Giữ nguyên dữ liệu và thiết bị đã ghép nối tại %s (thêm --purge để xoá)", dataDir))
	}
	return steps
}

// Install installs MiniRemote as an Automatic LocalSystem Windows Service.
func Install(opts InstallOptions) error {
	if opts.DataDir == "" {
		opts.DataDir = config.DefaultDataDir()
	}
	srcExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("không xác định được đường dẫn mrhost.exe: %w", err)
	}
	steps := PlanInstall(srcExe, opts.DataDir)
	if opts.DryRun {
		fmt.Println("[DRY-RUN] Các bước cài đặt MiniRemote Windows Service:")
		for i, st := range steps {
			fmt.Printf("  %d. %s\n", i+1, st)
		}
		return nil
	}
	if !winutil.IsAdmin() {
		return errors.New("cần chạy từ PowerShell với quyền Administrator (Run as Administrator)")
	}

	// 1. Copy mrhost.exe + openh264-*.dll to C:\Program Files\MiniRemote
	if err := os.MkdirAll(InstallDir, 0755); err != nil {
		return fmt.Errorf("tạo %s: %w", InstallDir, err)
	}
	dstExe := filepath.Join(InstallDir, "mrhost.exe")
	if !strings.EqualFold(filepath.Clean(srcExe), filepath.Clean(dstExe)) {
		if err := copyFile(srcExe, dstExe); err != nil {
			return fmt.Errorf("sao chép mrhost.exe: %w", err)
		}
	}
	copyOpenH264DLLs(filepath.Dir(srcExe), InstallDir)

	// 2. Ensure dataDir + logs dir exist & tighten ACL to SYSTEM + Administrators
	if err := os.MkdirAll(filepath.Join(opts.DataDir, "logs"), 0700); err != nil {
		return fmt.Errorf("tạo %s: %w", opts.DataDir, err)
	}
	if err := winutil.ApplyServiceOnlyACL(opts.DataDir); err != nil {
		fmt.Fprintf(os.Stderr, "Cảnh báo: không áp dụng được ACL lên %s: %v\n", opts.DataDir, err)
	}

	// 3. Enable SoftwareSASGeneration = 3 (with marker for clean uninstall)
	if err := enableSoftwareSAS(opts.DataDir); err != nil {
		fmt.Fprintf(os.Stderr, "Cảnh báo: không bật được SoftwareSASGeneration: %v\n", err)
	}

	// 4. Add Windows Firewall inbound UDP rule
	_ = removeFirewallRule()
	if err := addFirewallRule(dstExe); err != nil {
		fmt.Fprintf(os.Stderr, "Cảnh báo: không thêm được luật Windows Firewall: %v\n", err)
	}

	// 5. Register & configure Windows Service
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("kết nối Service Control Manager: %w", err)
	}
	defer m.Disconnect()

	if existing, err := m.OpenService(ServiceName); err == nil {
		_ = stopServiceAndWait(existing, 10*time.Second)
		_ = existing.Delete()
		_ = existing.Close()
		time.Sleep(500 * time.Millisecond)
	}

	s, err := m.CreateService(
		ServiceName,
		dstExe,
		mgr.Config{
			DisplayName:      ServiceDisplayName,
			Description:      ServiceDescription,
			StartType:        mgr.StartAutomatic,
			ServiceStartName: "LocalSystem",
		},
		"service",
		"--data-dir", opts.DataDir,
	)
	if err != nil {
		return fmt.Errorf("đăng ký service %s: %w", ServiceName, err)
	}
	defer s.Close()

	// Configure failure recovery: 5s -> 10s -> 30s
	recovery := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
	_ = s.SetRecoveryActions(recovery, 86400)

	// 6. Create "Send to -> MiniRemote (gửi tới điện thoại)" shortcut for current user
	if err := createSendToShortcut(dstExe); err != nil {
		fmt.Fprintf(os.Stderr, "Cảnh báo: không tạo được lối tắt SendTo: %v\n", err)
	}

	// 7. Start service
	if err := s.Start(); err != nil {
		return fmt.Errorf("khởi động service %s: %w", ServiceName, err)
	}
	if err := waitServiceState(s, svc.Running, 10*time.Second); err != nil {
		return fmt.Errorf("service chưa đạt trạng thái Running: %w", err)
	}

	fmt.Printf("Đã cài đặt và khởi động Windows Service %q thành công!\n", ServiceName)
	fmt.Printf("  Chương trình : %s\n", dstExe)
	fmt.Printf("  Dữ liệu      : %s\n", opts.DataDir)
	fmt.Printf("  Kiểm tra     : mrhost.exe status\n")
	fmt.Printf("  Xem log      : mrhost.exe logs\n")
	return nil
}

// Uninstall stops and removes the MiniRemote Windows Service.
func Uninstall(opts UninstallOptions) error {
	if opts.DataDir == "" {
		opts.DataDir = config.DefaultDataDir()
	}
	steps := PlanUninstall(opts.DataDir, opts.Purge)
	if opts.DryRun {
		fmt.Println("[DRY-RUN] Các bước gỡ cài đặt MiniRemote Windows Service:")
		for i, st := range steps {
			fmt.Printf("  %d. %s\n", i+1, st)
		}
		return nil
	}
	if !winutil.IsAdmin() {
		return errors.New("cần chạy từ PowerShell với quyền Administrator (Run as Administrator)")
	}

	if m, err := mgr.Connect(); err == nil {
		if s, err := m.OpenService(ServiceName); err == nil {
			_ = stopServiceAndWait(s, 10*time.Second)
			if delErr := s.Delete(); delErr != nil {
				fmt.Fprintf(os.Stderr, "Cảnh báo: xoá service thất bại: %v\n", delErr)
			}
			_ = s.Close()
		}
		_ = m.Disconnect()
	}

	_ = removeFirewallRule()
	restoreSoftwareSAS(opts.DataDir)
	removeSendToShortcut()

	// Give SCM a moment to release mrhost.exe file handle
	time.Sleep(500 * time.Millisecond)
	if err := os.RemoveAll(InstallDir); err != nil {
		fmt.Fprintf(os.Stderr, "Cảnh báo: không xoá hết được %s (%v) — có thể xoá thủ công sau.\n", InstallDir, err)
	}

	if opts.Purge {
		if err := os.RemoveAll(opts.DataDir); err != nil {
			fmt.Fprintf(os.Stderr, "Cảnh báo: không xoá được %s: %v\n", opts.DataDir, err)
		} else {
			fmt.Printf("Đã xoá toàn bộ dữ liệu tại %s.\n", opts.DataDir)
		}
	} else {
		fmt.Printf("Đã giữ nguyên dữ liệu và thiết bị đã ghép nối tại %s.\n", opts.DataDir)
	}

	fmt.Printf("Đã gỡ cài đặt Windows Service %q.\n", ServiceName)
	return nil
}

// Update safely replaces the installed binary in C:\Program Files\MiniRemote\ and restarts the service.
// Logs every step to %ProgramData%\MiniRemote\logs\update.log and rolls back automatically on failure.
func Update(dataDir string, pauseOnExit bool) error {
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}

	if !winutil.IsAdmin() {
		fmt.Println("Cần quyền Administrator để cập nhật Windows Service. Đang yêu cầu nâng quyền (UAC)...")
		if err := relaunchUpdateElevated(dataDir); err != nil {
			return fmt.Errorf("không nâng quyền được (hãy mở PowerShell bằng Run as Administrator và chạy lại): %w", err)
		}
		return nil
	}

	defer func() {
		if pauseOnExit {
			fmt.Print("\nNhấn Enter để đóng cửa sổ này...")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
	}()

	_ = os.MkdirAll(filepath.Join(dataDir, "logs"), 0o700)
	logFilePath := filepath.Join(dataDir, "logs", "update.log")
	logF, _ := os.OpenFile(logFilePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if logF != nil {
		defer logF.Close()
	}
	stepLog := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Println(line)
		if logF != nil {
			_, _ = fmt.Fprintf(logF, "[%s] %s\n", time.Now().Format(time.RFC3339), line)
		}
	}

	stepLog("=== Bắt đầu cập nhật MiniRemote Windows Service ===")
	srcExe, err := os.Executable()
	if err != nil {
		stepLog("[LỖI] Không xác định được đường dẫn mrhost.exe: %v", err)
		return err
	}
	dstExe := filepath.Join(InstallDir, "mrhost.exe")
	oldExe := dstExe + ".old"

	// (a) Remove any leftover .old from a previous update
	if err := os.Remove(oldExe); err == nil {
		stepLog("[OK]   Đã dọn tệp cũ %s", oldExe)
	}

	m, err := mgr.Connect()
	if err != nil {
		stepLog("[LỖI] Không kết nối được Service Control Manager: %v", err)
		return fmt.Errorf("kết nối SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		stepLog("[LỖI] Service %s chưa được cài đặt: %v", ServiceName, err)
		return fmt.Errorf("service %s chưa được cài đặt (hãy chạy mrhost.exe install): %w", ServiceName, err)
	}
	defer s.Close()

	// (b) Stop service and wait up to 20s for STOPPED
	stepLog("[1/6] Đang dừng service %s (chờ tối đa 20 giây)...", ServiceName)
	if err := stopServiceAndWait(s, 20*time.Second); err != nil {
		stepLog("[CẢNH BÁO] Service chưa dừng hoàn toàn trong 20s (%v), tiếp tục tắt các tiến trình con...", err)
	} else {
		stepLog("[OK]   Service %s đã dừng (STOPPED).", ServiceName)
	}

	// (c) Terminate any remaining mrhost.exe processes running from InstallDir (tray, agent, sendto)
	killed := terminateInstalledProcesses(InstallDir)
	stepLog("[2/6] Đã dừng %d tiến trình mrhost.exe đang chạy trong %s (tray/agent).", killed, InstallDir)
	time.Sleep(300 * time.Millisecond)

	// Helper to rollback and restart old service if anything fails below
	renamedOld := false
	rollback := func(cause error) error {
		stepLog("[LỖI] Cập nhật thất bại (%v) — đang tự khôi phục bản cũ...", cause)
		if renamedOld {
			_ = os.Remove(dstExe)
			if rErr := os.Rename(oldExe, dstExe); rErr != nil {
				stepLog("[CẢNH BÁO] Khôi phục %s thất bại: %v", dstExe, rErr)
			} else {
				stepLog("[OK]   Đã khôi phục bản cũ %s.", dstExe)
			}
		}
		if sErr := s.Start(); sErr == nil {
			_ = waitServiceState(s, svc.Running, 15*time.Second)
			stepLog("[OK]   Đã khởi động lại service bản cũ.")
		}
		return cause
	}

	// (d) Safe replacement: rename old -> .old, copy new + DLL, verify SHA-256 & version
	if err := os.MkdirAll(InstallDir, 0o755); err != nil {
		return rollback(fmt.Errorf("tạo %s: %w", InstallDir, err))
	}
	if !strings.EqualFold(filepath.Clean(srcExe), filepath.Clean(dstExe)) {
		stepLog("[3/6] Đang thay tệp %s -> %s...", srcExe, dstExe)
		if _, stErr := os.Stat(dstExe); stErr == nil {
			if rErr := os.Rename(dstExe, oldExe); rErr != nil {
				return rollback(fmt.Errorf("đổi tên bản cũ sang .old: %w", rErr))
			}
			renamedOld = true
		}
		if cErr := copyFile(srcExe, dstExe); cErr != nil {
			return rollback(fmt.Errorf("sao chép mrhost.exe mới: %w", cErr))
		}
		srcHash, h1 := fileSHA256(srcExe)
		dstHash, h2 := fileSHA256(dstExe)
		if h1 != nil || h2 != nil || srcHash != dstHash {
			return rollback(fmt.Errorf("xác minh SHA-256 tệp mới thất bại (src=%s dst=%s)", srcHash, dstHash))
		}
		verStr := queryExeVersion(dstExe)
		stepLog("[OK]   Đã thay & xác minh SHA-256 (%s...), phiên bản mới: %s", dstHash[:12], verStr)
	} else {
		stepLog("[3/6] Đang chạy trực tiếp từ %s, bỏ qua bước sao chép exe.", dstExe)
	}
	copyOpenH264DLLs(filepath.Dir(srcExe), InstallDir)

	// (e) Start service and wait up to 20s for RUNNING
	stepLog("[4/6] Đang khởi động lại service %s...", ServiceName)
	if err := s.Start(); err != nil {
		return rollback(fmt.Errorf("khởi động lại service: %w", err))
	}
	if err := waitServiceState(s, svc.Running, 20*time.Second); err != nil {
		return rollback(fmt.Errorf("service chưa đạt trạng thái Running: %w", err))
	}
	stepLog("[OK]   Service %s đã chạy (RUNNING); khay hệ thống sẽ tự khởi động lại.", ServiceName)

	// (f) Create/update SendTo shortcut
	stepLog("[5/6] Đang cập nhật lối tắt Chuột phải -> Send to -> MiniRemote...")
	if err := createSendToShortcut(dstExe); err != nil {
		stepLog("[CẢNH BÁO] Không tạo được lối tắt SendTo: %v", err)
	} else {
		stepLog("[OK]   Đã cập nhật lối tắt SendTo.")
	}

	// Best-effort cleanup of .old now (also cleaned on next service start)
	if err := os.Remove(oldExe); err == nil {
		stepLog("[6/6] Đã xoá tệp tạm %s.", oldExe)
	} else {
		stepLog("[6/6] Tệp %s sẽ được tự xoá ở lần khởi động tiếp theo.", oldExe)
	}

	stepLog("=== Cập nhật %s THÀNH CÔNG! (Log: %s) ===", ServiceName, logFilePath)
	return nil
}

func relaunchUpdateElevated(dataDir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	params, _ := syscall.UTF16PtrFromString(fmt.Sprintf(`update --pause --data-dir "%s"`, dataDir))
	procShellExec := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteW")
	r, _, callErr := procShellExec.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(params)), 0, 1)
	if r <= 32 {
		return fmt.Errorf("ShellExecuteW(runas) code=%d: %w", r, callErr)
	}
	return nil
}

// terminateInstalledProcesses stops all mrhost.exe instances running from installDir except the current PID.
func terminateInstalledProcesses(installDir string) int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return 0
	}

	selfPID := uint32(os.Getpid())
	wantPrefix := strings.ToLower(filepath.Clean(installDir)) + `\`
	killed := 0

	for {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if pe.ProcessID != selfPID && strings.EqualFold(name, "mrhost.exe") {
			if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pe.ProcessID); err == nil {
				buf := make([]uint16, 1024)
				sz := uint32(len(buf))
				if qErr := windows.QueryFullProcessImageName(h, 0, &buf[0], &sz); qErr == nil {
					full := strings.ToLower(filepath.Clean(windows.UTF16ToString(buf[:sz])))
					if strings.HasPrefix(full, wantPrefix) {
						if tErr := windows.TerminateProcess(h, 0); tErr == nil {
							_, _ = windows.WaitForSingleObject(h, 3000)
							killed++
						}
					}
				}
				_ = windows.CloseHandle(h)
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return killed
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func queryExeVersion(exePath string) string {
	out, err := exec.Command(exePath, "version").Output()
	if err != nil {
		return "(không đọc được)"
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 {
		return "(trống)"
	}
	return strings.TrimSpace(lines[0])
}

// PrintStatus prints the current service state, versions (installed vs local), active session, Host ID, and trusted device count.
func PrintStatus(dataDir string) error {
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}
	fmt.Printf("MiniRemote Service Status\n")
	fmt.Printf("  Thư mục dữ liệu : %s\n", dataDir)
	fmt.Printf("  Console session : %d (đăng nhập: %v)\n",
		winutil.ActiveConsoleSessionID(), winutil.HasLoggedInUser(winutil.ActiveConsoleSessionID()))

	installedExe := filepath.Join(InstallDir, "mrhost.exe")
	if _, err := os.Stat(installedExe); err == nil {
		fmt.Printf("  Bản đang cài    : %s (%s)\n", queryExeVersion(installedExe), installedExe)
	} else {
		fmt.Printf("  Bản đang cài    : (chưa có tại %s)\n", installedExe)
	}
	if curExe, err := os.Executable(); err == nil {
		fmt.Printf("  Bản hiện tại    : %s (%s)\n", queryExeVersion(curExe), curExe)
	}

	if m, err := mgr.Connect(); err == nil {
		defer m.Disconnect()
		if s, err := m.OpenService(ServiceName); err == nil {
			defer s.Close()
			st, _ := s.Query()
			cfg, _ := s.Config()
			fmt.Printf("  Windows Service : %s (%s)\n", ServiceName, stateString(st.State))
			fmt.Printf("  Đường dẫn chạy  : %s\n", cfg.BinaryPathName)
		} else {
			fmt.Printf("  Windows Service : Chưa cài đặt\n")
		}
	} else {
		fmt.Printf("  Windows Service : Không truy vấn được SCM (%v)\n", err)
	}

	if id, _, err := config.LoadOrCreateIdentity(dataDir); err == nil {
		fmt.Printf("  Host ID         : %s\n", id.HostID())
	}
	if ts, err := config.LoadTrustedStore(dataDir); err == nil {
		fmt.Printf("  Thiết bị tin cậy: %d\n", len(ts.List()))
	}
	fmt.Printf("  Tệp log service : %s\n", filepath.Join(dataDir, "logs", "service.log"))
	return nil
}

// PrintLogs outputs the last N lines of service.log (or sessions.log if service.log doesn't exist yet).
func PrintLogs(dataDir string, lines int) error {
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}
	if lines <= 0 {
		lines = 100
	}
	logPath := filepath.Join(dataDir, "logs", "service.log")
	if _, err := os.Stat(logPath); err != nil {
		logPath = filepath.Join(dataDir, "sessions.log")
	}
	out := logrot.ReadTail(logPath, lines)
	if len(out) == 0 {
		fmt.Printf("(Chưa có nội dung log trong %s)\n", logPath)
		return nil
	}
	for _, l := range out {
		fmt.Println(l)
	}
	return nil
}

// RunSelftest asks the running MiniRemote Windows Service over the tray pipe to
// run an end-to-end self-test ("files" or "clipboard") under the active logged-in user.
func RunSelftest(kind string) error {
	var cmd string
	switch kind {
	case "files":
		cmd = "selftest_files"
	case "clipboard":
		cmd = "selftest_clipboard"
	default:
		return fmt.Errorf("không hỗ trợ selftest %q (dùng: files | clipboard)", kind)
	}

	conn, err := ipc.DialPipe(ipc.TrayPipeName, 3*time.Second)
	if err != nil {
		return fmt.Errorf("không kết nối được tới MiniRemote Service (hãy kiểm tra mrhost.exe status): %w", err)
	}
	defer conn.Close()
	fc := ipc.NewFrameConn(conn)

	if err := fc.SendJSON(ipc.MsgTrayReq, ipc.TrayRequest{ID: 1, Cmd: cmd}); err != nil {
		return fmt.Errorf("gửi yêu cầu selftest thất bại: %w", err)
	}
	for {
		mt, payload, err := fc.Recv()
		if err != nil {
			return fmt.Errorf("đọc kết quả selftest thất bại: %w", err)
		}
		if mt != ipc.MsgTrayResp {
			continue
		}
		var resp ipc.TrayResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			return err
		}
		if resp.Detail != "" {
			fmt.Print(resp.Detail)
		}
		if !resp.OK {
			return fmt.Errorf("selftest %s THẤT BẠI: %s", kind, resp.Error)
		}
		fmt.Printf("==> selftest %s: ĐẠT (PASS)\n", kind)
		return nil
	}
}

func stateString(st svc.State) string {
	switch st {
	case svc.Stopped:
		return "Đã dừng (Stopped)"
	case svc.StartPending:
		return "Đang khởi động (StartPending)"
	case svc.StopPending:
		return "Đang dừng (StopPending)"
	case svc.Running:
		return "Đang chạy (Running)"
	case svc.Paused:
		return "Tạm dừng (Paused)"
	default:
		return fmt.Sprintf("Khác (%d)", st)
	}
}

func stopServiceAndWait(s *mgr.Service, timeout time.Duration) error {
	st, err := s.Query()
	if err == nil && st.State == svc.Stopped {
		return nil
	}
	_, _ = s.Control(svc.Stop)
	return waitServiceState(s, svc.Stopped, timeout)
}

func waitServiceState(s *mgr.Service, want svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err == nil && st.State == want {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("hết thời gian chờ trạng thái %s", stateString(want))
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func copyOpenH264DLLs(srcDir, dstDir string) {
	copied := map[string]bool{}
	matches, _ := filepath.Glob(filepath.Join(srcDir, "openh264-*.dll"))
	for _, m := range matches {
		base := filepath.Base(m)
		if copyFile(m, filepath.Join(dstDir, base)) == nil {
			copied[strings.ToLower(base)] = true
		}
	}
	if dllPath, err := encode.FindOpenH264DLL(); err == nil && dllPath != "" {
		base := filepath.Base(dllPath)
		if !copied[strings.ToLower(base)] {
			_ = copyFile(dllPath, filepath.Join(dstDir, base))
		}
	}
}

func sasMarkerPath(dataDir string) string {
	return filepath.Join(dataDir, ".sas_by_miniremote")
}

func enableSoftwareSAS(dataDir string) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, sasRegPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	prevVal, _, getErr := k.GetIntegerValue(sasRegValue)
	marker := sasMarkerPath(dataDir)
	if _, statErr := os.Stat(marker); os.IsNotExist(statErr) {
		if getErr != nil {
			_ = os.WriteFile(marker, []byte("absent"), 0600)
		} else if prevVal != 3 {
			_ = os.WriteFile(marker, []byte(strconv.FormatUint(prevVal, 10)), 0600)
		}
	}
	return k.SetDWordValue(sasRegValue, 3)
}

func restoreSoftwareSAS(dataDir string) {
	marker := sasMarkerPath(dataDir)
	raw, err := os.ReadFile(marker)
	if err != nil {
		return
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, sasRegPath, registry.SET_VALUE)
	if err == nil {
		defer k.Close()
		val := strings.TrimSpace(string(raw))
		if val == "absent" {
			_ = k.DeleteValue(sasRegValue)
		} else if n, pErr := strconv.ParseUint(val, 10, 32); pErr == nil {
			_ = k.SetDWordValue(sasRegValue, uint32(n))
		}
	}
	_ = os.Remove(marker)
}

func addFirewallRule(exePath string) error {
	cmd := exec.Command("netsh", "advfirewall", "firewall", "add", "rule",
		"name="+FirewallRuleName,
		"dir=in",
		"action=allow",
		"protocol=UDP",
		"program="+exePath,
		"enable=yes",
	)
	return cmd.Run()
}

func removeFirewallRule() error {
	cmd := exec.Command("netsh", "advfirewall", "firewall", "delete", "rule",
		"name="+FirewallRuleName,
	)
	return cmd.Run()
}

const sendToLinkName = "MiniRemote (gửi tới điện thoại).lnk"

func sendToLinkPath() (string, error) {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(appData, "Microsoft", "Windows", "SendTo", sendToLinkName), nil
}

func createSendToShortcut(exePath string) error {
	lnkPath, err := sendToLinkPath()
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(lnkPath), 0o755)
	ps := fmt.Sprintf(
		`$s=(New-Object -COM WScript.Shell).CreateShortcut('%s'); $s.TargetPath='%s'; $s.Arguments='sendto'; $s.IconLocation='%s,0'; $s.Save()`,
		strings.ReplaceAll(lnkPath, "'", "''"),
		strings.ReplaceAll(exePath, "'", "''"),
		strings.ReplaceAll(exePath, "'", "''"),
	)
	return exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps).Run()
}

func removeSendToShortcut() {
	if p, err := sendToLinkPath(); err == nil {
		_ = os.Remove(p)
	}
}

// RunSendTo sends selected file paths to the running MiniRemote Service to push to the connected Controller.
func RunSendTo(paths []string) error {
	var absPaths []string
	for _, p := range paths {
		if ap, err := filepath.Abs(p); err == nil {
			absPaths = append(absPaths, ap)
		}
	}
	if len(absPaths) == 0 {
		showMessageBox("MiniRemote", "Không có tệp nào được chọn.")
		return errors.New("no files provided")
	}

	conn, err := ipc.DialPipe(ipc.TrayPipeName, 3*time.Second)
	if err != nil {
		showMessageBox("MiniRemote", "Dịch vụ MiniRemote chưa chạy. Hãy kiểm tra MiniRemote Service.")
		return err
	}
	defer conn.Close()
	fc := ipc.NewFrameConn(conn)

	if err := fc.SendJSON(ipc.MsgTrayReq, ipc.TrayRequest{
		ID:    1,
		Cmd:   "sendto",
		Paths: absPaths,
	}); err != nil {
		showMessageBox("MiniRemote", "Không gửi được yêu cầu tới MiniRemote Service.")
		return err
	}
	for {
		mt, payload, err := fc.Recv()
		if err != nil {
			return err
		}
		if mt != ipc.MsgTrayResp {
			continue
		}
		var resp ipc.TrayResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			return err
		}
		if !resp.OK {
			showMessageBox("MiniRemote", resp.Error)
			return errors.New(resp.Error)
		}
		return nil
	}
}

var procMessageBoxW = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW")

func showMessageBox(title, text string) {
	tPtr, _ := syscall.UTF16PtrFromString(title)
	mPtr, _ := syscall.UTF16PtrFromString(text)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), 0x40)
}
