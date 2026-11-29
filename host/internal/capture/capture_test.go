//go:build windows

package capture

import (
	"runtime"
	"testing"
)

func TestDXGICaptureInit(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	EnablePerMonitorDPIAwareness()
	c, err := NewCapturer()
	if err != nil {
		t.Fatalf("NewCapturer failed: %v", err)
	}
	defer c.Close()

	w, h := c.Size()
	t.Logf("Capture backend=%s adapter=%q size=%dx%d lastDXGIErr=%q",
		c.Backend(), c.AdapterName(), w, h, c.LastDXGIError())
	if w <= 0 || h <= 0 {
		t.Fatalf("invalid capture size %dx%d", w, h)
	}
}
