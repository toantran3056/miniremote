import { describe, expect, it, vi } from 'vitest';
import { clientToVideoNorm, computeContainedBox } from './coords';
import { TouchGestureController } from './touch';

describe('Video coordinate mapping (letterbox + zoom/pan)', () => {
  it('computes contained box for portrait phone showing 16:9 video', () => {
    // Portrait phone 390x844 displaying 1920x1080
    const box = computeContainedBox(390, 844, 1920, 1080);
    expect(box.drawW).toBe(390);
    expect(Math.round(box.drawH)).toBe(219);
    expect(box.offsetX).toBe(0);
    expect(Math.round(box.offsetY)).toBe(312);
  });

  it('maps center of stage to (32768, 32768) regardless of letterbox', () => {
    const pt = clientToVideoNorm(195, 422, { left: 0, top: 0, width: 390, height: 844 }, 1920, 1080);
    expect(pt.inside).toBe(true);
    expect(Math.abs(pt.x - 32768)).toBeLessThan(20);
    expect(Math.abs(pt.y - 32768)).toBeLessThan(20);
  });

  it('accounts for 2x zoom and pan offset accurately', () => {
    // 1000x500 stage with 2:1 video (no letterbox), zoomed 2x, panned +100px right
    // Screen center is (500, 250). Clicking (600, 250) -> inverted to local center (500, 250) -> norm (32768, 32768)
    const pt = clientToVideoNorm(600, 250, { left: 0, top: 0, width: 1000, height: 500 }, 2000, 1000, 2, 100, 0);
    expect(pt.inside).toBe(true);
    expect(Math.abs(pt.x - 32768)).toBeLessThan(5);
    expect(Math.abs(pt.y - 32768)).toBeLessThan(5);
  });
});

describe('TouchGestureController state machine', () => {
  const stage = { left: 0, top: 0, width: 400, height: 800 };

  it('trackpad: 1-finger tap emits left click, 2-finger tap emits right click', () => {
    let t = 1000;
    const moves: Array<[number, number]> = [];
    const btns: Array<[number, boolean]> = [];
    const wheels: Array<[number, number]> = [];
    const ctrl = new TouchGestureController(
      {
        onMove: (x, y) => moves.push([x, y]),
        onButton: (b, d) => btns.push([b, d]),
        onWheel: (dx, dy) => wheels.push([dx, dy]),
        onZoomPan: () => {},
        now: () => t,
      },
      'trackpad',
    );

    // 1-finger tap -> left click
    ctrl.onStart([{ id: 1, clientX: 100, clientY: 100 }], stage, 1920, 1080);
    t += 80;
    ctrl.onEnd([]);
    expect(btns).toEqual([
      [0, true],
      [0, false],
    ]);

    // 2-finger tap -> right click
    btns.length = 0;
    ctrl.onStart(
      [
        { id: 1, clientX: 100, clientY: 100 },
        { id: 2, clientX: 160, clientY: 100 },
      ],
      stage,
      1920,
      1080,
    );
    t += 90;
    ctrl.onEnd([]);
    expect(btns).toEqual([
      [2, true],
      [2, false],
    ]);
  });

  it('trackpad: 1-finger drag moves cursor relatively, 2-finger drag scrolls', () => {
    let t = 1000;
    const moves: Array<[number, number]> = [];
    const wheels: Array<[number, number]> = [];
    const ctrl = new TouchGestureController(
      {
        onMove: (x, y) => moves.push([x, y]),
        onButton: () => {},
        onWheel: (dx, dy) => wheels.push([dx, dy]),
        onZoomPan: () => {},
        now: () => t,
      },
      'trackpad',
    );

    ctrl.onStart([{ id: 1, clientX: 100, clientY: 100 }], stage, 1920, 1080);
    ctrl.onMove([{ id: 1, clientX: 130, clientY: 110 }], stage, 1920, 1080);
    ctrl.onEnd([]);
    expect(moves.length).toBe(1);
    expect(moves[0][0]).toBeGreaterThan(32768);
    expect(moves[0][1]).toBeGreaterThan(32768);

    ctrl.onStart(
      [
        { id: 1, clientX: 100, clientY: 200 },
        { id: 2, clientX: 150, clientY: 200 },
      ],
      stage,
      1920,
      1080,
    );
    ctrl.onMove(
      [
        { id: 1, clientX: 100, clientY: 230 },
        { id: 2, clientX: 150, clientY: 230 },
      ],
      stage,
      1920,
      1080,
    );
    ctrl.onEnd([]);
    expect(wheels.length).toBe(1);
    expect(wheels[0][1]).toBeGreaterThan(0);
  });

  it('trackpad: long-press then drag emits left-down, moves, then left-up', () => {
    vi.useFakeTimers();
    const btns: Array<[number, boolean]> = [];
    const ctrl = new TouchGestureController(
      {
        onMove: () => {},
        onButton: (b, d) => btns.push([b, d]),
        onWheel: () => {},
        onZoomPan: () => {},
      },
      'trackpad',
    );

    ctrl.onStart([{ id: 1, clientX: 100, clientY: 100 }], stage, 1920, 1080);
    vi.advanceTimersByTime(350);
    expect(btns).toEqual([[0, true]]);
    ctrl.onMove([{ id: 1, clientX: 150, clientY: 120 }], stage, 1920, 1080);
    ctrl.onEnd([]);
    expect(btns).toEqual([
      [0, true],
      [0, false],
    ]);
    vi.useRealTimers();
  });

  it('trackpad: isotropic sensitivity produces identical Host pixel travel on X and Y in portrait and landscape', () => {
    const portrait = { left: 0, top: 0, width: 390, height: 844 };
    const landscape = { left: 0, top: 0, width: 844, height: 390 };
    const hostW = 1920;
    const hostH = 1080;

    const measureHostPx = (stageRect: typeof portrait, dx: number, dy: number, sens = 1.5) => {
      let lastX = 32768;
      let lastY = 32768;
      const ctrl = new TouchGestureController(
        {
          onMove: (x, y) => {
            lastX = x;
            lastY = y;
          },
          onButton: () => {},
          onWheel: () => {},
          onZoomPan: () => {},
        },
        'trackpad',
      );
      ctrl.setSensitivity(sens);
      ctrl.onStart([{ id: 1, clientX: 100, clientY: 100 }], stageRect, hostW, hostH);
      ctrl.onMove([{ id: 1, clientX: 100 + dx, clientY: 100 + dy }], stageRect, hostW, hostH);
      ctrl.onEnd([]);
      return {
        pxX: ((lastX - 32768) / 65535) * hostW,
        pxY: ((lastY - 32768) / 65535) * hostH,
      };
    };

    const pX = measureHostPx(portrait, 40, 0).pxX;
    const pY = measureHostPx(portrait, 0, 40).pxY;
    const lX = measureHostPx(landscape, 40, 0).pxX;
    const lY = measureHostPx(landscape, 0, 40).pxY;

    expect(Math.abs(pX - pY)).toBeLessThan(2);
    expect(Math.abs(lX - lY)).toBeLessThan(2);
    expect(Math.abs(pX - lX)).toBeLessThan(2);
    expect(Math.abs(pY - lY)).toBeLessThan(2);
  });
});
