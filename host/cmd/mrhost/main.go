package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"unsafe"
	"text/tabwriter"
	"time"

	"github.com/mdp/qrterminal/v3"
	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"miniremote/host/internal/agent"
	"miniremote/host/internal/capture"
	"miniremote/host/internal/clipboard"
	"miniremote/host/internal/config"
	"miniremote/host/internal/encode"
	"miniremote/host/internal/files"
	"miniremote/host/internal/identity"
	"miniremote/host/internal/lnaprobe"
	"miniremote/host/internal/localui"
	"miniremote/host/internal/netmap"
	"miniremote/host/internal/peer"
	"miniremote/host/internal/service"
	mrsig "miniremote/host/internal/signal"
	"miniremote/host/internal/tray"
	"miniremote/host/internal/updater"
	"miniremote/host/internal/webui"
	"miniremote/host/internal/winutil"
)

// appVersion is overridden at build time via -ldflags "-X main.appVersion=1.2.3".
var appVersion = "1.2.3"

func main() {
	service.SetAppVersion(appVersion)
	capture.EnablePerMonitorDPIAwareness()
	if len(os.Args) < 2 {
		hideOwnConsole()
		if err := service.HandleDoubleClick(); err != nil {
			os.Exit(1)
		}
		return
	}

	switch os.Args[1] {
	case "version":
		runVersion()
	case "diag":
		runDiag(os.Args[2:])
	case "run-console":
		runConsole(os.Args[2:])
	case "pair":
		runPair(os.Args[2:])
	case "service":
		runServiceCmd(os.Args[2:])
	case "agent":
		runAgentCmd(os.Args[2:])
	case "tray":
		runTrayCmd(os.Args[2:])
	case "install":
		runInstallCmd(os.Args[2:])
	case "uninstall":
		runUninstallCmd(os.Args[2:])
	case "update":
		runUpdateCmd(os.Args[2:])
	case "status":
		runStatusCmd(os.Args[2:])
	case "logs":
		runLogsCmd(os.Args[2:])
	case "selftest":
		runSelftestCmd(os.Args[2:])
	case "sendto":
		if err := service.RunSendTo(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "sendto error: %v\n", err)
			os.Exit(1)
		}
	case "open-ui":
		runOpenUICmd(os.Args[2:])
	case "open-app":
		tab := "host"
		if len(os.Args) > 2 {
			tab = os.Args[2]
		}
		hideOwnConsole()
		if err := service.OpenApp(tab); err != nil {
			os.Exit(1)
		}
	case "open-controller":
		if err := service.OpenEmbeddedController(); err != nil {
			fmt.Fprintf(os.Stderr, "open-controller error: %v\n", err)
			os.Exit(1)
		}
	case "debug-ice":
		runDebugICECmd(os.Args[2:])
	case "start-service":
		if err := service.StartServiceAndOpenUI(); err != nil {
			fmt.Fprintf(os.Stderr, "start-service error: %v\n", err)
			os.Exit(1)
		}
	case "wait-running":
		runWaitRunningCmd(os.Args[2:])
	case "release-keygen":
		runReleaseKeygenCmd(os.Args[2:])
	case "release-key-encrypt":
		runReleaseKeyEncryptCmd(os.Args[2:])
	case "sign-manifest":
		runSignManifestCmd(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

// hideOwnConsole detaches from a console window that Windows created just for this process
// (double-click / shortcut launch), so opening MiniRemote does not flash a black terminal.
// When started from an existing terminal (PowerShell/cmd), the console is shared and left alone.
func hideOwnConsole() {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	getList := k32.NewProc("GetConsoleProcessList")
	var pids [4]uint32
	n, _, _ := getList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if n == 1 { // we are the only process attached → the console exists only for us
		hwnd, _, _ := k32.NewProc("GetConsoleWindow").Call()
		if hwnd != 0 {
			syscall.NewLazyDLL("user32.dll").NewProc("ShowWindow").Call(hwnd, 0) // SW_HIDE
		}
		k32.NewProc("FreeConsole").Call()
	}
}

func printUsage() {
	fmt.Println("Usage: mrhost <install|uninstall|update|status|logs|debug-ice|selftest|service|agent|tray|pair|run-console|diag|version> [flags]")
}

func runDebugICECmd(args []string) {
	fs := flag.NewFlagSet("debug-ice", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	_ = fs.Parse(args)
	flagPath := peer.ICEDebugFlagPath(*dataDir)
	mode := "status"
	if fs.NArg() > 0 {
		mode = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	switch mode {
	case "on", "enable", "1", "true":
		if err := os.MkdirAll(*dataDir, 0700); err != nil {
			fmt.Fprintf(os.Stderr, "Không tạo được thư mục %s: %v\n", *dataDir, err)
			os.Exit(1)
		}
		if err := os.WriteFile(flagPath, []byte("on\n"), 0600); err != nil {
			fmt.Fprintf(os.Stderr, "Không bật được debug-ice (%s): %v\n", flagPath, err)
			os.Exit(1)
		}
		fmt.Println("Đã BẬT log chẩn đoán ICE chi tiết (có hiệu lực ngay trong ≤ 2 giây, không cần khởi động lại dịch vụ).")
	case "off", "disable", "0", "false":
		if err := os.Remove(flagPath); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Không tắt được debug-ice (%s): %v\n", flagPath, err)
			os.Exit(1)
		}
		fmt.Println("Đã TẮT log chẩn đoán ICE chi tiết (có hiệu lực ngay trong ≤ 2 giây).")
	case "status":
		if _, err := os.Stat(flagPath); err == nil {
			fmt.Println("debug-ice: ĐANG BẬT")
		} else {
			fmt.Println("debug-ice: ĐANG TẮT")
		}
	default:
		fmt.Fprintln(os.Stderr, "Cách dùng: mrhost.exe debug-ice <on|off|status>")
		os.Exit(1)
	}
}

func runSelftestCmd(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: mrhost selftest <files|clipboard>")
		os.Exit(1)
	}
	if args[0] == "clipboard" {
		fmt.Println("Cảnh báo: selftest clipboard sẽ tạm ghi chuỗi thử rồi khôi phục lại toàn bộ định dạng clipboard hiện có.")
	}
	if err := service.RunSelftest(args[0]); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func runServiceCmd(args []string) {
	fs := flag.NewFlagSet("service", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	_ = fs.Parse(args)
	if err := service.RunEntrypoint(*dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "service error: %v\n", err)
		os.Exit(1)
	}
}

func runAgentCmd(args []string) {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	sessionID := fs.Uint("session", uint(winutil.ActiveConsoleSessionID()), "Windows WTS session ID")
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	_ = fs.Parse(args)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := agent.Run(ctx, uint32(*sessionID), *dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "agent error: %v\n", err)
		os.Exit(1)
	}
}

func runTrayCmd(args []string) {
	fs := flag.NewFlagSet("tray", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	_ = fs.Parse(args)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := tray.RunTrayClient(ctx, *dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "tray error: %v\n", err)
		os.Exit(1)
	}
}

func runInstallCmd(args []string) {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	dryRun := fs.Bool("dry-run", false, "print install steps without modifying the system")
	fromSetup := fs.Bool("from-setup", false, "invoked by Inno Setup installer")
	upgrade := fs.Bool("upgrade", false, "upgrade existing installation while preserving data")
	hostName := fs.String("name", "", "friendly computer name shown on phone")
	noSleep := fs.Bool("no-sleep-on-ac", false, "prevent Windows from sleeping while plugged into AC power")
	autoUpdate := fs.Bool("autoupdate", false, "enable signed auto-updates")
	noAutoUpdate := fs.Bool("no-autoupdate", false, "disable auto-updates")
	_ = fs.Parse(args)

	setAuto := *autoUpdate || *noAutoUpdate
	autoVal := *autoUpdate && !*noAutoUpdate
	if *fromSetup && !setAuto && !*upgrade {
		setAuto = true
		autoVal = true
	}

	opts := service.InstallOptions{
		DataDir:       *dataDir,
		DryRun:        *dryRun,
		FromSetup:     *fromSetup,
		Upgrade:       *upgrade,
		HostName:      *hostName,
		NoSleepOnAC:   *noSleep,
		SetNoSleep:    *noSleep || *fromSetup,
		AutoUpdate:    autoVal,
		SetAutoUpdate: setAuto,
	}
	if err := service.Install(opts); err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi cài đặt: %v\n", err)
		os.Exit(1)
	}
}

func runOpenUICmd(args []string) {
	fs := flag.NewFlagSet("open-ui", flag.ExitOnError)
	waitSec := fs.Int("wait", 15, "seconds to wait for MiniRemote Service tray pipe")
	pair := fs.Bool("pair", false, "automatically display QR pairing code")
	_ = fs.Parse(args)
	if err := service.OpenLocalUI(time.Duration(*waitSec)*time.Second, *pair); err != nil {
		fmt.Fprintf(os.Stderr, "open-ui error: %v\n", err)
		os.Exit(1)
	}
}

func runWaitRunningCmd(args []string) {
	fs := flag.NewFlagSet("wait-running", flag.ExitOnError)
	timeoutSec := fs.Int("timeout", 20, "seconds to wait for MiniRemote Service to reach Running")
	_ = fs.Parse(args)
	if err := service.WaitServiceRunning(time.Duration(*timeoutSec) * time.Second); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func runReleaseKeygenCmd(args []string) {
	fs := flag.NewFlagSet("release-keygen", flag.ExitOnError)
	privOut := fs.String("priv-out", "", "path to write Ed25519 private key (refuses to overwrite)")
	pubOut := fs.String("pub-out", "", "path to write Ed25519 public key")
	_ = fs.Parse(args)
	if *privOut == "" {
		fmt.Fprintln(os.Stderr, "missing --priv-out")
		os.Exit(1)
	}
	if _, err := os.Stat(*privOut); err == nil {
		fmt.Fprintf(os.Stderr, "refusing to overwrite existing secret key at %s\n", *privOut)
		os.Exit(1)
	}
	pub, priv, err := updater.GenerateKeypair()
	if err != nil {
		fmt.Fprintf(os.Stderr, "keygen failed: %v\n", err)
		os.Exit(1)
	}
	var privContent []byte
	if pass := os.Getenv("MR_RELEASE_PASSPHRASE"); pass != "" {
		privContent, err = updater.EncryptReleaseKey(priv, pass)
		if err != nil {
			fmt.Fprintf(os.Stderr, "encrypt private key failed: %v\n", err)
			os.Exit(1)
		}
	} else {
		privContent = []byte(priv + "\n")
	}
	if err := os.WriteFile(*privOut, privContent, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write private key: %v\n", err)
		os.Exit(1)
	}
	if *pubOut != "" {
		header := "# MiniRemote Ed25519 release public key (base64, 32 bytes).\n# Generated by tools/new-release-key.ps1. Safe to commit.\n"
		if err := os.WriteFile(*pubOut, []byte(header+pub+"\n"), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write public key: %v\n", err)
			os.Exit(1)
		}
	}
	fmt.Println(pub)
}

func runReleaseKeyEncryptCmd(args []string) {
	fs := flag.NewFlagSet("release-key-encrypt", flag.ExitOnError)
	keyPath := fs.String("key", "", "path to existing plaintext Ed25519 release private key")
	_ = fs.Parse(args)
	if *keyPath == "" {
		fmt.Fprintln(os.Stderr, "usage: mrhost release-key-encrypt --key <path>")
		os.Exit(1)
	}
	pass := os.Getenv("MR_RELEASE_PASSPHRASE")
	if len(pass) < 8 {
		fmt.Fprintln(os.Stderr, "MR_RELEASE_PASSPHRASE must be at least 8 characters")
		os.Exit(1)
	}
	raw, err := os.ReadFile(*keyPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read key: %v\n", err)
		os.Exit(1)
	}
	if updater.IsEncryptedReleaseKey(raw) {
		fmt.Fprintln(os.Stderr, "key is already encrypted")
		os.Exit(1)
	}
	enc, err := updater.EncryptReleaseKey(string(raw), pass)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encrypt key: %v\n", err)
		os.Exit(1)
	}
	tmp := *keyPath + ".enc.tmp"
	if err := os.WriteFile(tmp, enc, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write encrypted key: %v\n", err)
		os.Exit(1)
	}
	if err := os.Rename(tmp, *keyPath); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintf(os.Stderr, "replace key file: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Encrypted release key in-place (scrypt + AES-256-GCM): %s\n", *keyPath)
}

func runSignManifestCmd(args []string) {
	fs := flag.NewFlagSet("sign-manifest", flag.ExitOnError)
	manifestPath := fs.String("manifest", "", "path to manifest.json")
	keyPath := fs.String("key", "", "path to Ed25519 release private key")
	sigOut := fs.String("out", "", "path to write manifest.sig")
	_ = fs.Parse(args)
	if *manifestPath == "" || *keyPath == "" || *sigOut == "" {
		fmt.Fprintln(os.Stderr, "usage: mrhost sign-manifest --manifest <manifest.json> --key <release-key> --out <manifest.sig>")
		os.Exit(1)
	}
	raw, err := os.ReadFile(*manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read manifest: %v\n", err)
		os.Exit(1)
	}
	privRaw, err := os.ReadFile(*keyPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read private key: %v\n", err)
		os.Exit(1)
	}
	privB64, err := updater.DecryptReleaseKey(privRaw, os.Getenv("MR_RELEASE_PASSPHRASE"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "decrypt private key: %v\n", err)
		os.Exit(1)
	}
	sig, err := updater.SignManifest(raw, privB64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sign manifest: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*sigOut, []byte(sig+"\n"), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write signature: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Signed %s -> %s\n", *manifestPath, *sigOut)
}

func runUninstallCmd(args []string) {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	purge := fs.Bool("purge", false, "also delete all config, keys, and trusted devices in %ProgramData%\\MiniRemote")
	dryRun := fs.Bool("dry-run", false, "print uninstall steps without modifying the system")
	_ = fs.Parse(args)
	if err := service.Uninstall(service.UninstallOptions{DataDir: *dataDir, Purge: *purge, DryRun: *dryRun}); err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi gỡ cài đặt: %v\n", err)
		os.Exit(1)
	}
}

func runUpdateCmd(args []string) {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	pause := fs.Bool("pause", false, "wait for Enter before closing (used when auto-elevated)")
	_ = fs.Parse(args)
	if err := service.Update(*dataDir, *pause); err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi cập nhật: %v\n", err)
		os.Exit(1)
	}
}

