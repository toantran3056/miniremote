import { useEffect, useRef, useState } from 'preact/hooks';

// "Máy tính này" — manage incoming access to the local Windows Host from inside the unified
// MiniRemote app (embedded build served on 127.0.0.1). Talks to the token-protected local
// management API mounted by the service at /app/host/api/*.

const TOKEN_KEY = 'mr.hostToken';

/** Reads the management token passed by MiniRemote.exe in the URL hash (#mrhost=...&tab=...). */
export function consumeLaunchParams(): { tab: string | null } {
  let tab: string | null = null;
  try {
    const hash = window.location.hash.replace(/^#/, '');
    if (hash) {
      const p = new URLSearchParams(hash);
      const tok = p.get('mrhost');
      if (tok) sessionStorage.setItem(TOKEN_KEY, tok);
      tab = p.get('tab');
      history.replaceState(null, '', window.location.pathname + window.location.search);
    }
  } catch {
    // ignore
  }
  return { tab };
}

export function hasHostToken(): boolean {
  try {
    return Boolean(sessionStorage.getItem(TOKEN_KEY));
  } catch {
    return false;
  }
}

type Peer = {
  signPub: string;
  deviceName?: string;
  pairedAt?: number;
  lastConnectedAt?: number;
  lastIp?: string;
};

type UpdateStatus = {
  state?: string;
  availableVersion?: string;
  lastError?: string;
  autoUpdate?: boolean;
};

type UDPMuxStatus = {
  active: boolean;
  port?: number;
  error?: string;
  ipv4Sockets?: number;
  ipv6Sockets?: number;
  partialBindErrors?: string[];
};

type HostStatus = {
  hostName: string;
  hostId: string;
  activeDevice: string;
  peers: Peer[] | null;
  version?: string;
  udpMux?: UDPMuxStatus;
  update?: UpdateStatus;
  paused?: boolean;
};

class AuthError extends Error {}

async function api<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const tok = sessionStorage.getItem(TOKEN_KEY) || '';
  const res = await fetch(`/app/host/api/${path}`, {
    method,
    cache: 'no-store',
    headers: { 'X-MR-Token': tok, ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}) },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (res.status === 403 || res.status === 404) throw new AuthError(await res.text());
  if (!res.ok) throw new Error(await res.text());
  return (await res.json()) as T;
}

function fmtTs(v?: number): string {
  if (!v) return '';
  const ms = v < 1e12 ? v * 1000 : v;
  return new Date(ms).toLocaleString('vi-VN', { dateStyle: 'short', timeStyle: 'short' });
}

