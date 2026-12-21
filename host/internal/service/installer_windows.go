//go:build windows

package service

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	ServiceName              = "MiniRemote"
	ServiceDisplayName       = "MiniRemote Host Service"
	ServiceDescription       = "MiniRemote serverless remote desktop host service (P2P WebRTC)."
	InstallDir               = `C:\Program Files\MiniRemote`
	FirewallRuleName         = "MiniRemote Host (UDP)"
	LNAProbeFirewallRuleName = "MiniRemote Host (LNA Probe TCP)"

	sasRegPath  = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	sasRegValue = "SoftwareSASGeneration"
)

type InstallOptions struct {
	DataDir       string
	DryRun        bool
	FromSetup     bool
	Upgrade       bool
	HostName      string
	NoSleepOnAC   bool
	SetNoSleep    bool
	AutoUpdate    bool
	SetAutoUpdate bool
}

type UninstallOptions struct {
	DataDir string
	Purge   bool
	DryRun  bool
}

// PlanInstall returns the ordered human-readable steps that Install will perform.
func PlanInstall(srcExe, dataDir string) []string {
	return PlanInstallWithOptions(srcExe, InstallOptions{DataDir: dataDir})
}

// PlanInstallWithOptions returns the ordered human-readable steps for Install given opts.
func PlanInstallWithOptions(srcExe string, opts InstallOptions) []string {
	if opts.DataDir == "" {
		opts.DataDir = config.DefaultDataDir()
	}
	dstExe := filepath.Join(InstallDir, "mrhost.exe")
	steps := []string{
		fmt.Sprintf("Sao chép %s -> %s", srcExe, InstallDir),
		fmt.Sprintf("Tải & xác minh SHA-256 Cisco OpenH264 DLL vào %s (nếu offline sẽ tự thử lại sau)", InstallDir),
		fmt.Sprintf("Tạo & khóa quyền thư mục dữ liệu %s (chỉ SYSTEM + Administrators)", opts.DataDir),
	}
	if opts.HostName != "" {
		steps = append(steps, fmt.Sprintf("Lưu tên máy %q vào config.json", opts.HostName))
	}
	if opts.SetAutoUpdate {
		state := "TẮT"
		if opts.AutoUpdate {
			state = "BẬT"
		}
		steps = append(steps, fmt.Sprintf("Cấu hình tự động cập nhật: %s", state))
	}
	if opts.NoSleepOnAC {
		steps = append(steps, "Đặt nguồn điện: không ngủ khi đang cắm sạc (powercfg /change standby-timeout-ac 0, có lưu giá trị cũ để khôi phục khi gỡ)")
	}
	probePort := config.DefaultLNAProbePort
	if cfg, err := config.LoadConfig(opts.DataDir); err == nil {
		probePort = cfg.EffectiveLNAProbePort()
	}
	steps = append(steps,
		fmt.Sprintf("Bật Registry HKLM\\%s\\%s = 3 (hỗ trợ Ctrl+Alt+Del từ Service)", sasRegPath, sasRegValue),
		fmt.Sprintf("Thêm luật tường lửa Windows Firewall UDP (%s) cho %s", FirewallRuleName, dstExe),
		fmt.Sprintf("Thêm luật tường lửa Windows Firewall TCP %d (%s, chỉ Private/Domain + LocalSubnet) cho %s", probePort, LNAProbeFirewallRuleName, dstExe),
		fmt.Sprintf("Đăng ký Windows Service %q (Automatic, LocalSystem, phục hồi 5s/10s/30s)", ServiceName),
		"Tạo lối tắt Chuột phải -> Send to -> MiniRemote",
		fmt.Sprintf("Khởi động Service %q", ServiceName),
	)
	if opts.Upgrade {
		steps = append([]string{
			fmt.Sprintf("Nâng cấp đè bản cũ (giữ nguyên identity, thiết bị tin cậy và config tại %s; sao lưu .old để rollback nếu lỗi)", opts.DataDir),
		}, steps...)
	}
	return steps
}

