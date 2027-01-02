package logrot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureCrashes(t *testing.T) {
	if p := os.Getenv("MR_CRASH_TEST"); p != "" {
		CaptureCrashes(p)
		done := make(chan struct{})
		go func() { panic("boom for test") }()
		<-done
	}
	p := filepath.Join(t.TempDir(), "crash.log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCaptureCrashes$")
	cmd.Env = append(os.Environ(), "MR_CRASH_TEST="+p)
	if cmd.Run() == nil {
		t.Fatal("child did not crash")
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "boom for test") || !strings.Contains(string(b), "goroutine") {
		t.Fatalf("crash reason not recorded: %q", b)
	}
}
