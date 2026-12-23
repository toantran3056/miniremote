export interface RectLike {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface NormPoint {
  x: number; // 0..65535
  y: number; // 0..65535
  inside: boolean;
}

/**
 * Computes the rendered video content box inside a container of size (boxW, boxH)
 * with CSS `object-fit: contain`.
 */
export function computeContainedBox(boxW: number, boxH: number, videoW: number, videoH: number) {
  if (boxW <= 0 || boxH <= 0 || videoW <= 0 || videoH <= 0) {
    return { offsetX: 0, offsetY: 0, drawW: boxW, drawH: boxH };
  }
  const boxRatio = boxW / boxH;
  const vidRatio = videoW / videoH;
  if (vidRatio > boxRatio) {
    // Letterboxed top/bottom
    const drawW = boxW;
    const drawH = boxW / vidRatio;
    return { offsetX: 0, offsetY: (boxH - drawH) / 2, drawW, drawH };
  }
  // Pillarboxed left/right
  const drawH = boxH;
  const drawW = boxH * vidRatio;
  return { offsetX: (boxW - drawW) / 2, offsetY: 0, drawW, drawH };
}

/**
 * Maps browser client coordinates (clientX, clientY) onto normalized 0..65535 video coordinates,
 * accounting for local CSS transform `translate(panX, panY) scale(zoom)` (transform-origin: center)
 * and `object-fit: contain` letterboxing.
 */
export function clientToVideoNorm(
  clientX: number,
  clientY: number,
  stageRect: RectLike,
  videoW: number,
  videoH: number,
  zoom = 1,
  panX = 0,
  panY = 0,
): NormPoint {
  const cx = stageRect.left + stageRect.width / 2;
  const cy = stageRect.top + stageRect.height / 2;

  // Invert translate(panX, panY) scale(zoom) around stage center
  const localX = (clientX - cx - panX) / (zoom || 1) + stageRect.width / 2;
  const localY = (clientY - cy - panY) / (zoom || 1) + stageRect.height / 2;

  const { offsetX, offsetY, drawW, drawH } = computeContainedBox(
    stageRect.width,
    stageRect.height,
    videoW,
    videoH,
  );
  if (drawW <= 0 || drawH <= 0) {
    return { x: 0, y: 0, inside: false };
  }

  const u = (localX - offsetX) / drawW;
  const v = (localY - offsetY) / drawH;
  const inside = u >= 0 && u <= 1 && v >= 0 && v <= 1;

  const clampedU = Math.max(0, Math.min(1, u));
  const clampedV = Math.max(0, Math.min(1, v));
  return {
    x: Math.round(clampedU * 65535),
    y: Math.round(clampedV * 65535),
    inside,
  };
}

/** Applies the stage CSS transform `translate(pan) scale(zoom)` (origin: center) to a stage-relative point. */
export function applyViewTransform(
  p: { x: number; y: number },
  stageW: number,
  stageH: number,
  zoom: number,
  panX: number,
  panY: number,
): { x: number; y: number } {
  return {
    x: stageW / 2 + (p.x - stageW / 2) * zoom + panX,
    y: stageH / 2 + (p.y - stageH / 2) * zoom + panY,
  };
}

/**
 * Converts normalized 0..65535 video coordinates back to stage-relative pixel coordinates
 * (before CSS zoom/pan transform) for rendering the local virtual cursor overlay.
 */
export function videoNormToStagePx(
  normX: number,
  normY: number,
  stageW: number,
  stageH: number,
  videoW: number,
  videoH: number,
): { x: number; y: number } {
  const { offsetX, offsetY, drawW, drawH } = computeContainedBox(stageW, stageH, videoW, videoH);
  return {
    x: offsetX + (Math.max(0, Math.min(65535, normX)) / 65535) * drawW,
    y: offsetY + (Math.max(0, Math.min(65535, normY)) / 65535) * drawH,
  };
}
