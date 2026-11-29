import { useEffect, useRef, useState } from 'preact/hooks';
import type { DeviceIdentity } from '../crypto/identity';
import type { SavedHost } from '../crypto/store';
import { type Lang, t } from '../features/i18n';
import { APP_VERSION, type AppSettings, type DefaultTouchPref, defaultSettings } from '../features/settings';
import { type InviteResult, type RemoteTrustedPeer, RtcClient } from '../rtc/session';

export interface SettingsScreenProps {
  identity: DeviceIdentity | null;
  hosts: SavedHost[];
  settings: AppSettings;
  signalConnectedCount: number;
  signalTotalCount: number;
  onUpdate: (next: AppSettings) => void;
}

export function SettingsScreen({
  identity,
  hosts,
  settings,
  signalConnectedCount,
  signalTotalCount,
  onUpdate,
}: SettingsScreenProps) {
  const [nostrText, setNostrText] = useState(() => settings.nostrRelays.join('\n'));
  const [mqttText, setMqttText] = useState(() => settings.mqttBrokers.join('\n'));
  const [savedNotice, setSavedNotice] = useState(false);

  // B6: Quick-connect management for Invite & Paired Devices
  const [manageHostPub, setManageHostPub] = useState(() => hosts[0]?.hostSignPub ?? '');
  const [manageBusy, setManageBusy] = useState(false);
  const [manageError, setManageError] = useState('');
  const [inviteRes, setInviteRes] = useState<InviteResult | null>(null);
  const [inviteCopied, setInviteCopied] = useState(false);
  const [peersData, setPeersData] = useState<{ selfPub: string; peers: RemoteTrustedPeer[] } | null>(null);
  const quickClientRef = useRef<RtcClient | null>(null);

  useEffect(() => {
    if (!manageHostPub && hosts.length > 0) {
      setManageHostPub(hosts[0].hostSignPub);
    }
  }, [hosts]);

  useEffect(() => {
    return () => {
      quickClientRef.current?.stop();
      quickClientRef.current = null;
    };
  }, []);

  const patch = (partial: Partial<AppSettings>) => {
    onUpdate({ ...settings, ...partial });
  };

  const runQuickAction = (action: 'invite' | 'peers' | 'revoke', revokePub?: string) => {
    const host = hosts.find((h) => h.hostSignPub === manageHostPub);
    if (!identity || !host) return;
    setManageBusy(true);
    setManageError('');
    quickClientRef.current?.stop();

    let sent = false;
    const client = new RtcClient({
      identity,
      host,
      nostrRelays: settings.nostrRelays,
      mqttBrokers: settings.mqttBrokers,
      wantVideo: false,
      onInvited: (res) => {
        setInviteRes(res);
        setManageBusy(false);
        client.stop();
        quickClientRef.current = null;
      },
      onPeersList: (data) => {
        setPeersData(data);
        setManageBusy(false);
        client.stop();
        quickClientRef.current = null;
      },
      onStateChange: (st) => {
        if (st.ctlState === 'open' && !sent) {
          sent = true;
          if (action === 'invite') client.requestInvite();
          else if (action === 'peers') client.requestPeersList();
          else if (action === 'revoke' && revokePub) client.revokePeer(revokePub);
        } else if (st.connectPhase === 'failed') {
          setManageError(st.errorMessage ?? 'Không kết nối được tới máy Windows.');
          setManageBusy(false);
          client.stop();
          quickClientRef.current = null;
        }
      },
      onLog: () => {},
    });
    quickClientRef.current = client;
    client.start();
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

      {/* B6: Invite New Device & Manage Paired Devices */}
      {hosts.length > 0 && (
        <div style={styles.card}>
          <div style={styles.sectionTitle}>🔐 {t(settings.lang, 'inviteTitle')}</div>
          <div style={{ fontSize: '0.8rem', color: '#94a3b8', marginBottom: 8 }}>
            {t(settings.lang, 'inviteDesc')}
          </div>
          <select
            style={{ ...styles.select, marginBottom: 10 }}
            value={manageHostPub}
            onChange={(e) => {
              setManageHostPub((e.target as HTMLSelectElement).value);
              setInviteRes(null);
              setPeersData(null);
              setManageError('');
            }}
          >
            {hosts.map((h) => (
              <option key={h.hostSignPub} value={h.hostSignPub}>
                {h.name} ({h.hostId})
              </option>
            ))}
          </select>

          <div style={{ display: 'flex', gap: 8 }}>
            <button
              type="button"
              style={styles.primaryBtn}
              disabled={manageBusy}
              onClick={() => runQuickAction('invite')}
            >
              {manageBusy ? t(settings.lang, 'inviteGenerating') : t(settings.lang, 'inviteGenBtn')}
            </button>
            <button
              type="button"
              style={styles.secondaryBtn}
              disabled={manageBusy}
              onClick={() => runQuickAction('peers')}
            >
              {t(settings.lang, 'peersLoadBtn')}
            </button>
          </div>

          {manageError && <div style={styles.errBox}>{manageError}</div>}

          {inviteRes?.ok && inviteRes.code && (
            <div style={styles.inviteBox}>
              <div style={{ fontSize: '0.78rem', color: '#93c5fd', marginBottom: 6 }}>
                Mã mời dùng 1 lần (hết hạn lúc{' '}
                {inviteRes.exp ? new Date(inviteRes.exp * 1000).toLocaleTimeString() : '+10 phút'}):
              </div>
              <textarea
                readOnly
                rows={3}
                style={{ ...styles.textarea, fontSize: '0.75rem' }}
                value={inviteRes.code}
              />
              <button
                type="button"
                style={{ ...styles.secondaryBtn, marginTop: 8, width: '100%' }}
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(inviteRes.code!);
                    setInviteCopied(true);
                    setTimeout(() => setInviteCopied(false), 2000);
                  } catch {
                    // ignore
                  }
                }}
              >
                {inviteCopied ? `✓ ${t(settings.lang, 'inviteCopied')}` : t(settings.lang, 'inviteCopyCode')}
              </button>
            </div>
          )}

          {peersData && (
            <div style={{ marginTop: 12, display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div style={{ fontSize: '0.84rem', fontWeight: 700 }}>{t(settings.lang, 'peersTitle')}</div>
              {peersData.peers.length === 0 ? (
                <div style={{ fontSize: '0.8rem', color: '#94a3b8' }}>{t(settings.lang, 'peersEmpty')}</div>
              ) : (
                peersData.peers.map((p) => {
                  const isSelf = p.signPub === peersData.selfPub;
                  return (
                    <div key={p.signPub} style={styles.peerRow}>
                      <div style={{ minWidth: 0 }}>
                        <div style={{ fontWeight: 600, fontSize: '0.86rem' }}>
                          {p.deviceName || 'Thiết bị'}{' '}
                          {isSelf && (
                            <span style={{ color: '#4ade80', fontSize: '0.74rem' }}>
                              ({t(settings.lang, 'peersThisDevice')})
                            </span>
                          )}
                        </div>
                        <div style={{ fontSize: '0.74rem', color: '#94a3b8' }}>
                          {p.pairedAt ? new Date(p.pairedAt).toLocaleDateString() : ''}
                        </div>
                      </div>
                      {!isSelf && (
                        <button
                          type="button"
                          style={styles.revokeBtn}
                          disabled={manageBusy}
                          onClick={() => runQuickAction('revoke', p.signPub)}
                        >
                          {t(settings.lang, 'peersRevoke')}
                        </button>
                      )}
                    </div>
                  );
                })
              )}
            </div>
          )}
        </div>
      )}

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
      </div>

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

      {/* Relays & Brokers */}
      <div style={styles.card}>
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
      <div style={styles.card}>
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

      {/* Version */}
      <div style={styles.versionRow}>
        <span>{t(settings.lang, 'versionLabel')}</span>
        <strong>MiniRemote v{APP_VERSION}</strong>
      </div>
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  wrap: { display: 'flex', flexDirection: 'column', gap: 12 },
  h2: { margin: 0, fontSize: '1.15rem', fontWeight: 700 },
  card: {
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 14,
    padding: 14,
    display: 'flex',
    flexDirection: 'column',
  },
  sectionTitle: { fontSize: '0.9rem', fontWeight: 700, marginBottom: 8, color: '#f8fafc' },
  label: { fontSize: '0.8rem', color: '#94a3b8', marginTop: 8, marginBottom: 4 },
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
    padding: '10px 4px',
    fontSize: '0.84rem',
    color: '#94a3b8',
  },
  errBox: {
    marginTop: 10,
    padding: 10,
    borderRadius: 8,
    background: '#450a0a',
    border: '1px solid #991b1b',
    color: '#fecaca',
    fontSize: '0.82rem',
  },
  inviteBox: {
    marginTop: 10,
    padding: 10,
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #1d4ed8',
  },
  peerRow: {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 8,
    padding: '8px 10px',
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
  },
  revokeBtn: {
    padding: '6px 10px',
    borderRadius: 8,
    border: '1px solid #991b1b',
    background: '#450a0a',
    color: '#fecaca',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
};
