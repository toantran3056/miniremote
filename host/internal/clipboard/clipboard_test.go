//go:build windows

package clipboard

import (
	"strings"
	"testing"
	"time"
)

func TestClipboardLoopGuardAndLimits(t *testing.T) {
	var g LoopGuard
	now := time.Now()

	// Text from remote must be suppressed when local listener fires immediately
	g.MarkFromRemote("Xin chào tiếng Việt 🎉", now)
	if g.ShouldForwardLocal("Xin chào tiếng Việt 🎉", now.Add(200*time.Millisecond)) {
		t.Fatalf("immediate echo of remote clipboard text must be suppressed")
	}

	// Different local copy is forwarded immediately
	if !g.ShouldForwardLocal("Nội dung mới từ Windows", now.Add(300*time.Millisecond)) {
		t.Fatalf("new local clipboard text should be forwarded")
	}

	// Duplicate identical local notification is suppressed
	if g.ShouldForwardLocal("Nội dung mới từ Windows", now.Add(500*time.Millisecond)) {
		t.Fatalf("duplicate identical local clipboard text should be suppressed")
	}

	// Oversized (> 1 MB) is rejected
	huge := strings.Repeat("a", MaxTextBytes+1)
	if g.ShouldForwardLocal(huge, now.Add(5*time.Second)) {
		t.Fatalf("clipboard text > 1 MB must be rejected")
	}
}
