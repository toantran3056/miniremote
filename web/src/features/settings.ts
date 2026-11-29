import { type RelayPolicy, getSavedRelayPolicy, setSavedRelayPolicy } from '../rtc/session';
import { DEFAULT_MQTT_BROKERS, DEFAULT_NOSTR_RELAYS } from '../signal/defaults';
import type { Lang } from './i18n';
import { isQualityPreset, type QualityPreset } from './quality';

export const APP_VERSION = '0.5.0';

export type DefaultTouchPref = 'auto' | 'trackpad' | 'direct';

export interface AppSettings {
  relayPolicy: RelayPolicy;
  nostrRelays: string[];
  mqttBrokers: string[];
  defaultTouchMode: DefaultTouchPref;
  lang: Lang;
  qualityPreset: QualityPreset;
}

const STORAGE_KEY = 'miniremote.settings.v1';

export function defaultSettings(): AppSettings {
  return {
    relayPolicy: getSavedRelayPolicy(),
    nostrRelays: [...DEFAULT_NOSTR_RELAYS],
    mqttBrokers: [...DEFAULT_MQTT_BROKERS],
    defaultTouchMode: 'auto',
    lang: 'vi',
    qualityPreset: 'auto',
  };
}

export function loadSettings(): AppSettings {
  const base = defaultSettings();
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return base;
    const parsed = JSON.parse(raw) as Partial<AppSettings>;
    return {
      relayPolicy:
        parsed.relayPolicy === 'ask' || parsed.relayPolicy === 'always' || parsed.relayPolicy === 'never'
          ? parsed.relayPolicy
          : base.relayPolicy,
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
      lang: parsed.lang === 'en' ? 'en' : 'vi',
      qualityPreset: isQualityPreset(parsed.qualityPreset) ? parsed.qualityPreset : base.qualityPreset,
    };
  } catch {
    return base;
  }
}

export function saveSettings(s: AppSettings): void {
  setSavedRelayPolicy(s.relayPolicy);
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(s));
  } catch {
    // ignore private mode / quota errors
  }
}