// PlanUninstall returns the ordered human-readable steps that Uninstall will perform.
func PlanUninstall(dataDir string, purge bool) []string {
	steps := []string{
		fmt.Sprintf("Dừng và gỡ Windows Service %q", ServiceName),
		fmt.Sprintf("Gỡ luật tường lửa Windows Firewall %q", FirewallRuleName),
		fmt.Sprintf("Gỡ luật tường lửa Windows Firewall %q", LNAProbeFirewallRuleName),
		fmt.Sprintf("Khôi phục Registry %s (nếu do MiniRemote bật)", sasRegValue),
		"Khôi phục thiết lập ngủ khi cắm sạc (nếu do MiniRemote thay đổi)",
		"Xoá lối tắt Send to -> MiniRemote",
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
	steps := PlanInstallWithOptions(srcExe, opts)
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

	// Prepare install.log in %ProgramData%\MiniRemote\logs\install.log
	_ = os.MkdirAll(filepath.Join(opts.DataDir, "logs"), 0o700)
	installLogPath := filepath.Join(opts.DataDir, "logs", "install.log")
	logF, _ := os.OpenFile(installLogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if logF != nil {
		defer logF.Close()
	}
	ilog := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Println(line)
		if logF != nil {
			_, _ = fmt.Fprintf(logF, "[%s] %s\n", time.Now().Format(time.RFC3339), line)
		}
	}

	ilog("=== Bắt đầu cài đặt MiniRemote v%s (fromSetup=%v upgrade=%v src=%s) ===",
		currentAppVersion, opts.FromSetup, opts.Upgrade, srcExe)

	// If upgrading an existing service, stop it first and terminate tray/agent processes.
	if m, err := mgr.Connect(); err == nil {
		if existing, err := m.OpenService(ServiceName); err == nil {
			ilog("[1/7] Đang dừng service %s hiện có...", ServiceName)
			if sErr := stopServiceAndWait(existing, 20*time.Second); sErr != nil {
				ilog("[CẢNH BÁO] Dừng service %s quá thời gian: %v", ServiceName, sErr)
			} else {
				ilog("[OK]   Service %s đã dừng.", ServiceName)
			}
			_ = existing.Close()
		}
		_ = m.Disconnect()
	}
	killed := terminateInstalledProcesses(InstallDir)
	ilog("[2/7] Đã dừng %d tiến trình mrhost.exe đang chạy trong %s.", killed, InstallDir)
	time.Sleep(250 * time.Millisecond)

	// 1. Copy mrhost.exe (with .old backup if replacing) + ensure Cisco OpenH264 DLL
	if err := os.MkdirAll(InstallDir, 0755); err != nil {
		ilog("[LỖI] Tạo %s thất bại: %v", InstallDir, err)
		return fmt.Errorf("tạo %s: %w", InstallDir, err)
	}
	dstExe := filepath.Join(InstallDir, "mrhost.exe")
	oldExe := dstExe + ".old"
	hasBackup := false
	if _, stErr := os.Stat(oldExe); stErr == nil {
		hasBackup = true
	}
	if !strings.EqualFold(filepath.Clean(srcExe), filepath.Clean(dstExe)) {
		_ = os.Remove(oldExe)
		hasBackup = false
		if _, stErr := os.Stat(dstExe); stErr == nil {
			if rErr := os.Rename(dstExe, oldExe); rErr == nil {
				hasBackup = true
			}
		}
		if err := copyFile(srcExe, dstExe); err != nil {
			if hasBackup {
				_ = os.Rename(oldExe, dstExe)
			}
			ilog("[LỖI] Sao chép mrhost.exe thất bại: %v", err)
			return fmt.Errorf("sao chép mrhost.exe: %w", err)
		}
		ilog("[OK]   Đã sao chép %s -> %s", srcExe, dstExe)
	} else {
		ilog("[OK]   Đang chạy trực tiếp từ %s (hasBackup=%v).", dstExe, hasBackup)
	}
	copyOpenH264DLLs(filepath.Dir(srcExe), InstallDir)
	// Download Cisco OpenH264 DLL directly from Cisco + verify SHA-256 (non-fatal if offline).
	fetchCtx, fetchCancel := context.WithTimeout(context.Background(), 35*time.Second)
	if dllPath, fErr := encode.EnsureOpenH264DLL(fetchCtx, InstallDir); fErr != nil {
		ilog("[CẢNH BÁO] Không tải được OpenH264 từ Cisco (%v) — dịch vụ sẽ tự thử lại sau và tạm dùng MF HW encoder.", fErr)
	} else {
		ilog("[OK]   OpenH264 DLL sẵn sàng & xác minh SHA-256: %s", dllPath)
	}
	fetchCancel()

	// 2. Ensure dataDir + logs dir exist & tighten ACL to SYSTEM + Administrators
	if err := os.MkdirAll(filepath.Join(opts.DataDir, "logs"), 0700); err != nil {
		ilog("[LỖI] Tạo %s thất bại: %v", opts.DataDir, err)
		return fmt.Errorf("tạo %s: %w", opts.DataDir, err)
	}
	if err := winutil.ApplyServiceOnlyACL(opts.DataDir); err != nil {
		ilog("[CẢNH BÁO] Không áp dụng được ACL lên %s: %v", opts.DataDir, err)
	}

	// Save install preferences (hostName, autoUpdate, noSleepOnAC) while preserving existing identity/config.
	if opts.HostName != "" || opts.SetAutoUpdate || opts.SetNoSleep {
		if err := config.SaveInstallPreferences(opts.DataDir, opts.HostName, opts.SetAutoUpdate, opts.AutoUpdate, opts.SetNoSleep, opts.NoSleepOnAC); err != nil {
			ilog("[CẢNH BÁO] Không lưu được cấu hình cài đặt: %v", err)
		}
	}
	if opts.NoSleepOnAC {
		if err := applyNoSleepOnAC(opts.DataDir); err != nil {
			ilog("[CẢNH BÁO] Không đặt được chế độ không ngủ khi cắm sạc: %v", err)
		} else {
			ilog("[OK]   Đã đặt không ngủ khi đang cắm sạc (standby-timeout-ac = 0).")
		}
	}

	// 3. Enable SoftwareSASGeneration = 3 (with marker for clean uninstall)
	if err := enableSoftwareSAS(opts.DataDir); err != nil {
		ilog("[CẢNH BÁO] Không bật được SoftwareSASGeneration: %v", err)
	}

	// 4. Add Windows Firewall inbound UDP rule + LAN-only LNA probe TCP rule (Private/Domain, LocalSubnet)
	_ = removeFirewallRule()
	if err := addFirewallRule(dstExe); err != nil {
		ilog("[CẢNH BÁO] Không thêm được luật Windows Firewall UDP: %v", err)
	} else {
		ilog("[OK]   Đã cấu hình Windows Firewall UDP cho %s.", dstExe)
	}
	probePort := config.DefaultLNAProbePort
	if cfg, cErr := config.LoadConfig(opts.DataDir); cErr == nil {
		probePort = cfg.EffectiveLNAProbePort()
	}
	_ = removeLNAProbeFirewallRule()
	if err := addLNAProbeFirewallRule(dstExe, probePort); err != nil {
		ilog("[CẢNH BÁO] Không thêm được luật Windows Firewall LNA Probe TCP %d: %v", probePort, err)
	} else {
		ilog("[OK]   Đã cấu hình Windows Firewall TCP %d (Private/Domain, LocalSubnet) cho LNA probe.", probePort)
	}

	// 5. Register or update Windows Service IN-PLACE (NEVER Delete+Create on upgrade,
	//    because DeleteService marks the service DISABLED / MARKED_FOR_DELETE if any handle is open!)
	ilog("[5/7] Đang đăng ký / cập nhật cấu hình Windows Service %q...", ServiceName)
	m, err := mgr.Connect()
	if err != nil {
		ilog("[LỖI] Kết nối Service Control Manager thất bại: %v", err)
		return fmt.Errorf("kết nối Service Control Manager: %w", err)
	}
	defer m.Disconnect()

	svcCfg := mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		BinaryPathName:   fmt.Sprintf(`"%s" service --data-dir "%s"`, dstExe, opts.DataDir),
		DisplayName:      ServiceDisplayName,
		Description:      ServiceDescription,
		ServiceStartName: "LocalSystem",
	}

	var s *mgr.Service
	if existing, openErr := m.OpenService(ServiceName); openErr == nil {
		_ = stopServiceAndWait(existing, 15*time.Second)
		if updErr := existing.UpdateConfig(svcCfg); updErr != nil {
			_ = existing.Close()
			if errors.Is(updErr, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
				ilog("[CẢNH BÁO] Service cũ đang ở trạng thái marked-for-delete, chờ SCM hoàn tất xoá...")
				waitServiceDeleted(m, ServiceName, 10*time.Second)
				s, err = m.CreateService(ServiceName, dstExe, svcCfg, "service", "--data-dir", opts.DataDir)
				if err != nil {
					ilog("[LỖI] Tạo lại service sau khi xoá thất bại: %v", err)
					return fmt.Errorf("đăng ký service %s: %w", ServiceName, err)
				}
			} else {
				ilog("[LỖI] UpdateConfig service %s thất bại: %v", ServiceName, updErr)
				return fmt.Errorf("cập nhật cấu hình service %s: %w", ServiceName, updErr)
			}
		} else {
			s = existing
			ilog("[OK]   Đã cập nhật cấu hình service %s tại chỗ (StartType=Automatic).", ServiceName)
		}
	} else {
		s, err = m.CreateService(ServiceName, dstExe, svcCfg, "service", "--data-dir", opts.DataDir)
		if err != nil {
			ilog("[LỖI] CreateService %s thất bại: %v", ServiceName, err)
			return fmt.Errorf("đăng ký service %s: %w", ServiceName, err)
		}
		ilog("[OK]   Đã đăng ký mới Windows Service %s (StartType=Automatic).", ServiceName)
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
		ilog("[CẢNH BÁO] Không tạo được lối tắt SendTo: %v", err)
	}

	// 7. Start service and verify RUNNING (rollback to .old if start fails)
	ilog("[7/7] Đang khởi động service %s...", ServiceName)
	rollbackOld := func(cause error) error {
		ilog("[LỖI] Khởi động service thất bại (%v)!", cause)
		if hasBackup {
			ilog("[ROLLBACK] Đang khôi phục bản cũ từ %s...", oldExe)
			_ = stopServiceAndWait(s, 10*time.Second)
			terminateInstalledProcesses(InstallDir)
			_ = os.Remove(dstExe)
			if rErr := os.Rename(oldExe, dstExe); rErr == nil {
				if sErr := s.Start(); sErr == nil {
					_ = waitServiceState(s, svc.Running, 15*time.Second)
					ilog("[ROLLBACK] Đã khôi phục và khởi động lại bản cũ.")
				}
			}
		}
		return cause
	}

	if err := s.Start(); err != nil {
		return rollbackOld(fmt.Errorf("khởi động service %s: %w", ServiceName, err))
	}
	if err := waitServiceState(s, svc.Running, 20*time.Second); err != nil {
		return rollbackOld(fmt.Errorf("service chưa đạt trạng thái Running: %w", err))
	}
	_ = os.Remove(oldExe)

	ilog("=== Cài đặt & khởi động Windows Service %q THÀNH CÔNG! (Log: %s) ===", ServiceName, installLogPath)
	fmt.Printf("  Chương trình : %s\n", dstExe)
	fmt.Printf("  Dữ liệu      : %s\n", opts.DataDir)
	fmt.Printf("  Kiểm tra     : mrhost.exe status\n")
	fmt.Printf("  Xem log      : mrhost.exe logs\n")
	return nil
}

