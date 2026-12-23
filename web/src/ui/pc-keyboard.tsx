import { useEffect, useRef, useState } from 'preact/hooks';
import {
  type KeyEventCmd,
  type ModifierCode,
  PC_EXTRA_ROW,
  PC_KEYBOARD_ROWS,
  type StickyModSnapshot,
  type VirtualKeyDef,
} from '../input/virtual-keyboard';

export interface PcKeyboardProps {
  mods: StickyModSnapshot;
  isWinlogon: boolean;
  onToggleModifier: (mod: ModifierCode) => void;
  onToggleCaps: () => void;
  onPressKey: (code: string) => void;
  /** Called repeatedly while a key is held. */
  onRepeatKey: (code: string) => void;
  onSendCombo: (keys: string[]) => void;
  onSendSas: () => void;
  onSwitchToMobile: () => void;
  onHide: () => void;
  onHeightChange?: (heightPx: number) => void;
}

const REPEAT_DELAY_MS = 450;
const REPEAT_INTERVAL_MS = 45;

export function PcKeyboard({
  mods,
  isWinlogon,
  onToggleModifier,
  onToggleCaps,
  onPressKey,
  onRepeatKey,
  onSendCombo,
  onSendSas,
  onSwitchToMobile,
  onHide,
  onHeightChange,
}: PcKeyboardProps) {
  const [landscape, setLandscape] = useState(
    typeof window !== 'undefined' ? window.innerWidth > window.innerHeight : false,
  );

  useEffect(() => {
    const onResize = () => setLandscape(window.innerWidth > window.innerHeight);
    window.addEventListener('resize', onResize);
    window.addEventListener('orientationchange', onResize);
    return () => {
      window.removeEventListener('resize', onResize);
      window.removeEventListener('orientationchange', onResize);
    };
  }, []);

  const shiftActive = mods.ShiftLeft !== 'off';
  const kbHeight = landscape
    ? Math.min(220, Math.round((typeof window !== 'undefined' ? window.innerHeight : 400) * 0.48))
    : Math.max(255, Math.min(340, Math.round((typeof window !== 'undefined' ? window.innerHeight : 800) * 0.4)));

  useEffect(() => {
    onHeightChange?.(kbHeight);
    return () => onHeightChange?.(0);
  }, [kbHeight]);

  const repeatTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => {
    const stop = () => {
      if (repeatTimerRef.current) clearTimeout(repeatTimerRef.current);
      repeatTimerRef.current = null;
    };
    const events = ['pointerup', 'pointercancel', 'blur'] as const;
    for (const ev of events) window.addEventListener(ev, stop, true);
    return () => {
      stop();
      for (const ev of events) window.removeEventListener(ev, stop, true);
    };
  }, []);
  const startRepeat = (code: string) => {
    if (repeatTimerRef.current) clearTimeout(repeatTimerRef.current);
    const tick = () => {
      onRepeatKey(code);
      repeatTimerRef.current = setTimeout(tick, REPEAT_INTERVAL_MS);
    };
    repeatTimerRef.current = setTimeout(tick, REPEAT_DELAY_MS);
  };

  const vibrate = () => {
    try {
      navigator.vibrate?.(8);
    } catch {
      // ignore on iOS
    }
  };

  const handleKeyDown = (k: VirtualKeyDef) => {
    vibrate();
    if (k.isSas) {
      onSendSas();
      return;
    }
    if (k.combo) {
      onSendCombo(k.combo);
      return;
    }
    if (k.modifier) {
      onToggleModifier(k.modifier);
      return;
    }
    if (k.isCaps) {
      onToggleCaps();
      return;
    }
    onPressKey(k.code);
    startRepeat(k.code);
  };

  const keyLabel = (k: VirtualKeyDef): string => {
    if (!k.shiftLabel) return k.label;
    const isLetter = k.code.startsWith('Key');
    if (isLetter) {
      const upper = shiftActive !== mods.capsLock;
      return upper ? k.shiftLabel : k.label;
    }
    return shiftActive ? k.shiftLabel : k.label;
  };

  const keyBg = (k: VirtualKeyDef): string => {
    if (k.modifier) {
      const st = mods[k.modifier];
      if (st === 'locked') return '#0284c7';
      if (st === 'oneshot') return '#2563eb';
      return '#334155';
    }
    if (k.isCaps && mods.capsLock) return '#0284c7';
    if (k.width && k.width > 1.1 && k.code !== 'Space') return '#334155';
    return '#1e293b';
  };

  return (
    <div
      style={{
        ...styles.root,
        height: `${kbHeight}px`,
      }}
      onTouchStart={(e) => e.stopPropagation()}
      onPointerDown={(e) => {
        e.preventDefault();
        e.stopPropagation();
      }}
    >
      {/* Header strip: Winlogon hint + scrollable Esc/F1-F12/Nav + Mode switch + Hide */}
      <div style={styles.headerRow}>
        {isWinlogon && <span style={styles.winlogonHint}>🔒 Dùng bàn phím này để gõ mật khẩu</span>}
        <div style={styles.extraScroll}>
          {PC_EXTRA_ROW.map((k) => (
            <button
              key={k.code}
              type="button"
              style={styles.extraChip}
              onPointerDown={(e) => {
                e.preventDefault();
                e.stopPropagation();
                handleKeyDown(k);
              }}
            >
              {k.label}
            </button>
          ))}
        </div>
        <button
          type="button"
          style={styles.modeBtn}
          onClick={(e) => {
            e.stopPropagation();
            onSwitchToMobile();
          }}
          title="Chuyển sang Bàn phím điện thoại (gõ tiếng Việt)"
        >
          📱 ĐT
        </button>
        <button
          type="button"
          style={styles.hideBtn}
          onPointerDown={(e) => {
            e.preventDefault();
            e.stopPropagation();
            onHide();
          }}
          title="Ẩn bàn phím"
        >
          ⌄
        </button>
      </div>

      {/* Main 5 QWERTY US rows */}
      <div style={styles.rowsWrap}>
        {PC_KEYBOARD_ROWS.map((row, rIdx) => (
          <div key={rIdx} style={styles.keyRow}>
            {row.map((k) => {
              const modState = k.modifier ? mods[k.modifier] : 'off';
              return (
                <button
                  key={k.code}
                  type="button"
                  style={{
                    ...styles.keyBtn,
                    flex: k.width ?? 1,
                    background: keyBg(k),
                    borderColor:
                      modState === 'locked' || (k.isCaps && mods.capsLock)
                        ? '#38bdf8'
                        : modState === 'oneshot'
                          ? '#60a5fa'
                          : '#475569',
                    fontSize: landscape ? '0.72rem' : k.label.length > 2 ? '0.68rem' : '0.84rem',
                  }}
                  onPointerDown={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    handleKeyDown(k);
                  }}
                >
                  <span>{keyLabel(k)}</span>
                  {(modState === 'locked' || (k.isCaps && mods.capsLock)) && <span style={styles.lockDot} />}
                </button>
              );
            })}
          </div>
        ))}
      </div>
    </div>
  );
}

