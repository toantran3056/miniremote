//go:build windows

package service

import (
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

// Update replaces the installed binary in C:\Program Files\MiniRemote\ and restarts the service.
func Update(dataDir string) error {
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}
	if !winutil.IsAdmin() {
		return errors.New("cần chạy từ PowerShell với quyền Administrator (Run as Administrator)")
	}
	srcExe, err := os.Executable()
	if err != nil {
		return err
	}
	dstExe := filepath.Join(InstallDir, "mrhost.exe")

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("kết nối SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("service %s chưa được cài đặt (hãy chạy mrhost.exe install): %w", ServiceName, err)
	}
	defer s.Close()

	fmt.Printf("Đang dừng service %s...\n", ServiceName)
	_ = stopServiceAndWait(s, 10*time.Second)
	time.Sleep(400 * time.Millisecond)

	if err := os.MkdirAll(InstallDir, 0755); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(srcExe), filepath.Clean(dstExe)) {
		if err := copyFile(srcExe, dstExe); err != nil {
			return fmt.Errorf("cập nhật mrhost.exe: %w", err)
		}
	}
	copyOpenH264DLLs(filepath.Dir(srcExe), InstallDir)
	if err := createSendToShortcut(dstExe); err != nil {
		fmt.Fprintf(os.Stderr, "Cảnh báo: không tạo được lối tắt SendTo: %v\n", err)
	}

	fmt.Printf("Đang khởi động lại service %s...\n", ServiceName)
	if err := s.Start(); err != nil {
		return fmt.Errorf("khởi động lại service: %w", err)
	}
	if err := waitServiceState(s, svc.Running, 10*time.Second); err != nil {
		return err
	}
	fmt.Printf("Đã cập nhật và khởi động lại %s thành công!\n", ServiceName)
	return nil
}

// PrintStatus prints the current service state, active session, Host ID, and trusted device count.
func PrintStatus(dataDir string) error {
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}
	fmt.Printf("MiniRemote Service Status\n")
	fmt.Printf("  Thư mục dữ liệu : %s\n", dataDir)
	fmt.Printf("  Console session : %d (đăng nhập: %v)\n",
		winutil.ActiveConsoleSessionID(), winutil.HasLoggedInUser(winutil.ActiveConsoleSessionID()))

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
