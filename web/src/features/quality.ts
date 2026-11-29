export type QualityPreset = 'auto' | 'smooth' | 'sharp' | 'saver';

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
    descVi: '1080p30 khi P2P, 720p20 khi qua trung gian',
    descEn: '1080p30 on P2P, 720p20 on relay',
  },
  {
    id: 'smooth',
    labelVi: 'Mượt 720p60',
    labelEn: 'Smooth 720p60',
    shortVi: '720p60',
    shortEn: '720p60',
    descVi: 'Ưu tiên 60 fps, độ trễ thấp',
    descEn: 'Prioritize 60 fps and low latency',
  },
  {
    id: 'sharp',
    labelVi: 'Nét 1080p',
    labelEn: 'Sharp 1080p',
    shortVi: '1080p',
    shortEn: '1080p',
    descVi: 'Full HD 1080p, chữ rõ nét (4 Mbps)',
    descEn: 'Full HD 1080p, crisp text (4 Mbps)',
  },
  {
    id: 'saver',
    labelVi: 'Tiết kiệm',
    labelEn: 'Data Saver',
    shortVi: 'Tiết kiệm',
    shortEn: 'Saver',
    descVi: '720p 15 fps, ~500 kbps (tiết kiệm 4G/5G)',
    descEn: '720p 15 fps, ~500 kbps (save mobile data)',
  },
];

export function isQualityPreset(v: unknown): v is QualityPreset {
  return v === 'auto' || v === 'smooth' || v === 'sharp' || v === 'saver';
}

export function buildQualityCommand(preset: QualityPreset): { t: 'quality'; preset: QualityPreset } {
  return { t: 'quality', preset };
}