func runStatusCmd(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	_ = fs.Parse(args)
	if err := service.PrintStatus(*dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi status: %v\n", err)
		os.Exit(1)
	}
}

func runLogsCmd(args []string) {
	fs := flag.NewFlagSet("logs", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	lines := fs.Int("lines", 100, "number of trailing log lines to show")
	_ = fs.Parse(args)
	if err := service.PrintLogs(*dataDir, *lines); err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi đọc log: %v\n", err)
		os.Exit(1)
	}
}

func runVersion() {
	fmt.Printf("mrhost %s\n", appVersion)
	if dll, err := encode.FindOpenH264DLL(); err == nil {
		if ver, err := encode.QueryOpenH264Version(dll); err == nil {
			fmt.Printf("openh264 %s (%s)\n", ver.String(), ver.DLLPath)
		} else {
			fmt.Printf("openh264 error: %v\n", err)
		}
	} else {
		fmt.Printf("openh264: %v\n", err)
	}
}

func runDiag(args []string) {
	fs := flag.NewFlagSet("diag", flag.ExitOnError)
	checkSignal := fs.Bool("signal", false, "probe Nostr relays (kind 25050) and MQTT brokers live")
	checkRTC := fs.Bool("rtc", false, "probe STUN (IPv4/IPv6 + NAT type), TURN Allocate (UDP/TCP/TLS), and TURN usage")
	checkSecurity := fs.Bool("security", false, "print Host security summary (trusted devices, stale >90d, updater keys, binary integrity)")
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "config & state directory")
	nostrCSV := fs.String("nostr-relays", "", "comma-separated Nostr relay URLs (overrides defaults)")
	mqttCSV := fs.String("mqtt-brokers", "", "comma-separated MQTT WSS broker URLs (overrides defaults)")
	_ = fs.Parse(args)

	if *checkSecurity {
		runSecurityDiag(*dataDir)
		return
	}

	fmt.Printf("mrhost %s diagnostics\n", appVersion)
	hw := encode.DetectHardware()
	fmt.Printf("CPU      : %s (%d logical cores)\n", hw.CPUName, hw.CPUCores)
	if len(hw.GPUs) > 0 {
		fmt.Printf("GPU      : %s\n", strings.Join(hw.GPUs, " | "))
	}
	if len(hw.MFH264HWEncs) > 0 {
		fmt.Printf("MF HW Enc: %s\n", strings.Join(hw.MFH264HWEncs, " | "))
	} else {
		fmt.Printf("MF HW Enc: (none detected)\n")
	}

	dll, err := encode.FindOpenH264DLL()
	if err != nil {
		fmt.Fprintf(os.Stderr, "openh264: FAIL (%v)\n", err)
		os.Exit(1)
	}
	ver, err := encode.QueryOpenH264Version(dll)
	if err != nil {
		fmt.Fprintf(os.Stderr, "openh264: FAIL (%v)\n", err)
		os.Exit(1)
	}
	fmt.Printf("openh264: OK (version %s, path %s)\n", ver.String(), ver.DLLPath)

	if *checkSignal {
		nostrList := mrsig.DefaultNostrRelays
		if *nostrCSV != "" {
			nostrList = splitCSV(*nostrCSV)
		}
		mqttList := mrsig.DefaultMQTTBrokers
		if *mqttCSV != "" {
			mqttList = splitCSV(*mqttCSV)
		}

		fmt.Printf("\nProbing %d Nostr relays (ephemeral kind %d) and %d MQTT brokers...\n\n",
			len(nostrList), mrsig.NostrEphemeralKind, len(mqttList))

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		results := mrsig.RunSignalDiag(ctx, nostrList, mqttList)
		cancel()

		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "TYPE\tURL\tWRITE\tECHO\tRTT(ms)\tERROR")
		fmt.Fprintln(tw, "----\t---\t-----\t----\t-------\t-----")
		okCount := 0
		for _, r := range results {
			writeStr, echoStr, rttStr := "NO", "NO", "-"
			if r.WriteAccepted {
				writeStr = "OK"
			}
			if r.RoundTripOK {
				echoStr = "OK"
				rttStr = fmt.Sprintf("%d", r.LatencyMS)
				okCount++
			}
			errStr := r.Error
			if errStr == "" {
				errStr = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Kind, r.URL, writeStr, echoStr, rttStr, errStr)
		}
		_ = tw.Flush()
		fmt.Printf("\nSummary: %d/%d endpoints passed full write+echo round-trip.\n", okCount, len(results))
	}

	if *checkRTC {
		runRTCDiag(*dataDir)
	}
}

