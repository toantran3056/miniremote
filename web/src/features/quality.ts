export type QualityPreset = 'auto' | 'ultra' | 'fast' | 'balanced' | 'sharp';

export interface QualityOption {
  id: QualityPreset;
  labelVi: string;
  labelEn: string;
  shortVi: string;
  shortEn: string;
  descVi: string;
  descEn: string;
}

export const QUALITY_OPTIONS: QualityOption[] = [
  {
    id: 'auto',
    labelVi: 'Tự động',
    labelEn: 'Auto',
    shortVi: 'Auto',
    shortEn: 'Auto',
    descVi: 'Điện thoại: Nhanh 720p60 · Tablet: Cân bằng · Máy tính: Nét',
    descEn: 'Phone: Fast 720p60 · Tablet: Balanced · Desktop: Sharp',
  },
  {
    id: 'ultra',
    labelVi: 'Siêu nhanh (540p60)',
    labelEn: 'Ultra Fast (540p60)',
    shortVi: '540p60',
    shortEn: '540p60',
    descVi: '960×540, 60 fps, ~1.2 Mbps — phản hồi tối đa',
    descEn: '960×540, 60 fps, ~1.2 Mbps — lowest latency',
  },
  {
    id: 'fast',
    labelVi: 'Nhanh (720p60)',
    labelEn: 'Fast (720p60)',
    shortVi: '720p60',
    shortEn: '720p60',
    descVi: '1280×720, 60 fps, ~2 Mbps — mặc định cho điện thoại',
    descEn: '1280×720, 60 fps, ~2 Mbps — default for phones',
  },
  {
    id: 'balanced',
    labelVi: 'Cân bằng (900p)',
    labelEn: 'Balanced (900p)',
    shortVi: '900p',
    shortEn: '900p',
    descVi: '1600×900, 45 fps, ~3 Mbps',
    descEn: '1600×900, 45 fps, ~3 Mbps',
  },
  {
    id: 'sharp',
    labelVi: 'Nét (1080p)',
    labelEn: 'Sharp (1080p)',
    shortVi: '1080p',
    shortEn: '1080p',
    descVi: '1920×1080, 30 fps, ~4 Mbps — đọc chữ nhỏ rõ nét',
    descEn: '1920×1080, 30 fps, ~4 Mbps — crisp small text',
  },
];

export function isQualityPreset(v: unknown): v is QualityPreset {
  return v === 'auto' || v === 'ultra' || v === 'fast' || v === 'balanced' || v === 'sharp';
}

export function resolveEffectiveQuality(
  preset: QualityPreset,
  screenWidth = typeof window !== 'undefined' ? Math.min(window.screen.width, window.screen.height) : 390,
): Exclude<QualityPreset, 'auto'> {
  if (preset !== 'auto') return preset;
  if (screenWidth < 768) return 'fast';
  if (screenWidth < 1200) return 'balanced';
  return 'sharp';
}

export function buildQualityCommand(
  preset: QualityPreset,
  screenWidth?: number,
): { t: 'quality'; preset: Exclude<QualityPreset, 'auto'> } {
  return { t: 'quality', preset: resolveEffectiveQuality(preset, screenWidth) };
}
