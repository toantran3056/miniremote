//go:build windows

// MiniRemote.exe — tiny GUI-subsystem launcher used by the Start Menu / Desktop shortcuts.
// Built with -H windowsgui so opening MiniRemote never flashes a console window; it simply
// runs "mrhost.exe open-app <tab>" (hidden) from the same folder and exits.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	tab := "host"
	if len(os.Args) > 1 {
		tab = os.Args[1]
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(exe), "mrhost.exe"), "open-app", tab)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	_ = cmd.Start()
}
