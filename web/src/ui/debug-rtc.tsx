import { render } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import QrScanner from 'qr-scanner';
import { bytesToUtf8, utf8ToBytes } from '../crypto/encoding';
import {
  decodePairingCode,
  decodePubKey32,
  type DeviceIdentity,
  hostIdFromPub,
  topicFromPubB64,
} from '../crypto/identity';
import {
  deleteHost,
  listSavedHosts,
  loadOrCreateDeviceIdentity,
  type SavedHost,
  saveHost,
} from '../crypto/store';
import {
  getSavedRelayPolicy,
  type RelayPolicy,
  RtcClient,
  type RtcStateSnapshot,
  setSavedRelayPolicy,
  type SpeedTestResult,
} from '../rtc/session';
import {
  DEFAULT_MQTT_BROKERS,
  DEFAULT_NOSTR_RELAYS,
  mqttTopicControllerIn,
  mqttTopicHostIn,
} from '../signal/defaults';
import { EnvelopeVerifier, sealEnvelope } from '../signal/envelope';
import { SignalMultiplexer } from '../signal/mux';
import { RelayConsentModal } from './relay-modal';

function DebugRtcApp() {
  const [identity, setIdentity] = useState<DeviceIdentity | null>(null);
  const [hosts, setHosts] = useState<SavedHost[]>([]);
  const [selectedHostPub, setSelectedHostPub] = useState<string>('');
  const [forceRelay, setForceRelay] = useState(false);
  const [relayPolicy, setRelayPolicy] = useState<RelayPolicy>(() => getSavedRelayPolicy());

  const [pairCodeInput, setPairCodeInput] = useState('');
  const [pairingBusy, setPairingBusy] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  const [rtcState, setRtcState] = useState<RtcStateSnapshot | null>(null);
  const [connected, setConnected] = useState(false);
  const [speedBusy, setSpeedBusy] = useState(false);
  const [speedProgress, setSpeedProgress] = useState('');
  const [speedResult, setSpeedResult] = useState<SpeedTestResult | null>(null);
  const [logs, setLogs] = useState<string[]>([]);
  const [copiedLog, setCopiedLog] = useState(false);

  const clientRef = useRef<RtcClient | null>(null);
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const scannerRef = useRef<QrScanner | null>(null);

  const addLog = (msg: string) => {
    const ts = new Date().toLocaleTimeString();
    setLogs((prev) => [`[${ts}] ${msg}`, ...prev].slice(0, 200));
  };

  useEffect(() => {
    void (async () => {
      try {
        const id = await loadOrCreateDeviceIdentity();
        setIdentity(id);
        const list = await listSavedHosts();
        setHosts(list);
        if (list.length > 0) setSelectedHostPub(list[0].hostSignPub);
        addLog(`Đã tải Identity từ IndexedDB (${list.length} Host đã ghép nối).`);
      } catch (e) {
        setErrorMsg(`Lỗi IndexedDB: ${e instanceof Error ? e.message : String(e)}`);
      }
    })();

    const onVis = () => {
      if (document.visibilityState === 'visible') {
        clientRef.current?.handleForegroundResume();
      }
    };
    document.addEventListener('visibilitychange', onVis);
    return () => {
      document.removeEventListener('visibilitychange', onVis);
      clientRef.current?.stop();
      scannerRef.current?.destroy();
    };
  }, []);

  const selectedHost = hosts.find((h) => h.hostSignPub === selectedHostPub) ?? null;

  const updateRelayPolicy = (p: RelayPolicy) => {
    setRelayPolicy(p);
    setSavedRelayPolicy(p);
  };

  const pairNewHost = async (rawCode?: string) => {
    if (!identity) return;
    setErrorMsg('');
    const input = (rawCode ?? pairCodeInput).trim();
    let parsed;
    try {
      parsed = decodePairingCode(input);
    } catch (e) {
      setErrorMsg(`Mã ghép nối không hợp lệ: ${e instanceof Error ? e.message : String(e)}`);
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

    setPairingBusy(true);
    addLog(`Đang ghép nối với "${parsed.name}"...`);
    const hTopic = topicFromPubB64(parsed.hostSignPub);
    const verifier = new EnvelopeVerifier({
      self: identity,
      lookupPeerBoxPub: (pub) => (pub === parsed.hostSignPub ? hostBoxRaw : undefined),
    });

    await new Promise<void>((resolve) => {
      let sent = false;
      let done = false;
      const finish = (err?: string) => {
        if (done) return;
        done = true;
        clearTimeout(timeout);
        mux.stop();
        setPairingBusy(false);
        if (err) setErrorMsg(err);
        resolve();
      };
      const timeout = setTimeout(() => {
        finish('Hết thời gian chờ phản hồi ghép nối (15s). Kiểm tra mrhost.exe đang chạy.');
      }, 15_000);

      const mux = new SignalMultiplexer({
        nostrRelays: DEFAULT_NOSTR_RELAYS,
        mqttBrokers: DEFAULT_MQTT_BROKERS,
        nostrSubTopics: [identity.topic],
        mqttSubTopics: [mqttTopicControllerIn(hTopic, identity.topic)],
        onMessage: (d) => {
          if (d.envelope.to !== identity.signPubB64) return;
          try {
            const { plaintext } = verifier.open(d.envelope);
            const msg = JSON.parse(bytesToUtf8(plaintext)) as { type?: string; ok?: boolean; hostName?: string };
            if (msg.type === 'paired' && msg.ok) {
              const saved: SavedHost = {
                hostSignPub: parsed.hostSignPub,
                hostBoxPub: parsed.hostBoxPub,
                hostId: hostIdFromPub(hostSignRaw),
                name: msg.hostName || parsed.name,
                pairedAt: Date.now(),
              };
              void saveHost(saved).then(async () => {
                const updated = await listSavedHosts();
                setHosts(updated);
                setSelectedHostPub(saved.hostSignPub);
                setPairCodeInput('');
                addLog(`Ghép nối & lưu vào IndexedDB thành công: ${saved.name} (${saved.hostId})`);
                finish();
              });
            }
          } catch {
            // ignore
          }
        },
        onStatusChange: (sts) => {
          if (!sent && sts.some((s) => s.state === 'connected')) {
            sent = true;
            const payload = JSON.stringify({
              type: 'pair',
              pairToken: parsed.pairToken,
              deviceName: navigator.userAgent.includes('Mobile') ? 'Mobile Browser' : 'Desktop Browser',
              ctrlBoxPub: identity.boxPubB64,
            });
            const env = sealEnvelope(identity, parsed.hostSignPub, hostBoxRaw, utf8ToBytes(payload), {
              includeFromBox: true,
            });
            void mux.publish(hTopic, mqttTopicHostIn(hTopic), env);
          }
        },
      });
      mux.start();
    });
  };

  const startQrScan = () => {
    setErrorMsg('');
    setScanning(true);
    setTimeout(async () => {
      if (!videoRef.current) return;
      try {
        const scanner = new QrScanner(
          videoRef.current,
          (res) => {
            const text = res.data.trim();
            if (text.startsWith('mr1:')) {
              setPairCodeInput(text);
              scanner.stop();
              scanner.destroy();
              scannerRef.current = null;
              setScanning(false);
              void pairNewHost(text);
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

  const connectRtc = () => {
    if (!identity || !selectedHost) return;
    setErrorMsg('');
    setSpeedResult(null);
    clientRef.current?.stop();

    const client = new RtcClient({
      identity,
      host: selectedHost,
      forceRelay,
      relayPolicy,
      wantVideo: false,
      onStateChange: (st) => setRtcState(st),
      onLog: (line) => addLog(line),
    });
    clientRef.current = client;
    setConnected(true);
    void saveHost({ ...selectedHost, lastConnectedAt: Date.now() });
    client.start();
  };

  const disconnectRtc = () => {
    clientRef.current?.stop();
    clientRef.current = null;
    setConnected(false);
  };

  const removeSelectedHost = async () => {
    if (!selectedHost) return;
    if (!confirm(`Xoá Host "${selectedHost.name}" khỏi trình duyệt?`)) return;
    disconnectRtc();
    await deleteHost(selectedHost.hostSignPub);
    const updated = await listSavedHosts();
    setHosts(updated);
    setSelectedHostPub(updated[0]?.hostSignPub ?? '');
  };

  const runSpeedTest = async () => {
    const client = clientRef.current;
    if (!client || rtcState?.ctlState !== 'open') return;
    if (rtcState.isRelay) {
      const ok = confirm(
        'Kết nối hiện đang đi qua TURN relay! Đo tốc độ 20 MB mỗi chiều sẽ tiêu tốn ~40 MB hạn mức TURN tháng này. Bạn vẫn muốn tiếp tục?',
      );
      if (!ok) return;
    }
    setSpeedBusy(true);
    setSpeedResult(null);
    setSpeedProgress('Đang chuẩn bị...');
    try {
      const res = await client.runSpeedTest(20 * 1024 * 1024, (phase, pct) => {
        setSpeedProgress(`${phase === 'upload' ? 'Upload ↑' : 'Download ↓'}: ${pct}%`);
      });
      setSpeedResult(res);
      setSpeedProgress('');
    } catch (e) {
      setErrorMsg(`Đo tốc độ lỗi: ${e instanceof Error ? e.message : String(e)}`);
      setSpeedProgress('');
    } finally {
      setSpeedBusy(false);
    }
  };

  const copyLogs = async () => {
    const summary = [
      `=== MiniRemote Phase 2.1 RTC Debug ===`,
      `Host: ${selectedHost?.name ?? '-'} (${selectedHost?.hostId ?? '-'})`,
      `Relay Policy: ${relayPolicy} | Force TURN: ${forceRelay}`,
      `States: sig=${rtcState?.signalingState} ice=${rtcState?.iceState} dtls=${rtcState?.dtlsState} ctl=${rtcState?.ctlState} mouse=${rtcState?.mouseState}`,
      `Active Pair: ${JSON.stringify(rtcState?.candidatePair ?? null)}`,
      `Timings(ms): ${JSON.stringify(rtcState?.timings ?? null)}`,
      `DC RTT(ms): ${rtcState?.dcRttMs ?? '-'}`,
      `TURN Usage: ${JSON.stringify(rtcState?.turnUsage ?? null)}`,
      `Speed: ${JSON.stringify(speedResult ?? null)}`,
      `--- Local Candidates (${rtcState?.localCandidates.length ?? 0}) ---`,
      ...(rtcState?.localCandidates ?? []).map(
        (c) => `  [local] ${c.candidateType} ${c.protocol} ${c.address}:${c.port} (${c.ipVersion})`,
      ),
      `--- Remote Candidates (${rtcState?.remoteCandidates.length ?? 0}) ---`,
      ...(rtcState?.remoteCandidates ?? []).map(
        (c) => `  [remote] ${c.candidateType} ${c.protocol} ${c.address}:${c.port} (${c.ipVersion})`,
      ),
      `--- All Candidate Pairs (${rtcState?.candidatePairs.length ?? 0}) ---`,
      ...(rtcState?.candidatePairs ?? []).map(
        (p) =>
          `  ${p.selected ? '*' : ' '} ${p.localLabel} <-> ${p.remoteLabel} | state=${p.state} nom=${p.nominated} req=${p.requestsSent} resp=${p.responsesReceived} rtt=${p.rttMs ?? '-'}ms`,
      ),
      `--- Logs ---`,
      ...[...logs].reverse(),
    ].join('\n');
    try {
      await navigator.clipboard.writeText(summary);
      setCopiedLog(true);
      setTimeout(() => setCopiedLog(false), 2000);
    } catch {
      setErrorMsg('Trình duyệt không cho phép copy tự động; hãy chọn thủ công trong khung log.');
    }
  };

  const pair = rtcState?.candidatePair;
  const usage = rtcState?.turnUsage;

  return (
    <div style={styles.page}>
      {rtcState?.relayPrompt && (
        <RelayConsentModal
          prompt={rtcState.relayPrompt}
          onApprove={() => clientRef.current?.approveRelay()}
          onCancel={() => {
            clientRef.current?.cancelRelay();
            setConnected(false);
          }}
          onCopyDiagLog={copyLogs}
        />
      )}

      <header style={styles.header}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
          <h1 style={{ margin: 0, fontSize: '1.25rem' }}>MiniRemote — Debug WebRTC</h1>
          {rtcState?.isRelay && rtcState.ctlState === 'open' && (
            <span style={styles.relayBadge}>Đang qua trung gian</span>
          )}
        </div>
        <div style={styles.sub}>
          Controller ID: <code>{identity?.hostId ?? '...'}</code> ·{' '}
          <a href="./viewer.html" style={{ color: '#60a5fa' }}>
            Xem màn hình (Phase 3)
          </a>{' '}
          ·{' '}
          <a href="./debug-signal.html" style={{ color: '#60a5fa' }}>
            Debug Signaling
          </a>
        </div>
      </header>

      {usage && (usage.warning || usage.exceeded) && (
        <div style={usage.exceeded ? styles.bannerDanger : styles.bannerWarn}>
          {usage.exceeded
            ? `CẢNH BÁO: Đã vượt hạn mức TURN tháng ${usage.month} (${usage.usedMB.toFixed(1)} / ${usage.budgetMB} MB)!`
            : `Cảnh báo: Đã dùng ${usage.percent.toFixed(1)}% hạn mức TURN tháng ${usage.month} (${usage.usedMB.toFixed(1)} / ${usage.budgetMB} MB).`}
        </div>
      )}

      {rtcState?.cancelledDirect && (
        <div style={styles.bannerWarn}>
          <span>Đã huỷ. Không kết nối trực tiếp được từ mạng hiện tại. </span>
          <button
            style={{ ...styles.btnPrimary, padding: '6px 12px', marginLeft: 8 }}
            onClick={() => {
              setConnected(true);
              clientRef.current?.retryDirect();
            }}
          >
            Thử lại
          </button>
        </div>
      )}

      <section style={styles.card}>
        <h2 style={styles.h2}>1. Host đã ghép nối & Cài đặt trung gian</h2>
        <div style={{ fontSize: '0.8rem', color: '#94a3b8', marginBottom: 8 }}>
          Dữ liệu ghép nối được lưu riêng cho từng trình duyệt.
        </div>

        {hosts.length > 0 ? (
          <>
            <select
              style={styles.select}
              value={selectedHostPub}
              onChange={(e) => setSelectedHostPub((e.target as HTMLSelectElement).value)}
            >
              {hosts.map((h) => (
                <option key={h.hostSignPub} value={h.hostSignPub}>
                  {h.name} — {h.hostId}
                </option>
              ))}
            </select>

            <div style={styles.row}>
              <label style={{ fontSize: '0.88rem' }}>
                Máy chủ trung gian:{' '}
                <select
                  style={{ ...styles.select, width: 'auto', padding: '6px 8px', marginLeft: 4 }}
                  value={relayPolicy}
                  disabled={connected}
                  onChange={(e) => updateRelayPolicy((e.target as HTMLSelectElement).value as RelayPolicy)}
                >
                  <option value="ask">Hỏi mỗi lần (mặc định)</option>
                  <option value="always">Luôn cho phép</option>
                  <option value="never">Không bao giờ</option>
                </select>
              </label>

              <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: '0.88rem' }}>
                <input
                  type="checkbox"
                  checked={forceRelay}
                  disabled={connected}
                  onChange={(e) => setForceRelay((e.target as HTMLInputElement).checked)}
                />
                Buộc TURN
              </label>
            </div>

            <div style={styles.row}>
              {!connected ? (
                <button style={styles.btnPrimary} onClick={connectRtc}>
                  Kết nối WebRTC
                </button>
              ) : (
                <button style={styles.btnDanger} onClick={disconnectRtc}>
                  Ngắt kết nối
                </button>
              )}
              <button style={styles.btn} onClick={() => void removeSelectedHost()}>
                Xoá Host này
              </button>
            </div>
          </>
        ) : (
          <div style={{ color: '#94a3b8', fontSize: '0.9rem' }}>
            Chưa có Host nào. Hãy ghép nối một lần bên dưới.
          </div>
        )}

        <details style={{ marginTop: 12 }} open={hosts.length === 0}>
          <summary style={{ cursor: 'pointer', color: '#93c5fd', fontSize: '0.9rem' }}>
            + Ghép nối Host mới (dán mã mr1:... hoặc quét QR)
          </summary>
          <textarea
            rows={2}
            style={{ ...styles.textarea, marginTop: 8 }}
            placeholder="Dán mã mr1:... từ mrhost.exe run-console"
            value={pairCodeInput}
            onInput={(e) => setPairCodeInput((e.target as HTMLTextAreaElement).value)}
          />
          <div style={styles.row}>
            <button style={styles.btnPrimary} disabled={pairingBusy} onClick={() => void pairNewHost()}>
              {pairingBusy ? 'Đang ghép nối...' : 'Ghép nối & Lưu'}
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
          </div>
          {scanning && (
            <div style={{ marginTop: 8 }}>
              <video ref={videoRef} style={{ width: '100%', maxWidth: 320, borderRadius: 8 }} playsInline muted />
            </div>
          )}
        </details>

        {errorMsg && <div style={styles.error}>{errorMsg}</div>}
      </section>

      <section style={styles.card}>
        <h2 style={styles.h2}>2. Trạng thái kết nối & Candidate Pair</h2>
        <div style={styles.grid}>
          <div style={styles.statBox}>
            <div style={styles.statLabel}>Signaling</div>
            <div style={styles.statVal}>{rtcState?.signalingState ?? 'idle'}</div>
          </div>
          <div style={styles.statBox}>
            <div style={styles.statLabel}>ICE</div>
            <div style={styles.statVal}>{rtcState?.iceState ?? 'new'}</div>
          </div>
          <div style={styles.statBox}>
            <div style={styles.statLabel}>DTLS / PC</div>
            <div style={styles.statVal}>{rtcState?.dtlsState ?? 'new'}</div>
          </div>
          <div style={styles.statBox}>
            <div style={styles.statLabel}>DataChannel</div>
            <div style={styles.statVal}>
              ctl:{rtcState?.ctlState ?? '-'} / mouse:{rtcState?.mouseState ?? '-'}
            </div>
          </div>
          <div style={styles.statBox}>
            <div style={styles.statLabel}>RTT (DC / ICE)</div>
            <div style={styles.statVal}>
              {rtcState?.dcRttMs !== null && rtcState?.dcRttMs !== undefined ? `${rtcState.dcRttMs} ms` : '-'}
              {' / '}
              {pair?.rttMs !== null && pair?.rttMs !== undefined ? `${pair.rttMs} ms` : '-'}
            </div>
          </div>
          <div style={styles.statBox}>
            <div style={styles.statLabel}>TURN tháng này</div>
            <div style={styles.statVal}>
              {usage ? `${usage.usedMB.toFixed(2)} / ${usage.budgetMB} MB (${usage.percent.toFixed(1)}%)` : '-'}
            </div>
          </div>
        </div>

        <div style={styles.infoBox}>
          <div>
            <strong>Candidate Pair đang dùng:</strong>{' '}
            {pair ? (
              <span style={{ color: pair.isRelay ? '#f59e0b' : '#22c55e', fontWeight: 700 }}>
                {pair.localType} ↔ {pair.remoteType} {pair.isRelay ? '(QUA TRUNG GIAN)' : '(TRỰC TIẾP P2P)'}
              </span>
            ) : (
              <span style={{ color: '#94a3b8' }}>chưa chọn</span>
            )}
          </div>
          {pair && (
            <>
              <div>
                <strong>Local (Controller):</strong> <code>{pair.localAddress}:{pair.localPort}</code> ({pair.localIPVersion}, {pair.localProtocol}
                {pair.relayProtocol ? ` via ${pair.relayProtocol}` : ''})
              </div>
              <div>
                <strong>Remote (Host):</strong> <code>{pair.remoteAddress}:{pair.remotePort}</code> ({pair.remoteIPVersion}, {pair.remoteProtocol})
              </div>
            </>
          )}
        </div>

        <div style={{ ...styles.infoBox, marginTop: 8 }}>
          <strong>Thời gian thiết lập (ms):</strong>
          <div style={{ marginTop: 4, lineHeight: 1.6 }}>
            Signaling: <strong>{rtcState?.timings.signalingMs ?? '-'} ms</strong>
            {' | '}ICE: <strong>{rtcState?.timings.iceMs ?? '-'} ms</strong>
            {' | '}DTLS: <strong>{rtcState?.timings.dtlsMs ?? '-'} ms</strong>
            {' | '}DC Open: <strong>{rtcState?.timings.dcMs ?? '-'} ms</strong>
          </div>
        </div>
      </section>

      <section style={styles.card}>
        <h2 style={styles.h2}>3. Chẩn đoán ICE (Candidates & Pairs)</h2>
        <div style={{ overflowX: 'auto', marginBottom: 10 }}>
          <table style={styles.table}>
            <thead>
              <tr>
                <th style={styles.th}>Bên</th>
                <th style={styles.th}>Loại</th>
                <th style={styles.th}>Giao thức</th>
                <th style={styles.th}>Địa chỉ : Cổng</th>
                <th style={styles.th}>IP</th>
              </tr>
            </thead>
            <tbody>
              {[...(rtcState?.localCandidates ?? []), ...(rtcState?.remoteCandidates ?? [])].map((c) => (
                <tr key={c.id}>
                  <td style={styles.td}>{c.side}</td>
                  <td style={styles.td}><code>{c.candidateType}</code></td>
                  <td style={styles.td}>{c.protocol}{c.relayProtocol ? `/${c.relayProtocol}` : ''}</td>
                  <td style={styles.td}><code>{c.address}:{c.port}</code></td>
                  <td style={styles.td}>{c.ipVersion}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        <div style={{ overflowX: 'auto' }}>
          <table style={styles.table}>
            <thead>
              <tr>
                <th style={styles.th}>Local ↔ Remote</th>
                <th style={styles.th}>State</th>
                <th style={styles.th}>Nom</th>
                <th style={styles.th}>Req / Resp</th>
                <th style={styles.th}>RTT</th>
              </tr>
            </thead>
            <tbody>
              {(rtcState?.candidatePairs ?? []).map((p) => (
                <tr key={p.id} style={p.selected ? { background: '#172554' } : undefined}>
                  <td style={styles.td}><code>{p.localLabel} ↔ {p.remoteLabel}</code></td>
                  <td style={styles.td}>{p.state}</td>
                  <td style={styles.td}>{p.nominated ? 'YES' : 'no'}</td>
                  <td style={styles.td}>{p.requestsSent} / {p.responsesReceived}</td>
                  <td style={styles.td}>{p.rttMs !== null ? `${p.rttMs} ms` : '-'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section style={styles.card}>
        <h2 style={styles.h2}>4. Đo tốc độ DataChannel (20 MB mỗi chiều)</h2>
        <div style={styles.row}>
          <button
            style={styles.btnPrimary}
            disabled={rtcState?.ctlState !== 'open' || speedBusy}
            onClick={() => void runSpeedTest()}
          >
            {speedBusy ? 'Đang đo...' : 'Đo tốc độ datachannel (20 MB ↑/↓)'}
          </button>
          {speedProgress && <span style={{ fontSize: '0.9rem', color: '#93c5fd' }}>{speedProgress}</span>}
        </div>
        {speedResult && (
          <div style={styles.infoBox}>
            <div>
              <strong>Upload (Controller → Host):</strong>{' '}
              <span style={{ color: '#22c55e', fontWeight: 700 }}>{speedResult.uploadMbps.toFixed(2)} Mbps</span> ({speedResult.uploadMs} ms)
            </div>
            <div>
              <strong>Download (Host → Controller):</strong>{' '}
              <span style={{ color: '#22c55e', fontWeight: 700 }}>{speedResult.downloadMbps.toFixed(2)} Mbps</span> ({speedResult.downloadMs} ms)
            </div>
          </div>
        )}
      </section>

      <section style={styles.card}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 8 }}>
          <h2 style={{ ...styles.h2, margin: 0 }}>5. Nhật ký (Log)</h2>
          <button style={styles.btn} onClick={() => void copyLogs()}>
            {copiedLog ? 'Đã copy!' : 'Copy toàn bộ log'}
          </button>
        </div>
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
    padding: 16,
    maxWidth: 860,
    margin: '0 auto',
    boxSizing: 'border-box',
  },
  header: { marginBottom: 14 },
  sub: { fontSize: '0.85rem', color: '#94a3b8', marginTop: 4 },
  relayBadge: {
    background: '#d97706',
    color: '#fff',
    fontSize: '0.78rem',
    fontWeight: 700,
    padding: '3px 8px',
    borderRadius: 6,
  },
  card: {
    background: '#1e293b',
    borderRadius: 10,
    padding: 14,
    marginBottom: 14,
    border: '1px solid #334155',
  },
  h2: { margin: '0 0 10px 0', fontSize: '1rem', color: '#f8fafc' },
  select: {
    width: '100%',
    padding: 10,
    borderRadius: 8,
    background: '#0f172a',
    color: '#f8fafc',
    border: '1px solid #475569',
    fontSize: '0.9rem',
  },
  textarea: {
    width: '100%',
    boxSizing: 'border-box',
    background: '#0f172a',
    color: '#f8fafc',
    border: '1px solid #475569',
    borderRadius: 8,
    padding: 10,
    fontFamily: 'monospace',
    fontSize: '0.84rem',
  },
  row: { display: 'flex', flexWrap: 'wrap', gap: 10, marginTop: 10, alignItems: 'center' },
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
  grid: {
    display: 'grid',
    gridTemplateColumns: 'repeat(auto-fit, minmax(150px, 1fr))',
    gap: 8,
    marginBottom: 10,
  },
  statBox: {
    background: '#0f172a',
    borderRadius: 8,
    padding: '8px 10px',
    border: '1px solid #334155',
  },
  statLabel: { fontSize: '0.75rem', color: '#94a3b8' },
  statVal: { fontSize: '0.9rem', fontWeight: 600, marginTop: 2 },
  infoBox: {
    marginTop: 8,
    padding: 10,
    borderRadius: 8,
    background: '#0f172a',
    fontSize: '0.86rem',
    display: 'flex',
    flexDirection: 'column',
    gap: 4,
  },
  table: { width: '100%', borderCollapse: 'collapse', fontSize: '0.78rem' },
  th: { textAlign: 'left', borderBottom: '1px solid #334155', padding: '5px 6px', color: '#94a3b8' },
  td: { borderBottom: '1px solid #0f172a', padding: '5px 6px', verticalAlign: 'top' },
  error: {
    marginTop: 10,
    padding: 10,
    borderRadius: 8,
    background: '#450a0a',
    color: '#fca5a5',
    fontSize: '0.88rem',
  },
  bannerWarn: {
    padding: 10,
    borderRadius: 8,
    background: '#78350f',
    color: '#fde68a',
    marginBottom: 12,
    fontSize: '0.9rem',
    fontWeight: 600,
  },
  bannerDanger: {
    padding: 10,
    borderRadius: 8,
    background: '#7f1d1d',
    color: '#fecaca',
    marginBottom: 12,
    fontSize: '0.9rem',
    fontWeight: 600,
  },
  logBox: {
    background: '#020617',
    color: '#94a3b8',
    padding: 10,
    borderRadius: 8,
    fontSize: '0.78rem',
    maxHeight: 220,
    overflowY: 'auto',
    margin: 0,
    whiteSpace: 'pre-wrap',
  },
};

render(<DebugRtcApp />, document.getElementById('app')!);
