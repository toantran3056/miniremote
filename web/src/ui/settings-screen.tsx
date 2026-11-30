import { useState } from 'preact/hooks';
import { type Lang, t } from '../features/i18n';
import { QUALITY_OPTIONS, type QualityPreset } from '../features/quality';
import { type AppSettings, type DefaultTouchPref, defaultSettings } from '../features/settings';
import {
  APP_VERSION,
  applyWebUpdateAndReload,
  fetchLatestWebVersion,
  isEmbeddedHostApp,
  isNewerSemver,
} from '../features/version';

export interface SettingsScreenProps {
  settings: AppSettings;
  signalConnectedCount: number;
  signalTotalCount: number;
  onUpdate: (next: AppSettings) => void;
}

export function SettingsScreen({
  settings,
  signalConnectedCount,
  signalTotalCount,
  onUpdate,
}: SettingsScreenProps) {
  const [nostrText, setNostrText] = useState(() => settings.nostrRelays.join('\n'));
  const [mqttText, setMqttText] = useState(() => settings.mqttBrokers.join('\n'));
  const [savedNotice, setSavedNotice] = useState(false);
  const [checkingUpd, setCheckingUpd] = useState(false);
  const [updStatus, setUpdStatus] = useState<string>('');
  const [newWebVer, setNewWebVer] = useState<string | null>(null);
  const embedded = isEmbeddedHostApp();

  const handleCheckUpdate = async () => {
    setCheckingUpd(true);
    setUpdStatus('Đang kiểm tra...');
    const info = await fetchLatestWebVersion();
    setCheckingUpd(false);
    if (!info) {
      setUpdStatus('Không kiểm tra được (kiểm tra mạng hoặc thử lại).');
      return;
    }
    if (isNewerSemver(APP_VERSION, info.version)) {
      setNewWebVer(info.version);
      setUpdStatus(`Có bản mới ${info.version}!`);
    } else {
      setNewWebVer(null);
      setUpdStatus(`Đang ở phiên bản mới nhất (${APP_VERSION}).`);
    }
  };

  const patch = (partial: Partial<AppSettings>) => {
    onUpdate({ ...settings, ...partial });
  };

  const handleSaveRelays = () => {
    const nostr = nostrText
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter((s) => s.startsWith('wss://') || s.startsWith('ws://'));
    const mqtt = mqttText
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter((s) => s.startsWith('wss://') || s.startsWith('ws://'));
    const def = defaultSettings();
    patch({
      nostrRelays: nostr.length > 0 ? nostr : def.nostrRelays,
      mqttBrokers: mqtt.length > 0 ? mqtt : def.mqttBrokers,
    });
    setSavedNotice(true);
    setTimeout(() => setSavedNotice(false), 2000);
  };

  const handleResetRelays = () => {
    const def = defaultSettings();
    setNostrText(def.nostrRelays.join('\n'));
    setMqttText(def.mqttBrokers.join('\n'));
    patch({ nostrRelays: def.nostrRelays, mqttBrokers: def.mqttBrokers });
    setSavedNotice(true);
    setTimeout(() => setSavedNotice(false), 2000);
  };

  return (
    <div style={styles.wrap}>
      <h2 style={styles.h2}>{t(settings.lang, 'settingsTitle')}</h2>

      {/* Language */}
      <div style={styles.card}>
        <div style={styles.sectionTitle}>{t(settings.lang, 'langTitle')}</div>
        <div style={{ display: 'flex', gap: 8 }}>
          {(['vi', 'en'] as Lang[]).map((code) => (
            <button
              key={code}
              type="button"
              style={{
                ...styles.choiceBtn,
                background: settings.lang === code ? '#2563eb' : '#0f172a',
                borderColor: settings.lang === code ? '#60a5fa' : '#475569',
              }}
              onClick={() => patch({ lang: code })}
            >
              {code === 'vi' ? 'Tiếng Việt' : 'English'}
            </button>
          ))}
        </div>
      </div>

      {/* Default Touch Mode */}
      <div style={styles.card}>
        <div style={styles.sectionTitle}>{t(settings.lang, 'touchDefaultTitle')}</div>
        <select
          style={styles.select}
          value={settings.defaultTouchMode}
          onChange={(e) => patch({ defaultTouchMode: (e.target as HTMLSelectElement).value as DefaultTouchPref })}
        >
          <option value="auto">{t(settings.lang, 'touchAuto')}</option>
          <option value="trackpad">{t(settings.lang, 'touchPad')}</option>
          <option value="direct">{t(settings.lang, 'touchDirect')}</option>
        </select>

        <div style={{ display: 'flex', justifyContent: 'space-between', marginTop: 12, fontSize: '0.86rem' }}>
          <span>{settings.lang === 'en' ? 'Trackpad sensitivity' : 'Độ nhạy chuột (Pad)'}</span>
          <strong>{settings.trackpadSensitivity.toFixed(1)}×</strong>
        </div>
        <input
          type="range"
          min="0.5"
          max="3.0"
          step="0.1"
          value={settings.trackpadSensitivity}
          onInput={(e) => patch({ trackpadSensitivity: Number((e.target as HTMLInputElement).value) })}
          style={{ width: '100%', marginTop: 6 }}
        />
      </div>

      {/* Default Quality */}
      <div style={styles.card}>
        <div style={styles.sectionTitle}>
          {settings.lang === 'en' ? 'Default Quality' : 'Chất lượng mặc định'}
        </div>
        <select
          style={styles.select}
          value={settings.qualityPreset}
          onChange={(e) => patch({ qualityPreset: (e.target as HTMLSelectElement).value as QualityPreset })}
        >
          {QUALITY_OPTIONS.map((opt) => (
            <option key={opt.id} value={opt.id}>
              {settings.lang === 'en' ? opt.labelEn : opt.labelVi}
            </option>
          ))}
        </select>
      </div>

      {/* Advanced (collapsed by default) */}
      <details style={styles.card}>
        <summary style={styles.advSummary}>
          {settings.lang === 'en' ? 'Advanced' : 'Nâng cao'}
        </summary>

        <div style={{ display: 'flex', flexDirection: 'column', gap: 14, marginTop: 14 }}>
          {/* Auto-read phone clipboard on return */}
          <label style={styles.toggleRow}>
            <span>
              {settings.lang === 'en'
                ? 'Auto-read phone clipboard when returning to app'
                : 'Tự lấy clipboard điện thoại khi quay lại app'}
            </span>
            <input
              type="checkbox"
              checked={settings.autoReadClipboardOnReturn}
              onChange={(e) => patch({ autoReadClipboardOnReturn: (e.target as HTMLInputElement).checked })}
              style={{ width: 20, height: 20 }}
            />
          </label>

          {/* Touch Debug Toggle */}
          <label style={styles.toggleRow}>
            <span>{settings.lang === 'en' ? 'Show touch points (debug)' : 'Hiện điểm chạm (debug xoay)'}</span>
            <input
              type="checkbox"
              checked={settings.showTouchDebug}
              onChange={(e) => patch({ showTouchDebug: (e.target as HTMLInputElement).checked })}
              style={{ width: 20, height: 20 }}
            />
          </label>

          {/* Relays & Brokers */}
          <div>
            <div style={styles.sectionTitle}>
              {t(settings.lang, 'signalListTitle')} ({signalConnectedCount}/{signalTotalCount})
            </div>
            <label style={styles.label}>{t(settings.lang, 'nostrLabel')}</label>
            <textarea
              rows={4}
              style={styles.textarea}
              value={nostrText}
              onInput={(e) => setNostrText((e.target as HTMLTextAreaElement).value)}
            />
            <label style={styles.label}>{t(settings.lang, 'mqttLabel')}</label>
            <textarea
              rows={3}
              style={styles.textarea}
              value={mqttText}
              onInput={(e) => setMqttText((e.target as HTMLTextAreaElement).value)}
            />
            <div style={{ display: 'flex', gap: 8, marginTop: 10 }}>
              <button type="button" style={styles.primaryBtn} onClick={handleSaveRelays}>
                {savedNotice ? '✓' : t(settings.lang, 'saveRelays')}
              </button>
              <button type="button" style={styles.secondaryBtn} onClick={handleResetRelays}>
                {t(settings.lang, 'resetDefaults')}
              </button>
            </div>
          </div>

          {/* Diagnostics */}
          <div>
            <div style={styles.sectionTitle}>{t(settings.lang, 'diagTitle')}</div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <a href="./debug-signal.html" style={styles.linkBtn}>
                📡 {t(settings.lang, 'diagSignal')} →
              </a>
              <a href="./debug-rtc.html" style={styles.linkBtn}>
                🌐 {t(settings.lang, 'diagRtc')} →
              </a>
            </div>
          </div>
        </div>
      </details>

      {/* Version & Manual Update Check (always visible) */}
      <div style={styles.card}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10 }}>
          <div>
            <div style={{ fontSize: '0.82rem', color: '#94a3b8' }}>{t(settings.lang, 'versionLabel')}</div>
            <div style={{ fontWeight: 700, fontSize: '1rem', marginTop: 2 }}>
              MiniRemote {APP_VERSION} {embedded ? '(Bản nhúng Windows)' : ''}
            </div>
          </div>
          {!embedded && (
            <button
              type="button"
              style={{ ...styles.secondaryBtn, flex: 'none', padding: '0 14px' }}
              disabled={checkingUpd}
              onClick={() => void handleCheckUpdate()}
            >
              {checkingUpd ? 'Đang kiểm tra...' : 'Kiểm tra cập nhật'}
            </button>
          )}
        </div>
        {updStatus && (
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, marginTop: 10 }}>
            <span style={{ fontSize: '0.84rem', color: newWebVer ? '#38bdf8' : '#94a3b8' }}>{updStatus}</span>
            {newWebVer && (
              <button
                type="button"
                style={{ ...styles.primaryBtn, flex: 'none', padding: '0 14px', minHeight: 36 }}
                onClick={() => void applyWebUpdateAndReload()}
              >
                Tải lại
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  wrap: { display: 'flex', flexDirection: 'column', gap: 14 },
  h2: { margin: 0, fontSize: '1.15rem', fontWeight: 700 },
  card: {
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 14,
    padding: 16,
    display: 'flex',
    flexDirection: 'column',
  },
  advSummary: {
    cursor: 'pointer',
    fontWeight: 700,
    fontSize: '0.94rem',
    color: '#cbd5e1',
    userSelect: 'none',
  },
  toggleRow: {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 12,
    padding: '10px 12px',
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
    fontSize: '0.9rem',
    cursor: 'pointer',
  },
  sectionTitle: { fontSize: '0.9rem', fontWeight: 700, marginBottom: 8, color: '#f8fafc' },
  label: { display: 'block', fontSize: '0.8rem', color: '#94a3b8', marginTop: 8, marginBottom: 4 },
  select: {
    width: '100%',
    minHeight: 44,
    padding: '8px 12px',
    borderRadius: 10,
    background: '#0f172a',
    color: '#f8fafc',
    border: '1px solid #475569',
    fontSize: '0.92rem',
  },
  textarea: {
    width: '100%',
    boxSizing: 'border-box',
    background: '#0f172a',
    color: '#e2e8f0',
    border: '1px solid #475569',
    borderRadius: 10,
    padding: 10,
    fontFamily: 'monospace',
    fontSize: '0.8rem',
  },
  choiceBtn: {
    flex: 1,
    minHeight: 44,
    borderRadius: 10,
    border: '1px solid #475569',
    color: '#f8fafc',
    fontWeight: 600,
    fontSize: '0.9rem',
    cursor: 'pointer',
  },
  primaryBtn: {
    flex: 1,
    minHeight: 44,
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.9rem',
    cursor: 'pointer',
  },
  secondaryBtn: {
    minHeight: 44,
    padding: '0 14px',
    borderRadius: 10,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#cbd5e1',
    fontWeight: 600,
    fontSize: '0.86rem',
    cursor: 'pointer',
  },
  linkBtn: {
    display: 'flex',
    alignItems: 'center',
    minHeight: 44,
    padding: '0 14px',
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
    color: '#93c5fd',
    textDecoration: 'none',
    fontSize: '0.88rem',
    fontWeight: 600,
  },
  versionRow: {
    display: 'flex',
    justifyContent: 'space-between',
    padding: '6px 2px',
    fontSize: '0.84rem',
    color: '#94a3b8',
  },
};