export type { KeyEventCmd };

const styles: Record<string, Record<string, string | number>> = {
  root: {
    position: 'fixed',
    left: 0,
    right: 0,
    bottom: 0,
    zIndex: 1150,
    background: 'rgba(15, 23, 42, 0.98)',
    borderTop: '1px solid #334155',
    padding: '4px 4px calc(env(safe-area-inset-bottom, 0px) + 4px) 4px',
    display: 'flex',
    flexDirection: 'column',
    gap: 4,
    boxSizing: 'border-box',
    userSelect: 'none',
    WebkitUserSelect: 'none',
    touchAction: 'manipulation',
  },
  headerRow: {
    display: 'flex',
    alignItems: 'center',
    gap: 4,
    minHeight: 30,
  },
  winlogonHint: {
    fontSize: '0.7rem',
    color: '#fde68a',
    background: '#78350f',
    padding: '3px 6px',
    borderRadius: 6,
    whiteSpace: 'nowrap',
    flexShrink: 0,
  },
  extraScroll: {
    flex: 1,
    display: 'flex',
    gap: 4,
    overflowX: 'auto',
    WebkitOverflowScrolling: 'touch',
    scrollbarWidth: 'none',
  },
  extraChip: {
    background: '#1e293b',
    color: '#e2e8f0',
    border: '1px solid #475569',
    borderRadius: 6,
    padding: '4px 8px',
    fontSize: '0.72rem',
    fontWeight: 600,
    whiteSpace: 'nowrap',
    flexShrink: 0,
    cursor: 'pointer',
  },
  modeBtn: {
    background: '#0f172a',
    color: '#93c5fd',
    border: '1px solid #3b82f6',
    borderRadius: 6,
    padding: '4px 7px',
    fontSize: '0.72rem',
    fontWeight: 700,
    whiteSpace: 'nowrap',
    flexShrink: 0,
    cursor: 'pointer',
  },
  hideBtn: {
    background: '#334155',
    color: '#f8fafc',
    border: '1px solid #475569',
    borderRadius: 6,
    padding: '4px 9px',
    fontSize: '0.84rem',
    fontWeight: 700,
    flexShrink: 0,
    cursor: 'pointer',
  },
  rowsWrap: {
    flex: 1,
    display: 'flex',
    flexDirection: 'column',
    gap: 4,
  },
  keyRow: {
    flex: 1,
    display: 'flex',
    gap: 3,
  },
  keyBtn: {
    position: 'relative',
    color: '#f8fafc',
    border: '1px solid #475569',
    borderRadius: 6,
    padding: 0,
    fontWeight: 600,
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    cursor: 'pointer',
    minWidth: 0,
  },
  lockDot: {
    position: 'absolute',
    top: 3,
    right: 4,
    width: 5,
    height: 5,
    borderRadius: '50%',
    background: '#38bdf8',
  },
};
