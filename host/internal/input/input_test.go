//go:build windows

package input

import (
	"testing"
)

type recordedEvent struct {
	kind  string // "mouse" or "key"
	dx    int32
	dy    int32
	data  uint32
	vk    uint16
	scan  uint16
	flags uint32
}

type mockInjector struct {
	metrics ScreenMetrics
	events  []recordedEvent
}

func (m *mockInjector) ScreenMetrics() ScreenMetrics { return m.metrics }
func (m *mockInjector) SendMouse(dx, dy int32, mouseData, flags uint32) {
	m.events = append(m.events, recordedEvent{kind: "mouse", dx: dx, dy: dy, data: mouseData, flags: flags})
}
func (m *mockInjector) SendKey(vk, scan uint16, flags uint32) {
	m.events = append(m.events, recordedEvent{kind: "key", vk: vk, scan: scan, flags: flags})
}

func TestKeymapExtendedAndMediaKeys(t *testing.T) {
	extendedCodes := []string{
		"ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
		"Insert", "Delete", "Home", "End", "PageUp", "PageDown",
		"ControlRight", "AltRight", "MetaLeft", "MetaRight", "ContextMenu",
		"PrintScreen", "NumpadEnter", "NumpadDivide",
	}
	for _, c := range extendedCodes {
		sp, ok := CodeToKeySpec(c)
		if !ok || !sp.Extended || sp.Scan == 0 {
			t.Errorf("code %q expected extended scancode, got ok=%v spec=%+v", c, ok, sp)
		}
	}

	mediaCodes := []string{"AudioVolumeMute", "AudioVolumeUp", "MediaPlayPause"}
	for _, c := range mediaCodes {
		sp, ok := CodeToKeySpec(c)
		if !ok || sp.VK == 0 {
			t.Errorf("media code %q expected VK, got ok=%v spec=%+v", c, ok, sp)
		}
	}
}

func TestPrimaryNormToVirtualDesktop(t *testing.T) {
	// Single 1920x1080 monitor
	m1 := ScreenMetrics{PrimW: 1920, PrimH: 1080, VirtX: 0, VirtY: 0, VirtW: 1920, VirtH: 1080}
	vx, vy := PrimaryNormToVirtualDesktop(32768, 32768, m1)
	if vx < 32700 || vx > 32850 || vy < 32700 || vy > 32850 {
		t.Fatalf("single monitor center mismatch: (%d, %d)", vx, vy)
	}

	// Dual monitor: secondary 1920x1080 to the LEFT of primary (virtX = -1920, virtW = 3840)
	m2 := ScreenMetrics{PrimW: 1920, PrimH: 1080, VirtX: -1920, VirtY: 0, VirtW: 3840, VirtH: 1080}
	// Top-left of primary (0, 0) should land at ~50% of virtual width (x ~= 32768)
	vx2, vy2 := PrimaryNormToVirtualDesktop(0, 0, m2)
	if vx2 < 32700 || vx2 > 32850 || vy2 != 0 {
		t.Fatalf("dual monitor primary origin mismatch: (%d, %d)", vx2, vy2)
	}
}

func TestUnicodeSurrogatePairsAndReleaseAll(t *testing.T) {
	inj := &mockInjector{
		metrics: ScreenMetrics{PrimW: 1920, PrimH: 1080, VirtW: 1920, VirtH: 1080},
	}
	ctrl := NewController(inj)

	// Vietnamese + Emoji (🎉 = U+1F389 -> UTF-16 surrogate pair 0xD83C, 0xDF89)
	ctrl.Text("ệ🎉")
	// 'ệ' (1 unit) + '🎉' (2 units) = 3 UTF-16 units -> 6 SendKey calls (down+up each)
	if len(inj.events) != 6 {
		t.Fatalf("expected 6 key events for 'ệ🎉', got %d", len(inj.events))
	}
	if inj.events[2].scan != 0xD83C || inj.events[4].scan != 0xDF89 {
		t.Fatalf("surrogate pair mismatch: got 0x%X, 0x%X", inj.events[2].scan, inj.events[4].scan)
	}

	// Hold ShiftLeft + KeyA + Left mouse button, then ReleaseAll()
	inj.events = nil
	ctrl.Key("ShiftLeft", true)
	ctrl.Key("KeyA", true)
	ctrl.MouseButton(0, true)
	inj.events = nil

	ctrl.ReleaseAll()
	if len(inj.events) != 3 {
		t.Fatalf("ReleaseAll should release 2 keys + 1 mouse button (3 events), got %d", len(inj.events))
	}
	for _, ev := range inj.events {
		if ev.kind == "key" && (ev.flags&keyEventKeyUp) == 0 {
			t.Errorf("expected keyUp flag on released key: %+v", ev)
		}
		if ev.kind == "mouse" && (ev.flags&mouseEventLeftUp) == 0 {
			t.Errorf("expected LeftUp flag on released button: %+v", ev)
		}
	}
}