func waitServiceDeleted(m *mgr.Mgr, name string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s, err := m.OpenService(name)
		if err != nil {
			return
		}
		_ = s.Close()
		time.Sleep(300 * time.Millisecond)
	}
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
	_ = removeLNAProbeFirewallRule()
	restoreSoftwareSAS(opts.DataDir)
	restoreNoSleepOnAC(opts.DataDir)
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

	// (f) Ensure Windows Firewall rules cover UDP (all profiles) and LNA probe TCP (Private/Domain, LocalSubnet) & SendTo shortcut
	_ = removeFirewallRule()
	if fErr := addFirewallRule(dstExe); fErr != nil {
		stepLog("[CẢNH BÁO] Không cập nhật được luật Windows Firewall UDP: %v", fErr)
	}
	probePort := config.DefaultLNAProbePort
	if cfg, cErr := config.LoadConfig(dataDir); cErr == nil {
		probePort = cfg.EffectiveLNAProbePort()
	}
	_ = removeLNAProbeFirewallRule()
	if fErr := addLNAProbeFirewallRule(dstExe, probePort); fErr != nil {
		stepLog("[CẢNH BÁO] Không cập nhật được luật Windows Firewall LNA Probe TCP %d: %v", probePort, fErr)
	} else {
		stepLog("[OK]   Đã cập nhật luật Windows Firewall TCP %d (Private/Domain, LocalSubnet).", probePort)
	}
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
	present, verified, dllPath := encode.OpenH264Status(InstallDir)
	if present && verified {
		fmt.Printf("  OpenH264 DLL    : Sẵn sàng (SHA-256 hợp lệ: %s)\n", dllPath)
	} else if present {
		fmt.Printf("  OpenH264 DLL    : Có tệp nhưng sai SHA-256 (%s) — sẽ tự tải lại\n", dllPath)
	} else {
		fmt.Printf("  OpenH264 DLL    : Chưa tải (đang dùng MF HW encoder; sẽ tự thử tải lại từ Cisco)\n")
	}
	if cfg, err := config.LoadConfig(dataDir); err == nil {
		autoStr := "Tắt"
		if cfg.Update.IsAutoUpdateEnabled() {
			autoStr = "Bật"
		}
		fmt.Printf("  Tự động cập nhật: %s\n", autoStr)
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
	// Also ship the GUI launcher used by shortcuts (bin\MiniRemote.exe next to mrhost.exe).
	if launcher := filepath.Join(srcDir, "MiniRemote.exe"); !strings.EqualFold(srcDir, dstDir) {
		if _, err := os.Stat(launcher); err == nil {
			_ = copyFile(launcher, filepath.Join(dstDir, "MiniRemote.exe"))
		}
	}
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

func powerMarkerPath(dataDir string) string {
	return filepath.Join(dataDir, ".power_by_miniremote")
}

var reACPowerIndex = regexp.MustCompile(`(?i)Current AC Power Setting Index:\s*0x([0-9a-f]+)`)

func applyNoSleepOnAC(dataDir string) error {
	marker := powerMarkerPath(dataDir)
	if _, err := os.Stat(marker); os.IsNotExist(err) {
		// Query current AC standby timeout (in seconds, hex) so uninstall can restore it.
		out, err := exec.Command("powercfg", "/query", "SCHEME_CURRENT", "SUB_SLEEP", "STANDBYIDLE").CombinedOutput()
		if err == nil {
			if m := reACPowerIndex.FindStringSubmatch(string(out)); len(m) == 2 {
				if sec, pErr := strconv.ParseUint(m[1], 16, 32); pErr == nil {
					mins := sec / 60
					_ = os.WriteFile(marker, []byte(strconv.FormatUint(mins, 10)), 0o600)
				}
			}
		}
	}
	return exec.Command("powercfg", "/change", "standby-timeout-ac", "0").Run()
}

func restoreNoSleepOnAC(dataDir string) {
	marker := powerMarkerPath(dataDir)
	raw, err := os.ReadFile(marker)
	if err != nil {
		return
	}
	val := strings.TrimSpace(string(raw))
	if mins, pErr := strconv.ParseUint(val, 10, 32); pErr == nil {
		_ = exec.Command("powercfg", "/change", "standby-timeout-ac", strconv.FormatUint(mins, 10)).Run()
	}
	_ = os.Remove(marker)
}

func lnaProbeFirewallAddArgs(exePath string, port int) []string {
	if port <= 0 || port > 65535 {
		port = config.DefaultLNAProbePort
	}
	return []string{
		"advfirewall", "firewall", "add", "rule",
		"name=" + LNAProbeFirewallRuleName,
		"dir=in",
		"action=allow",
		"protocol=TCP",
		"localport=" + strconv.Itoa(port),
		"profile=private,domain",
		"remoteip=localsubnet",
		"program=" + exePath,
		"enable=yes",
	}
}

func addLNAProbeFirewallRule(exePath string, port int) error {
	return exec.Command("netsh", lnaProbeFirewallAddArgs(exePath, port)...).Run()
}

func removeLNAProbeFirewallRule() error {
	return exec.Command("netsh", "advfirewall", "firewall", "delete", "rule",
		"name="+LNAProbeFirewallRuleName,
	).Run()
}

func addFirewallRule(exePath string) error {
	cmd := exec.Command("netsh", "advfirewall", "firewall", "add", "rule",
		"name="+FirewallRuleName,
		"dir=in",
		"action=allow",
		"protocol=UDP",
		"profile=any",
		"program="+exePath,
		"enable=yes",
	)
	return cmd.Run()
}

// PrintFirewallDiag checks Windows Firewall rules, active network profile (Domain/Private/Public),
// and whether Group Policy overrides local firewall rules.
func PrintFirewallDiag() {
	fmt.Printf("\n=== Windows Firewall (IPv4 & IPv6 UDP + LNA Probe TCP) ===\n")
	ps := `
$profiles = Get-NetConnectionProfile -ErrorAction SilentlyContinue | ForEach-Object { "$($_.InterfaceAlias)=$($_.NetworkCategory)" }
Write-Output ("ActiveProfile : " + ($(if($profiles){ $profiles -join ', ' } else { '(unknown)' })))
$rules = Get-NetFirewallRule -DisplayName 'MiniRemote Host (UDP)' -ErrorAction SilentlyContinue
if (-not $rules) {
  Write-Output "RuleStatus    : THIẾU luật 'MiniRemote Host (UDP)' — chạy lại Setup hoặc mrhost.exe update để sửa"
} else {
  foreach ($r in $rules) {
    $pf = $r | Get-NetFirewallPortFilter -ErrorAction SilentlyContinue
    $af = $r | Get-NetFirewallApplicationFilter -ErrorAction SilentlyContinue
    Write-Output ("RuleStatus    : Enabled=$($r.Enabled) Action=$($r.Action) Direction=$($r.Direction) Profile=$($r.Profile) Proto=$($pf.Protocol) Program=$($af.Program)")
  }
}
$lnaRules = Get-NetFirewallRule -DisplayName 'MiniRemote Host (LNA Probe TCP)' -ErrorAction SilentlyContinue
if (-not $lnaRules) {
  Write-Output "LNAProbeRule  : THIẾU luật 'MiniRemote Host (LNA Probe TCP)' — chạy lại Setup hoặc mrhost.exe update để sửa"
} else {
  foreach ($r in $lnaRules) {
    $pf = $r | Get-NetFirewallPortFilter -ErrorAction SilentlyContinue
    $af = $r | Get-NetFirewallAddressFilter -ErrorAction SilentlyContinue
    $app = $r | Get-NetFirewallApplicationFilter -ErrorAction SilentlyContinue
    Write-Output ("LNAProbeRule  : Enabled=$($r.Enabled) Action=$($r.Action) Profile=$($r.Profile) Proto=$($pf.Protocol) LocalPort=$($pf.LocalPort) Remote=$($af.RemoteAddress) Program=$($app.Program)")
  }
}
$gpo = Get-NetFirewallProfile -ErrorAction SilentlyContinue | Where-Object { $_.AllowLocalFirewallRules -eq 'False' } | ForEach-Object { $_.Name }
if ($gpo) {
  Write-Output ("GroupPolicy   : CẢNH BÁO — GPO công ty đang chặn local firewall rules trên profile: " + ($gpo -join ', '))
} else {
  Write-Output "GroupPolicy   : OK (cho phép local firewall rules)"
}
`
	out, err := exec.Command("powershell.exe", "-NoProfile", "-Command", ps).CombinedOutput()
	if err != nil {
		fmt.Printf("  Không kiểm tra được Windows Firewall: %v\n", err)
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) != "" {
			fmt.Printf("  %s\n", strings.TrimSpace(line))
		}
	}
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

func showYesNoBox(title, text string) bool {
	tPtr, _ := syscall.UTF16PtrFromString(title)
	mPtr, _ := syscall.UTF16PtrFromString(text)
	// MB_YESNO (0x04) | MB_ICONINFORMATION (0x40) | MB_DEFBUTTON1 (0x00)
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), 0x44)
	return r == 6 // IDYES
}

