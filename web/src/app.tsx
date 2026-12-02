import { useEffect, useRef, useState } from 'preact/hooks';
import { bytesToUtf8 } from './crypto/encoding';
import { decodePubKey32, type DeviceIdentity, topicFromPubB64 } from './crypto/identity';
import {
  deleteHost,
  listSavedHosts,
  loadOrCreateDeviceIdentity,
  renameHost,
  type SavedHost,
  saveHost,
} from './crypto/store';
import { t } from './features/i18n';
import { PresenceTracker, verifyPresenceEvent } from './features/presence';
import {
  type BeforeInstallPromptEvent,
  initServiceWorker,
  isIOSDevice,
  isStandaloneMode,
} from './features/pwa';
import type { QualityPreset } from './features/quality';
import { type AppSettings, loadSettings, saveSettings } from './features/settings';
import {
  APP_VERSION,
  applyWebUpdateAndReload,
  fetchLatestWebVersion,
  isEmbeddedHostApp,
  isNewerSemver,
} from './features/version';
import { mqttTopicControllerIn, mqttTopicPresence } from './signal/defaults';
import { EnvelopeVerifier } from './signal/envelope';
import { SignalMultiplexer } from './signal/mux';
import type { EndpointStatus } from './signal/nostr';
import { AddHostScreen } from './ui/add-host';
import { HostManageModal } from './ui/host-manage-modal';
import { SettingsScreen } from './ui/settings-screen';
import { consumeLaunchParams, ThisPcScreen } from './ui/this-pc-screen';
import { ViewerScreen } from './ui/viewer-screen';

type Tab = 'thispc' | 'hosts' | 'add' | 'settings';

// Read #mrhost=<token>&tab=<host|host-pair|remote> once at startup (embedded Windows app only).
const launchParams = isEmbeddedHostApp() ? consumeLaunchParams() : { tab: null };
const initialTab: Tab = launchParams.tab?.startsWith('host') ? 'thispc' : 'hosts';
const initialAutoPair = launchParams.tab === 'host-pair';

