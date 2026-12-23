import type { RefObject } from 'preact';
import { useState } from 'preact/hooks';
import { applyViewTransform, videoNormToStagePx } from '../input/coords';

export interface VirtualCursorState {
  x: number;
  y: number;
  visible: boolean;
}

export interface HostCursorState {
  x: number;
  y: number;
  vis: boolean;
  url: string;
  w: number;
  h: number;
  hx: number;
  hy: number;
}

export interface CursorOverlayApi {
  setVirtual: (update: (prev: VirtualCursorState) => VirtualCursorState) => void;
  setHost: (update: (prev: HostCursorState | null) => HostCursorState | null) => void;
}

export interface CursorOverlayProps {
  apiRef: { current: CursorOverlayApi | null };
  stageRef: RefObject<HTMLDivElement | null>;
  videoRef: RefObject<HTMLVideoElement | null>;
  lastLocalPadMoveRef: { current: number };
  view: { scale: number; panX: number; panY: number };
  trackpad: boolean;
  hideHostCursor: boolean;
}

/** Owns the cursor positions, so a pointer move redraws only this element and not the whole viewer. */
export function CursorOverlay({
  apiRef,
  stageRef,
  videoRef,
  lastLocalPadMoveRef,
  view,
  trackpad,
  hideHostCursor,
}: CursorOverlayProps) {
  const [virtual, setVirtual] = useState<VirtualCursorState>({ x: 32768, y: 32768, visible: false });
  const [host, setHost] = useState<HostCursorState | null>(null);
  apiRef.current = { setVirtual, setHost };

  const stage = stageRef.current;
  const video = videoRef.current;
  if (!stage || !video) return null;
  const rect = stage.getBoundingClientRect();
  const toScreen = (x: number, y: number) =>
    applyViewTransform(
      videoNormToStagePx(x, y, rect.width, rect.height, video.videoWidth || rect.width, video.videoHeight || rect.height),
      rect.width,
      rect.height,
      view.scale,
      view.panX,
      view.panY,
    );

  if (host?.vis && host.url && !hideHostCursor) {
    // In Pad mode while actively moving, draw at the instant local position; otherwise where the Host says.
    const useLocal = trackpad && virtual.visible && performance.now() - lastLocalPadMoveRef.current <= 200;
    const p = useLocal ? toScreen(virtual.x, virtual.y) : toScreen(host.x, host.y);
    return (
      <img
        src={host.url}
        alt=""
        style={{
          position: 'fixed',
          left: `${p.x - host.hx}px`,
          top: `${p.y - host.hy}px`,
          width: `${host.w}px`,
          height: `${host.h}px`,
          pointerEvents: 'none',
          zIndex: 26,
        }}
      />
    );
  }
  if (!virtual.visible) return null;
  const p = toScreen(virtual.x, virtual.y);
  return <div style={{ ...dotStyle, left: `${p.x}px`, top: `${p.y}px` }} />;
}

const dotStyle: Record<string, string | number> = {
  position: 'fixed',
  width: 14,
  height: 14,
  marginLeft: -7,
  marginTop: -7,
  borderRadius: '50%',
  border: '2px solid #fff',
  background: 'rgba(37, 99, 235, 0.78)',
  boxShadow: '0 0 6px rgba(0,0,0,0.8)',
  pointerEvents: 'none',
  zIndex: 25,
};