// IsServiceRunning queries SCM to check whether MiniRemote is installed and currently RUNNING.
//
// It deliberately requests only SC_MANAGER_CONNECT and SERVICE_QUERY_STATUS: mgr.Connect() asks for
// SC_MANAGER_ALL_ACCESS, which fails for a normal (non-elevated) user and previously made the desktop
// shortcut wrongly report "service not installed" while the service was running.
func IsServiceRunning() (installed bool, running bool) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, false
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(ServiceName)
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		// Access denied means the service exists but we may not query it; treat as installed.
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return true, false
		}
		return false, false
	}
	defer windows.CloseServiceHandle(h)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &st); err != nil {
		return true, false
	}
	return true, st.CurrentState == windows.SERVICE_RUNNING
}

// WaitServiceRunning polls SCM until MiniRemote reaches Running or timeout expires.
func WaitServiceRunning(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_, running := IsServiceRunning()
		if running {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("dịch vụ %s không ở trạng thái Running sau %v", ServiceName, timeout)
}

// StartServiceAndOpenUI ensures the MiniRemote service is Automatic & Running (self-elevating if needed),
// then opens the Local Management UI.
func StartServiceAndOpenUI() error {
	if !winutil.IsAdmin() {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		verb, _ := syscall.UTF16PtrFromString("runas")
		file, _ := syscall.UTF16PtrFromString(exe)
		params, _ := syscall.UTF16PtrFromString("start-service")
		procShellExec := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteW")
		r, _, callErr := procShellExec.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(params)), 0, 0)
		if r <= 32 {
			return fmt.Errorf("ShellExecuteW(runas) code=%d: %w", r, callErr)
		}
		return nil
	}

	m, err := mgr.Connect()
	if err != nil {
		showMessageBox("MiniRemote", fmt.Sprintf("Không kết nối được Service Control Manager: %v", err))
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		showMessageBox("MiniRemote", "Dịch vụ MiniRemote chưa được cài đặt. Hãy chạy lại MiniRemote-Setup.exe để cài đặt.")
		return err
	}
	defer s.Close()

	// Ensure StartType is Automatic in case it was previously Disabled.
	if cfg, cErr := s.Config(); cErr == nil && cfg.StartType != mgr.StartAutomatic {
		cfg.StartType = mgr.StartAutomatic
		_ = s.UpdateConfig(cfg)
	}

	st, _ := s.Query()
	if st.State != svc.Running {
		if err := s.Start(); err != nil {
			showMessageBox("MiniRemote", fmt.Sprintf("Không khởi động được dịch vụ MiniRemote: %v\n\nXem log tại: %s", err, filepath.Join(config.DefaultDataDir(), "logs", "service.log")))
			return err
		}
		if err := waitServiceState(s, svc.Running, 20*time.Second); err != nil {
			showMessageBox("MiniRemote", fmt.Sprintf("Dịch vụ MiniRemote chưa khởi động kịp: %v", err))
			return err
		}
	}
	return OpenLocalUI(15*time.Second, false)
}

