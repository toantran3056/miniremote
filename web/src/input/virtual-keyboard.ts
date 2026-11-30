export type KeyboardMode = 'pc' | 'mobile';
export type StickyState = 'off' | 'oneshot' | 'locked';
export type ModifierCode = 'ShiftLeft' | 'ControlLeft' | 'AltLeft' | 'MetaLeft';

export interface VirtualKeyDef {
  code: string;
  label: string;
  shiftLabel?: string;
  width?: number; // relative flex weight (default 1)
  modifier?: ModifierCode;
  isCaps?: boolean;
  isSas?: boolean;
  combo?: string[];
}

export const PC_EXTRA_ROW: VirtualKeyDef[] = [
  { code: 'Escape', label: 'Esc' },
  { code: 'F1', label: 'F1' },
  { code: 'F2', label: 'F2' },
  { code: 'F3', label: 'F3' },
  { code: 'F4', label: 'F4' },
  { code: 'F5', label: 'F5' },
  { code: 'F6', label: 'F6' },
  { code: 'F7', label: 'F7' },
  { code: 'F8', label: 'F8' },
  { code: 'F9', label: 'F9' },
  { code: 'F10', label: 'F10' },
  { code: 'F11', label: 'F11' },
  { code: 'F12', label: 'F12' },
  { code: 'Insert', label: 'Ins' },
  { code: 'Delete', label: 'Del' },
  { code: 'Home', label: 'Home' },
  { code: 'End', label: 'End' },
  { code: 'PageUp', label: 'PgUp' },
  { code: 'PageDown', label: 'PgDn' },
  { code: 'PrintScreen', label: 'PrtSc' },
  { code: 'SAS', label: 'Ctrl+Alt+Del', isSas: true },
  { code: 'TaskMgr', label: 'Ctrl+Shift+Esc', combo: ['ControlLeft', 'ShiftLeft', 'Escape'] },
];

export const PC_KEYBOARD_ROWS: VirtualKeyDef[][] = [
  [
    { code: 'Backquote', label: '`', shiftLabel: '~' },
    { code: 'Digit1', label: '1', shiftLabel: '!' },
    { code: 'Digit2', label: '2', shiftLabel: '@' },
    { code: 'Digit3', label: '3', shiftLabel: '#' },
    { code: 'Digit4', label: '4', shiftLabel: '$' },
    { code: 'Digit5', label: '5', shiftLabel: '%' },
    { code: 'Digit6', label: '6', shiftLabel: '^' },
    { code: 'Digit7', label: '7', shiftLabel: '&' },
    { code: 'Digit8', label: '8', shiftLabel: '*' },
    { code: 'Digit9', label: '9', shiftLabel: '(' },
    { code: 'Digit0', label: '0', shiftLabel: ')' },
    { code: 'Minus', label: '-', shiftLabel: '_' },
    { code: 'Equal', label: '=', shiftLabel: '+' },
    { code: 'Backspace', label: '⌫', width: 1.7 },
  ],
  [
    { code: 'Tab', label: 'Tab', width: 1.4 },
    { code: 'KeyQ', label: 'q', shiftLabel: 'Q' },
    { code: 'KeyW', label: 'w', shiftLabel: 'W' },
    { code: 'KeyE', label: 'e', shiftLabel: 'E' },
    { code: 'KeyR', label: 'r', shiftLabel: 'R' },
    { code: 'KeyT', label: 't', shiftLabel: 'T' },
    { code: 'KeyY', label: 'y', shiftLabel: 'Y' },
    { code: 'KeyU', label: 'u', shiftLabel: 'U' },
    { code: 'KeyI', label: 'i', shiftLabel: 'I' },
    { code: 'KeyO', label: 'o', shiftLabel: 'O' },
    { code: 'KeyP', label: 'p', shiftLabel: 'P' },
    { code: 'BracketLeft', label: '[', shiftLabel: '{' },
    { code: 'BracketRight', label: ']', shiftLabel: '}' },
    { code: 'Backslash', label: '\\', shiftLabel: '|', width: 1.3 },
  ],
  [
    { code: 'CapsLock', label: 'Caps', width: 1.65, isCaps: true },
    { code: 'KeyA', label: 'a', shiftLabel: 'A' },
    { code: 'KeyS', label: 's', shiftLabel: 'S' },
    { code: 'KeyD', label: 'd', shiftLabel: 'D' },
    { code: 'KeyF', label: 'f', shiftLabel: 'F' },
    { code: 'KeyG', label: 'g', shiftLabel: 'G' },
    { code: 'KeyH', label: 'h', shiftLabel: 'H' },
    { code: 'KeyJ', label: 'j', shiftLabel: 'J' },
    { code: 'KeyK', label: 'k', shiftLabel: 'K' },
    { code: 'KeyL', label: 'l', shiftLabel: 'L' },
    { code: 'Semicolon', label: ';', shiftLabel: ':' },
    { code: 'Quote', label: "'", shiftLabel: '"' },
    { code: 'Enter', label: 'Enter', width: 2.05 },
  ],
  [
    { code: 'ShiftLeft', label: 'Shift', width: 2.1, modifier: 'ShiftLeft' },
    { code: 'KeyZ', label: 'z', shiftLabel: 'Z' },
    { code: 'KeyX', label: 'x', shiftLabel: 'X' },
    { code: 'KeyC', label: 'c', shiftLabel: 'C' },
    { code: 'KeyV', label: 'v', shiftLabel: 'V' },
    { code: 'KeyB', label: 'b', shiftLabel: 'B' },
    { code: 'KeyN', label: 'n', shiftLabel: 'N' },
    { code: 'KeyM', label: 'm', shiftLabel: 'M' },
    { code: 'Comma', label: ',', shiftLabel: '<' },
    { code: 'Period', label: '.', shiftLabel: '>' },
    { code: 'Slash', label: '/', shiftLabel: '?' },
    { code: 'ShiftRight', label: 'Shift', width: 2.1, modifier: 'ShiftLeft' },
  ],
  [
    { code: 'ControlLeft', label: 'Ctrl', width: 1.3, modifier: 'ControlLeft' },
    { code: 'MetaLeft', label: 'Win', width: 1.2, modifier: 'MetaLeft' },
    { code: 'AltLeft', label: 'Alt', width: 1.2, modifier: 'AltLeft' },
    { code: 'Space', label: 'Space', width: 4.5 },
    { code: 'AltRight', label: 'Alt', width: 1.2, modifier: 'AltLeft' },
    { code: 'ControlRight', label: 'Ctrl', width: 1.2, modifier: 'ControlLeft' },
    { code: 'ArrowLeft', label: '←', width: 1.0 },
    { code: 'ArrowUp', label: '↑', width: 1.0 },
    { code: 'ArrowDown', label: '↓', width: 1.0 },
    { code: 'ArrowRight', label: '→', width: 1.0 },
  ],
];

