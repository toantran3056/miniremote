export const WINDOWS_WHEEL_DELTA = 120;

const PIXEL_TO_WHEEL_DELTA = 1.2; // 100px Chrome notch -> 120 WHEEL_DELTA
const LINE_TO_WHEEL_DELTA = 40; // 3 lines (Windows default) -> 120 WHEEL_DELTA
const PAGE_TO_WHEEL_DELTA = 360; // 1 page -> 3 notches

export interface WheelEventLike {
  deltaX: number;
  deltaY: number;
  deltaMode?: number;
}

/**
 * Single source of truth converting DOM scroll deltas (+scrollY = scroll down, +scrollX = scroll right)
 * into Windows SendInput WHEEL_DELTA units (+dy = scroll UP, -dy = scroll DOWN, +dx = scroll RIGHT).
 */
export function domScrollToHostWheel(scrollX: number, scrollY: number): { dx: number; dy: number } {
  const dx = Number.isFinite(scrollX) && scrollX !== 0 ? scrollX : 0;
  const dy = Number.isFinite(scrollY) && scrollY !== 0 ? -scrollY : 0;
  return { dx, dy };
}

/**
 * Normalizes a DOM WheelEvent across deltaMode (0=pixel, 1=line, 2=page)
 * and converts sign to Windows WHEEL_DELTA (+dy = up, -dy = down).
 */
export function wheelEventToHostDelta(e: WheelEventLike): { dx: number; dy: number } {
  let scale = PIXEL_TO_WHEEL_DELTA;
  if (e.deltaMode === 1) {
    scale = LINE_TO_WHEEL_DELTA;
  } else if (e.deltaMode === 2) {
    scale = PAGE_TO_WHEEL_DELTA;
  }
  return domScrollToHostWheel(e.deltaX * scale, e.deltaY * scale);
}
