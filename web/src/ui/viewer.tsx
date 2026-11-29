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

interface LatencyStats {
  current: number | null;
  avg: number | null;
  min: number | null;
  max: number | null;
  samples: number;
}

/**
 * Decodes the 40-bit 8x8 px black/white latency barcode at (8, 8) from the video element.
 * Returns the decoded uint32 timestamp if sync header + 4-bit XOR checksum match, else null.
 */
function decodeLatencyBarcode(
  video: HTMLVideoElement,
  canvas: HTMLCanvasElement,
): number | null {
  if (video.readyState < 2 || video.videoWidth < 340 || video.videoHeight < 24) return null;
  const cropW = 336;
  const cropH = 24;
  if (canvas.width !== cropW || canvas.height !== cropH) {
    canvas.width = cropW;
    canvas.height = cropH;
  }
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  if (!ctx) return null;
  ctx.drawImage(video, 0, 0, cropW, cropH, 0, 0, cropW, cropH);
  const img = ctx.getImageData(0, 0, cropW, cropH).data;

  // Sample center 4x4 of each 8x8 cell starting at (8, 8)
  const bits: number[] = [];
  for (let b = 0; b < 40; b++) {
    const cx = 8 + b * 8 + 2;
    const cy = 8 + 2;
    let lumaSum = 0;
    for (let dy = 0; dy < 4; dy++) {
      for (let dx = 0; dx < 4; dx++) {
        const off = ((cy + dy) * cropW + (cx + dx)) * 4;
        lumaSum += 0.299 * img[off] + 0.587 * img[off + 1] + 0.114 * img[off + 2];
      }
    }
    bits.push(lumaSum / 16 > 127 ? 1 : 0);
  }

  // Verify sync header: 1, 0, 1, 0
  if (bits[0] !== 1 || bits[1] !== 0 || bits[2] !== 1 || bits[3] !== 0) {
    return null;
  }

  let ts = 0;
  for (let i = 0; i < 32; i++) {
    ts = ((ts << 1) | bits[4 + i]) >>> 0;
  }
  let rxChk = 0;
  for (let i = 0; i < 4; i++) {
    rxChk = (rxChk << 1) | bits[36 + i];
  }

  let expChk = 0;
  for (let shift = 0; shift < 32; shift += 4) {
    expChk ^= (ts >>> shift) & 0xf;
  }
  expChk ^= 0xa;
  if (rxChk !== expChk) return null;
  return ts;
}