export function cycleStickyState(cur: StickyState): StickyState {
  if (cur === 'off') return 'oneshot';
  if (cur === 'oneshot') return 'locked';
  return 'off';
}

export interface StickyModSnapshot {
  ShiftLeft: StickyState;
  ControlLeft: StickyState;
  AltLeft: StickyState;
  MetaLeft: StickyState;
  capsLock: boolean;
}

export interface KeyEventCmd {
  code: string;
  down: boolean;
}

/**
 * Manages 3-state sticky modifiers (off -> oneshot -> locked -> off) and Caps Lock
 * for the virtual PC keyboard, emitting clean keydown/keyup scancode sequences.
 */
export class StickyModManager {
  private state: StickyModSnapshot = {
    ShiftLeft: 'off',
    ControlLeft: 'off',
    AltLeft: 'off',
    MetaLeft: 'off',
    capsLock: false,
  };

  snapshot(): StickyModSnapshot {
    return { ...this.state };
  }

  toggleModifier(mod: ModifierCode): KeyEventCmd[] {
    const prev = this.state[mod];
    const next = cycleStickyState(prev);
    this.state[mod] = next;
    if (prev === 'off' && next === 'oneshot') {
      return [{ code: mod, down: true }];
    }
    if (next === 'off') {
      return [{ code: mod, down: false }];
    }
    return [];
  }

  toggleCapsLock(): KeyEventCmd[] {
    this.state.capsLock = !this.state.capsLock;
    return [
      { code: 'CapsLock', down: true },
      { code: 'CapsLock', down: false },
    ];
  }

  /** Produces keydown + keyup for `code` and releases any `oneshot` modifiers afterward. */
  pressKey(code: string): KeyEventCmd[] {
    const cmds: KeyEventCmd[] = [
      { code, down: true },
      { code, down: false },
    ];
    for (const mod of ['ShiftLeft', 'ControlLeft', 'AltLeft', 'MetaLeft'] as ModifierCode[]) {
      if (this.state[mod] === 'oneshot') {
        this.state[mod] = 'off';
        cmds.push({ code: mod, down: false });
      }
    }
    return cmds;
  }

  releaseAll(): KeyEventCmd[] {
    const cmds: KeyEventCmd[] = [];
    for (const mod of ['ShiftLeft', 'ControlLeft', 'AltLeft', 'MetaLeft'] as ModifierCode[]) {
      if (this.state[mod] !== 'off') {
        this.state[mod] = 'off';
        cmds.push({ code: mod, down: false });
      }
    }
    return cmds;
  }
}

export interface AsciiKeySpec {
  code: string;
  shift: boolean;
}

