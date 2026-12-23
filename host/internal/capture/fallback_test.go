//go:build windows

package capture

import (
	"testing"
	"time"
)

func TestCapturerLeavesGDIFallback(t *testing.T) {
	c, err := NewCapturer()
	if err != nil || c.usingGDI {
		t.Skip("DXGI capture not available here")
	}
	defer c.Close()
	if err := c.initGDI(); err != nil {
		t.Fatal(err)
	}
	c.retryDXGI(time.Now())
	if !c.usingGDI {
		t.Fatal("retried DXGI immediately, want a delay")
	}
	c.retryDXGI(time.Now().Add(dxgiRetryMin + time.Second))
	if c.usingGDI {
		t.Fatalf("still on GDI after the delay: %s", c.lastDXGIErr)
	}
}