function ViewerApp() {
  const [identity, setIdentity] = useState<DeviceIdentity | null>(null);
  const [hosts, setHosts] = useState<SavedHost[]>([]);
  const [selectedHostPub, setSelectedHostPub] = useState('');
  const [relayPolicy, setRelayPolicy] = useState<RelayPolicy>(() => getSavedRelayPolicy());

  const [pairCodeInput, setPairCodeInput] = useState('');
  const [pairingBusy, setPairingBusy] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  const [viewing, setViewing] = useState(false);
  const [rtcState, setRtcState] = useState<RtcStateSnapshot | null>(null);
  const [showStats, setShowStats] = useState(true);
  const [toolbarCollapsed, setToolbarCollapsed] = useState(false);

  // Latency measurement state (B6)
  const [latencyActive, setLatencyActive] = useState(false);
  const [latencyStats, setLatencyStats] = useState<LatencyStats>({
    current: null,
    avg: null,
    min: null,
    max: null,
    samples: 0,
  });

  // Local pinch-zoom & pan state
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const touchRef = useRef<{
    mode: 'none' | 'pan' | 'pinch';
    startX: number;
    startY: number;
    origPanX: number;
    origPanY: number;
    startDist: number;
    origZoom: number;
    lastTap: number;
  }>({ mode: 'none', startX: 0, startY: 0, origPanX: 0, origPanY: 0, startDist: 1, origZoom: 1, lastTap: 0 });

  const clientRef = useRef<RtcClient | null>(null);
  const videoElRef = useRef<HTMLVideoElement | null>(null);
  const qrVideoRef = useRef<HTMLVideoElement | null>(null);
  const scannerRef = useRef<QrScanner | null>(null);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const latencySamplesRef = useRef<number[]>([]);
  const lastDecodedTsRef = useRef<number>(0);

  useEffect(() => {
    void (async () => {
      try {
        const id = await loadOrCreateDeviceIdentity();
        setIdentity(id);
        const list = await listSavedHosts();
        setHosts(list);
        if (list.length > 0) setSelectedHostPub(list[0].hostSignPub);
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

  // Latency measurement loop (B6)
  useEffect(() => {
    if (!latencyActive || !viewing) {
      clientRef.current?.sendLatencyMarker(0);
      return;
    }
    latencySamplesRef.current = [];
    lastDecodedTsRef.current = 0;
    setLatencyStats({ current: null, avg: null, min: null, max: null, samples: 0 });

    const sendNow = () => {
      const ts32 = (Math.floor(performance.now()) & 0x7fffffff) || 1;
      clientRef.current?.sendLatencyMarker(ts32);
    };
    sendNow();
    const sendTimer = setInterval(sendNow, 500);

    if (!canvasRef.current) {
      canvasRef.current = document.createElement('canvas');
    }
    let stopped = false;
    let rafId = 0;
    let vfcId = 0;

    const sampleFrame = () => {
      const vid = videoElRef.current;
      const cvs = canvasRef.current;
      if (vid && cvs) {
        const decoded = decodeLatencyBarcode(vid, cvs);
        if (decoded !== null && decoded !== lastDecodedTsRef.current) {
          lastDecodedTsRef.current = decoded;
          const now32 = Math.floor(performance.now()) & 0x7fffffff;
          const diff = (now32 - decoded) >>> 0;
          if (diff < 5000) {
            const arr = latencySamplesRef.current;
            arr.push(diff);
            if (arr.length > 30) arr.shift();
            const sum = arr.reduce((a, b) => a + b, 0);
            setLatencyStats({
              current: diff,
              avg: Math.round(sum / arr.length),
              min: Math.min(...arr),
              max: Math.max(...arr),
              samples: arr.length,
            });
          }
        }
      }
    };

    const vid = videoElRef.current as (HTMLVideoElement & {
      requestVideoFrameCallback?: (cb: () => void) => number;
      cancelVideoFrameCallback?: (id: number) => void;
    }) | null;

    if (vid && typeof vid.requestVideoFrameCallback === 'function') {
      const onVfc = () => {
        if (stopped) return;
        sampleFrame();
        vfcId = vid.requestVideoFrameCallback!(onVfc);
      };
      vfcId = vid.requestVideoFrameCallback(onVfc);
    } else {
      const tick = () => {
        if (stopped) return;
        sampleFrame();
        rafId = requestAnimationFrame(tick);
      };
      rafId = requestAnimationFrame(tick);
    }

    return () => {
      stopped = true;
      clearInterval(sendTimer);
      if (rafId) cancelAnimationFrame(rafId);
      if (vfcId && vid?.cancelVideoFrameCallback) vid.cancelVideoFrameCallback(vfcId);
      clientRef.current?.sendLatencyMarker(0);
    };
  }, [latencyActive, viewing]);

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
        finish('Hết thời gian chờ phản hồi ghép nối (15s).');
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
      if (!qrVideoRef.current) return;
      try {
        const scanner = new QrScanner(
          qrVideoRef.current,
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

  const connectViewer = () => {
    if (!identity || !selectedHost) return;
    setErrorMsg('');
    setZoom(1);
    setPan({ x: 0, y: 0 });
    clientRef.current?.stop();

    const client = new RtcClient({
      identity,
      host: selectedHost,
      relayPolicy,
      wantVideo: true,
      onVideoStream: (stream) => {
        const v = videoElRef.current;
        if (v) {
          v.srcObject = stream;
          void v.play().catch(() => {});
        }
      },
      onStateChange: (st) => setRtcState(st),
      onLog: () => {},
    });
    clientRef.current = client;
    setViewing(true);
    void saveHost({ ...selectedHost, lastConnectedAt: Date.now() });
    client.start();
  };

  const disconnectViewer = () => {
    setLatencyActive(false);
    clientRef.current?.stop();
    clientRef.current = null;
    if (videoElRef.current) videoElRef.current.srcObject = null;
    setViewing(false);
  };

  const toggleFullscreen = async () => {
    try {
      if (!document.fullscreenElement) {
        await stageRef.current?.requestFullscreen();
      } else {
        await document.exitFullscreen();
      }
    } catch {
      // iOS Safari may not support Fullscreen API on div; ignore gracefully
    }
  };

  // Touch pinch-zoom & local pan handlers
  const onTouchStart = (e: TouchEvent) => {
    const t = touchRef.current;
    if (e.touches.length === 1) {
      const now = Date.now();
      if (now - t.lastTap < 280) {
        setZoom(1);
        setPan({ x: 0, y: 0 });
        t.lastTap = 0;
        return;
      }
      t.lastTap = now;
      t.mode = 'pan';
      t.startX = e.touches[0].clientX;
      t.startY = e.touches[0].clientY;
      t.origPanX = pan.x;
      t.origPanY = pan.y;
    } else if (e.touches.length === 2) {
      t.mode = 'pinch';
      const dx = e.touches[0].clientX - e.touches[1].clientX;
      const dy = e.touches[0].clientY - e.touches[1].clientY;
      t.startDist = Math.hypot(dx, dy) || 1;
      t.origZoom = zoom;
    }
  };

  const onTouchMove = (e: TouchEvent) => {
    const t = touchRef.current;
    if (t.mode === 'pan' && e.touches.length === 1 && zoom > 1) {
      e.preventDefault();
      setPan({
        x: t.origPanX + (e.touches[0].clientX - t.startX),
        y: t.origPanY + (e.touches[0].clientY - t.startY),
      });
    } else if (t.mode === 'pinch' && e.touches.length === 2) {
      e.preventDefault();
      const dx = e.touches[0].clientX - e.touches[1].clientX;
      const dy = e.touches[0].clientY - e.touches[1].clientY;
      const dist = Math.hypot(dx, dy) || 1;
      const nextZoom = Math.max(1, Math.min(4, t.origZoom * (dist / t.startDist)));
      setZoom(nextZoom);
      if (nextZoom <= 1.02) setPan({ x: 0, y: 0 });
    }
  };

  const onTouchEnd = () => {
    touchRef.current.mode = 'none';
  };

  if (!viewing) {
    return (
      <div style={styles.lobby}>
        <h1 style={{ margin: '0 0 6px 0', fontSize: '1.35rem' }}>MiniRemote — Xem màn hình</h1>
        <div style={{ fontSize: '0.84rem', color: '#94a3b8', marginBottom: 16 }}>
          Dữ liệu ghép nối được lưu riêng cho từng trình duyệt ·{' '}
          <a href="./debug-rtc.html" style={{ color: '#60a5fa' }}>
            Debug WebRTC
          </a>
        </div>

        <div style={styles.card}>
          <h2 style={styles.h2}>Chọn máy Windows</h2>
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

              <div style={{ marginTop: 10 }}>
                <label style={{ fontSize: '0.88rem' }}>
                  Máy chủ trung gian:{' '}
                  <select
                    style={{ ...styles.select, width: 'auto', padding: '6px 8px', marginLeft: 4 }}
                    value={relayPolicy}
                    onChange={(e) => updateRelayPolicy((e.target as HTMLSelectElement).value as RelayPolicy)}
                  >
                    <option value="ask">Hỏi mỗi lần (mặc định)</option>
                    <option value="always">Luôn cho phép</option>
                    <option value="never">Không bao giờ</option>
                  </select>
                </label>
              </div>

              <div style={{ marginTop: 12 }}>
                <button style={styles.btnPrimary} onClick={connectViewer}>
                  Kết nối & Xem màn hình
                </button>
              </div>
            </>
          ) : (
            <div style={{ color: '#94a3b8', fontSize: '0.9rem' }}>
              Chưa có máy nào được ghép nối. Hãy quét QR hoặc dán mã bên dưới.
            </div>
          )}

          <details style={{ marginTop: 14 }} open={hosts.length === 0}>
            <summary style={{ cursor: 'pointer', color: '#93c5fd', fontSize: '0.9rem' }}>
              + Ghép nối máy mới (QR hoặc mã mr1:...)
            </summary>
            <textarea
              rows={2}
              style={{ ...styles.textarea, marginTop: 8 }}
              placeholder="Dán mã mr1:... từ mrhost.exe run-console"
              value={pairCodeInput}
              onInput={(e) => setPairCodeInput((e.target as HTMLTextAreaElement).value)}
            />
            <div style={{ display: 'flex', gap: 8, marginTop: 8, flexWrap: 'wrap' }}>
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
                <video ref={qrVideoRef} style={{ width: '100%', maxWidth: 320, borderRadius: 8 }} playsInline muted />
              </div>
            )}
          </details>

          {errorMsg && <div style={styles.error}>{errorMsg}</div>}
        </div>
      </div>
    );
  }

  const vStats = rtcState?.videoStats;

  return (
    <div
      ref={stageRef}
      style={styles.stage}
      onTouchStart={onTouchStart}
      onTouchMove={onTouchMove}
      onTouchEnd={onTouchEnd}
    >
      {rtcState?.relayPrompt && (
        <RelayConsentModal
          prompt={rtcState.relayPrompt}
          onApprove={() => clientRef.current?.approveRelay()}
          onCancel={() => {
            clientRef.current?.cancelRelay();
          }}
        />
      )}

      <video
        ref={videoElRef}
        muted
        autoPlay
        playsInline
        style={{
          width: '100%',
          height: '100%',
          objectFit: 'contain',
          transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})`,
          transformOrigin: 'center center',
          touchAction: 'none',
        }}
      />

      {/* Cancelled direct connection overlay */}
      {rtcState?.cancelledDirect && (
        <div style={styles.centerOverlay}>
          <div style={styles.centerCard}>
            <div style={{ marginBottom: 12 }}>
              Đã huỷ. Không kết nối trực tiếp được từ mạng hiện tại.
            </div>
            <div style={{ display: 'flex', gap: 10, justifyContent: 'center' }}>
              <button style={styles.btnPrimary} onClick={() => clientRef.current?.retryDirect()}>
                Thử lại
              </button>
              <button style={styles.btn} onClick={disconnectViewer}>
                Quay lại
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Floating top toolbar */}
      <div style={styles.toolbar}>
        <button
          style={styles.toolBtn}
          onClick={() => setToolbarCollapsed((v) => !v)}
          title="Thu gọn / Mở rộng"
        >
          {toolbarCollapsed ? '☰' : '✕'}
        </button>

        {!toolbarCollapsed && (
          <>
            <span style={{ fontSize: '0.82rem', fontWeight: 600, marginRight: 4 }}>
              {selectedHost?.name}
            </span>
            {rtcState?.ctlState === 'open' ? (
              rtcState.isRelay ? (
                <span style={styles.relayBadge}>Đang qua trung gian</span>
              ) : (
                <span style={styles.directBadge}>Trực tiếp</span>
              )
            ) : (
              <span style={styles.connectingBadge}>
                {rtcState?.iceState === 'checking' ? 'Đang kết nối...' : (rtcState?.signalingState ?? '...')}
              </span>
            )}
            <button style={styles.toolBtn} onClick={() => setShowStats((v) => !v)}>
              {showStats ? 'Ẩn chỉ số' : 'Chỉ số'}
            </button>
            <button
              style={latencyActive ? styles.toolBtnActive : styles.toolBtn}
              disabled={rtcState?.ctlState !== 'open'}
              onClick={() => setLatencyActive((v) => !v)}
            >
              {latencyActive ? 'Dừng đo trễ' : 'Đo độ trễ'}
            </button>
            <button style={styles.toolBtn} onClick={() => void toggleFullscreen()}>
              Toàn MH
            </button>
            <button style={styles.toolBtnDanger} onClick={disconnectViewer}>
              Ngắt
            </button>
          </>
        )}
      </div>

      {/* Stats & Latency overlay */}
      {showStats && (
        <div style={styles.statsOverlay}>
          <div>
            <strong>{rtcState?.isRelay ? 'Qua trung gian (TURN)' : 'Trực tiếp (P2P)'}</strong>
            {' · '}
            {vStats?.width ? `${vStats.width}×${vStats.height}` : 'đang chờ hình...'}
          </div>
          <div>
            FPS: <strong>{vStats?.fps ?? 0}</strong>
            {' · '}Bitrate: <strong>{vStats?.bitrateKbps ?? 0} kbps</strong>
          </div>
          <div>
            RTT: <strong>{rtcState?.dcRttMs ?? '-'} ms</strong>
            {' · '}Decode: <strong>{vStats?.avgDecodeMs ?? '-'} ms</strong>
            {' · '}Dropped: <strong>{vStats?.framesDropped ?? 0}</strong>
          </div>
          <div>
            Jitter buffer: <strong>{vStats?.jitterBufferMs ?? '-'} ms</strong>
            {' '}
            (jitterBufferTarget:{' '}
            {rtcState?.jitterBufferTargetSupported === null
              ? '...'
              : rtcState?.jitterBufferTargetSupported
                ? 'hỗ trợ'
                : 'không hỗ trợ'}
            )
          </div>
          {rtcState?.hostStats && (
            <div style={{ color: '#a5f3fc' }}>
              Host: cap <strong>{rtcState.hostStats.capMs}</strong> ms
              {' · '}conv <strong>{rtcState.hostStats.convMs}</strong> ms
              {' · '}enc <strong>{rtcState.hostStats.encMs}</strong> ms
              {' · '}fps chụp/mã hoá{' '}
              <strong>
                {rtcState.hostStats.capFps}/{rtcState.hostStats.encFps}
              </strong>
              {' · '}bỏ <strong>{rtcState.hostStats.dropped}</strong>
              {' · '}encoder <strong>{rtcState.hostStats.encoder}</strong>
            </div>
          )}
          {latencyActive && (
            <div style={{ marginTop: 4, borderTop: '1px solid #334155', paddingTop: 4, color: '#38bdf8' }}>
              Độ trễ thật (khứ hồi):{' '}
              <strong>{latencyStats.current !== null ? `${latencyStats.current} ms` : 'đang đọc...'}</strong>
              {latencyStats.samples > 0 && (
                <span>
                  {' '}
                  (TB: {latencyStats.avg} | Min: {latencyStats.min} | Max: {latencyStats.max})
                </span>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  lobby: {
    fontFamily: 'system-ui, -apple-system, sans-serif',
    background: '#0f172a',
    color: '#e2e8f0',
    minHeight: '100vh',
    padding: 16,
    maxWidth: 600,
    margin: '0 auto',
    boxSizing: 'border-box',
    overflowY: 'auto',
  },
  card: {
    background: '#1e293b',
    borderRadius: 12,
    padding: 16,
    border: '1px solid #334155',
  },
  h2: { margin: '0 0 10px 0', fontSize: '1rem' },
  select: {
    width: '100%',
    padding: 10,
    borderRadius: 8,
    background: '#0f172a',
    color: '#f8fafc',
    border: '1px solid #475569',
    fontSize: '0.92rem',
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
  btnPrimary: {
    background: '#2563eb',
    color: '#fff',
    border: 'none',
    borderRadius: 8,
    padding: '10px 16px',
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
  stage: {
    position: 'fixed',
    inset: 0,
    background: '#000',
    overflow: 'hidden',
    userSelect: 'none',
    fontFamily: 'system-ui, -apple-system, sans-serif',
  },
  toolbar: {
    position: 'fixed',
    top: 'max(8px, env(safe-area-inset-top))',
    left: '50%',
    transform: 'translateX(-50%)',
    display: 'flex',
    alignItems: 'center',
    gap: 6,
    padding: '6px 10px',
    borderRadius: 10,
    background: 'rgba(15, 23, 42, 0.82)',
    backdropFilter: 'blur(6px)',
    border: '1px solid rgba(148, 163, 184, 0.25)',
    zIndex: 50,
    maxWidth: '96vw',
    flexWrap: 'wrap',
  },
  toolBtn: {
    background: '#334155',
    color: '#f8fafc',
    border: 'none',
    borderRadius: 6,
    padding: '6px 10px',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  toolBtnActive: {
    background: '#0284c7',
    color: '#fff',
    border: 'none',
    borderRadius: 6,
    padding: '6px 10px',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  toolBtnDanger: {
    background: '#dc2626',
    color: '#fff',
    border: 'none',
    borderRadius: 6,
    padding: '6px 10px',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  relayBadge: {
    background: '#d97706',
    color: '#fff',
    fontSize: '0.74rem',
    fontWeight: 700,
    padding: '3px 7px',
    borderRadius: 6,
  },
  directBadge: {
    background: '#16a34a',
    color: '#fff',
    fontSize: '0.74rem',
    fontWeight: 700,
    padding: '3px 7px',
    borderRadius: 6,
  },
  connectingBadge: {
    background: '#475569',
    color: '#e2e8f0',
    fontSize: '0.74rem',
    fontWeight: 600,
    padding: '3px 7px',
    borderRadius: 6,
  },
  statsOverlay: {
    position: 'fixed',
    bottom: 'max(10px, env(safe-area-inset-bottom))',
    left: 10,
    background: 'rgba(2, 6, 23, 0.78)',
    border: '1px solid rgba(148, 163, 184, 0.25)',
    borderRadius: 8,
    padding: '8px 10px',
    fontSize: '0.76rem',
    lineHeight: 1.45,
    color: '#e2e8f0',
    zIndex: 40,
    pointerEvents: 'none',
  },
  centerOverlay: {
    position: 'fixed',
    inset: 0,
    background: 'rgba(2, 6, 23, 0.75)',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 16,
    zIndex: 60,
  },
  centerCard: {
    background: '#1e293b',
    border: '1px solid #475569',
    borderRadius: 12,
    padding: 18,
    maxWidth: 400,
    textAlign: 'center',
    fontSize: '0.94rem',
  },
};

render(<ViewerApp />, document.getElementById('app')!);
