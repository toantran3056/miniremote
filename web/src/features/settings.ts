import { DEFAULT_MQTT_BROKERS, DEFAULT_NOSTR_RELAYS } from '../signal/defaults';
import type { Lang } from './i18n';
import { isQualityPreset, type QualityPreset } from './quality';

export const APP_VERSION = '0.8.1';

export type DefaultTouchPref = 'auto' | 'trackpad' | 'direct';

export interface AppSettings {
  nostrRelays: string[];
  mqttBrokers: string[];
  defaultTouchMode: DefaultTouchPref;
  trackpadSensitivity: number;
  lang: Lang;
  qualityPreset: QualityPreset;
  showTouchDebug: boolean;
  autoReadClipboardOnReturn: boolean;
}

const STORAGE_KEY = 'miniremote.settings.v1';

export function defaultSettings(): AppSettings {
  return {
    nostrRelays: [...DEFAULT_NOSTR_RELAYS],
    mqttBrokers: [...DEFAULT_MQTT_BROKERS],
    defaultTouchMode: 'auto',
    trackpadSensitivity: 1.2,
    lang: 'vi',
    qualityPreset: 'auto',
    showTouchDebug: false,
    autoReadClipboardOnReturn: true,
  };
}

export function loadSettings(): AppSettings {
  const base = defaultSettings();
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return base;
    const parsed = JSON.parse(raw) as Partial<AppSettings>;
    return {
      nostrRelays:
        Array.isArray(parsed.nostrRelays) && parsed.nostrRelays.length > 0
          ? parsed.nostrRelays.filter((x) => typeof x === 'string' && x.trim().length > 0)
          : base.nostrRelays,
      mqttBrokers:
        Array.isArray(parsed.mqttBrokers) && parsed.mqttBrokers.length > 0
          ? parsed.mqttBrokers.filter((x) => typeof x === 'string' && x.trim().length > 0)
          : base.mqttBrokers,
      defaultTouchMode:
        parsed.defaultTouchMode === 'auto' ||
        parsed.defaultTouchMode === 'trackpad' ||
        parsed.defaultTouchMode === 'direct'
          ? parsed.defaultTouchMode
          : base.defaultTouchMode,
      trackpadSensitivity:
        typeof parsed.trackpadSensitivity === 'number' &&
        Number.isFinite(parsed.trackpadSensitivity) &&
        parsed.trackpadSensitivity >= 0.5 &&
        parsed.trackpadSensitivity <= 3.0
          ? parsed.trackpadSensitivity
          : base.trackpadSensitivity,
      lang: parsed.lang === 'en' ? 'en' : 'vi',
      qualityPreset: isQualityPreset(parsed.qualityPreset) ? parsed.qualityPreset : base.qualityPreset,
      showTouchDebug: Boolean(parsed.showTouchDebug),
      autoReadClipboardOnReturn:
        typeof parsed.autoReadClipboardOnReturn === 'boolean'
          ? parsed.autoReadClipboardOnReturn
          : base.autoReadClipboardOnReturn,
    };
  } catch {
    return base;
  }
}

export function saveSettings(s: AppSettings): void {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(s));
  } catch {
    // ignore private mode / quota errors
  }
}