export function App() {
  const [identity, setIdentity] = useState<DeviceIdentity | null>(null);
  const [hosts, setHosts] = useState<SavedHost[]>([]);
  const [settings, setSettings] = useState<AppSettings>(() => loadSettings());
  const [tab, setTab] = useState<Tab>(initialTab);
  const [activeHost, setActiveHost] = useState<SavedHost | null>(null);
  const [menuHostPub, setMenuHostPub] = useState<string | null>(null);
  const [manageModal, setManageModal] = useState<{ mode: 'invite' | 'peers' | 'update'; host: SavedHost } | null>(null);

  // Presence state
  const presenceRef = useRef(new PresenceTracker());
  const [presenceTick, setPresenceTick] = useState(0);
  const [endpoints, setEndpoints] = useState<EndpointStatus[]>([]);

  // PWA update & install prompt
  const [swReload, setSwReload] = useState<(() => void) | null>(null);
  const [latestWebVersion, setLatestWebVersion] = useState<string | null>(null);
  const [selfHostSignPub, setSelfHostSignPub] = useState<string | null>(null);
  const [installPrompt, setInstallPrompt] = useState<BeforeInstallPromptEvent | null>(null);
  const [installDismissed, setInstallDismissed] = useState(false);
  const [peerAlerts, setPeerAlerts] = useState<Array<{ id: string; text: string }>>([]);
  const [appMountedAt] = useState<number>(() => Date.now());

  const standalone = isStandaloneMode();
  const embedded = isEmbeddedHostApp();
  const ios = isIOSDevice();

  // Check ./version.json (no-store) on mount & whenever returning to foreground (Pages PWA only)
  useEffect(() => {
    if (embedded) {
      // Embedded Windows Controller: query local Host identity so we hide "this PC" from the list
      void fetch('/app/api/self-host', { cache: 'no-store' })
        .then((r) => (r.ok ? r.json() : null))
        .then((d: { hostSignPub?: string } | null) => {
          if (d?.hostSignPub) setSelfHostSignPub(d.hostSignPub);
        })
        .catch(() => {});
      return;
    }
    const checkVer = () => {
      void fetchLatestWebVersion().then((info) => {
        if (info && isNewerSemver(APP_VERSION, info.version)) {
          setLatestWebVersion(info.version);
        }
      });
    };
    checkVer();
    const onVis = () => {
      if (document.visibilityState === 'visible') checkVer();
    };
    document.addEventListener('visibilitychange', onVis);
    window.addEventListener('focus', checkVer);
    return () => {
      document.removeEventListener('visibilitychange', onVis);
      window.removeEventListener('focus', checkVer);
    };
  }, [embedded]);

  // Load device identity + saved hosts on mount
  useEffect(() => {
    void (async () => {
      const id = await loadOrCreateDeviceIdentity();
      setIdentity(id);
      const list = await listSavedHosts();
      setHosts(list);
    })();

    initServiceWorker((doReload) => setSwReload(() => doReload));

    const onBip = (e: Event) => {
      e.preventDefault();
      setInstallPrompt(e as BeforeInstallPromptEvent);
    };
    window.addEventListener('beforeinstallprompt', onBip);
    return () => window.removeEventListener('beforeinstallprompt', onBip);
  }, []);

  // Periodic UI tick every 5s so 90s Offline expiry transitions promptly even with zero incoming messages
  useEffect(() => {
    const timer = setInterval(() => setPresenceTick((n) => n + 1), 5_000);
    return () => clearInterval(timer);
  }, []);

  // Subscribe to presence & peer connection alerts for all saved hosts while NOT actively viewing
  useEffect(() => {
    if (activeHost || hosts.length === 0) return;

    const knownPubs = new Set(hosts.map((h) => h.hostSignPub));
    const hostBoxMap = new Map<string, Uint8Array>();
    for (const h of hosts) {
      try {
        hostBoxMap.set(h.hostSignPub, decodePubKey32(h.hostBoxPub));
      } catch {
        // ignore malformed entry
      }
    }
    const hostTopics = hosts.map((h) => topicFromPubB64(h.hostSignPub));
    const nostrTopics = identity ? [...hostTopics, identity.topic] : hostTopics;
    const mqttTopics = [
      ...hostTopics.map((tp) => mqttTopicPresence(tp)),
      ...(identity ? hostTopics.map((tp) => mqttTopicControllerIn(tp, identity.topic)) : []),
    ];
    const alertVerifier = identity
      ? new EnvelopeVerifier({
          self: identity,
          lookupPeerBoxPub: (pub) => hostBoxMap.get(pub),
        })
      : null;

    const mux = new SignalMultiplexer({
      nostrRelays: settings.nostrRelays,
      mqttBrokers: settings.mqttBrokers,
      nostrSubTopics: nostrTopics,
      mqttSubTopics: mqttTopics,
      onMessage: (d) => {
        const presEv = verifyPresenceEvent(d.envelope, knownPubs, d.receivedAt);
        if (presEv) {
          if (presenceRef.current.recordEvent(presEv, d.receivedAt)) {
            setPresenceTick((n) => n + 1);
          }
          if (presEv.hostVersion) {
            const nextVer = presEv.hostVersion;
            setHosts((prev) => {
              const target = prev.find((x) => x.hostSignPub === presEv.hostSignPub);
              if (!target || target.hostVersion === nextVer) return prev;
              const updated = { ...target, hostVersion: nextVer };
              void saveHost(updated);
              return prev.map((x) => (x.hostSignPub === presEv.hostSignPub ? updated : x));
            });
          }
          return;
        }
        if (alertVerifier && identity && d.envelope.to === identity.signPubB64) {
          void alertVerifier
            .openAsync(d.envelope)
            .then(({ plaintext, trusted }) => {
              if (!trusted) return;
              const msg = JSON.parse(bytesToUtf8(plaintext)) as {
                type?: string;
                hostName?: string;
                device?: string;
                at?: number;
                ip?: string;
              };
              if (msg.type === 'peer_alert' && msg.device) {
                const when = msg.at
                  ? new Date(msg.at * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
                  : new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
                const hostLabel = msg.hostName ? `${msg.hostName}: ` : '';
                const ipLabel = msg.ip ? ` (${msg.ip})` : '';
                const text = `🔔 ${hostLabel}${msg.device} vừa kết nối lúc ${when}${ipLabel}`;
                const alertId = d.envelope.id;
                setPeerAlerts((prev) =>
                  prev.some((a) => a.id === alertId) ? prev : [{ id: alertId, text }, ...prev].slice(0, 3),
                );
              }
            })
            .catch(() => {
              // ignore non-alert or invalid envelopes
            });
        }
      },
      onStatusChange: (sts) => setEndpoints(sts),
    });
    mux.start();
    return () => {
      mux.stop();
    };
  }, [activeHost, hosts, identity, settings.nostrRelays, settings.mqttBrokers]);

  const updateSettings = (next: AppSettings) => {
    setSettings(next);
    saveSettings(next);
  };

  const refreshHosts = async () => {
    setHosts(await listSavedHosts());
  };

  const handleRenameHost = async (h: SavedHost) => {
    setMenuHostPub(null);
    const nextName = window.prompt(t(settings.lang, 'renamePrompt'), h.name);
    if (nextName && nextName.trim()) {
      await renameHost(h.hostSignPub, nextName.trim());
      await refreshHosts();
    }
  };

  const handleDeleteHost = async (h: SavedHost) => {
    setMenuHostPub(null);
    if (window.confirm(t(settings.lang, 'removeConfirm'))) {
      await deleteHost(h.hostSignPub);
      await refreshHosts();
    }
  };

  const handleInstallClick = async () => {
    if (!installPrompt) return;
    await installPrompt.prompt();
    const res = await installPrompt.userChoice;
    if (res.outcome === 'accepted') {
      setInstallPrompt(null);
    }
  };

  // Fullscreen remote control viewer
  if (activeHost && identity) {
    return (
      <ViewerScreen
        identity={identity}
        host={activeHost}
        settings={settings}
        onChangeQuality={(preset: QualityPreset) => updateSettings({ ...settings, qualityPreset: preset })}
        onChangeSensitivity={(val: number) => updateSettings({ ...settings, trackpadSensitivity: val })}
        onHostVersionUpdate={(ver: string) => {
          setHosts((prev) =>
            prev.map((x) => (x.hostSignPub === activeHost.hostSignPub ? { ...x, hostVersion: ver } : x)),
          );
        }}
        onBack={() => {
          setActiveHost(null);
          void refreshHosts();
        }}
      />
    );
  }

  const connectedEndpoints = endpoints.filter((e) => e.state === 'connected').length;
  const nowMs = Date.now();
  // Reference presenceTick so Preact re-evaluates Online/Offline labels on tick
  void presenceTick;

  return (
    <div style={styles.shell}>
      {/* Top Header */}
      <header style={styles.header}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
          <img src="./icons/icon.svg" alt="" width={28} height={28} style={{ borderRadius: 7 }} />
          <div>
            <div style={{ fontWeight: 700, fontSize: '1.05rem', lineHeight: 1.1 }}>MiniRemote</div>
            {hosts.length > 0 && (
              <div style={{ fontSize: '0.72rem', color: connectedEndpoints > 0 ? '#4ade80' : '#94a3b8' }}>
                {connectedEndpoints > 0
                  ? `${t(settings.lang, 'signalOnline')} (${connectedEndpoints}/${endpoints.length})`
                  : t(settings.lang, 'signalConnecting')}
              </div>
            )}
          </div>
        </div>
        {(swReload || latestWebVersion) && !embedded && (
          <button
            type="button"
            style={styles.updateBtn}
            onClick={() => void applyWebUpdateAndReload(swReload)}
          >
            ↻ {latestWebVersion ? `Có bản mới ${latestWebVersion} – Tải lại` : t(settings.lang, 'updateAvailable')}
          </button>
        )}
      </header>

      {/* Main Content */}
      <main style={styles.main}>
        {!embedded && latestWebVersion && (
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 10,
              padding: '10px 12px',
              marginBottom: 10,
              borderRadius: 12,
              background: '#0c4a6e',
              border: '1px solid #38bdf8',
              color: '#e0f2fe',
              fontSize: '0.86rem',
            }}
          >
            <span>✨ Có bản mới <strong>{latestWebVersion}</strong> (bản hiện tại: {APP_VERSION})</span>
            <button
              type="button"
              style={{
                padding: '6px 12px',
                borderRadius: 8,
                border: 'none',
                background: '#38bdf8',
                color: '#0f172a',
                fontWeight: 700,
                cursor: 'pointer',
                flexShrink: 0,
              }}
              onClick={() => void applyWebUpdateAndReload(swReload)}
            >
              Tải lại
            </button>
          </div>
        )}
        {peerAlerts.map((al) => (
          <div
            key={al.id}
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 10,
              padding: '10px 12px',
              marginBottom: 10,
              borderRadius: 12,
              background: '#172554',
              border: '1px solid #3b82f6',
              color: '#dbeafe',
              fontSize: '0.84rem',
            }}
          >
            <span>{al.text}</span>
            <button
              type="button"
              style={{
                border: 'none',
                background: 'transparent',
                color: '#93c5fd',
                cursor: 'pointer',
                fontWeight: 700,
              }}
              onClick={() => setPeerAlerts((prev) => prev.filter((x) => x.id !== al.id))}
            >
              ✕
            </button>
          </div>
        ))}
        {/* Browser Install Hint Banner (hidden when already installed as standalone PWA) */}
        {!standalone && !installDismissed && tab === 'hosts' && (ios || installPrompt) && (
          <div style={styles.installBanner}>
            <div style={{ flex: 1, fontSize: '0.82rem', lineHeight: 1.45 }}>
              {ios ? t(settings.lang, 'installIosBanner') : t(settings.lang, 'installGenericBanner')}
            </div>
            <div style={{ display: 'flex', gap: 6, flexShrink: 0 }}>
              {!ios && installPrompt && (
                <button type="button" style={styles.installBtn} onClick={() => void handleInstallClick()}>
                  {t(settings.lang, 'installBtn')}
                </button>
              )}
              <button type="button" style={styles.dismissBtn} onClick={() => setInstallDismissed(true)}>
                {t(settings.lang, 'dismiss')}
              </button>
            </div>
          </div>
        )}

        {/* TAB 0: THIS PC (embedded Windows app only) */}
        {tab === 'thispc' && embedded && <ThisPcScreen autoPair={initialAutoPair} />}

        {/* TAB 1: HOSTS LIST */}
        {tab === 'hosts' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            {embedded && (
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10 }}>
                <div>
                  <div style={{ fontWeight: 700, fontSize: '1rem' }}>Truy cập máy khác</div>
                  <div style={{ fontSize: '0.82rem', color: '#94a3b8' }}>Chọn máy để điều khiển từ máy tính này.</div>
                </div>
                <button type="button" style={{ ...styles.primaryBtn, minHeight: 38, fontSize: '0.84rem' }} onClick={() => setTab('add')}>
                  ＋ Thêm máy
                </button>
              </div>
            )}
            {hosts.length === 0 ? (
              <div style={styles.emptyCard}>
                <div style={{ fontSize: '1.05rem', fontWeight: 700, marginBottom: 6 }}>
                  {t(settings.lang, 'hostsEmptyTitle')}
                </div>
                <div style={{ fontSize: '0.86rem', color: '#94a3b8', lineHeight: 1.5 }}>
                  {t(settings.lang, 'hostsEmptyDesc')}
                </div>
                {standalone && (
                  <div style={styles.iosPwaNotice}>ℹ️ {t(settings.lang, 'iosPwaEmptyHint')}</div>
                )}
                <button
                  type="button"
                  style={{ ...styles.primaryBtn, marginTop: 14, width: '100%' }}
                  onClick={() => setTab('add')}
                >
                  ＋ {t(settings.lang, 'navAdd')}
                </button>
              </div>
            ) : (
              hosts
                .filter((h) => !selfHostSignPub || h.hostSignPub !== selfHostSignPub)
                .map((h) => {
                const online = presenceRef.current.isOnline(h.hostSignPub, nowMs);
                const paused = presenceRef.current.isPaused(h.hostSignPub, nowMs);
                const neverSeen = presenceRef.current.getLastSeen(h.hostSignPub) === null;
                const checking = neverSeen && nowMs - appMountedAt < 6_000;
                const statusText = checking
                  ? settings.lang === 'en'
                    ? 'Checking...'
                    : 'Đang kiểm tra...'
                  : presenceRef.current.formatLastSeen(h.hostSignPub, nowMs, settings.lang);
                const dotColor = online ? '#22c55e' : paused ? '#f59e0b' : '#64748b';
                const statusColor = online ? '#86efac' : paused ? '#fde68a' : '#94a3b8';
                const refVer = latestWebVersion ?? APP_VERSION;
                const hostOutdated = Boolean(h.hostVersion && isNewerSemver(h.hostVersion, refVer));
                const pwaOlderThanHost = Boolean(!embedded && h.hostVersion && isNewerSemver(APP_VERSION, h.hostVersion));
                const menuOpen = menuHostPub === h.hostSignPub;
                return (
                  <div key={h.hostSignPub} style={styles.hostCard}>
                    <div style={{ display: 'flex', alignItems: 'flex-start', justifyContent: 'space-between', gap: 8 }}>
                      <div style={{ minWidth: 0 }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                          <span
                            style={{
                              width: 10,
                              height: 10,
                              borderRadius: '50%',
                              background: dotColor,
                              boxShadow: online ? '0 0 8px rgba(34,197,94,0.7)' : 'none',
                              flexShrink: 0,
                            }}
                          />
                          <span style={{ fontWeight: 700, fontSize: '1rem', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                            {h.name}
                          </span>
                        </div>
                        <div style={{ fontSize: '0.78rem', color: '#94a3b8', marginTop: 4, fontFamily: 'monospace' }}>
                          ID: {h.hostId}
                          {h.hostVersion ? ` · v${h.hostVersion}` : ''}
                        </div>
                        <div
                          style={{
                            fontSize: '0.78rem',
                            color: statusColor,
                            marginTop: 2,
                          }}
                        >
                          {statusText}
                        </div>
                        <div style={{ fontSize: '0.7rem', color: '#64748b', marginTop: 2 }}>
                          Online = MiniRemote đang chạy ngầm trên máy đó
                        </div>
                        {hostOutdated && (
                          <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginTop: 6, flexWrap: 'wrap' }}>
                            <span
                              style={{
                                background: '#78350f',
                                color: '#fde68a',
                                padding: '2px 7px',
                                borderRadius: 6,
                                fontSize: '0.72rem',
                                fontWeight: 600,
                              }}
                            >
                              Có bản cập nhật
                            </span>
                            <button
                              type="button"
                              style={{
                                padding: '3px 8px',
                                borderRadius: 6,
                                border: '1px solid #f59e0b',
                                background: 'transparent',
                                color: '#fde68a',
                                fontSize: '0.72rem',
                                fontWeight: 600,
                                cursor: 'pointer',
                              }}
                              onClick={() => setManageModal({ mode: 'update', host: h })}
                            >
                              Cập nhật máy này
                            </button>
                          </div>
                        )}
                        {pwaOlderThanHost && (
                          <div style={{ fontSize: '0.74rem', color: '#38bdf8', marginTop: 4 }}>
                            ⚠ PWA ({APP_VERSION}) cũ hơn Host ({h.hostVersion}) — hãy tải lại trang để cập nhật.
                          </div>
                        )}
                      </div>

                      <div style={{ position: 'relative' }}>
                        <button
                          type="button"
                          style={styles.menuBtn}
                          aria-label="Menu"
                          onClick={() => setMenuHostPub(menuOpen ? null : h.hostSignPub)}
                        >
                          ⋯
                        </button>
                        {menuOpen && (
                          <div style={styles.menuPopover}>
                            <button
                              type="button"
                              style={styles.menuItem}
                              onClick={() => {
                                setMenuHostPub(null);
                                setManageModal({ mode: 'invite', host: h });
                              }}
                            >
                              🔗 {t(settings.lang, 'inviteTitle')}
                            </button>
                            <button
                              type="button"
                              style={styles.menuItem}
                              onClick={() => {
                                setMenuHostPub(null);
                                setManageModal({ mode: 'peers', host: h });
                              }}
                            >
                              📱 {settings.lang === 'en' ? 'Allowed Devices' : 'Thiết bị được phép'}
                            </button>
                            <button
                              type="button"
                              style={styles.menuItem}
                              onClick={() => {
                                setMenuHostPub(null);
                                setManageModal({ mode: 'update', host: h });
                              }}
                            >
                              🔄 {settings.lang === 'en' ? 'Update this PC now' : 'Cập nhật máy này ngay'}
                            </button>
                            <button
                              type="button"
                              style={styles.menuItem}
                              onClick={() => void handleRenameHost(h)}
                            >
                              ✏️ {t(settings.lang, 'rename')}
                            </button>
                            <button
                              type="button"
                              style={{ ...styles.menuItem, color: '#fca5a5' }}
                              onClick={() => void handleDeleteHost(h)}
                            >
                              🗑 {t(settings.lang, 'remove')}
                            </button>
                          </div>
                        )}
                      </div>
                    </div>

                    <button
                      type="button"
                      style={{ ...styles.primaryBtn, marginTop: 12, width: '100%' }}
                      disabled={!identity}
                      onClick={() => {
                        setMenuHostPub(null);
                        setActiveHost(h);
                      }}
                    >
                      {t(settings.lang, 'connect')}
                    </button>
                  </div>
                );
              })
            )}
            <div style={{ textAlign: 'center', fontSize: '0.74rem', color: '#64748b', marginTop: 8 }}>
              MiniRemote {APP_VERSION} {embedded ? '· Bản nhúng Windows' : ''}
            </div>
          </div>
        )}

        {/* TAB 2: ADD HOST */}
        {tab === 'add' && identity && (
          <AddHostScreen
            identity={identity}
            settings={settings}
            onAdded={async () => {
              await refreshHosts();
              setTab('hosts');
            }}
            onCancel={() => setTab('hosts')}
          />
        )}

        {/* TAB 3: SETTINGS */}
        {tab === 'settings' && (
          <SettingsScreen
            settings={settings}
            signalConnectedCount={connectedEndpoints}
            signalTotalCount={endpoints.length || settings.nostrRelays.length + settings.mqttBrokers.length}
            onUpdate={updateSettings}
          />
        )}
      </main>

      {manageModal && identity && (
        <HostManageModal
          mode={manageModal.mode}
          host={manageModal.host}
          identity={identity}
          settings={settings}
          onHostUpdated={() => void refreshHosts()}
          onClose={() => setManageModal(null)}
        />
      )}

      {/* Bottom Navigation Bar (safe-area aware, >=48px tap targets) */}
      <nav style={styles.navBar}>
        {(
          [
            ...(embedded ? [{ id: 'thispc', icon: '💻', label: 'Máy tính này' }] : []),
            { id: 'hosts', icon: '🖥', label: embedded ? 'Truy cập máy khác' : t(settings.lang, 'navHosts') },
            { id: 'add', icon: '➕', label: t(settings.lang, 'navAdd') },
            { id: 'settings', icon: '⚙', label: t(settings.lang, 'navSettings') },
          ] as Array<{ id: Tab; icon: string; label: string }>
        ).map((item) => {
          const active = tab === item.id;
          return (
            <button
              key={item.id}
              type="button"
              style={{
                ...styles.navItem,
                color: active ? '#38bdf8' : '#94a3b8',
              }}
              onClick={() => {
                setMenuHostPub(null);
                setTab(item.id);
              }}
            >
              <span style={{ fontSize: '1.15rem', lineHeight: 1 }}>{item.icon}</span>
              <span style={{ fontSize: '0.74rem', fontWeight: active ? 700 : 500 }}>{item.label}</span>
            </button>
          );
        })}
      </nav>
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  shell: {
    minHeight: '100dvh',
    background: '#0f172a',
    color: '#f8fafc',
    fontFamily: 'system-ui, -apple-system, sans-serif',
    display: 'flex',
    flexDirection: 'column',
  },
  header: {
    position: 'sticky',
    top: 0,
    zIndex: 20,
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 10,
    paddingTop: 'calc(env(safe-area-inset-top, 0px) + 12px)',
    paddingBottom: 12,
    paddingLeft: 'calc(env(safe-area-inset-left, 0px) + 16px)',
    paddingRight: 'calc(env(safe-area-inset-right, 0px) + 16px)',
    background: 'rgba(15, 23, 42, 0.92)',
    backdropFilter: 'blur(8px)',
    borderBottom: '1px solid #1e293b',
  },
  main: {
    flex: 1,
    width: '100%',
    maxWidth: 560,
    margin: '0 auto',
    boxSizing: 'border-box',
    paddingTop: 18,
    paddingLeft: 'calc(env(safe-area-inset-left, 0px) + 16px)',
    paddingRight: 'calc(env(safe-area-inset-right, 0px) + 16px)',
    paddingBottom: 'calc(env(safe-area-inset-bottom, 0px) + 92px)',
  },
  navBar: {
    position: 'fixed',
    left: 0,
    right: 0,
    bottom: 0,
    zIndex: 25,
    display: 'flex',
    justifyContent: 'center',
    background: 'rgba(15, 23, 42, 0.96)',
    backdropFilter: 'blur(10px)',
    borderTop: '1px solid #1e293b',
    paddingBottom: 'env(safe-area-inset-bottom, 0px)',
  },
  navItem: {
    flex: 1,
    maxWidth: 186,
    minHeight: 58,
    padding: '6px 4px',
    border: 'none',
    background: 'transparent',
    display: 'flex',
    flexDirection: 'column',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 4,
    cursor: 'pointer',
  },
  updateBtn: {
    padding: '7px 11px',
    borderRadius: 999,
    border: 'none',
    background: '#0284c7',
    color: '#fff',
    fontSize: '0.78rem',
    fontWeight: 700,
    cursor: 'pointer',
  },
  installBanner: {
    display: 'flex',
    alignItems: 'center',
    gap: 10,
    background: '#172554',
    border: '1px solid #1d4ed8',
    borderRadius: 12,
    padding: '10px 12px',
    marginBottom: 12,
    color: '#dbeafe',
  },
  installBtn: {
    padding: '8px 12px',
    borderRadius: 8,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.82rem',
    cursor: 'pointer',
  },
  dismissBtn: {
    padding: '8px 10px',
    borderRadius: 8,
    border: '1px solid #3b82f6',
    background: 'transparent',
    color: '#bfdbfe',
    fontSize: '0.8rem',
    cursor: 'pointer',
  },
  emptyCard: {
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 14,
    padding: 20,
    textAlign: 'center',
  },
  iosPwaNotice: {
    marginTop: 12,
    padding: 10,
    borderRadius: 10,
    background: '#0c4a6e',
    border: '1px solid #0284c7',
    color: '#e0f2fe',
    fontSize: '0.82rem',
    lineHeight: 1.45,
    textAlign: 'left',
  },
  hostCard: {
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 14,
    padding: 15,
  },
  primaryBtn: {
    minHeight: 46,
    padding: '10px 16px',
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.95rem',
    cursor: 'pointer',
  },
  menuBtn: {
    width: 40,
    height: 40,
    borderRadius: 10,
    border: '1px solid #334155',
    background: '#0f172a',
    color: '#cbd5e1',
    fontSize: '1.15rem',
    cursor: 'pointer',
  },
  menuPopover: {
    position: 'absolute',
    right: 0,
    top: 44,
    minWidth: 168,
    background: '#0f172a',
    border: '1px solid #475569',
    borderRadius: 10,
    padding: 4,
    zIndex: 30,
    boxShadow: '0 8px 24px rgba(0,0,0,0.45)',
    display: 'flex',
    flexDirection: 'column',
  },
  menuItem: {
    textAlign: 'left',
    padding: '10px 12px',
    borderRadius: 8,
    border: 'none',
    background: 'transparent',
    color: '#e2e8f0',
    fontSize: '0.86rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
};