const ASCII_MAP: Record<string, AsciiKeySpec> = {
  ' ': { code: 'Space', shift: false },
  '\n': { code: 'Enter', shift: false },
  '\t': { code: 'Tab', shift: false },
  '`': { code: 'Backquote', shift: false },
  '~': { code: 'Backquote', shift: true },
  '1': { code: 'Digit1', shift: false },
  '!': { code: 'Digit1', shift: true },
  '2': { code: 'Digit2', shift: false },
  '@': { code: 'Digit2', shift: true },
  '3': { code: 'Digit3', shift: false },
  '#': { code: 'Digit3', shift: true },
  '4': { code: 'Digit4', shift: false },
  $: { code: 'Digit4', shift: true },
  '5': { code: 'Digit5', shift: false },
  '%': { code: 'Digit5', shift: true },
  '6': { code: 'Digit6', shift: false },
  '^': { code: 'Digit6', shift: true },
  '7': { code: 'Digit7', shift: false },
  '&': { code: 'Digit7', shift: true },
  '8': { code: 'Digit8', shift: false },
  '*': { code: 'Digit8', shift: true },
  '9': { code: 'Digit9', shift: false },
  '(': { code: 'Digit9', shift: true },
  '0': { code: 'Digit0', shift: false },
  ')': { code: 'Digit0', shift: true },
  '-': { code: 'Minus', shift: false },
  _: { code: 'Minus', shift: true },
  '=': { code: 'Equal', shift: false },
  '+': { code: 'Equal', shift: true },
  '[': { code: 'BracketLeft', shift: false },
  '{': { code: 'BracketLeft', shift: true },
  ']': { code: 'BracketRight', shift: false },
  '}': { code: 'BracketRight', shift: true },
  '\\': { code: 'Backslash', shift: false },
  '|': { code: 'Backslash', shift: true },
  ';': { code: 'Semicolon', shift: false },
  ':': { code: 'Semicolon', shift: true },
  "'": { code: 'Quote', shift: false },
  '"': { code: 'Quote', shift: true },
  ',': { code: 'Comma', shift: false },
  '<': { code: 'Comma', shift: true },
  '.': { code: 'Period', shift: false },
  '>': { code: 'Period', shift: true },
  '/': { code: 'Slash', shift: false },
  '?': { code: 'Slash', shift: true },
};

for (let c = 97; c <= 122; c++) {
  const lower = String.fromCharCode(c);
  const upper = lower.toUpperCase();
  const code = `Key${upper}`;
  ASCII_MAP[lower] = { code, shift: false };
  ASCII_MAP[upper] = { code, shift: true };
}

/** Maps a single printable ASCII char (or \n, \t) to its US QWERTY physical scancode + Shift flag. */
export function asciiCharToKeySpec(ch: string): AsciiKeySpec | null {
  return ASCII_MAP[ch] ?? null;
}

export type InputAction =
  | { kind: 'key'; code: string; shift: boolean }
  | { kind: 'text'; text: string };

/**
 * Splits a committed IME string into physical scancode actions for ASCII characters
 * and KEYEVENTF_UNICODE text actions for non-ASCII characters (Vietnamese diacritics, emoji).
 */
export function splitTextToActions(text: string): InputAction[] {
  const out: InputAction[] = [];
  let unicodeBuf = '';

  const flushUnicode = () => {
    if (unicodeBuf.length > 0) {
      out.push({ kind: 'text', text: unicodeBuf });
      unicodeBuf = '';
    }
  };

  for (const ch of text) {
    const spec = asciiCharToKeySpec(ch);
    if (spec) {
      flushUnicode();
      out.push({ kind: 'key', code: spec.code, shift: spec.shift });
    } else {
      unicodeBuf += ch;
    }
  }
  flushUnicode();
  return out;
}

export interface KeyboardViewportLayout {
  /** Top coordinate (px) where the special-keys bar sits (right above the system keyboard). */
  barTopPx: number;
  /** Available video stage height (px) above the bar + keyboard. */
  stageHeightPx: number;
  /** Estimated system keyboard height (px). */
  systemKeyboardPx: number;
}

/**
 * Computes exact layout using visualViewport metrics so the special-keys bar sits
 * directly above the iOS/Android system keyboard and the video stage shrinks cleanly above it.
 */
export function computeKeyboardLayout(
  vvHeight: number,
  vvOffsetTop: number,
  layoutHeight: number,
  barHeightPx: number,
): KeyboardViewportLayout {
  const safeVVH = Math.max(120, Math.round(vvHeight));
  const safeOffsetTop = Math.max(0, Math.round(vvOffsetTop));
  const systemKeyboardPx = Math.max(0, Math.round(layoutHeight - (vvHeight + vvOffsetTop)));
  const barTopPx = Math.max(0, safeOffsetTop + safeVVH - barHeightPx);
  const stageHeightPx = Math.max(100, safeVVH - barHeightPx);
  return {
    barTopPx,
    stageHeightPx,
    systemKeyboardPx,
  };
}
