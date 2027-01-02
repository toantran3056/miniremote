//go:build windows

package tray

import (
	"bufio"
	"os"
	"os/exec"
	"testing"
	"time"
)

// A tray process left over from a crashed service must exit when a newer one starts.
func TestNewTrayClosesOldOnes(t *testing.T) {
	if cls := os.Getenv("MR_TRAY_TEST"); cls != "" {
		trayClassName = cls
		tr := Start(Callbacks{})
		os.Stdout.WriteString("ready\n")
		<-tr.done
		os.Exit(0)
	}
	trayClassName = "MiniRemoteTrayTest"
	const n = 3
	exited := make(chan error, n)
	for i := 0; i < n; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestNewTrayClosesOldOnes$")
		cmd.Env = append(os.Environ(), "MR_TRAY_TEST="+trayClassName)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer cmd.Process.Kill()
		if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		go func() { exited <- cmd.Wait() }()
	}
	if got := closeOtherTrays(); got != n {
		t.Fatalf("found %d old trays, want %d", got, n)
	}
	for i := 0; i < n; i++ {
		select {
		case err := <-exited:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("an old tray is still running")
		}
	}
}