export function ThisPcScreen(props: { autoPair?: boolean }) {
  const [st, setSt] = useState<HostStatus | null>(null);
  const [authErr, setAuthErr] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [updMsg, setUpdMsg] = useState<string | null>(null);
  const [pair, setPair] = useState<{ code: string; exp: number; qrSvg: string } | null>(null);
  const [now, setNow] = useState(() => Math.floor(Date.now() / 1000));
  const [copied, setCopied] = useState(false);
  const autoPairDone = useRef(false);

  const refresh = async () => {
    try {
      const s = await api<HostStatus>('status');
      setSt(s);
      setErr(null);
    } catch (e) {
      if (e instanceof AuthError) setAuthErr(true);
      else setErr('Không đọc được trạng thái MiniRemote trên máy này.');
    }
  };

  useEffect(() => {
    if (!hasHostToken()) {
      setAuthErr(true);
      return;
    }
    void refresh();
    const t1 = setInterval(() => void refresh(), 3000);
    const t2 = setInterval(() => setNow(Math.floor(Date.now() / 1000)), 1000);
    return () => {
      clearInterval(t1);
      clearInterval(t2);
    };
  }, []);

  const createPair = async () => {
    setBusy(true);
    try {
      const r = await api<{ code: string; exp: number; qrSvg: string }>('pair', 'POST');
      setPair(r);
      setCopied(false);
    } catch (e) {
      setErr(`Không tạo được mã: ${(e as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (props.autoPair && st && !autoPairDone.current) {
      autoPairDone.current = true;
      void createPair();
    }
  }, [props.autoPair, st]);

  if (authErr) {
    return (
      <div style={s.card}>
        <div style={s.h2}>Máy tính này</div>
        <div style={s.muted}>
          Hãy mở MiniRemote bằng biểu tượng <strong>MiniRemote</strong> trên Desktop hoặc Start Menu để quản lý máy
          này (phiên quản lý cũ đã hết hạn sau khi dịch vụ khởi động lại).
        </div>
      </div>
    );
  }
  if (!st) {
    return <div style={{ ...s.card, ...s.muted }}>{err ?? 'Đang tải...'}</div>;
  }

  const allowed = !st.paused;
  const upd = st.update ?? {};
  const pending = upd.state === 'pending_idle' && upd.availableVersion;
  const pairLeft = pair ? Math.max(0, pair.exp - now) : 0;

  const togglePause = async () => {
    if (allowed && st.activeDevice && !window.confirm(`Đang có ${st.activeDevice} điều khiển máy này. Tắt sẽ ngắt kết nối ngay. Tiếp tục?`)) {
      return;
    }
    setBusy(true);
    try {
      await api('pause', 'POST', { paused: allowed });
      await refresh();
    } finally {
      setBusy(false);
    }
  };

  const updateNow = async () => {
    if (!window.confirm('Cài bản mới ngay bây giờ? Phiên điều khiển đang mở sẽ bị ngắt khoảng 1 phút.')) return;
    const r = await api<{ ok: boolean; error?: string }>('update-now', 'POST');
    setUpdMsg(r.ok ? 'Đang cài bản mới... MiniRemote sẽ tự khởi động lại sau ít phút.' : `Lỗi: ${r.error ?? ''}`);
  };

  const checkUpdate = async () => {
    setUpdMsg('Đang kiểm tra bản mới...');
    try {
      const r = await api<{ ok: boolean; error?: string }>('check-update', 'POST');
      setUpdMsg(r.ok ? null : `Lỗi kiểm tra: ${r.error ?? ''}`);
      await refresh();
    } catch (e) {
      setUpdMsg(`Lỗi: ${(e as Error).message}`);
    }
  };

  const renameHost = async () => {
    const name = window.prompt('Tên hiển thị của máy tính này:', st.hostName);
    if (!name || !name.trim()) return;
    await api('rename', 'POST', { name: name.trim() });
    await refresh();
  };

  const renamePeer = async (p: Peer) => {
    const name = window.prompt('Tên mới cho thiết bị:', p.deviceName ?? '');
    if (!name || !name.trim()) return;
    await api('peer-rename', 'POST', { signPub: p.signPub, name: name.trim() });
    await refresh();
  };

  const revokePeer = async (p: Peer) => {
    if (!window.confirm(`Thu hồi quyền truy cập của "${p.deviceName ?? 'thiết bị'}"? Nếu đang kết nối sẽ bị ngắt ngay.`)) return;
    await api('revoke', 'POST', { signPub: p.signPub });
    await refresh();
  };

  const updateLine = (() => {
    if (updMsg) return <span>{updMsg}</span>;
    if (pending) {
      return (
        <span>
          Đã tải bản mới v{upd.availableVersion}, sẽ cập nhật sau khi phiên này kết thúc.{' '}
          <button type="button" style={s.linkBtn} onClick={() => void updateNow()}>
            Cập nhật ngay
          </button>
        </span>
      );
    }
    if (upd.availableVersion) return <span>Có bản mới v{upd.availableVersion}.</span>;
    if (upd.lastError) return <span>Cập nhật: {upd.lastError}</span>;
    if (upd.state === 'up_to_date') return <span>Đang ở phiên bản mới nhất.</span>;
    return null;
  })();

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
      {/* Allow access */}
      <div style={s.card}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}>
          <div>
            <div style={s.h2}>Cho phép truy cập máy này</div>
            <div style={{ ...s.muted, marginTop: 4 }}>
              {allowed
                ? 'Đang bật — các thiết bị đã ghép nối có thể điều khiển máy này.'
                : 'Đang tắt — không thiết bị nào kết nối được vào máy này.'}
            </div>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={allowed}
            disabled={busy}
            onClick={() => void togglePause()}
            style={{ ...s.switch, background: allowed ? '#16a34a' : '#475569' }}
          >
            <span style={{ ...s.knob, left: allowed ? 26 : 3 }} />
          </button>
        </div>
        <div style={s.infoGrid}>
          <div style={s.infoLabel}>Tên máy</div>
          <div>
            {st.hostName}{' '}
            <button type="button" style={s.linkBtn} onClick={() => void renameHost()}>
              Đổi tên
            </button>
          </div>
          <div style={s.infoLabel}>Mã máy</div>
          <div style={{ fontFamily: 'monospace', fontSize: '1rem' }}>{st.hostId}</div>
          <div style={s.infoLabel}>Trạng thái</div>
          <div style={{ color: st.activeDevice ? '#fbbf24' : allowed ? '#86efac' : '#94a3b8' }}>
            {st.activeDevice ? `Đang được điều khiển bởi ${st.activeDevice}` : allowed ? 'Sẵn sàng' : 'Đã tạm ngưng'}
            {st.activeDevice && (
              <button
                type="button"
                style={{ ...s.smallBtn, marginLeft: 10, background: '#991b1b', borderColor: '#991b1b' }}
                onClick={() => void api('disconnect', 'POST').then(refresh)}
              >
                Ngắt kết nối
              </button>
            )}
          </div>
          {st.udpMux && (
            <>
              <div style={s.infoLabel}>Cổng P2P</div>
              <div style={{ color: st.udpMux.active ? '#86efac' : '#fbbf24', fontSize: '0.84rem' }}>
                {st.udpMux.active
                  ? `UDP cố định ${st.udpMux.port ?? '?'} (IPv4: ${st.udpMux.ipv4Sockets ?? 0}, IPv6: ${st.udpMux.ipv6Sockets ?? 0})`
                  : `⚠ Không mở được cổng UDP cố định ${st.udpMux.port ?? '?'} — đang dùng cổng ngẫu nhiên (${st.udpMux.error ?? 'lỗi không xác định'})`}
              </div>
            </>
          )}
        </div>
        {st.udpMux && !st.udpMux.active && (
          <div
            style={{
              marginTop: 10,
              padding: '10px 12px',
              borderRadius: 10,
              background: '#451a03',
              border: '1px solid #b45309',
              color: '#fde68a',
              fontSize: '0.82rem',
              lineHeight: 1.45,
            }}
          >
            <strong>Cảnh báo mạng:</strong> Cổng UDP cố định ({st.udpMux.port ?? '?'}) không khởi tạo được nên Host
            đang dùng cổng ngẫu nhiên. Kết nối từ thiết bị Android/ngoài mạng có thể không ổn định.
            MiniRemote sẽ tự thử lại khi có mạng. Lý do:{' '}
            <code>{st.udpMux.error ?? 'không xác định'}</code>
          </div>
        )}
      </div>

      {/* Pair a new device */}
      <div style={s.card}>
        <div style={s.h2}>Thêm thiết bị được phép điều khiển</div>
        <div style={{ ...s.muted, marginTop: 4 }}>
          Trên điện thoại hoặc máy tính khác: mở MiniRemote → <strong>Thêm máy</strong> → quét mã QR hoặc dán mã bên
          dưới. Mã dùng 1 lần, hết hạn sau 10 phút.
        </div>
        {!pair || pairLeft === 0 ? (
          <button type="button" style={{ ...s.primaryBtn, marginTop: 12 }} disabled={busy} onClick={() => void createPair()}>
            {pair ? 'Mã đã hết hạn — Tạo mã mới' : 'Tạo mã ghép nối'}
          </button>
        ) : (
          <div style={s.qrBox}>
            <img
              alt="Mã QR ghép nối"
              width={200}
              height={200}
              style={{ borderRadius: 8, background: '#fff' }}
              src={`data:image/svg+xml;utf8,${encodeURIComponent(pair.qrSvg)}`}
            />
            <div style={{ flex: 1, minWidth: 220 }}>
              <div style={{ fontWeight: 700, color: '#38bdf8' }}>
                Hết hạn sau {Math.floor(pairLeft / 60)}:{String(pairLeft % 60).padStart(2, '0')}
              </div>
              <textarea readOnly value={pair.code} rows={4} style={s.codeArea} onFocus={(e) => (e.target as HTMLTextAreaElement).select()} />
              <div style={{ display: 'flex', gap: 8, marginTop: 8 }}>
                <button
                  type="button"
                  style={s.smallBtn}
                  onClick={() =>
                    void navigator.clipboard?.writeText(pair.code).then(() => setCopied(true), () => setCopied(false))
                  }
                >
                  {copied ? 'Đã copy' : 'Copy mã'}
                </button>
                <button type="button" style={s.smallBtn} onClick={() => setPair(null)}>
                  Ẩn mã
                </button>
              </div>
            </div>
          </div>
        )}
      </div>

      {/* Allowed devices */}
      <div style={s.card}>
        <div style={s.h2}>Thiết bị được phép điều khiển ({st.peers?.length ?? 0})</div>
        {!st.peers || st.peers.length === 0 ? (
          <div style={{ ...s.muted, marginTop: 6 }}>Chưa có thiết bị nào.</div>
        ) : (
          st.peers.map((p) => (
            <div key={p.signPub} style={s.peerRow}>
              <div style={{ minWidth: 0 }}>
                <div style={{ fontWeight: 600 }}>{p.deviceName || 'Thiết bị'}</div>
                <div style={{ ...s.muted, fontSize: '0.76rem' }}>
                  Ghép nối: {fmtTs(p.pairedAt) || '—'} · Lần cuối: {fmtTs(p.lastConnectedAt) || 'chưa kết nối'}
                </div>
              </div>
              <div style={{ display: 'flex', gap: 6, flexShrink: 0 }}>
                <button type="button" style={s.smallBtn} onClick={() => void renamePeer(p)}>
                  Đổi tên
                </button>
                <button
                  type="button"
                  style={{ ...s.smallBtn, color: '#fca5a5', borderColor: '#7f1d1d' }}
                  onClick={() => void revokePeer(p)}
                >
                  Thu hồi
                </button>
              </div>
            </div>
          ))
        )}
      </div>

      {/* Version */}
      <div style={s.card}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10, flexWrap: 'wrap' }}>
          <div>
            <div style={s.h2}>Phiên bản {st.version ?? ''}</div>
            <div style={{ ...s.muted, marginTop: 4 }}>{updateLine}</div>
          </div>
          <button type="button" style={s.smallBtn} onClick={() => void checkUpdate()}>
            Kiểm tra cập nhật
          </button>
        </div>
      </div>
      {err && <div style={{ ...s.muted, color: '#fca5a5' }}>{err}</div>}
    </div>
  );
}

const s: Record<string, Record<string, string | number>> = {
  card: { background: '#1e293b', border: '1px solid #334155', borderRadius: 14, padding: 16 },
  h2: { fontWeight: 700, fontSize: '1rem' },
  muted: { color: '#94a3b8', fontSize: '0.84rem', lineHeight: 1.5 },
  switch: {
    position: 'relative',
    width: 52,
    height: 29,
    borderRadius: 999,
    border: 'none',
    cursor: 'pointer',
    flexShrink: 0,
    transition: 'background 0.15s',
  },
  knob: {
    position: 'absolute',
    top: 3,
    width: 23,
    height: 23,
    borderRadius: '50%',
    background: '#fff',
    transition: 'left 0.15s',
  },
  infoGrid: {
    display: 'grid',
    gridTemplateColumns: '90px 1fr',
    rowGap: 8,
    columnGap: 12,
    marginTop: 14,
    fontSize: '0.9rem',
    alignItems: 'center',
  },
  infoLabel: { color: '#94a3b8', fontSize: '0.82rem' },
  primaryBtn: {
    minHeight: 44,
    padding: '10px 16px',
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.92rem',
    cursor: 'pointer',
  },
  smallBtn: {
    padding: '6px 11px',
    borderRadius: 8,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#e2e8f0',
    fontSize: '0.8rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  linkBtn: {
    padding: '3px 9px',
    borderRadius: 7,
    border: '1px solid #38bdf8',
    background: 'transparent',
    color: '#7dd3fc',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  qrBox: {
    display: 'flex',
    gap: 16,
    alignItems: 'center',
    flexWrap: 'wrap',
    marginTop: 12,
    padding: 14,
    borderRadius: 12,
    background: '#0f172a',
    border: '1px solid #1d4ed8',
  },
  codeArea: {
    width: '100%',
    boxSizing: 'border-box',
    marginTop: 8,
    background: '#020617',
    color: '#93c5fd',
    border: '1px solid #334155',
    borderRadius: 8,
    padding: 8,
    fontFamily: 'monospace',
    fontSize: '0.72rem',
    resize: 'none',
  },
  peerRow: {
    display: 'flex',
    justifyContent: 'space-between',
    alignItems: 'center',
    gap: 10,
    marginTop: 8,
    padding: 10,
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
  },
};
