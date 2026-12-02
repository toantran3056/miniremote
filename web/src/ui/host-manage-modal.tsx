import { useEffect, useRef, useState } from 'preact/hooks';
import type { DeviceIdentity } from '../crypto/identity';
import { type SavedHost, saveHost } from '../crypto/store';
import { formatUnixTimestamp } from '../features/device-name';
import type { AppSettings } from '../features/settings';
import { type InviteResult, type RemoteTrustedPeer, RtcClient } from '../rtc/session';

export interface HostManageModalProps {
  mode: 'invite' | 'peers' | 'update';
  host: SavedHost;
  identity: DeviceIdentity;
  settings: AppSettings;
  onHostUpdated?: () => void;
  onClose: () => void;
}

export function HostManageModal({ mode, host, identity, settings, onHostUpdated, onClose }: HostManageModalProps) {
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState('');
  const [invite, setInvite] = useState<InviteResult | null>(null);
  const [copied, setCopied] = useState(false);
  const [peersData, setPeersData] = useState<{ selfPub: string; peers: RemoteTrustedPeer[] } | null>(null);
  const [updateResult, setUpdateResult] = useState<{ ok: boolean; msg: string; pending?: boolean; applying?: boolean } | null>(null);
  const [hostVer, setHostVer] = useState<string>(host.hostVersion ?? '');
  const clientRef = useRef<RtcClient | null>(null);

  const runAction = (
    kind: 'invite' | 'peers' | 'revoke' | 'rename' | 'update' | 'update-force',
    targetPub?: string,
    newName?: string,
  ) => {
    setBusy(true);
    setError('');
    setUpdateResult(null);
    clientRef.current?.stop();

    let sent = false;
    const client = new RtcClient({
      identity,
      host,
      nostrRelays: settings.nostrRelays,
      mqttBrokers: settings.mqttBrokers,
      wantVideo: false,
      onHostVersion: (ver) => {
        setHostVer(ver);
        if (ver !== host.hostVersion) {
          void saveHost({ ...host, hostVersion: ver }).then(() => onHostUpdated?.());
        }
      },
      onInvited: (res) => {
        setInvite(res);
        setBusy(false);
        client.stop();
        clientRef.current = null;
      },
      onPeersList: (data) => {
        setPeersData(data);
        setBusy(false);
        client.stop();
        clientRef.current = null;
      },
      onUpdateResult: (res) => {
        setUpdateResult(res);
        setBusy(false);
        client.stop();
        clientRef.current = null;
      },
      onStateChange: (st) => {
        if (st.ctlState === 'open' && !sent) {
          sent = true;
          if (kind === 'invite') client.requestInvite();
          else if (kind === 'peers') client.requestPeersList();
          else if (kind === 'update') client.requestHostUpdate();
          else if (kind === 'update-force') client.requestHostUpdate(true);
          else if (kind === 'revoke' && targetPub) client.revokePeer(targetPub);
          else if (kind === 'rename' && targetPub && newName) client.renamePeer(targetPub, newName);
        } else if (st.connectPhase === 'failed') {
          setError(st.errorMessage ?? `Không kết nối được tới ${host.name}.`);
          setBusy(false);
          client.stop();
          clientRef.current = null;
        }
      },
      onLog: () => {},
    });
    clientRef.current = client;
    client.start();
  };

  useEffect(() => {
    runAction(mode);
    return () => {
      clientRef.current?.stop();
      clientRef.current = null;
    };
  }, [mode, host.hostSignPub]);

  const canShare = typeof navigator !== 'undefined' && typeof navigator.share === 'function';

  return (
    <div style={styles.backdrop} onClick={onClose}>
      <div style={styles.card} onClick={(e) => e.stopPropagation()}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12 }}>
          <div>
            <h3 style={{ margin: 0, fontSize: '1.05rem' }}>
              {mode === 'invite'
                ? 'Mời thiết bị mới'
                : mode === 'update'
                  ? 'Cập nhật máy tính'
                  : 'Thiết bị được phép'}{' '}
              — {host.name}
            </h3>
            {hostVer && (
              <div style={{ fontSize: '0.76rem', color: '#94a3b8', marginTop: 2 }}>Phiên bản Host: v{hostVer}</div>
            )}
          </div>
          <button type="button" style={styles.closeBtn} onClick={onClose}>
            ✕
          </button>
        </div>

        {busy && <div style={styles.statusBox}>Đang kết nối tới {host.name}...</div>}
        {error && <div style={styles.errBox}>{error}</div>}

        {mode === 'update' && updateResult && (
          <div style={updateResult.ok ? styles.statusBox : styles.errBox}>
            <div style={{ fontWeight: 600, marginBottom: 4 }}>
              {updateResult.ok ? '✓ Phản hồi từ Host' : '⚠ Không cập nhật được'}
            </div>
            <div>
              {updateResult.msg || (updateResult.ok ? 'Đã hoàn tất kiểm tra cập nhật.' : 'Lỗi không xác định.')}
              {updateResult.ok && updateResult.pending && !updateResult.applying && (
                <button
                  type="button"
                  style={{
                    marginLeft: 8,
                    padding: '4px 10px',
                    borderRadius: 7,
                    border: '1px solid #38bdf8',
                    background: 'transparent',
                    color: '#7dd3fc',
                    fontWeight: 600,
                    cursor: 'pointer',
                  }}
                  disabled={busy}
                  onClick={() => {
                    if (window.confirm('Cài bản mới ngay bây giờ? Máy tính sẽ mất kết nối khoảng 1 phút rồi tự trở lại.')) {
                      runAction('update-force');
                    }
                  }}
                >
                  Cập nhật ngay
                </button>
              )}
            </div>
          </div>
        )}

        {mode === 'invite' && invite?.ok && invite.code && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12, alignItems: 'center' }}>
            <div style={{ fontSize: '0.86rem', color: '#cbd5e1', lineHeight: 1.5, textAlign: 'center' }}>
              Quét mã này trên thiết bị mới để nó điều khiển được <strong>{host.name}</strong>. Dùng 1 lần, hết hạn
              sau 10 phút.
            </div>
            {invite.qrSvg && invite.qrSvg.trim().startsWith('<svg') && (
              <div style={{ background: '#fff', padding: 10, borderRadius: 12 }}>
                <img
                  src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(invite.qrSvg)}`}
                  alt="QR ghép nối MiniRemote"
                  width={220}
                  height={220}
                  style={{ display: 'block' }}
                />
              </div>
            )}
            <textarea readOnly rows={3} style={styles.codeBox} value={invite.code} />
            <div style={{ display: 'flex', gap: 8, width: '100%' }}>
              {canShare && (
                <button
                  type="button"
                  style={{ ...styles.primaryBtn, flex: 1 }}
                  onClick={async () => {
                    try {
                      await navigator.share({
                        title: `Mã mời MiniRemote — ${host.name}`,
                        text: invite.code!,
                      });
                    } catch {
                      // user canceled share
                    }
                  }}
                >
                  Chia sẻ
                </button>
              )}
              <button
                type="button"
                style={{ ...styles.secondaryBtn, flex: 1 }}
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(invite.code!);
                    setCopied(true);
                    setTimeout(() => setCopied(false), 2000);
                  } catch {
                    // ignore
                  }
                }}
              >
                {copied ? '✓ Đã copy' : 'Copy mã'}
              </button>
            </div>
          </div>
        )}

        {mode === 'peers' && peersData && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8, maxHeight: '60dvh', overflowY: 'auto' }}>
            {peersData.peers.length === 0 ? (
              <div style={{ color: '#94a3b8', fontSize: '0.86rem' }}>Chưa có thiết bị nào.</div>
            ) : (
              peersData.peers.map((p) => {
                const isSelf = p.signPub === peersData.selfPub;
                const refTs = p.lastConnectedAt || p.pairedAt || 0;
                const isStale = refTs > 0 && Math.floor(Date.now() / 1000) - refTs > 90 * 24 * 3600;
                return (
                  <div key={p.signPub} style={styles.peerRow}>
                    <div style={{ minWidth: 0, flex: 1 }}>
                      <div style={{ fontWeight: 600, fontSize: '0.92rem' }}>
                        {p.deviceName || 'Thiết bị'}{' '}
                        {isSelf && <span style={{ color: '#4ade80', fontSize: '0.75rem' }}>(Thiết bị này)</span>}
                        {isStale && !isSelf && (
                          <span
                            style={{
                              background: '#78350f',
                              color: '#fde68a',
                              padding: '2px 6px',
                              borderRadius: 6,
                              fontSize: '0.72rem',
                              marginLeft: 4,
                            }}
                          >
                            Lâu không dùng — gợi ý thu hồi
                          </span>
                        )}
                      </div>
                      <div style={{ fontSize: '0.76rem', color: '#94a3b8', marginTop: 2 }}>
                        Ghép: {formatUnixTimestamp(p.pairedAt, settings.lang)}
                      </div>
                      <div style={{ fontSize: '0.76rem', color: '#94a3b8' }}>
                        Lần kết nối cuối: {formatUnixTimestamp(p.lastConnectedAt, settings.lang)}
                        {p.lastIp ? ` · IP: ${p.lastIp}` : ''}
                      </div>
                    </div>
                    <div style={{ display: 'flex', gap: 6, flexShrink: 0 }}>
                      <button
                        type="button"
                        style={styles.smallSecBtn}
                        disabled={busy}
                        onClick={() => {
                          const next = window.prompt('Đổi tên thiết bị:', p.deviceName);
                          if (next && next.trim()) runAction('rename', p.signPub, next.trim());
                        }}
                      >
                        Đổi tên
                      </button>
                      {!isSelf && (
                        <button
                          type="button"
                          style={styles.smallDangerBtn}
                          disabled={busy}
                          onClick={() => {
                            if (window.confirm(`Thu hồi "${p.deviceName}"? Nếu đang kết nối sẽ bị ngắt ngay.`)) {
                              runAction('revoke', p.signPub);
                            }
                          }}
                        >
                          Thu hồi
                        </button>
                      )}
                    </div>
                  </div>
                );
              })
            )}
          </div>
        )}
      </div>
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  backdrop: {
    position: 'fixed',
    inset: 0,
    background: 'rgba(0,0,0,0.72)',
    zIndex: 1200,
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 16,
  },
  card: {
    width: 'min(440px, 100%)',
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 16,
    padding: 18,
    color: '#f8fafc',
  },
  closeBtn: {
    width: 36,
    height: 36,
    borderRadius: 10,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#e2e8f0',
    cursor: 'pointer',
  },
  statusBox: {
    padding: 12,
    borderRadius: 10,
    background: '#0f172a',
    color: '#93c5fd',
    fontSize: '0.88rem',
    textAlign: 'center',
  },
  errBox: {
    padding: 10,
    borderRadius: 10,
    background: '#450a0a',
    border: '1px solid #991b1b',
    color: '#fecaca',
    fontSize: '0.84rem',
  },
  codeBox: {
    width: '100%',
    boxSizing: 'border-box',
    background: '#0f172a',
    color: '#93c5fd',
    border: '1px solid #334155',
    borderRadius: 10,
    padding: 10,
    fontFamily: 'monospace',
    fontSize: '0.75rem',
  },
  primaryBtn: {
    minHeight: 44,
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.92rem',
    cursor: 'pointer',
  },
  secondaryBtn: {
    minHeight: 44,
    borderRadius: 10,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#e2e8f0',
    fontWeight: 600,
    fontSize: '0.9rem',
    cursor: 'pointer',
  },
  peerRow: {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 8,
    padding: 10,
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
  },
  smallSecBtn: {
    padding: '7px 10px',
    borderRadius: 8,
    border: '1px solid #475569',
    background: '#1e293b',
    color: '#e2e8f0',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  smallDangerBtn: {
    padding: '7px 10px',
    borderRadius: 8,
    border: '1px solid #991b1b',
    background: '#450a0a',
    color: '#fecaca',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
};
