import { clientToVideoNorm, type RectLike } from './coords';
import { domScrollToHostWheel } from './wheel';

export type TouchMode = 'trackpad' | 'direct' | 'zoom';

export interface SimpleTouch {
  id: number;
  clientX: number;
  clientY: number;
}

export interface TouchCallbacks {
  onMove: (normX: number, normY: number) => void;
  onButton: (btn: number, down: boolean) => void;
  onWheel: (dx: number, dy: number) => void;
  onZoomPan: (zoom: number, panX: number, panY: number) => void;
  now?: () => number;
}

/**
 * Pure, testable state machine for mobile touch input:
 * - trackpad: 1-finger relative move (with acceleration), tap=left click, double-tap=double-click,
 *             long-press+drag=drag-and-drop, 2-finger tap=right click, 2-finger drag=scroll.
 * - direct:   tap=click at exact point, drag=left-drag, long-press=right click.
 * - zoom:     pinch-zoom & 1-finger pan (isolated from mouse gestures to avoid conflicts).
 */
export class TouchGestureController {
  mode: TouchMode = 'trackpad';
  sensitivity = 1.2;
  cursorX = 32768;
  cursorY = 32768;
  zoom = 1;
  panX = 0;
  panY = 0;

  private readonly cb: TouchCallbacks;
  private readonly nowFn: () => number;

  private activeTouches = new Map<number, SimpleTouch>();
  private gestureStartAt = 0;
  private maxTouchCount = 0;
  private startX = 0;
  private startY = 0;
  private lastX = 0;
  private lastY = 0;
  private movedDist = 0;
  private isDraggingLeft = false;
  private longPressTriggered = false;
  private longPressTimer: ReturnType<typeof setTimeout> | null = null;
  private lastTapAt = 0;

  // Zoom mode state
  private origZoom = 1;
  private origPanX = 0;
  private origPanY = 0;
  private pinchStartDist = 1;

  constructor(cb: TouchCallbacks, initialMode: TouchMode = 'trackpad') {
    this.cb = cb;
    this.nowFn = cb.now ?? (() => Date.now());
    this.mode = initialMode;
  }

  setSensitivity(val: number): void {
    this.sensitivity = Math.max(0.5, Math.min(3.0, Number.isFinite(val) ? val : 1.2));
  }

  setMode(mode: TouchMode): void {
    this.cancelTimers();
    if (this.isDraggingLeft) {
      this.isDraggingLeft = false;
      this.cb.onButton(0, false);
    }
    this.mode = mode;
  }

  /** Forgets zoom/pan (call when the view itself was reset, e.g. after rotation). */
  resetView(): void {
    this.zoom = 1;
    this.panX = 0;
    this.panY = 0;
  }

  private cancelTimers(): void {
    if (this.longPressTimer) {
      clearTimeout(this.longPressTimer);
      this.longPressTimer = null;
    }
  }

  onStart(touches: SimpleTouch[], stageRect: RectLike, videoW: number, videoH: number): void {
    this.cancelTimers();
    this.activeTouches.clear();
    for (const t of touches) this.activeTouches.set(t.id, t);

    const n = touches.length;
    const now = this.nowFn();
    if (n === 1) {
      this.gestureStartAt = now;
      this.maxTouchCount = 1;
      this.startX = touches[0].clientX;
      this.startY = touches[0].clientY;
      this.lastX = this.startX;
      this.lastY = this.startY;
      this.movedDist = 0;
      this.longPressTriggered = false;

      if (this.mode === 'zoom') {
        if (now - this.lastTapAt < 280) {
          this.zoom = 1;
          this.panX = 0;
          this.panY = 0;
          this.cb.onZoomPan(1, 0, 0);
          this.lastTapAt = 0;
          return;
        }
        this.lastTapAt = now;
        this.origPanX = this.panX;
        this.origPanY = this.panY;
        return;
      }

      if (this.mode === 'direct') {
        const pt = clientToVideoNorm(
          touches[0].clientX,
          touches[0].clientY,
          stageRect,
          videoW,
          videoH,
          this.zoom,
          this.panX,
          this.panY,
        );
        this.cursorX = pt.x;
        this.cursorY = pt.y;
        this.cb.onMove(this.cursorX, this.cursorY);

        this.longPressTimer = setTimeout(() => {
          if (this.movedDist < 12 && this.activeTouches.size === 1) {
            this.longPressTriggered = true;
            this.cb.onButton(2, true);
            this.cb.onButton(2, false);
          }
        }, 450);
        return;
      }

      // Trackpad mode: long-press (320ms) starts left-button drag-and-drop
      this.longPressTimer = setTimeout(() => {
        if (this.movedDist < 10 && this.activeTouches.size === 1) {
          this.longPressTriggered = true;
          this.isDraggingLeft = true;
          this.cb.onButton(0, true);
        }
      }, 320);
    } else if (n === 2) {
      this.maxTouchCount = Math.max(this.maxTouchCount, 2);
      this.gestureStartAt = now;
      this.movedDist = 0;
      const mx = (touches[0].clientX + touches[1].clientX) / 2;
      const my = (touches[0].clientY + touches[1].clientY) / 2;
      this.startX = mx;
      this.startY = my;
      this.lastX = mx;
      this.lastY = my;

      if (this.mode === 'zoom') {
        this.pinchStartDist =
          Math.hypot(touches[0].clientX - touches[1].clientX, touches[0].clientY - touches[1].clientY) || 1;
        this.origZoom = this.zoom;
      }
    }
  }