func runRTCDiag(dataDir string) {
	cfg, err := config.LoadConfig(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "\nconfig error (%s): %v\n", config.ConfigPath(dataDir), err)
		cfg = config.DefaultConfig()
	}

	fmt.Printf("\n=== STUN & NAT Diagnostics ===\n")
	fmt.Printf("Data directory : %s\n", dataDir)
	lanIPs := netmap.LocalLANIPv4s(cfg.Network.IgnoreInterfaces)
	if len(lanIPs) > 0 {
		fmt.Printf("Host LAN IPv4  : %s\n", strings.Join(lanIPs, ", "))
	} else {
		fmt.Printf("Host LAN IPv4  : (không tìm thấy)\n")
	}
	if gw := netmap.DefaultGatewayIP(); gw != "" {
		fmt.Printf("Default Gateway: %s\n", gw)
	} else {
		fmt.Printf("Default Gateway: (không tìm thấy)\n")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	nat := netmap.ProbeSTUN(ctx, cfg.Network.STUNServers)
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NET\tSTUN SERVER\tPUBLIC ADDR\tRTT(ms)\tERROR")
	fmt.Fprintln(tw, "---\t-----------\t-----------\t-------\t-----")
	for _, r := range append(nat.IPv4Results, nat.IPv6Results...) {
		addr, rtt, errStr := "-", "-", "-"
		if r.Error == "" {
			addr = fmt.Sprintf("%s:%d", r.PublicIP, r.PublicPort)
			rtt = fmt.Sprintf("%d", r.LatencyMS)
		} else {
			errStr = r.Error
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Network, r.Server, addr, rtt, errStr)
	}
	_ = tw.Flush()
	anySTUNOK := false
	for _, r := range append(nat.IPv4Results, nat.IPv6Results...) {
		if r.Error == "" && r.PublicIP != "" {
			anySTUNOK = true
			break
		}
	}
	if !anySTUNOK {
		fmt.Printf("UDP ra Internet   : BỊ CHẶN (không máy chủ STUN nào phản hồi — tường lửa mạng có thể chặn UDP)\n")
	} else {
		fmt.Printf("UDP ra Internet   : OK\n")
	}
	fmt.Printf("IPv4 NAT Estimate : %s\n", nat.IPv4NATType)
	fmt.Printf("IPv6 Status       : %s\n", nat.IPv6Status)

	fmt.Printf("\n=== UPnP / NAT-PMP / PCP ===\n")
	icePort, _ := config.EnsureICEPort(dataDir, cfg)
	if icePort == 0 {
		icePort = 45678
	}
	nmLogger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelError}))
	var diagUDP net.PacketConn
	var stunVerify netmap.STUNProbeFunc
	diagPort := icePort
	if c, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", diagPort)); err == nil {
		diagUDP = c
	} else if c2, err2 := net.ListenPacket("udp4", ":0"); err2 == nil {
		diagUDP = c2
		if ua, ok := c2.LocalAddr().(*net.UDPAddr); ok {
			diagPort = ua.Port
		}
		fmt.Printf("Note    : UDP port %d đang bận (mrhost đang chạy?), test tạm trên cổng %d\n", icePort, diagPort)
	}
	if diagUDP != nil {
		defer diagUDP.Close()
		stunVerify = netmap.MakeSTUNVerifier(diagUDP, cfg.Network.STUNServers)
	}
	mapping := netmap.MapUDP(ctx, diagPort, stunVerify, nmLogger)
	var inRes netmap.InboundFilterResult
	if mapping.Res.OK {
		fmt.Printf("Status  : OK (%s)\n", mapping.Res.Note)
		fmt.Printf("Method  : %s\n", mapping.Res.Method)
		fmt.Printf("Mapped  : %s:%d -> local UDP %d\n", mapping.Res.ExternalIP, mapping.Res.ExternalPort, mapping.Res.InternalPort)
		if diagUDP != nil {
			inRes = netmap.ProbeInboundFiltering(ctx, diagUDP)
			fmt.Printf("Inbound : %s\n", inRes.StatusText)
			if inRes.Server != "" {
				fmt.Printf("Filter  : %s (via %s)\n", inRes.FilteringType, inRes.Server)
			}
		}
		mapping.Close()
	} else {
		fmt.Printf("Status  : Không khả dụng (%s)\n", mapping.Res.Note)
		fmt.Printf("Method  : %s (UDP port %d, router raw IP=%q)\n", mapping.Res.Method, icePort, mapping.Res.RawRouterIP)
		if diagUDP != nil {
			inRes = netmap.ProbeInboundFiltering(ctx, diagUDP)
			fmt.Printf("Inbound : %s\n", inRes.StatusText)
			if inRes.Server != "" {
				fmt.Printf("Filter  : %s (via %s)\n", inRes.FilteringType, inRes.Server)
			}
		}
	}

	hasIPv6 := strings.HasPrefix(nat.IPv6Status, "Available")
	switch {
	case !anySTUNOK:
		fmt.Printf("Kết luận: UDP ra Internet BỊ CHẶN — MiniRemote cần UDP để kết nối trực tiếp.\n")
	case inRes.InboundOpen:
		fmt.Printf("Kết luận: IPv4 chiều vào mở (1 lớp NAT) – có thể kết nối trực tiếp từ 4G/5G và mạng ngoài.\n")
	case hasIPv6:
		fmt.Printf("Kết luận: IPv4: 2 lớp NAT / chiều vào bị chặn. Kết nối từ ngoài cần IPv6 ở cả hai phía (Host đã có IPv6 global).\n")
	default:
		fmt.Printf("Kết luận: IPv4: 2 lớp NAT / chiều vào bị chặn và không có IPv6 – kết nối P2P từ ngoài có thể thất bại.\n")
	}
	fmt.Printf("\n=== Fixed ICE UDPMux (UDP %d) ===\n", icePort)
	liveReported := false
	httpClient := &http.Client{Timeout: 500 * time.Millisecond}
	if resp, hErr := httpClient.Get(fmt.Sprintf("http://127.0.0.1:%d/app/api/self-host", webui.DefaultControllerPort)); hErr == nil {
		var body struct {
			UDPMux *peer.UDPMuxStatus `json:"udpMux"`
		}
		if dErr := json.NewDecoder(resp.Body).Decode(&body); dErr == nil && body.UDPMux != nil {
			liveReported = true
			if body.UDPMux.Active {
				fmt.Printf("Service : OK (cổng cố định UDP %d, IPv4=%d, IPv6=%d)\n",
					body.UDPMux.Port, body.UDPMux.IPv4Sockets, body.UDPMux.IPv6Sockets)
				if len(body.UDPMux.PartialBindErrors) > 0 {
					fmt.Printf("Cảnh báo: %s\n", strings.Join(body.UDPMux.PartialBindErrors, "; "))
				}
			} else {
				fmt.Printf("Service : THẤT BẠI trên cổng %d — %s (Host đang rơi về cổng ngẫu nhiên)\n",
					body.UDPMux.Port, body.UDPMux.Error)
			}
		}
		_ = resp.Body.Close()
	}
	if !liveReported {
		if dm, dmErr := peer.NewDualStackUDPMux(icePort, cfg, nil, nil); dmErr != nil {
			fmt.Printf("UDPMux  : THẤT BẠI trên cổng %d — %v (Host sẽ rơi về cổng ngẫu nhiên)\n", icePort, dmErr)
		} else {
			fmt.Printf("UDPMux  : OK (cổng cố định UDP %d, IPv4=%d, IPv6=%d)\n",
				dm.Port, len(dm.IPv4Conns), len(dm.IPv6Conns))
			if len(dm.PartialBindErrors) > 0 {
				fmt.Printf("Cảnh báo: %s\n", strings.Join(dm.PartialBindErrors, "; "))
			}
			_ = dm.Close()
		}
	}

	service.PrintFirewallDiag()
}

