package logrot

import (
	"os"
	"runtime/debug"
)

const maxCrashLog = 1 << 20

// CaptureCrashes makes the Go runtime append the reason of a fatal crash to path. Services have no
// console, so without this a crash leaves no trace at all.
func CaptureCrashes(path string) {
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if st, err := os.Stat(path); err == nil && st.Size() > maxCrashLog {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return
	}
	_ = debug.SetCrashOutput(f, debug.CrashOptions{}) // keeps its own duplicate of f
	_ = f.Close()
}