// HandleDoubleClick is invoked when the user opens MiniRemote (desktop/Start Menu shortcut, tray, or
// double-clicking mrhost.exe with no arguments). If the service is running it opens the unified
// MiniRemote app; otherwise it explains the problem and offers to start the service.
func HandleDoubleClick() error {
	return OpenApp("host")
}

// OpenApp opens the unified MiniRemote window (tab "host" = Cho phép truy cập máy này,
// tab "remote" = Truy cập máy khác).
func OpenApp(tab string) error {
	installed, running := IsServiceRunning()
	if !installed {
		showMessageBox("MiniRemote", "Dịch vụ MiniRemote chưa được cài đặt trên máy này.\n\nHãy chạy bộ cài đặt MiniRemote-Setup.exe để cài đặt.")
		return errors.New("service not installed")
	}
	if !running {
		if showYesNoBox(
			"MiniRemote — Dịch vụ đang dừng",
			"Dịch vụ nền MiniRemote đang dừng, nên máy khác chưa thể truy cập máy này.\n\nBạn có muốn khởi động lại MiniRemote ngay bây giờ không? (Sẽ hỏi quyền Administrator)",
		) {
			return StartServiceAndOpenUI()
		}
		return nil
	}
	token, err := fetchLocalUIToken(10 * time.Second)
	if err != nil {
		// The app still works for "Truy cập máy khác" without the management token.
		token = ""
	}
	return openAppWindow(tab, token)
}

