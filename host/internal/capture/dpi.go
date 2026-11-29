//go:build windows

package capture

/*
#include <windows.h>
*/
import "C"
import "syscall"

// EnablePerMonitorDPIAwareness sets DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
// so screen dimensions and mouse coordinates are exact at 125%/150%/200% Windows scaling.
func EnablePerMonitorDPIAwareness() {
	user32 := syscall.NewLazyDLL("user32.dll")
	proc := user32.NewProc("SetProcessDpiAwarenessContext")
	if proc.Find() == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4
		const perMonitorAwareV2 = ^uintptr(3)
		_, _, _ = proc.Call(perMonitorAwareV2)
		return
	}
	// Fallback for older Windows
	shcore := syscall.NewLazyDLL("shcore.dll")
	if p2 := shcore.NewProc("SetProcessDpiAwareness"); p2.Find() == nil {
		_, _, _ = p2.Call(2) // PROCESS_PER_MONITOR_DPI_AWARE
	}
}
