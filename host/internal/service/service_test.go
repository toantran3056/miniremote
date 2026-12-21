package service

import (
	"strings"
	"testing"
	"time"
)

func TestSupervisorSessionTransitions(t *testing.T) {
	sup := NewAgentSupervisor(1, false)
	initAct := sup.InitialActions()
	if initAct.StartAgentSID != 1 || initAct.StartTraySID != NoSession {
		t.Fatalf("unexpected initial actions: %+v", initAct)
	}

	// User logs on -> starts tray in session 1
	act := sup.HandleSessionEvent(EvSessionLogon, 1)
	if !sup.IsLoggedIn() || act.StartTraySID != 1 {
		t.Fatalf("expected logged in + StartTraySID=1, got %+v", act)
	}

	// User locks screen -> desktop hint Winlogon, agent stays running
	act = sup.HandleSessionEvent(EvSessionLock, 1)
	if !sup.IsLocked() || act.DesktopHint != "Winlogon" || act.StopAgent {
		t.Fatalf("unexpected lock action: %+v", act)
	}

	// User unlocks screen -> desktop hint Default
	act = sup.HandleSessionEvent(EvSessionUnlock, 1)
	if sup.IsLocked() || act.DesktopHint != "Default" {
		t.Fatalf("unexpected unlock action: %+v", act)
	}

	// Fast User Switching: console connects to session 2 -> stop old agent, start agent in session 2
	act = sup.HandleSessionEvent(EvConsoleConnect, 2)
	if !act.StopAgent || act.StartAgentSID != 2 || !act.NotifySwitching {
		t.Fatalf("unexpected console switch action: %+v", act)
	}

	// User logs off -> stops tray
	act = sup.HandleSessionEvent(EvSessionLogoff, 2)
	if sup.IsLoggedIn() || !act.StopTray {
		t.Fatalf("expected logoff to stop tray, got %+v", act)
	}

	// Power resume -> triggers network renewal
	act = sup.HandleSessionEvent(EvPowerResume, 2)
	if !act.RenewNetwork {
		t.Fatalf("expected RenewNetwork on power resume, got %+v", act)
	}
}

func TestSupervisorCrashBackoffAndCap(t *testing.T) {
	sup := NewAgentSupervisor(1, true)
	_ = sup.InitialActions()

	now := time.Now()
	wantDelays := []time.Duration{
		500 * time.Millisecond,
		1 * time.Second,
		2 * time.Second,
		5 * time.Second,
		5 * time.Second,
	}

	for i, want := range wantDelays {
		ok, delay := sup.HandleAgentExit(1, 2*time.Second, now.Add(time.Duration(i)*time.Second))
		if !ok || delay != want {
			t.Fatalf("crash %d: got ok=%v delay=%v, want ok=true delay=%v", i, ok, delay, want)
		}
	}

	// Healthy uptime >= 15s resets backoff to 500ms
	ok, delay := sup.HandleAgentExit(1, 20*time.Second, now.Add(10*time.Second))
	if !ok || delay != 500*time.Millisecond {
		t.Fatalf("post-healthy crash: got ok=%v delay=%v, want 500ms", ok, delay)
	}

	// Hit the 12 restarts/minute cap (6 already recorded above -> 6 more allowed, 13th rejected)
	for i := 0; i < 6; i++ {
		ok, _ = sup.HandleAgentExit(1, 1*time.Second, now.Add(time.Duration(11+i)*time.Second))
		if !ok {
			t.Fatalf("expected restart %d within cap to be allowed", 7+i)
		}
	}
	ok, _ = sup.HandleAgentExit(1, 1*time.Second, now.Add(20*time.Second))
	if ok {
		t.Fatalf("expected 13th restart within 1 minute to be rejected by rate cap")
	}
}

func TestPlanInstallAndUninstallDryRun(t *testing.T) {
	steps := PlanInstall(`C:\build\mrhost.exe`, `C:\ProgramData\MiniRemote`)
	if len(steps) < 5 {
		t.Fatalf("expected at least 5 install steps, got %d", len(steps))
	}
	joined := strings.Join(steps, "\n")
	for _, want := range []string{"Program Files\\MiniRemote", "SoftwareSASGeneration", "Firewall", "LocalSystem"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("install plan missing %q:\n%s", want, joined)
		}
	}

	uKeep := strings.Join(PlanUninstall(`C:\ProgramData\MiniRemote`, false), "\n")
	if !strings.Contains(uKeep, "Giữ nguyên dữ liệu") {
		t.Fatalf("uninstall without --purge should mention keeping data:\n%s", uKeep)
	}
	uPurge := strings.Join(PlanUninstall(`C:\ProgramData\MiniRemote`, true), "\n")
	if !strings.Contains(uPurge, "--purge") {
		t.Fatalf("uninstall with --purge should mention purging data:\n%s", uPurge)
	}
	if !strings.Contains(uPurge, "ngủ khi cắm sạc") {
		t.Fatalf("uninstall should mention restoring power sleep setting:\n%s", uPurge)
	}

	upgSteps := strings.Join(PlanInstallWithOptions(`C:\Program Files\MiniRemote\mrhost.exe`, InstallOptions{
		DataDir:       `C:\ProgramData\MiniRemote`,
		FromSetup:     true,
		Upgrade:       true,
		HostName:      "PC-PhongKhach",
		NoSleepOnAC:   true,
		SetNoSleep:    true,
		AutoUpdate:    true,
		SetAutoUpdate: true,
	}), "\n")
	for _, want := range []string{"Nâng cấp đè bản cũ", "OpenH264", "PC-PhongKhach", "powercfg", "tự động cập nhật: BẬT", LNAProbeFirewallRuleName, "Private/Domain", "LocalSubnet"} {
		if !strings.Contains(upgSteps, want) {
			t.Fatalf("upgrade/setup install plan missing %q:\n%s", want, upgSteps)
		}
	}
	if !strings.Contains(uKeep, LNAProbeFirewallRuleName) {
		t.Fatalf("uninstall plan missing %q:\n%s", LNAProbeFirewallRuleName, uKeep)
	}
}

func TestLNAProbeFirewallAddArgs(t *testing.T) {
	args := strings.Join(lnaProbeFirewallAddArgs(`C:\Program Files\MiniRemote\mrhost.exe`, 48766), " ")
	for _, want := range []string{
		"name=" + LNAProbeFirewallRuleName,
		"dir=in",
		"action=allow",
		"protocol=TCP",
		"localport=48766",
		"profile=private,domain",
		"remoteip=localsubnet",
		"enable=yes",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("lnaProbeFirewallAddArgs missing %q: %s", want, args)
		}
	}
	defArgs := strings.Join(lnaProbeFirewallAddArgs(`C:\Program Files\MiniRemote\mrhost.exe`, 0), " ")
	if !strings.Contains(defArgs, "localport=48766") {
		t.Fatalf("expected fallback default port 48766: %s", defArgs)
	}
}