// fetchLocalUIToken asks the running service (tray pipe) for the per-launch management token.
func fetchLocalUIToken(waitTimeout time.Duration) (string, error) {
	u, err := fetchLocalUIURL(waitTimeout)
	if err != nil {
		return "", err
	}
	parsed, err := neturl.Parse(u)
	if err != nil {
		return "", err
	}
	tok := parsed.Query().Get("token")
	if tok == "" {
		return "", errors.New("local UI URL has no token")
	}
	return tok, nil
}

func openAppWindow(tab, token string) error {
	frag := "tab=" + neturl.QueryEscape(tab)
	if token != "" {
		frag += "&mrhost=" + neturl.QueryEscape(token)
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/app/#%s", 48765, frag)
	edgePaths := []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	}
	for _, ep := range edgePaths {
		if _, err := os.Stat(ep); err == nil {
			return exec.Command(ep, "--app="+url, "--window-size=1100,780").Start()
		}
	}
	if p, err := exec.LookPath("msedge.exe"); err == nil {
		return exec.Command(p, "--app="+url, "--window-size=1100,780").Start()
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// fetchLocalUIURL asks the running MiniRemote Service for its local management URL.
// Waits up to waitTimeout for the service pipe to become ready.
func fetchLocalUIURL(waitTimeout time.Duration) (string, error) {
	if waitTimeout <= 0 {
		waitTimeout = 15 * time.Second
	}
	deadline := time.Now().Add(waitTimeout)
	var conn *ipc.PipeConn
	var err error
	for time.Now().Before(deadline) {
		conn, err = ipc.DialPipe(ipc.TrayPipeName, 1500*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(350 * time.Millisecond)
	}
	if err != nil {
		return "", fmt.Errorf("không kết nối được tới MiniRemote Service sau %v: %w", waitTimeout, err)
	}
	defer conn.Close()
	fc := ipc.NewFrameConn(conn)
	if err := fc.SendJSON(ipc.MsgTrayReq, ipc.TrayRequest{ID: 1, Cmd: "get_localui_url"}); err != nil {
		return "", err
	}
	for {
		mt, payload, err := fc.Recv()
		if err != nil {
			return "", err
		}
		if mt != ipc.MsgTrayResp {
			continue
		}
		var resp ipc.TrayResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			return "", err
		}
		if !resp.OK || resp.URL == "" {
			return "", errors.New("local UI chưa sẵn sàng")
		}
		return resp.URL, nil
	}
}

// OpenLocalUI opens the unified MiniRemote app on the "this computer" tab. With autoPair it
// immediately shows a pairing QR code (used right after Setup finishes).
func OpenLocalUI(waitTimeout time.Duration, autoPair bool) error {
	token, err := fetchLocalUIToken(waitTimeout)
	if err != nil {
		return err
	}
	tab := "host"
	if autoPair {
		tab = "host-pair"
	}
	return openAppWindow(tab, token)
}

// OpenEmbeddedController opens the unified MiniRemote app on the "Truy cập máy khác" tab.
func OpenEmbeddedController() error {
	return OpenApp("remote")
}
