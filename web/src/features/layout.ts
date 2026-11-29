export interface Point2D {
  x: number;
  y: number;
}

export interface ViewportSize {
  width: number;
  height: number;
}

export interface SafeAreaInsets {
  top: number;
  right: number;
  bottom: number;
  left: number;
}

/**
 * Clamps the draggable floating toolbar button (FAB) inside the visible viewport,
 * respecting iOS/Android safe-area insets (notch, Dynamic Island, home indicator)
 * across landscape <-> portrait rotations.
 */
export function clampFabPosition(
  pos: Point2D,
  viewport: ViewportSize,
  safe: SafeAreaInsets = { top: 0, right: 0, bottom: 0, left: 0 },
  fabSize = 44,
  margin = 8,
): Point2D {
  const minX = Math.max(0, safe.left + margin);
  const maxX = Math.max(minX, viewport.width - safe.right - fabSize - margin);
  const minY = Math.max(0, safe.top + margin);
  const maxY = Math.max(minY, viewport.height - safe.bottom - fabSize - margin);

  return {
    x: Math.round(Math.min(maxX, Math.max(minX, pos.x))),
    y: Math.round(Math.min(maxY, Math.max(minY, pos.y))),
  };
}

/**
 * Reads the current visual viewport dimensions (falling back to window.innerWidth/Height).
 */
export function getViewportSize(): ViewportSize {
  if (typeof window === 'undefined') return { width: 390, height: 844 };
  const vv = window.visualViewport;
  return {
    width: Math.round(vv?.width || window.innerWidth || 390),
    height: Math.round(vv?.height || window.innerHeight || 844),
  };
}

/**
 * Reads CSS env(safe-area-inset-*) values in pixels via CSS custom properties on :root.
 */
export function getSafeAreaInsets(): SafeAreaInsets {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return { top: 0, right: 0, bottom: 0, left: 0 };
  }
  const cs = getComputedStyle(document.documentElement);
  const parse = (prop: string) => {
    const v = Number.parseFloat(cs.getPropertyValue(prop));
    return Number.isFinite(v) && v > 0 ? v : 0;
  };
  return {
    top: parse('--sat'),
    right: parse('--sar'),
    bottom: parse('--sab'),
    left: parse('--sal'),
  };
}
