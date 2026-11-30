import { render } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import QrScanner from 'qr-scanner';
import { bytesToUtf8, utf8ToBytes } from '../crypto/encoding';
import {
  decodePairingCode,
  decodePubKey32,
  generateIdentity,
  hostIdFromPub,
  type PairingCode,
  topicFromPubB64,
} from '../crypto/identity';
import {
  DEFAULT_MQTT_BROKERS,
  DEFAULT_NOSTR_RELAYS,
  mqttTopicControllerIn,
  mqttTopicHostIn,
  mqttTopicPresence,
} from '../signal/defaults';
import { EnvelopeVerifier, sealEnvelopeAsync } from '../signal/envelope';
import { SignalMultiplexer } from '../signal/mux';
import type { Delivery, EndpointStatus } from '../signal/nostr';

interface PingRecord {
  seq: number;
  sentAt: number;
  arrivals: Array<{
    kind: 'nostr' | 'mqtt';
    url: string;
    rttMs: number;
    hostRxKind?: string;
    hostRxUrl?: string;
  }>;
}

function DebugSignalApp() {
  const [identity] = useState(() => generateIdentity());
  const [codeInput, setCodeInput] = useState('');
  const [parsedHost, setParsedHost] = useState<PairingCode | null>(null);
  const [hostIdDisplay, setHostIdDisplay] = useState('');
  const [errorMsg, setErrorMsg] = useState('');

  const [enabledRelays, setEnabledRelays] = useState<Record<string, boolean>>(() => {
    const map: Record<string, boolean> = {};
    for (const u of DEFAULT_NOSTR_RELAYS) map[u] = true;
    for (const u of DEFAULT_MQTT_BROKERS) map[u] = true;
    return map;
  });

  const [connected, setConnected] = useState(false);
  const [pairedHostName, setPairedHostName] = useState('');
  const [statuses, setStatuses] = useState<EndpointStatus[]>([]);
  const [pings, setPings] = useState<PingRecord[]>([]);
  const [logs, setLogs] = useState<string[]>([]);
  const [autoPing, setAutoPing] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [lastPresence, setLastPresence] = useState('');

  const muxRef = useRef<SignalMultiplexer | null>(null);
  const verifierRef = useRef<EnvelopeVerifier | null>(null);
  const hostBoxPubRef = useRef<Uint8Array | null>(null);
  const hostSignPubRef = useRef<string>('');
  const hostTopicRef = useRef<string>('');
  const seqRef = useRef<number>(0);
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const scannerRef = useRef<QrScanner | null>(null);

  const addLog = (msg: string) => {
    const ts = new Date().toLocaleTimeString();
    setLogs((prev) => [`[${ts}] ${msg}`, ...prev].slice(0, 80));
  };

  const stopSession = () => {
    setAutoPing(false);
    muxRef.current?.stop();
    muxRef.current = null;
    verifierRef.current = null;
    setConnected(false);
    setPairedHostName('');
    setStatuses([]);
    addLog('Đã ngắt kết nối signaling.');
  };

  useEffect(() => {
    return () => {
      muxRef.current?.stop();
      scannerRef.current?.destroy();
    };
  }, []);

  const connectWithCode = (rawCode?: string) => {
    setErrorMsg('');
    const input = (rawCode ?? codeInput).trim();
    let parsed: PairingCode;
    try {
      parsed = decodePairingCode(input);
    } catch (e) {
      setErrorMsg(`Mã kết nối không hợp lệ: ${e instanceof Error ? e.message : String(e)}`);
      return;
    }

    let hostSignRaw: Uint8Array;
    let hostBoxRaw: Uint8Array;
    try {
      hostSignRaw = decodePubKey32(parsed.hostSignPub);
      hostBoxRaw = decodePubKey32(parsed.hostBoxPub);
    } catch (e) {
      setErrorMsg(`Khoá Host không hợp lệ: ${e instanceof Error ? e.message : String(e)}`);
      return;
    }

    stopSession();
    setParsedHost(parsed);
    setHostIdDisplay(hostIdFromPub(hostSignRaw));
    hostBoxPubRef.current = hostBoxRaw;
    hostSignPubRef.current = parsed.hostSignPub;
    const hTopic = topicFromPubB64(parsed.hostSignPub);
    hostTopicRef.current = hTopic;

    const activeNostr = DEFAULT_NOSTR_RELAYS.filter((u) => enabledRelays[u]);
    const activeMqtt = DEFAULT_MQTT_BROKERS.filter((u) => enabledRelays[u]);
    if (activeNostr.length === 0 && activeMqtt.length === 0) {
      setErrorMsg('Cần bật ít nhất 1 Nostr relay hoặc MQTT broker.');
      return;
    }

    const verifier = new EnvelopeVerifier({
      self: identity,
      lookupPeerBoxPub: (pub) => (pub === parsed.hostSignPub ? hostBoxRaw : undefined),
    });
    verifierRef.current = verifier;

    let pairSent = false;

    const handleArrival = (d: Delivery, isDup: boolean) => {
      // Check presence heartbeat (to == "")
      if (d.envelope.to === '' && d.envelope.from === parsed.hostSignPub) {
        if (!isDup) {
          setLastPresence(`${new Date().toLocaleTimeString()} via ${d.sourceKind} (${d.sourceUrl})`);
          addLog(`Nhận presence từ Host qua ${d.sourceKind}`);
        }
        return;
      }

      if (d.envelope.to !== identity.signPubB64) return;

      // For duplicate arrivals of a pong, still measure per-transport RTT by decoding with a stateless check
      // (only first arrival updates the replay cache via verifier.open).
      void (async () => {
        let payloadObj: Record<string, unknown> | null = null;
        if (!isDup) {
          try {
            const { plaintext } = await verifier.openAsync(d.envelope);
            payloadObj = JSON.parse(bytesToUtf8(plaintext)) as Record<string, unknown>;
          } catch (err) {
            addLog(`Bỏ qua gói lỗi (${d.sourceKind}): ${err instanceof Error ? err.message : String(err)}`);
            return;
          }
        } else {
          // Re-verify signature & open without replay cache solely for per-transport RTT stats
          try {
            const statVerifier = new EnvelopeVerifier({
              self: identity,
              lookupPeerBoxPub: (pub) => (pub === parsed.hostSignPub ? hostBoxRaw : undefined),
            });
            const { plaintext } = await statVerifier.openAsync(d.envelope);
            payloadObj = JSON.parse(bytesToUtf8(plaintext)) as Record<string, unknown>;
          } catch {
            return;
          }
        }

        if (!payloadObj) return;

        if (payloadObj.type === 'paired' && payloadObj.ok === true && !isDup) {
          const hName = String(payloadObj.hostName ?? parsed.name);
          setPairedHostName(hName);
          addLog(`Ghép nối thành công với Host "${hName}" (qua ${d.sourceKind} ${d.sourceUrl})`);
        } else if (payloadObj.type === 'pong') {
          const seq = Number(payloadObj.seq ?? 0);
          const sentAt = Number(payloadObj.sentAt ?? 0);
          const rttMs = Math.max(0, d.receivedAt - sentAt);
          const hostRxKind = payloadObj.rxKind ? String(payloadObj.rxKind) : undefined;
          const hostRxUrl = payloadObj.rxUrl ? String(payloadObj.rxUrl) : undefined;

          setPings((prev) =>
            prev.map((p) => {
              if (p.seq !== seq) return p;
              if (p.arrivals.some((a) => a.url === d.sourceUrl)) return p;
              return {
                ...p,
                arrivals: [...p.arrivals, { kind: d.sourceKind, url: d.sourceUrl, rttMs, hostRxKind, hostRxUrl }],
              };
            }),
          );
          if (!isDup) {
            addLog(`Pong #${seq}: ${rttMs} ms (về qua ${d.sourceKind}, Host nhận qua ${hostRxKind ?? '?'})`);
          }
        }
      })();
    };

    const mux = new SignalMultiplexer({
      nostrRelays: activeNostr,
      mqttBrokers: activeMqtt,
      nostrSubTopics: [identity.topic, hTopic],
      mqttSubTopics: [mqttTopicControllerIn(hTopic, identity.topic), mqttTopicPresence(hTopic)],
      onMessage: () => {
        // handled in onArrival to capture both primary & secondary transport RTT
      },
      onArrival: handleArrival,
      onStatusChange: (st) => {
        setStatuses(st);
        const anyConnected = st.some((s) => s.state === 'connected');
        if (anyConnected && !pairSent) {
          pairSent = true;
          void sendPair(mux, parsed, hostBoxRaw, hTopic);
        }
      },
    });

    muxRef.current = mux;
    setConnected(true);
    setPings([]);
    addLog(`Đang kết nối ${activeNostr.length} Nostr + ${activeMqtt.length} MQTT...`);
    mux.start();
  };

  const sendPair = async (
    mux: SignalMultiplexer,
    host: PairingCode,
    hostBoxPub: Uint8Array,
    hTopic: string,
  ) => {
    try {
      const payload = JSON.stringify({
        type: 'pair',
        pairToken: host.pairToken,
        deviceName: navigator.userAgent.includes('Mobile') ? 'Mobile Browser' : 'Desktop Browser',
        ctrlBoxPub: identity.boxPubB64,
      });
      const env = await sealEnvelopeAsync(identity, host.hostSignPub, hostBoxPub, utf8ToBytes(payload), {
        includeFromBox: true,
      });
      const n = await mux.publish(hTopic, mqttTopicHostIn(hTopic), env);
      addLog(`Đã gửi yêu cầu ghép nối (pair) lên ${n} transport.`);
    } catch (e) {
      addLog(`Gửi pair thất bại: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  const sendPing = async () => {
    const mux = muxRef.current;
    const hostBox = hostBoxPubRef.current;
    if (!mux || !hostBox || !hostSignPubRef.current) return;

    const seq = ++seqRef.current;
    const sentAt = Date.now();
    setPings((prev) => [{ seq, sentAt, arrivals: [] }, ...prev].slice(0, 20));

    try {
      const payload = JSON.stringify({ type: 'ping', seq, sentAt });
      const env = await sealEnvelopeAsync(identity, hostSignPubRef.current, hostBox, utf8ToBytes(payload));
      const n = await mux.publish(hostTopicRef.current, mqttTopicHostIn(hostTopicRef.current), env);
      addLog(`Đã gửi Ping #${seq} lên ${n} transport.`);
    } catch (e) {
      addLog(`Gửi Ping #${seq} lỗi: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  useEffect(() => {
    if (!autoPing || !connected) return;
    const id = setInterval(() => {
      void sendPing();
    }, 2000);
    return () => clearInterval(id);
  }, [autoPing, connected]);

  const startQrScan = async () => {
    setErrorMsg('');
    setScanning(true);
    setTimeout(async () => {
      if (!videoRef.current) return;
      try {
        const scanner = new QrScanner(
          videoRef.current,
          (result) => {
            const text = result.data.trim();
            if (text.startsWith('mr1:')) {
              setCodeInput(text);
              scanner.stop();
              scanner.destroy();
              scannerRef.current = null;
              setScanning(false);
              addLog('Đã quét QR thành công!');
              connectWithCode(text);
            }
          },
          { preferredCamera: 'environment', highlightScanRegion: true },
        );
        scannerRef.current = scanner;
        await scanner.start();
      } catch (e) {
        setScanning(false);
        setErrorMsg(`Không mở được camera: ${e instanceof Error ? e.message : String(e)}`);
      }
    }, 50);
  };

  const stopQrScan = () => {
    scannerRef.current?.stop();
    scannerRef.current?.destroy();
    scannerRef.current = null;
    setScanning(false);
  };

  const toggleEndpoint = (url: string) => {
    setEnabledRelays((prev) => ({ ...prev, [url]: !prev[url] }));
  };

  const stateColor = (st: EndpointStatus['state']) => {
    if (st === 'connected') return '#22c55e';
    if (st === 'connecting') return '#eab308';
    if (st === 'error') return '#ef4444';
    return '#64748b';
  };

  return (
    <div style={styles.page}>
      <header style={styles.header}>
        <h1 style={{ margin: 0, fontSize: '1.25rem' }}>MiniRemote — Debug Signaling (Phase 1)</h1>
        <div style={styles.sub}>
          Controller Topic: <code>{identity.topic.slice(0, 12)}…</code>
        </div>
      </header>

      <section style={styles.card}>
        <h2 style={styles.h2}>1. Kết nối tới Host</h2>
        <textarea
          rows={3}
          style={styles.textarea}
          placeholder="Dán mã kết nối mr1:... từ lệnh mrhost.exe run-console --signal-only"
          value={codeInput}
          onInput={(e) => setCodeInput((e.target as HTMLTextAreaElement).value)}
        />
        <div style={styles.row}>
          <button style={styles.btnPrimary} onClick={() => connectWithCode()}>
            Kết nối & Ghép nối
          </button>
          {!scanning ? (
            <button style={styles.btn} onClick={startQrScan}>
              Quét QR
            </button>
          ) : (
            <button style={styles.btnDanger} onClick={stopQrScan}>
              Đóng Camera
            </button>
          )}
          {connected && (
            <button style={styles.btnDanger} onClick={stopSession}>
              Ngắt
            </button>
          )}
        </div>

        {scanning && (
          <div style={{ marginTop: 10 }}>
            <video ref={videoRef} style={{ width: '100%', maxWidth: 360, borderRadius: 8 }} playsInline muted />
          </div>
        )}

        {errorMsg && <div style={styles.error}>{errorMsg}</div>}

        {parsedHost && (
          <div style={styles.infoBox}>
            <div>
              <strong>Host:</strong> {parsedHost.name} (<code>{hostIdDisplay}</code>)
            </div>
            <div>
              <strong>Trạng thái ghép nối:</strong>{' '}
              {pairedHostName ? (
                <span style={{ color: '#22c55e', fontWeight: 600 }}>Đã ghép nối ({pairedHostName})</span>
              ) : (
                <span style={{ color: '#eab308' }}>Đang chờ phản hồi paired…</span>
              )}
            </div>
            {lastPresence && (
              <div>
                <strong>Presence gần nhất:</strong> {lastPresence}
              </div>
            )}
          </div>
        )}
      </section>

      <section style={styles.card}>
        <h2 style={styles.h2}>2. Ping / Pong hai chiều & RTT theo transport</h2>
        <div style={styles.row}>
          <button style={styles.btnPrimary} disabled={!pairedHostName} onClick={() => void sendPing()}>
            Gửi Ping
          </button>
          <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: '0.9rem' }}>
            <input
              type="checkbox"
              checked={autoPing}
              disabled={!pairedHostName}
              onChange={(e) => setAutoPing((e.target as HTMLInputElement).checked)}
            />
            Tự động Ping mỗi 2 giây
          </label>
        </div>

        {pings.length > 0 && (
          <div style={{ marginTop: 10, overflowX: 'auto' }}>
            <table style={styles.table}>
              <thead>
                <tr>
                  <th style={styles.th}>#</th>
                  <th style={styles.th}>RTT nhanh nhất</th>
                  <th style={styles.th}>Chi tiết từng transport (về Controller)</th>
                </tr>
              </thead>
              <tbody>
                {pings.map((p) => {
                  const fastest =
                    p.arrivals.length > 0 ? Math.min(...p.arrivals.map((a) => a.rttMs)) : null;
                  return (
                    <tr key={p.seq}>
                      <td style={styles.td}>#{p.seq}</td>
                      <td style={styles.td}>
                        {fastest !== null ? (
                          <strong style={{ color: fastest < 2000 ? '#22c55e' : '#ef4444' }}>
                            {fastest} ms
                          </strong>
                        ) : (
                          <span style={{ color: '#94a3b8' }}>đang chờ…</span>
                        )}
                      </td>
                      <td style={styles.td}>
                        {p.arrivals.map((a) => (
                          <div key={a.url} style={{ fontSize: '0.82rem' }}>
                            <code>{a.kind}</code> {a.url.replace(/^wss:\/\//, '')}:{' '}
                            <strong>{a.rttMs} ms</strong>
                            {a.hostRxKind ? ` (Host nhận: ${a.hostRxKind})` : ''}
                          </div>
                        ))}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section style={styles.card}>
        <h2 style={styles.h2}>3. Trạng thái Relay / Broker (bỏ tích rồi bấm Kết nối lại để test tắt)</h2>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
          {[
            ...DEFAULT_NOSTR_RELAYS.map((url) => ({ kind: 'nostr' as const, url })),
            ...DEFAULT_MQTT_BROKERS.map((url) => ({ kind: 'mqtt' as const, url })),
          ].map((ep) => {
            const st = statuses.find((s) => s.url === ep.url);
            const enabled = enabledRelays[ep.url];
            return (
              <div key={ep.url} style={styles.epRow}>
                <label style={{ display: 'flex', alignItems: 'center', gap: 8, flex: 1 }}>
                  <input
                    type="checkbox"
                    checked={enabled}
                    onChange={() => toggleEndpoint(ep.url)}
                  />
                  <span style={styles.badge}>{ep.kind.toUpperCase()}</span>
                  <span style={{ fontSize: '0.85rem', wordBreak: 'break-all' }}>{ep.url}</span>
                </label>
                <span
                  style={{
                    fontSize: '0.8rem',
                    fontWeight: 600,
                    color: enabled ? stateColor(st?.state ?? 'disconnected') : '#64748b',
                  }}
                >
                  {!enabled ? 'disabled' : (st?.state ?? 'idle')}
                </span>
              </div>
            );
          })}
        </div>
      </section>

      <section style={styles.card}>
        <h2 style={styles.h2}>4. Nhật ký (Log)</h2>
        <pre style={styles.logBox}>{logs.join('\n') || 'Chưa có sự kiện.'}</pre>
      </section>
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  page: {
    fontFamily: 'system-ui, -apple-system, sans-serif',
    background: '#0f172a',
    color: '#e2e8f0',
    minHeight: '100vh',
    padding: '16px',
    maxWidth: 780,
    margin: '0 auto',
    boxSizing: 'border-box',
  },
  header: { marginBottom: 16 },
  sub: { fontSize: '0.85rem', color: '#94a3b8', marginTop: 4 },
  card: {
    background: '#1e293b',
    borderRadius: 10,
    padding: 14,
    marginBottom: 14,
    border: '1px solid #334155',
  },
  h2: { margin: '0 0 10px 0', fontSize: '1rem', color: '#f8fafc' },
  textarea: {
    width: '100%',
    boxSizing: 'border-box',
    background: '#0f172a',
    color: '#f8fafc',
    border: '1px solid #475569',
    borderRadius: 8,
    padding: 10,
    fontFamily: 'monospace',
    fontSize: '0.85rem',
  },
  row: { display: 'flex', flexWrap: 'wrap', gap: 8, marginTop: 10, alignItems: 'center' },
  btnPrimary: {
    background: '#2563eb',
    color: '#fff',
    border: 'none',
    borderRadius: 8,
    padding: '10px 14px',
    fontWeight: 600,
    cursor: 'pointer',
  },
  btn: {
    background: '#334155',
    color: '#f8fafc',
    border: 'none',
    borderRadius: 8,
    padding: '10px 14px',
    fontWeight: 600,
    cursor: 'pointer',
  },
  btnDanger: {
    background: '#dc2626',
    color: '#fff',
    border: 'none',
    borderRadius: 8,
    padding: '10px 14px',
    fontWeight: 600,
    cursor: 'pointer',
  },
  error: {
    marginTop: 10,
    padding: 10,
    borderRadius: 8,
    background: '#450a0a',
    color: '#fca5a5',
    fontSize: '0.88rem',
  },
  infoBox: {
    marginTop: 10,
    padding: 10,
    borderRadius: 8,
    background: '#0f172a',
    fontSize: '0.88rem',
    display: 'flex',
    flexDirection: 'column',
    gap: 4,
  },
  table: { width: '100%', borderCollapse: 'collapse', fontSize: '0.85rem' },
  th: { textAlign: 'left', borderBottom: '1px solid #334155', padding: '6px 8px', color: '#94a3b8' },
  td: { borderBottom: '1px solid #1e293b', padding: '6px 8px', verticalAlign: 'top' },
  epRow: {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 8,
    padding: '6px 8px',
    borderRadius: 6,
    background: '#0f172a',
  },
  badge: {
    fontSize: '0.7rem',
    fontWeight: 700,
    padding: '2px 6px',
    borderRadius: 4,
    background: '#334155',
    color: '#cbd5e1',
  },
  logBox: {
    background: '#020617',
    color: '#94a3b8',
    padding: 10,
    borderRadius: 8,
    fontSize: '0.78rem',
    maxHeight: 200,
    overflowY: 'auto',
    margin: 0,
    whiteSpace: 'pre-wrap',
  },
};

render(<DebugSignalApp />, document.getElementById('app')!);