  onMove(touches: SimpleTouch[], stageRect: RectLike, videoW: number, videoH: number): void {
    this.activeTouches.clear();
    for (const t of touches) this.activeTouches.set(t.id, t);

    if (this.mode === 'zoom') {
      if (touches.length === 1 && this.zoom > 1) {
        this.panX = this.origPanX + (touches[0].clientX - this.startX);
        this.panY = this.origPanY + (touches[0].clientY - this.startY);
        this.cb.onZoomPan(this.zoom, this.panX, this.panY);
      } else if (touches.length === 2) {
        const dist =
          Math.hypot(touches[0].clientX - touches[1].clientX, touches[0].clientY - touches[1].clientY) || 1;
        this.zoom = Math.max(1, Math.min(4, this.origZoom * (dist / this.pinchStartDist)));
        if (this.zoom <= 1.02) {
          this.zoom = 1;
          this.panX = 0;
          this.panY = 0;
        }
        this.cb.onZoomPan(this.zoom, this.panX, this.panY);
      }
      return;
    }

    if (touches.length === 1 && this.maxTouchCount === 1) {
      const dx = touches[0].clientX - this.lastX;
      const dy = touches[0].clientY - this.lastY;
      this.lastX = touches[0].clientX;
      this.lastY = touches[0].clientY;
      this.movedDist += Math.hypot(dx, dy);

      if (this.movedDist > 10) {
        this.cancelTimers();
      }

      if (this.mode === 'trackpad') {
        const speed = Math.hypot(dx, dy);
        const accel = 1.0 + Math.min(speed * 0.035, 1.6);
        // Isotropic Host-pixel scaling: identical sensitivity on X and Y, independent of portrait vs landscape
        const hostW = Math.max(320, videoW || 1920);
        const hostH = Math.max(240, videoH || 1080);
        const hostPxPerTouchPx = 3.0 * this.sensitivity * accel;
        const dNormX = ((dx * hostPxPerTouchPx) / hostW) * 65535;
        const dNormY = ((dy * hostPxPerTouchPx) / hostH) * 65535;
        this.cursorX = Math.max(0, Math.min(65535, this.cursorX + dNormX));
        this.cursorY = Math.max(0, Math.min(65535, this.cursorY + dNormY));
        this.cb.onMove(Math.round(this.cursorX), Math.round(this.cursorY));
      } else if (this.mode === 'direct' && !this.longPressTriggered) {
        if (!this.isDraggingLeft && this.movedDist > 10) {
          this.isDraggingLeft = true;
          this.cb.onButton(0, true);
        }
        const pt = clientToVideoNorm(
          touches[0].clientX,
          touches[0].clientY,
          stageRect,
          videoW,
          videoH,
          this.zoom,
          this.panX,
          this.panY,
        );
        this.cursorX = pt.x;
        this.cursorY = pt.y;
        this.cb.onMove(this.cursorX, this.cursorY);
      }
    } else if (touches.length === 2 && this.mode === 'trackpad') {
      const mx = (touches[0].clientX + touches[1].clientX) / 2;
      const my = (touches[0].clientY + touches[1].clientY) / 2;
      const dx = mx - this.lastX;
      const dy = my - this.lastY;
      this.lastX = mx;
      this.lastY = my;
      this.movedDist += Math.hypot(dx, dy);

      if (this.movedDist > 8) {
        // Natural scrolling: dragging 2 fingers down (dy > 0) pulls content down -> scroll UP (DOM scrollY < 0)
        const wheel = domScrollToHostWheel(dx * 3, -dy * 3);
        this.cb.onWheel(wheel.dx, wheel.dy);
      }
    }
  }

  onEnd(remainingTouches: SimpleTouch[]): void {
    this.cancelTimers();
    const prevCount = this.activeTouches.size;
    this.activeTouches.clear();
    for (const t of remainingTouches) this.activeTouches.set(t.id, t);

    if (remainingTouches.length > 0) return;

    if (this.isDraggingLeft) {
      this.isDraggingLeft = false;
      this.cb.onButton(0, false);
      return;
    }

    if (this.mode === 'zoom' || this.longPressTriggered) {
      return;
    }

    const elapsed = this.nowFn() - this.gestureStartAt;
    if (this.maxTouchCount === 2 && elapsed < 300 && this.movedDist < 16 && this.mode === 'trackpad') {
      // 2-finger tap = right click
      this.cb.onButton(2, true);
      this.cb.onButton(2, false);
      return;
    }

    if (this.maxTouchCount === 1 && prevCount >= 1 && elapsed < 260 && this.movedDist < 12) {
      // Single tap = left click (double-tap naturally emits two fast clicks -> Windows double-click!)
      this.cb.onButton(0, true);
      this.cb.onButton(0, false);
    }
  }
}
