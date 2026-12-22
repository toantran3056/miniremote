import { describe, expect, it } from 'vitest';
import {
  asciiCharToKeySpec,
  computeKeyboardLayout,
  PC_EXTRA_ROW,
  PC_KEYBOARD_ROWS,
  resolveInjectedText,
  resolvePhysicalKey,
  StickyModManager,
  splitTextToActions,
} from './virtual-keyboard';

describe('Virtual PC Keyboard, ASCII->Scancode, Sticky Mods, visualViewport layout', () => {
  it('maps every key on the virtual PC keyboard to a valid W3C code', () => {
    const all = [...PC_KEYBOARD_ROWS.flat(), ...PC_EXTRA_ROW];
    expect(all.length).toBeGreaterThanOrEqual(75);
    for (const k of all) {
      expect(k.code.length).toBeGreaterThan(0);
      expect(k.label.length).toBeGreaterThan(0);
    }
    // Check shifted symbol pairs on digit row
    const d1 = PC_KEYBOARD_ROWS[0].find((k) => k.code === 'Digit1');
    const d2 = PC_KEYBOARD_ROWS[0].find((k) => k.code === 'Digit2');
    expect(d1?.shiftLabel).toBe('!');
    expect(d2?.shiftLabel).toBe('@');
  });

  it('converts ASCII characters to physical scancodes with Shift and preserves non-ASCII as Unicode text', () => {
    expect(asciiCharToKeySpec('a')).toEqual({ code: 'KeyA', shift: false });
    expect(asciiCharToKeySpec('A')).toEqual({ code: 'KeyA', shift: true });
    expect(asciiCharToKeySpec('@')).toEqual({ code: 'Digit2', shift: true });
    expect(asciiCharToKeySpec('!')).toEqual({ code: 'Digit1', shift: true });
    expect(asciiCharToKeySpec(' ')).toEqual({ code: 'Space', shift: false });
    expect(asciiCharToKeySpec('ệ')).toBeNull();

    const actions = splitTextToActions('Hi! Tiếng Việt 123');
    expect(actions[0]).toEqual({ kind: 'key', code: 'KeyH', shift: true });
    expect(actions[1]).toEqual({ kind: 'key', code: 'KeyI', shift: false });
    expect(actions[2]).toEqual({ kind: 'key', code: 'Digit1', shift: true });
    expect(actions.some((a) => a.kind === 'text' && a.text.includes('ế'))).toBe(true);
    expect(actions.some((a) => a.kind === 'text' && a.text.includes('ệ'))).toBe(true);
    expect(actions[actions.length - 1]).toEqual({ kind: 'key', code: 'Digit3', shift: false });
  });

  it('manages 3-state sticky modifiers (off -> oneshot -> locked -> off) and CapsLock', () => {
    const mgr = new StickyModManager();

    // Tap 1: oneshot -> ShiftLeft down
    expect(mgr.toggleModifier('ShiftLeft')).toEqual([{ code: 'ShiftLeft', down: true }]);
    expect(mgr.snapshot().ShiftLeft).toBe('oneshot');

    // Press KeyA -> KeyA down/up then ShiftLeft up (oneshot consumed)
    expect(mgr.pressKey('KeyA')).toEqual([
      { code: 'KeyA', down: true },
      { code: 'KeyA', down: false },
      { code: 'ShiftLeft', down: false },
    ]);
    expect(mgr.snapshot().ShiftLeft).toBe('off');

    // Tap twice -> locked (stays held across multiple key presses)
    mgr.toggleModifier('ControlLeft');
    mgr.toggleModifier('ControlLeft');
    expect(mgr.snapshot().ControlLeft).toBe('locked');
    expect(mgr.pressKey('KeyC')).toEqual([
      { code: 'KeyC', down: true },
      { code: 'KeyC', down: false },
    ]);
    expect(mgr.snapshot().ControlLeft).toBe('locked');

    // Tap 3rd time -> off (releases ControlLeft)
    expect(mgr.toggleModifier('ControlLeft')).toEqual([{ code: 'ControlLeft', down: false }]);
    expect(mgr.snapshot().ControlLeft).toBe('off');

    // CapsLock toggles
    expect(mgr.toggleCapsLock()).toEqual([
      { code: 'CapsLock', down: true },
      { code: 'CapsLock', down: false },
    ]);
    expect(mgr.snapshot().capsLock).toBe(true);
  });

  it('computes special-keys bar position directly above system keyboard using visualViewport', () => {
    // Portrait phone (844px layout), system keyboard 310px -> vvHeight = 534, offsetTop = 0, barHeight = 42
    const layout = computeKeyboardLayout(534, 0, 844, 42);
    expect(layout.systemKeyboardPx).toBe(310);
    expect(layout.barTopPx).toBe(492);
    expect(layout.stageHeightPx).toBe(492);

    // iOS Safari scrolled viewport (offsetTop = 20)
    const iosLayout = computeKeyboardLayout(500, 20, 844, 42);
    expect(iosLayout.barTopPx).toBe(478);
    expect(iosLayout.stageHeightPx).toBe(458);
  });

  it('resolves physical Bluetooth keyboard digits 1-0 when KeyboardEvent.code is empty or Unidentified', () => {
    // Exact scenario from Android Bluetooth keyboard: code="", key="1", keyCode=49
    expect(resolvePhysicalKey({ code: '', key: '1', keyCode: 49 })).toEqual({ code: 'Digit1', shift: false });
    expect(resolvePhysicalKey({ code: 'Unidentified', key: '0', keyCode: 48 })).toEqual({
      code: 'Digit0',
      shift: false,
    });
    // Fallback purely from keyCode when both code and key are Unidentified
    expect(resolvePhysicalKey({ code: '', key: 'Unidentified', keyCode: 53 })).toEqual({
      code: 'Digit5',
      shift: false,
    });
    // Physical key still resolves to scancode even when hidden IME textarea is focused
    expect(resolvePhysicalKey({ code: '', key: '1', keyCode: 49 }, { inImeBox: true })).toEqual({
      code: 'Digit1',
      shift: false,
    });
    // Shifted symbol without separate Shift
    expect(resolvePhysicalKey({ code: '', key: '!', keyCode: 49, shiftKey: false })).toEqual({
      code: 'Digit1',
      shift: true,
    });
    // IME active composition or non-ASCII character inside IME box returns null so IME handles it
    expect(resolvePhysicalKey({ code: '', key: 'Unidentified', keyCode: 229 }, { inImeBox: true })).toBeNull();
    expect(resolvePhysicalKey({ code: '', key: 'a', keyCode: 65, isComposing: true }, { inImeBox: true })).toBeNull();
    expect(resolvePhysicalKey({ code: '', key: 'ệ', keyCode: 0 }, { inImeBox: true })).toBeNull();
  });

  it('forwards accented characters injected by Unikey (VNI "a1" -> a, Backspace, á) as text', () => {
    // Event sequence recorded from Edge on Windows with Unikey VNI enabled
    const events = [
      { code: 'KeyA', key: 'a', keyCode: 65 },
      { code: 'Backspace', key: 'Backspace', keyCode: 8 },
      { code: '', key: 'á', keyCode: 231 },
    ];
    const sent = events.map((e) => resolveInjectedText(e) ?? resolvePhysicalKey(e)?.code);
    expect(sent).toEqual(['KeyA', 'Backspace', 'á']);
    // Unikey re-sends plain letters of the word the same way ("anh1" -> "ánh")
    expect(resolveInjectedText({ code: '', key: 'n', keyCode: 231 })).toBe('n');
    // Real keys, shortcuts, named keys and Bluetooth digits keep the scancode path
    expect(resolveInjectedText({ code: 'Digit1', key: '1', keyCode: 49 })).toBeNull();
    expect(resolveInjectedText({ code: '', key: '1', keyCode: 49 })).toBeNull();
    expect(resolveInjectedText({ code: '', key: 'Unidentified', keyCode: 229 })).toBeNull();
    expect(resolveInjectedText({ code: '', key: 'á', keyCode: 231, ctrlKey: true })).toBeNull();
  });
});