func runConsole(args []string) {
	fs := flag.NewFlagSet("run-console", flag.ExitOnError)
	signalOnly := fs.Bool("signal-only", false, "run Phase 1 signaling ping-pong only (no WebRTC)")
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "directory for persistent identity, trusted peers, config, usage")
	hostName := fs.String("name", "", "display name override")
	disableCSV := fs.String("disable-relay", "", "comma-separated relay/broker URLs to exclude")
	noNostr := fs.Bool("no-nostr", false, "disable all Nostr relays")
	noMQTT := fs.Bool("no-mqtt", false, "disable all MQTT brokers")
	noTray := fs.Bool("no-tray", false, "disable Windows system tray icon")
	e2eIsolated := fs.Bool("e2e-isolated", false, "use per-process mutex for isolated E2E test runs")
	ctrlPort := fs.Int("controller-port", 0, "optional loopback port to serve embedded Controller (/app/)")
	verbose := fs.Bool("verbose", false, "enable debug logging")
	_ = fs.Parse(args)

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	// Ensure run-console and Windows Service never run concurrently (unless --e2e-isolated).
	if !*e2eIsolated {
		mutexH, mErr := winutil.AcquireHostMutex()
		if mErr != nil {
			fmt.Fprintln(os.Stderr, "Lỗi: MiniRemote Host (Windows Service hoặc một cửa sổ run-console khác) đang chạy.")
			fmt.Fprintln(os.Stderr, "Hãy dừng service trước (PowerShell Admin: Stop-Service MiniRemote) hoặc dùng `mrhost.exe status` để kiểm tra.")
			os.Exit(1)
		}
		defer winutil.ReleaseMutex(mutexH)
	}

	if err := config.EnsureDataDir(*dataDir); err != nil {
		logger.Error("cannot access data directory", "dir", *dataDir, "err", err)
		os.Exit(1)
	}

	cfg, err := config.LoadConfig(*dataDir)
	if err != nil {
		logger.Error("failed to load config.json", "err", err)
		os.Exit(1)
	}
	if *hostName != "" {
		cfg.HostName = *hostName
	}

	id, created, err := config.LoadOrCreateIdentity(*dataDir)
	if err != nil {
		logger.Error("failed to load/create identity", "err", err)
		os.Exit(1)
	}
	trustedStore, err := config.LoadTrustedStore(*dataDir)
	if err != nil {
		logger.Error("failed to load trusted store", "err", err)
		os.Exit(1)
	}

	pairToken, err := identity.RandomToken16()
	if err != nil {
		logger.Error("failed to generate pair token", "err", err)
		os.Exit(1)
	}
	pairExp := time.Now().Add(10 * time.Minute).Unix()
	if err := config.WritePairToken(*dataDir, pairToken, pairExp); err != nil {
		logger.Warn("failed to persist pair token", "err", err)
	}
	pairCode, err := identity.EncodePairingCode(identity.PairingCode{
		V:           1,
		Name:        cfg.HostName,
		HostSignPub: id.SignPubB64(),
		HostBoxPub:  id.BoxPubB64(),
		PairToken:   pairToken,
		Exp:         pairExp,
	})
	if err != nil {
		logger.Error("failed to encode pairing code", "err", err)
		os.Exit(1)
	}

	disabled := map[string]bool{}
	for _, u := range splitCSV(*disableCSV) {
		disabled[u] = true
	}

	baseNostr := mrsig.DefaultNostrRelays
	if len(cfg.Signal.NostrRelays) > 0 {
		baseNostr = cfg.Signal.NostrRelays
	}
	baseMQTT := mrsig.DefaultMQTTBrokers
	if len(cfg.Signal.MQTTBrokers) > 0 {
		baseMQTT = cfg.Signal.MQTTBrokers
	}

	var nostrRelays []string
	if !*noNostr {
		for _, u := range baseNostr {
			if !disabled[u] {
				nostrRelays = append(nostrRelays, u)
			}
		}
	}
	var mqttBrokers []string
	if !*noMQTT {
		for _, u := range baseMQTT {
			if !disabled[u] {
				mqttBrokers = append(mqttBrokers, u)
			}
		}
	}

	modeLabel := "P2P Direct (Signaling + WebRTC)"
	if *signalOnly {
		modeLabel = "Phase 1 (--signal-only)"
	}

	var (
		cfgMu      sync.RWMutex
		pairMu     sync.Mutex
		sessMu     sync.Mutex
		sessions   = map[string]*peer.Session{}
		activeMeta = map[string]struct {
			peerPub   string
			device    string
			connType  string
			startedAt time.Time
		}{}
	)

	getHostName := func() string {
		cfgMu.RLock()
		defer cfgMu.RUnlock()
		return cfg.HostName
	}

	mintPairCode := func(invitedBy string) (string, int64, error) {
		tok, err := identity.RandomToken16()
		if err != nil {
			return "", 0, err
		}
		exp := time.Now().Add(10 * time.Minute).Unix()
		if err := config.WritePairTokenWithActor(*dataDir, tok, exp, invitedBy); err != nil {
			return "", 0, err
		}
		code, err := identity.EncodePairingCode(identity.PairingCode{
			V:           1,
			Name:        getHostName(),
			HostSignPub: id.SignPubB64(),
			HostBoxPub:  id.BoxPubB64(),
			PairToken:   tok,
			Exp:         exp,
		})
		return code, exp, err
	}

	activeDeviceName := func() string {
		sessMu.Lock()
		defer sessMu.Unlock()
		for _, m := range activeMeta {
			if m.device != "" {
				return m.device
			}
		}
		return ""
	}

	disconnectAll := func() {
		sessMu.Lock()
		list := make([]*peer.Session, 0, len(sessions))
		for _, s := range sessions {
			list = append(list, s)
		}
		sessMu.Unlock()
		for _, s := range list {
			s.Close()
		}
	}

	revokeAndDisconnect := func(targetPub string) error {
		trustedStore.Revoke(targetPub)
		sessMu.Lock()
		var toClose []*peer.Session
		for _, s := range sessions {
			if s.PeerPub == targetPub {
				toClose = append(toClose, s)
			}
		}
		sessMu.Unlock()
		for _, s := range toClose {
			s.Close()
		}
		logger.Info("revoked trusted device", "peer", targetPub, "closedSessions", len(toClose))
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		udpMuxStatMu sync.RWMutex
		udpMuxStat   *peer.UDPMuxStatus
	)

	// B5: Start Local Management UI (127.0.0.1 random port + bearer token)
	uiSrv, err := localui.Start(localui.Backend{
		HostName:      getHostName,
		HostID:        func() string { return id.HostID() },
		UDPMuxStatus: func() any {
			udpMuxStatMu.RLock()
			defer udpMuxStatMu.RUnlock()
			if udpMuxStat == nil {
				return nil
			}
			return *udpMuxStat
		},
		ActiveDevice:  activeDeviceName,
		ListPeers:     func() []config.TrustedPeer { return trustedStore.List() },
		RecentLogs:    func() []string { return config.ReadRecentSessionLogs(*dataDir, 40) },
		CreatePair:    func() (string, int64, error) { return mintPairCode("") },
		RevokePeer:    revokeAndDisconnect,
		RenamePeer: func(signPub, newName string) error {
			trustedStore.Rename(signPub, newName)
			return nil
		},
		DisconnectNow: disconnectAll,
		RenameHost: func(newName string) error {
			cfgMu.Lock()
			cfg.HostName = newName
			cfgMu.Unlock()
			return config.SaveHostName(*dataDir, newName)
		},
	})
	if err != nil {
		logger.Warn("localui failed to start", "err", err)
	} else {
		defer uiSrv.Close()
	}

	// B4: Start Windows System Tray Icon
	var trayIcon *tray.Tray
	if !*noTray {
		trayIcon = tray.Start(tray.Callbacks{
			LocalUIURL: func() string {
				if uiSrv != nil {
					return uiSrv.URL()
				}
				return ""
			},
			DownloadsDir: func() string {
				d := files.DefaultDownloadDir()
				_ = os.MkdirAll(d, 0o755)
				return d
			},
			LogsDir:      func() string { return config.LogsDir(*dataDir) },
			ActiveDevice: activeDeviceName,
			OnDisconnect: disconnectAll,
			OnQuit:       stop,
		})
		defer trayIcon.Close()
	}

	// Session-only Windows clipboard watcher: NEVER listens or opens clipboard when idle.
	var clipMu sync.Mutex
	var clipWatcher *clipboard.Watcher
	ensureClipWatcher := func() *clipboard.Watcher {
		clipMu.Lock()
		defer clipMu.Unlock()
		if clipWatcher == nil {
			clipWatcher = clipboard.StartWatcher(func(text string) {
				sessMu.Lock()
				list := make([]*peer.Session, 0, len(sessions))
				for _, s := range sessions {
					list = append(list, s)
				}
				sessMu.Unlock()
				for _, s := range list {
					s.SendClipboard(text)
				}
			})
		}
		return clipWatcher
	}
	stopClipWatcher := func() {
		clipMu.Lock()
		w := clipWatcher
		clipWatcher = nil
		clipMu.Unlock()
		if w != nil {
			w.Close()
		}
	}
	defer stopClipWatcher()

	fmt.Println("============================================================")
	fmt.Printf("MiniRemote Host — %s\n", modeLabel)
	fmt.Printf("Data Dir  : %s (identity %s, DPAPI)\n", *dataDir, map[bool]string{true: "NEW", false: "loaded"}[created])
	fmt.Printf("Host Name : %s\n", getHostName())
	fmt.Printf("Host ID   : %s\n", id.HostID())
	fmt.Printf("Topic     : %s\n", id.Topic())
	fmt.Printf("Paired    : %d trusted controller(s)\n", len(trustedStore.List()))
	if uiSrv != nil {
		fmt.Printf("Local UI  : %s\n", uiSrv.URL())
	}
	fmt.Printf("Pair Exp  : %s (10m, for new devices)\n", time.Unix(pairExp, 0).Format(time.RFC3339))
	fmt.Println("------------------------------------------------------------")
	fmt.Printf("Pairing Code (only needed for NEW devices):\n%s\n", pairCode)
	fmt.Println("------------------------------------------------------------")
	qrterminal.GenerateHalfBlock(pairCode, qrterminal.L, os.Stdout)
	fmt.Println("============================================================")

	icePort, err := config.EnsureICEPort(*dataDir, cfg)
	if err != nil {
		logger.Warn("could not persist icePort; using ephemeral", "err", err)
	}

	var (
		dualMux        *peer.DualStackUDPMux
		udpMux         ice.UDPMux
		portMapping    *netmap.Mapping
		mappedPublicIP string
		muxStatus      = peer.UDPMuxStatus{Port: icePort}
	)
	if !*signalOnly && icePort > 0 {
		var probeErr error
		if probeConn, lErr := net.ListenPacket("udp4", fmt.Sprintf(":%d", icePort)); lErr == nil {
			stunVerify := netmap.MakeSTUNVerifier(probeConn, cfg.Network.STUNServers)
			portMapping = netmap.MapUDP(ctx, icePort, stunVerify, logger)
			_ = probeConn.Close()
			if portMapping.Res.OK {
				mappedPublicIP = portMapping.Res.ExternalIP
				portMapping.StartRenew(ctx)
				logger.Info("UPnP/NAT-PMP mapped for ICE UDPMux", "localPort", icePort)
			}
		} else {
			probeErr = lErr
			logger.Warn("UPnP probe socket bind failed on ICE port", "port", icePort, "err", lErr)
		}
		if dm, dmErr := peer.NewDualStackUDPMux(icePort, cfg, nil, logger); dmErr == nil {
			dualMux = dm
			udpMux = dm.Mux
			muxStatus.Active = true
			muxStatus.IPv4Sockets = len(dm.IPv4Conns)
			muxStatus.IPv6Sockets = len(dm.IPv6Conns)
			muxStatus.PartialBindErrors = dm.PartialBindErrors
		} else {
			if probeErr != nil {
				muxStatus.Error = fmt.Sprintf("%v (probe: %v)", dmErr, probeErr)
			} else {
				muxStatus.Error = dmErr.Error()
			}
			logger.Warn("failed to bind dual-stack ICE UDPMux; falling back to ephemeral ports", "port", icePort, "err", muxStatus.Error)
		}
	} else if !*signalOnly {
		muxStatus.Error = fmt.Sprintf("invalid icePort=%d", icePort)
	}
	udpMuxStatMu.Lock()
	muxStatusCopy := muxStatus
	udpMuxStat = &muxStatusCopy
	udpMuxStatMu.Unlock()
	defer func() {
		if portMapping != nil {
			portMapping.Close()
		}
		if dualMux != nil {
			_ = dualMux.Close()
		}
	}()

	var allowedIPs map[string]bool
	if dualMux != nil {
		allowedIPs = dualMux.AllowedIPMap
		if !*e2eIsolated {
			if stIP, stPort := dualMux.DiscoverPublicIPv4(ctx, cfg.Network.STUNServers); stIP != "" && stPort == icePort {
				mappedPublicIP = stIP
			}
		}
	}

	var lnaProbeURLs []string
	if !*signalOnly {
		lnaPort := cfg.EffectiveLNAProbePort()
		if ps, pErr := lnaprobe.Start(lnaprobe.Options{
			Port:            lnaPort,
			IgnoreInterface: cfg.ShouldIgnoreInterface,
			TempIPv6:        peer.TempIPv6Set(),
			Logger:          logger,
		}); pErr != nil {
			logger.Warn("LAN lna-probe server failed to start", "port", lnaPort, "err", pErr)
		} else {
			defer ps.Close()
			lnaProbeURLs = ps.URLs()
			logger.Info("LAN lna-probe server listening", "port", ps.Port(), "endpoints", len(lnaProbeURLs))
		}
	}

	rtcAPI := peer.NewAPIWithConfig(peer.APIOptions{
		Config:             cfg,
		UDPMux:             udpMux,
		MappedPublicIP:     mappedPublicIP,
		MappedExternalPort: icePort,
		LocalFixedPort:     icePort,
		AllowedIPs:         allowedIPs,
		RegisterH264:       true,
		Logger:             logger,
	})
	hostTopic := id.Topic()

	verifier := mrsig.NewVerifier(id, trustedStore.Lookup)
	invalidLimiter := mrsig.NewInvalidRateLimiter(30)

	var mux *mrsig.Multiplexer

	sendEncrypted := func(peerSignPub string, peerBox [32]byte, payload any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			return
		}
		env, err := mrsig.SealEnvelope(id, peerSignPub, peerBox, raw, nil)
		if err != nil {
			logger.Warn("seal envelope failed", "err", err)
			return
		}
		ctrlTopic := identity.TopicFromPubB64(peerSignPub)
		mqttReply := mrsig.MQTTTopicControllerIn(hostTopic, ctrlTopic)
		if _, err := mux.Publish(ctx, ctrlTopic, mqttReply, env); err != nil {
			logger.Warn("publish reply failed", "err", err)
		}
	}

	buildSTUNList := func() []map[string]any {
		out := make([]map[string]any, 0, len(cfg.Network.STUNServers))
		for _, u := range cfg.Network.STUNServers {
			out = append(out, map[string]any{"urls": []string{u}})
		}
		return out
	}

	mux = mrsig.NewMultiplexer(mrsig.MuxConfig{
		NostrRelays:   nostrRelays,
		MQTTBrokers:   mqttBrokers,
		NostrSec:      id.NostrSec,
		NostrSubTopic: hostTopic,
		MQTTSubTopics: []string{mrsig.MQTTTopicHostIn(hostTopic)},
		Logger:        logger,
		OnStatusChange: func(st mrsig.EndpointStatus) {
			if st.LastError != "" {
				logger.Info("transport status", "kind", st.Kind, "url", st.URL, "state", st.State, "err", st.LastError)
			} else {
				logger.Info("transport status", "kind", st.Kind, "url", st.URL, "state", st.State)
			}
		},
		OnMessage: func(d mrsig.Delivery) {
			plain, isTrusted, err := verifier.Open(d.Envelope)
			if err != nil {
				// B1: strict silence + rate-limited handling of invalid/untrusted/replayed messages
				if invalidLimiter.Allow(time.Now()) {
					logger.Debug("dropped invalid/untrusted envelope", "via", d.SourceKind, "url", d.SourceURL, "err", err)
				}
				return
			}

			var msg struct {
				Type       string `json:"type"`
				PairToken  string `json:"pairToken"`
				DeviceName string `json:"deviceName"`
				CtrlBoxPub string `json:"ctrlBoxPub"`
				SentAt     int64  `json:"sentAt"`
				Seq        int    `json:"seq"`
				SessionID  string `json:"sessionId"`
				Caps       struct {
					Video []string `json:"video"`
				} `json:"caps"`
				SDP       string                  `json:"sdp"`
				Candidate webrtc.ICECandidateInit `json:"candidate"`
			}
			if err := json.Unmarshal(plain, &msg); err != nil {
				if invalidLimiter.Allow(time.Now()) {
					logger.Debug("malformed plaintext json", "err", err)
				}
				return
			}

			switch msg.Type {
			case "pair":
				pairMu.Lock()
				_, already := trustedStore.Lookup(d.Envelope.From)
				validTok, invitedBy := config.ConsumePairTokenWithActor(*dataDir, msg.PairToken, time.Now().Unix())
				var peerBox [32]byte
				okPair := false
				if already || validTok {
					if pk, decErr := identity.DecodePubKey32(msg.CtrlBoxPub); decErr == nil {
						if err := trustedStore.Add(config.TrustedPeer{
							SignPub:    d.Envelope.From,
							BoxPub:     msg.CtrlBoxPub,
							DeviceName: msg.DeviceName,
							InvitedBy:  invitedBy,
						}); err == nil {
							peerBox = pk
							okPair = true
							if invitedBy != "" {
								config.LogInviteEvent(*dataDir, invitedBy, msg.DeviceName)
							}
							logger.Info("controller paired & persisted", "device", msg.DeviceName, "invitedBy", invitedBy, "via", d.SourceKind)
						}
					}
				} else if invalidLimiter.Allow(time.Now()) {
					logger.Warn("rejected pair attempt (invalid/expired/used token)", "device", msg.DeviceName)
				}
				pairMu.Unlock()

				if okPair {
					sendEncrypted(d.Envelope.From, peerBox, map[string]any{
						"type":     "paired",
						"ok":       true,
						"hostName": getHostName(),
					})
				}

			case "ping":
				if !isTrusted {
					return
				}
				peerBox, ok := trustedStore.Lookup(d.Envelope.From)
				if !ok {
					return
				}
				sendEncrypted(d.Envelope.From, peerBox, map[string]any{
					"type":   "pong",
					"sentAt": msg.SentAt,
					"seq":    msg.Seq,
					"hostTs": time.Now().UnixMilli(),
					"rxKind": d.SourceKind,
					"rxUrl":  d.SourceURL,
				})
				logger.Info("ping -> pong", "seq", msg.Seq, "rxVia", d.SourceKind)

			case "hello":
				if *signalOnly || !isTrusted || msg.SessionID == "" {
					return
				}
				peerBox, ok := trustedStore.Lookup(d.Envelope.From)
				if !ok {
					return
				}
				iceServers := buildSTUNList()

				// A3: If Controller retransmits hello for an already-created session, resend welcome idempotently.
				sessMu.Lock()
				if existing, exists := sessions[msg.SessionID]; exists && existing.PeerPub == d.Envelope.From {
					sessMu.Unlock()
					welcome := map[string]any{
						"type":       "welcome",
						"sessionId":  msg.SessionID,
						"iceServers": iceServers,
						"screen":     map[string]int{"w": 0, "h": 0},
					}
					if len(lnaProbeURLs) > 0 {
						welcome["lnaProbeUrls"] = lnaProbeURLs
					}
					sendEncrypted(d.Envelope.From, peerBox, welcome)
					logger.Debug("deduplicated hello -> resent welcome", "session", msg.SessionID)
					return
				}
				sessMu.Unlock()

				wantVideo := len(msg.Caps.Video) > 0
				var streamer *peer.VideoStreamer
				var sess *peer.Session
				if wantVideo {
					cfgMu.RLock()
					cachedEnc := encode.EncoderChoice{
						Preferred: cfg.Encoder.Preferred,
						Reason:    cfg.Encoder.Reason,
						BenchMs:   cfg.Encoder.BenchMs,
					}
					cfgMu.RUnlock()
					var sErr error
					streamer, sErr = peer.NewVideoStreamer(
						cachedEnc,
						func(ch encode.EncoderChoice) {
							ec := config.EncoderConfig{Preferred: ch.Preferred, Reason: ch.Reason, BenchMs: ch.BenchMs}
							cfgMu.Lock()
							cfg.Encoder = ec
							cfgMu.Unlock()
							_ = config.SaveEncoderChoice(*dataDir, ec)
							logger.Info("saved encoder benchmark choice to config.json", "preferred", ch.Preferred, "reason", ch.Reason)
						},
						func(st peer.HostPipelineStats) {
							if sess != nil {
								sess.SendHostStats(st)
								sess.SetVideoCongested(st.CapFPS >= 15 && st.EncFPS < int(float64(st.CapFPS)*0.7))
							}
						},
						logger,
					)
					if sErr != nil {
						logger.Error("create video streamer failed", "err", sErr)
					}
				}

				sess, err = peer.NewSession(
					rtcAPI,
					cfg,
					msg.SessionID,
					d.Envelope.From,
					cfg.Network.STUNServers,
					peer.Callbacks{
						SendAnswer: func(sid, sdp string) error {
							sendEncrypted(d.Envelope.From, peerBox, map[string]any{
								"type":      "answer",
								"sessionId": sid,
								"sdp":       sdp,
							})
							return nil
						},
						SendCandidate: func(sid string, cand webrtc.ICECandidateInit) error {
							sendEncrypted(d.Envelope.From, peerBox, map[string]any{
								"type":      "ice",
								"sessionId": sid,
								"candidate": cand,
							})
							return nil
						},
						OnConnected: func(sid, pPub, connType string) {
							trustedStore.TouchConnected(pPub)
							devName := trustedStore.GetName(pPub)
							sessMu.Lock()
							activeMeta[sid] = struct {
								peerPub   string
								device    string
								connType  string
								startedAt time.Time
							}{peerPub: pPub, device: devName, connType: connType, startedAt: time.Now()}
							sessMu.Unlock()
							config.LogSessionEvent(*dataDir, "connected", devName, connType, 0)
							ensureClipWatcher()
							if trayIcon != nil {
								trayIcon.SetConnected(devName)
							}
						},
						OnPLI: func() {
							if streamer != nil {
								streamer.ForceKeyframe()
							}
						},
						OnBitrateEstimate: func(bps int) {
							if streamer != nil {
								streamer.SetEstimatedBitrate(bps)
							}
						},
						OnTWCCFeedback: func(total uint64) {
							if streamer != nil {
								streamer.SetTWCCCount(total)
							}
						},
						OnLatencyMarker: func(ts uint32) {
							if streamer != nil {
								streamer.SetLatencyMarker(ts)
							}
						},
						OnQuality: func(preset string) {
							if streamer != nil {
								streamer.SetQualityPreset(preset)
							}
						},
						OnInvite: func(pPub string) (string, int64, string, error) {
							inviter := trustedStore.GetName(pPub)
							logger.Info("remote invite requested", "by", inviter)
							code, exp, err := mintPairCode(inviter)
							if err != nil {
								return "", 0, "", err
							}
							qrSvg, _ := localui.RenderQRSVG(code)
							return code, exp, qrSvg, nil
						},
						OnPeersList: func() []config.TrustedPeer {
							return trustedStore.List()
						},
						OnPeerRevoke: func(_ string, targetPub string) error {
							return revokeAndDisconnect(targetPub)
						},
						OnPeerRename: func(targetPub, newName string) error {
							trustedStore.Rename(targetPub, newName)
							return nil
						},
						OnClipboardFromRemote: func(text string) {
							_ = ensureClipWatcher().WriteFromRemote(text)
						},
						OnFileReceived: func(savedName, _ string) {
							logger.Info("file received from controller", "file", savedName)
							if trayIcon != nil {
								trayIcon.NotifyFileReceived(savedName)
							}
						},
						FileDownloadDir: files.DefaultDownloadDir(),
						OnICEFailed: func(sid string, diag map[string]any) {
							hasSrflx, _ := diag["hasSrflx"].(bool)
							diag["udpBlocked"] = !hasSrflx
							diag["udpMuxActive"] = muxStatus.Active
							diag["udpMuxPort"] = muxStatus.Port
							diag["ephemeralFallback"] = !muxStatus.Active
							if muxStatus.Error != "" {
								diag["udpMuxError"] = muxStatus.Error
							}
							logger.Warn("ICE failed; sending host diagnostics to controller", "session", sid, "diag", diag)
							sendEncrypted(d.Envelope.From, peerBox, map[string]any{
								"type":      "host_ice_diag",
								"sessionId": sid,
								"diag":      diag,
							})
						},
						OnClosed: func(sid string) {
							if streamer != nil {
								streamer.Stop()
							}
							sessMu.Lock()
							meta, hadMeta := activeMeta[sid]
							delete(activeMeta, sid)
							delete(sessions, sid)
							remaining := len(activeMeta)
							sessMu.Unlock()
							if remaining == 0 {
								stopClipWatcher()
							}
							if hadMeta {
								dur := time.Since(meta.startedAt)
								config.LogSessionEvent(*dataDir, "disconnected", meta.device, meta.connType, dur)
								if remaining == 0 && trayIcon != nil {
									trayIcon.SetIdle(meta.device)
								}
							}
						},
					},
					logger,
				)
				if err != nil {
					logger.Error("create WebRTC session failed", "err", err)
					return
				}

				if streamer != nil {
					streamer.SetCursorCallbacks(
						func(x, y uint16) {
							if sess != nil {
								sess.SendCursorPos(x, y)
							}
						},
						func(sh capture.CursorShape) {
							if sess != nil {
								sess.SendCursorShape(sh)
							}
						},
					)
					if err := sess.AttachVideoTrack(streamer.Track); err != nil {
						logger.Error("attach video track failed", "err", err)
					} else {
						streamer.Start(ctx)
					}
				}

				sessMu.Lock()
				for oldID, oldSess := range sessions {
					if oldID != msg.SessionID {
						go oldSess.Close()
						delete(sessions, oldID)
					}
				}
				sessions[msg.SessionID] = sess
				sessMu.Unlock()

				welcome := map[string]any{
					"type":        "welcome",
					"sessionId":   msg.SessionID,
					"iceServers":  iceServers,
					"hostVersion": appVersion,
					"screen":      map[string]int{"w": 0, "h": 0},
				}
				if len(lnaProbeURLs) > 0 {
					welcome["lnaProbeUrls"] = lnaProbeURLs
				}
				sendEncrypted(d.Envelope.From, peerBox, welcome)
				logger.Info("hello -> welcome sent", "session", msg.SessionID, "stunServers", len(iceServers))

			case "offer":
				if *signalOnly || !isTrusted || msg.SessionID == "" {
					return
				}
				sessMu.Lock()
				sess := sessions[msg.SessionID]
				sessMu.Unlock()
				if sess == nil {
					logger.Warn("offer for unknown session", "session", msg.SessionID)
					return
				}
				if err := sess.HandleOffer(msg.SDP); err != nil {
					logger.Error("handle offer failed", "session", msg.SessionID, "err", err)
				}

			case "ice":
				if *signalOnly || !isTrusted || msg.SessionID == "" {
					return
				}
				sessMu.Lock()
				sess := sessions[msg.SessionID]
				sessMu.Unlock()
				if sess == nil {
					return
				}
				if err := sess.AddICECandidate(msg.Candidate); err != nil {
					logger.Debug("add remote ice candidate failed", "session", msg.SessionID, "err", err)
				}

			case "bye":
				if !isTrusted || msg.SessionID == "" {
					return
				}
				sessMu.Lock()
				sess := sessions[msg.SessionID]
				delete(sessions, msg.SessionID)
				sessMu.Unlock()
				if sess != nil {
					sess.Close()
					logger.Info("session closed by remote bye", "session", msg.SessionID)
				}
			}
		},
	})

	if *ctrlPort > 0 {
		var hostAPI http.Handler
		if uiSrv != nil {
			hostAPI = uiSrv.APIHandler()
		}
		if ctrlSrv, cErr := webui.Start(*ctrlPort, id.SignPubB64(), hostAPI); cErr != nil {
			logger.Warn("embedded controller webui failed to start", "err", cErr)
		} else {
			ctrlSrv.SetUDPMuxStatus(muxStatus)
			defer ctrlSrv.Close()
			logger.Info("embedded controller webui listening", "url", ctrlSrv.URL())
		}
	}

	muxCtx, muxCancel := context.WithCancel(context.Background())
	mux.Start(muxCtx)
	defer func() {
		sessMu.Lock()
		for _, s := range sessions {
			s.Close()
		}
		sessMu.Unlock()
		muxCancel()
		mux.Stop()
	}()

	publishPresenceState := func(state string) {
		ver := appVersion
		if *e2eIsolated {
			if b, rErr := os.ReadFile(*dataDir + string(os.PathSeparator) + "e2e_version.txt"); rErr == nil {
				if v := strings.TrimSpace(string(b)); v != "" {
					ver = v
				}
			}
		}
		toField := "presence:online:v" + ver
		if state == "offline" {
			toField = "presence:offline:v" + ver
		}
		presEnv, err := mrsig.SealEnvelope(id, toField, id.BoxPub, []byte(`{"type":"presence","state":"`+state+`","version":"`+ver+`"}`), nil)
		if err != nil {
			return
		}
		pubCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = mux.Publish(pubCtx, hostTopic, mrsig.MQTTTopicPresence(hostTopic), presEnv)
	}

	// Presence heartbeat: send once shortly after startup, then every 30s (or every 2s in --e2e-isolated).
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
			publishPresenceState("online")
		}
		interval := 30 * time.Second
		if *e2eIsolated {
			interval = 2 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				publishPresenceState("online")
			}
		}
	}()

	e2eQuit := make(chan struct{})
	if *e2eIsolated {
		go func() {
			buf := make([]byte, 64)
			var acc string
			for {
				n, err := os.Stdin.Read(buf)
				if n > 0 {
					acc += string(buf[:n])
					if strings.Contains(acc, "quit") {
						close(e2eQuit)
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
	}

	logger.Info("MiniRemote host listening; press Ctrl+C to stop")
	select {
	case <-ctx.Done():
	case <-e2eQuit:
		stop()
	}
	logger.Info("shutting down MiniRemote host (publishing offline presence)...")
	publishPresenceState("offline")
}

func runPair(args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	dataDir := fs.String("data-dir", config.DefaultDataDir(), "directory for persistent identity, config, and pairing token")
	hostName := fs.String("name", "", "display name override")
	_ = fs.Parse(args)

	if err := config.EnsureDataDir(*dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "cannot access data directory %s: %v\n", *dataDir, err)
		os.Exit(1)
	}
	cfg, err := config.LoadConfig(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load config: %v\n", err)
		os.Exit(1)
	}
	if *hostName != "" {
		cfg.HostName = *hostName
	}
	id, _, err := config.LoadOrCreateIdentity(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load/create identity: %v\n", err)
		os.Exit(1)
	}

	pairToken, err := identity.RandomToken16()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to generate pair token: %v\n", err)
		os.Exit(1)
	}
	pairExp := time.Now().Add(10 * time.Minute).Unix()
	if err := config.WritePairToken(*dataDir, pairToken, pairExp); err != nil {
		fmt.Fprintf(os.Stderr, "failed to save pair token: %v\n", err)
		os.Exit(1)
	}

	pairCode, err := identity.EncodePairingCode(identity.PairingCode{
		V:           1,
		Name:        cfg.HostName,
		HostSignPub: id.SignPubB64(),
		HostBoxPub:  id.BoxPubB64(),
		PairToken:   pairToken,
		Exp:         pairExp,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to encode pairing code: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("============================================================\n")
	fmt.Printf("MiniRemote — Mã ghép nối mới (dùng 1 lần, hết hạn sau 10 phút)\n")
	fmt.Printf("Host Name : %s\n", cfg.HostName)
	fmt.Printf("Host ID   : %s\n", id.HostID())
	fmt.Printf("Hết hạn   : %s\n", time.Unix(pairExp, 0).Format("15:04:05"))
	fmt.Printf("Mã mr1    : %s\n", pairCode)
	fmt.Printf("============================================================\n")
	qrterminal.GenerateHalfBlock(pairCode, qrterminal.L, os.Stdout)
	fmt.Println()
	fmt.Println("Lưu ý: nếu mrhost.exe run-console đang chạy, mã này có hiệu lực ngay lập tức mà không cần khởi động lại.")
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func runSecurityDiag(dataDir string) {
	fmt.Printf("MiniRemote Security Diagnostics (v%s)\n", appVersion)
	fmt.Printf("============================================================\n")

	if exe, err := os.Executable(); err == nil {
		sha := "(không đọc được)"
		if f, oErr := os.Open(exe); oErr == nil {
			h := sha256.New()
			if _, cErr := io.Copy(h, f); cErr == nil {
				sha = hex.EncodeToString(h.Sum(nil))
			}
			_ = f.Close()
		}
		fmt.Printf("  Bản đang chạy    : v%s (%s)\n", appVersion, exe)
		fmt.Printf("  SHA-256 binary   : %s\n", sha)
	}

	pubKeys := updater.EffectivePubKeysB64()
	if len(pubKeys) > 0 {
		fmt.Printf("  Khoá xác thực UD : %d khoá Ed25519 nhúng sẵn (xác thực chữ ký BẬT)\n", len(pubKeys))
	} else {
		fmt.Printf("  Khoá xác thực UD : CHƯA NHÚNG (tự động cập nhật đang bị tắt)\n")
	}

	if cfg, err := config.LoadConfig(dataDir); err == nil {
		autoStr := "Tắt"
		if cfg.Update.IsAutoUpdateEnabled() {
			autoStr = "Bật"
		}
		fmt.Printf("  Tự động cập nhật : %s\n", autoStr)
	}

	present, verified, dllPath := encode.OpenH264Status(service.InstallDir)
	if present && verified {
		fmt.Printf("  OpenH264 DLL     : HỢP LỆ (SHA-256 khớp Cisco: %s)\n", dllPath)
	} else if present {
		fmt.Printf("  OpenH264 DLL     : CẢNH BÁO — sai SHA-256 (%s)\n", dllPath)
	} else {
		fmt.Printf("  OpenH264 DLL     : Chưa tải (tạm dùng MF HW)\n")
	}

	dpapiPath := config.IdentityDPAPIPath(dataDir)
	if _, err := os.Stat(dpapiPath); err == nil {
		fmt.Printf("  Khoá Host DPAPI  : HỢP LỆ (%s)\n", dpapiPath)
	} else {
		fmt.Printf("  Khoá Host DPAPI  : Chưa khởi tạo (%s)\n", dpapiPath)
	}
	fmt.Printf("  Named Pipe ACL   : Agent=SYSTEM-only + exe check | Tray=SYSTEM/Admins/IU + exe check\n")
	fmt.Printf("  Local UI         : 127.0.0.1 + random bearer token + Host/Origin check + xác nhận thu hồi/tạo QR\n")

	if ts, err := config.LoadTrustedStore(dataDir); err == nil {
		peers := ts.List()
		nowUnix := time.Now().Unix()
		var stale []config.TrustedPeer
		for _, p := range peers {
			if p.IsStale(nowUnix) {
				stale = append(stale, p)
			}
		}
		fmt.Printf("  Thiết bị tin cậy : %d (lâu không dùng >90 ngày: %d)\n", len(peers), len(stale))
		for _, p := range stale {
			lastStr := "chưa từng kết nối"
			if p.LastConnectedAt > 0 {
				lastStr = time.Unix(p.LastConnectedAt, 0).Format("2006-01-02")
			}
			fmt.Printf("    [!] %s — lần cuối: %s (gợi ý thu hồi)\n", p.DeviceName, lastStr)
		}
	} else {
		fmt.Printf("  Thiết bị tin cậy : Không đọc được (%v)\n", err)
	}
}