func TestMouseWheelSignAndAccumulation(t *testing.T) {
	inj := &mockInjector{
		metrics: ScreenMetrics{PrimW: 1920, PrimH: 1080, VirtW: 1920, VirtH: 1080},
	}
	ctrl := NewController(inj)

	// Negative dy -> scroll DOWN on Windows (mouseData = uint32(int32(-120)))
	ctrl.MouseWheel(0, -120)
	// Positive dy -> scroll UP on Windows (mouseData = 120)
	ctrl.MouseWheel(0, 120)
	// Positive dx -> horizontal scroll RIGHT
	ctrl.MouseWheel(60, 0)
	// Fractional accumulation: 0.4 + 0.4 + 0.4 -> emits 1 on 3rd call
	ctrl.MouseWheel(0, 0.4)
	ctrl.MouseWheel(0, 0.4)
	ctrl.MouseWheel(0, 0.4)

	if len(inj.events) != 4 {
		t.Fatalf("expected 4 mouse wheel events, got %d: %+v", len(inj.events), inj.events)
	}
	if inj.events[0].flags != mouseEventWheel || int32(inj.events[0].data) != -120 {
		t.Fatalf("expected scroll down (-120), got %+v (signed=%d)", inj.events[0], int32(inj.events[0].data))
	}
	if inj.events[1].flags != mouseEventWheel || int32(inj.events[1].data) != 120 {
		t.Fatalf("expected scroll up (+120), got %+v (signed=%d)", inj.events[1], int32(inj.events[1].data))
	}
	if inj.events[2].flags != mouseEventHWheel || int32(inj.events[2].data) != 60 {
		t.Fatalf("expected hwheel right (+60), got %+v", inj.events[2])
	}
	if inj.events[3].flags != mouseEventWheel || int32(inj.events[3].data) != 1 {
		t.Fatalf("expected accumulated fractional wheel (+1), got %+v", inj.events[3])
	}
}

func TestKeyBurstIsNotDropped(t *testing.T) {
	inj := &mockInjector{metrics: ScreenMetrics{PrimW: 1920, PrimH: 1080, VirtW: 1920, VirtH: 1080}}
	ctrl := NewController(inj)
	for range 500 {
		ctrl.Key("KeyA", true)
		ctrl.Key("KeyA", false)
	}
	if len(inj.events) != 1000 {
		t.Fatalf("got %d key events, want 1000", len(inj.events))
	}
}

func TestClickMovesToItsOwnPositionFirst(t *testing.T) {
	inj := &mockInjector{metrics: ScreenMetrics{PrimW: 1920, PrimH: 1080, VirtW: 1920, VirtH: 1080}}
	ctrl := NewController(inj)
	x, y := uint16(1000), uint16(2000)
	ctrl.MouseButtonAt(0, true, &x, &y)
	ctrl.MouseButtonAt(0, false, nil, nil)
	if len(inj.events) != 3 {
		t.Fatalf("got %d events, want move, down, up", len(inj.events))
	}
	if inj.events[0].flags&mouseEventMove == 0 || inj.events[1].flags != mouseEventLeftDown || inj.events[2].flags != mouseEventLeftUp {
		t.Fatalf("wrong order: %+v", inj.events)
	}
}
