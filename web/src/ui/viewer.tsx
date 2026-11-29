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
import { clientToVideoNorm, videoNormToStagePx } from '../input/coords';
import { attachMobileIme } from '../input/ime';
import { type SimpleTouch, TouchGestureController, type TouchMode } from '../input/touch';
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

const STICKY_MODS: Array<{ label: string; code: string }> = [
  { label: 'Ctrl', code: 'ControlLeft' },
  { label: 'Alt', code: 'AltLeft' },
  { label: 'Shift', code: 'ShiftLeft' },
  { label: 'Win', code: 'MetaLeft' },
];

const SPECIAL_KEYS: Array<{ label: string; code?: string; combo?: string[]; sas?: boolean }> = [
  { label: 'Esc', code: 'Escape' },
  { label: 'Tab', code: 'Tab' },
  { label: 'Del', code: 'Delete' },
  { label: 'Home', code: 'Home' },
  { label: 'End', code: 'End' },
  { label: '←', code: 'ArrowLeft' },
  { label: '↑', code: 'ArrowUp' },
  { label: '↓', code: 'ArrowDown' },
  { label: '→', code: 'ArrowRight' },
  { label: 'Ctrl+C', combo: ['ControlLeft', 'KeyC'] },
  { label: 'Ctrl+V', combo: ['ControlLeft', 'KeyV'] },
  { label: 'Ctrl+Z', combo: ['ControlLeft', 'KeyZ'] },
  { label: 'Alt+F4', combo: ['AltLeft', 'F4'] },
  { label: 'Win+R', combo: ['MetaLeft', 'KeyR'] },
  { label: 'Win+D', combo: ['MetaLeft', 'KeyD'] },
  { label: 'Ctrl+Alt+Del', sas: true },
  { label: 'F1', code: 'F1' },
  { label: 'F2', code: 'F2' },
  { label: 'F3', code: 'F3' },
  { label: 'F4', code: 'F4' },
  { label: 'F5', code: 'F5' },
  { label: 'F6', code: 'F6' },
  { label: 'F7', code: 'F7' },
  { label: 'F8', code: 'F8' },
  { label: 'F9', code: 'F9' },
  { label: 'F10', code: 'F10' },
  { label: 'F11', code: 'F11' },
  { label: 'F12', code: 'F12' },
];

function decodeLatencyBarcode(video: HTMLVideoElement, canvas: HTMLCanvasElement): number | null {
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
  if (bits[0] !== 1 || bits[1] !== 0 || bits[2] !== 1 || bits[3] !== 0) return null;

  let ts = 0;
  for (let i = 0; i < 32; i++) ts = ((ts << 1) | bits[4 + i]) >>> 0;
  let rxChk = 0;
  for (let i = 0; i < 4; i++) rxChk = (rxChk << 1) | bits[36 + i];

  let expChk = 0;
  for (let shift = 0; shift < 32; shift += 4) expChk ^= (ts >>> shift) & 0xf;
  expChk ^= 0xa;
  return rxChk === expChk ? ts : null;
}

function defaultTouchMode(): TouchMode {
  return window.innerWidth >= 768 ? 'direct' : 'trackpad';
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
  const [toastMsg, setToastMsg] = useState('');

  const [viewing, setViewing] = useState(false);
  const [rtcState, setRtcState] = useState<RtcStateSnapshot | null>(null);
  const [showStats, setShowStats] = useState(false);
  const [toolbarCollapsed, setToolbarCollapsed] = useState(false);
  const [pillPos, setPillPos] = useState({ x: 12, y: 12 });

  // Input UI state
  const [touchMode, setTouchMode] = useState<TouchMode>(() => defaultTouchMode());
  const [showKbdBar, setShowKbdBar] = useState(false);
  const [stickyMods, setStickyMods] = useState<Record<string, boolean>>({});
  const [virtualCursor, setVirtualCursor] = useState({ x: 32768, y: 32768, visible: false });

  // Latency measurement state
  const [latencyActive, setLatencyActive] = useState(false);
  const [latencyStats, setLatencyStats] = useState<LatencyStats>({
    current: null,
    avg: null,
    min: null,
    max: null,
    samples: 0,
  });

  // Local zoom & pan state
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });

  const clientRef = useRef<RtcClient | null>(null);
  const videoElRef = useRef<HTMLVideoElement | null>(null);
  const qrVideoRef = useRef<HTMLVideoElement | null>(null);
  const scannerRef = useRef<QrScanner | null>(null);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const imeInputRef = useRef<HTMLTextAreaElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const latencySamplesRef = useRef<number[]>([]);
  const lastDecodedTsRef = useRef<number>(0);

  // Coalesced mouse move via requestAnimationFrame
  const pendingMouseRef = useRef<{ x: number; y: number } | null>(null);
  const mouseRafRef = useRef<number>(0);

  // Draggable collapsed pill ref
  const pillDragRef = useRef<{ dragging: boolean; moved: boolean; startX: number; startY: number; origX: number; origY: number }>({
    dragging: false,
    moved: false,
    startX: 0,
    startY: 0,
    origX: 12,
    origY: 12,
  });

  const stickyRef = useRef<Record<string, boolean>>({});
  stickyRef.current = stickyMods;

  const showToast = (msg: string) => {
    setToastMsg(msg);
    setTimeout(() => setToastMsg((cur) => (cur === msg ? '' : cur)), 3200);
  };

  const scheduleMouseMove = (nx: number, ny: number) => {
    pendingMouseRef.current = { x: nx, y: ny };
    if (!mouseRafRef.current) {
      mouseRafRef.current = requestAnimationFrame(() => {
        mouseRafRef.current = 0;
        const pt = pendingMouseRef.current;
        if (pt) {
          pendingMouseRef.current = null;
          clientRef.current?.sendMouseMove(pt.x, pt.y);
        }
      });
    }
  };

  // Touch gesture state machine
  const touchCtrlRef = useRef<TouchGestureController | null>(null);
  if (!touchCtrlRef.current) {
    touchCtrlRef.current = new TouchGestureController(
      {
        onMove: (nx, ny) => {
          setVirtualCursor({ x: nx, y: ny, visible: true });
          scheduleMouseMove(nx, ny);
        },
        onButton: (b, d) => {
          clientRef.current?.sendCtl({ t: 'mb', b, d });
        },
        onWheel: (dx, dy) => {
          clientRef.current?.sendCtl({ t: 'wh', dx, dy });
        },
        onZoomPan: (z, px, py) => {
          setZoom(z);
          setPan({ x: px, y: py });
        },
      },
      defaultTouchMode(),
    );
  }

  useEffect(() => {
    touchCtrlRef.current?.setMode(touchMode);
    if (touchMode !== 'trackpad') {
      setVirtualCursor((v) => ({ ...v, visible: false }));
    }
  }, [touchMode]);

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
      } else {
        clientRef.current?.sendCtl({ t: 'release' });
      }
    };
    const onBlur = () => {
      clientRef.current?.sendCtl({ t: 'release' });
    };
    document.addEventListener('visibilitychange', onVis);
    window.addEventListener('blur', onBlur);
    return () => {
      document.removeEventListener('visibilitychange', onVis);
      window.removeEventListener('blur', onBlur);
      if (mouseRafRef.current) cancelAnimationFrame(mouseRafRef.current);
      clientRef.current?.stop();
      scannerRef.current?.destroy();
    };
  }, []);

  // Desktop keyboard capture + navigator.keyboard.lock() in fullscreen
  useEffect(() => {
    if (!viewing) return;

    const onKeyDown = (e: KeyboardEvent) => {
      if (document.activeElement === imeInputRef.current) return;
      if (!clientRef.current) return;
      e.preventDefault();
      if (!e.repeat) {
        clientRef.current.sendCtl({ t: 'key', code: e.code, d: true });
      } else {
        clientRef.current.sendCtl({ t: 'key', code: e.code, d: true });
      }
    };

    const onKeyUp = (e: KeyboardEvent) => {
      if (document.activeElement === imeInputRef.current) return;
      if (!clientRef.current) return;
      e.preventDefault();
      clientRef.current.sendCtl({ t: 'key', code: e.code, d: false });
    };

    const onFsChange = () => {
      const kb = (navigator as unknown as { keyboard?: { lock?: () => Promise<void>; unlock?: () => void } }).keyboard;
      if (document.fullscreenElement) {
        void kb?.lock?.().catch(() => {});
      } else {
        kb?.unlock?.();
      }
    };

    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('keyup', onKeyUp);
    document.addEventListener('fullscreenchange', onFsChange);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('keyup', onKeyUp);
      document.removeEventListener('fullscreenchange', onFsChange);
      const kb = (navigator as unknown as { keyboard?: { unlock?: () => void } }).keyboard;
      kb?.unlock?.();
    };
  }, [viewing]);

  // Attach mobile IME handler to hidden textarea
  useEffect(() => {
    if (!viewing || !imeInputRef.current) return;
    const consumeStickyWrap = (fn: () => void) => {
      const armed = Object.keys(stickyRef.current).filter((k) => stickyRef.current[k]);
      for (const m of armed) clientRef.current?.sendCtl({ t: 'key', code: m, d: true });
      fn();
      for (let i = armed.length - 1; i >= 0; i--) {
        clientRef.current?.sendCtl({ t: 'key', code: armed[i], d: false });
      }
      if (armed.length > 0) setStickyMods({});
    };

    return attachMobileIme(imeInputRef.current, {
      onText: (text) => {
        const armed = Object.keys(stickyRef.current).filter((k) => stickyRef.current[k]);
        if (armed.length > 0 && text.length === 1 && /^[a-zA-Z0-9]$/.test(text)) {
          const code = /^[0-9]$/.test(text) ? `Digit${text}` : `Key${text.toUpperCase()}`;
          consumeStickyWrap(() => {
            clientRef.current?.sendCtl({ t: 'key', code, d: true });
            clientRef.current?.sendCtl({ t: 'key', code, d: false });
          });
          return;
        }
        clientRef.current?.sendCtl({ t: 'text', s: text });
      },
      onKey: (code) => {
        consumeStickyWrap(() => {
          clientRef.current?.sendCtl({ t: 'key', code, d: true });
          clientRef.current?.sendCtl({ t: 'key', code, d: false });
        });
      },
    });
  }, [viewing]);

  // Latency measurement loop using requestVideoFrameCallback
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

    if (!canvasRef.current) canvasRef.current = document.createElement('canvas');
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

    const vid = videoElRef.current as
      | (HTMLVideoElement & {
          requestVideoFrameCallback?: (cb: () => void) => number;
          cancelVideoFrameCallback?: (id: number) => void;
        })
      | null;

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
      const timeout = setTimeout(() => finish('Hết thời gian chờ phản hồi ghép nối (15s).'), 15_000);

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
      onNotice: (msg) => showToast(msg),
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
    setShowKbdBar(false);
    clientRef.current?.stop();
    clientRef.current = null;
    if (videoElRef.current) videoElRef.current.srcObject = null;
    setViewing(false);
  };

  const toggleFullscreen = async () => {
    try {
      if (!document.fullscreenElement) await stageRef.current?.requestFullscreen();
      else await document.exitFullscreen();
    } catch {
      // ignore on iOS Safari
    }
  };

  const cycleTouchMode = () => {
    setTouchMode((cur) => (cur === 'trackpad' ? 'direct' : cur === 'direct' ? 'zoom' : 'trackpad'));
  };

  const toggleVirtualKeyboard = () => {
    const next = !showKbdBar;
    setShowKbdBar(next);
    if (next) {
      setTimeout(() => imeInputRef.current?.focus(), 30);
    } else {
      imeInputRef.current?.blur();
    }
  };

  const sendSpecialKey = (item: (typeof SPECIAL_KEYS)[number]) => {
    if (item.sas) {
      clientRef.current?.sendCtl({ t: 'sas' });
      return;
    }
    if (item.combo) {
      clientRef.current?.sendCtl({ t: 'combo', keys: item.combo });
      return;
    }
    if (item.code) {
      const armed = Object.keys(stickyMods).filter((k) => stickyMods[k]);
      for (const m of armed) clientRef.current?.sendCtl({ t: 'key', code: m, d: true });
      clientRef.current?.sendCtl({ t: 'key', code: item.code, d: true });
      clientRef.current?.sendCtl({ t: 'key', code: item.code, d: false });
      for (let i = armed.length - 1; i >= 0; i--) {
        clientRef.current?.sendCtl({ t: 'key', code: armed[i], d: false });
      }
      if (armed.length > 0) setStickyMods({});
    }
  };

  // Desktop pointer handlers (mouse only; touch handled by TouchGestureController)
  const handlePointerMove = (e: PointerEvent) => {
    if (e.pointerType !== 'mouse' || !stageRef.current || !videoElRef.current) return;
    const rect = stageRef.current.getBoundingClientRect();
    const pt = clientToVideoNorm(
      e.clientX,
      e.clientY,
      rect,
      videoElRef.current.videoWidth || rect.width,
      videoElRef.current.videoHeight || rect.height,
      zoom,
      pan.x,
      pan.y,
    );
    scheduleMouseMove(pt.x, pt.y);
  };

  const handlePointerDown = (e: PointerEvent) => {
    if (e.pointerType !== 'mouse') return;
    e.preventDefault();
    handlePointerMove(e);
    clientRef.current?.sendCtl({ t: 'mb', b: e.button, d: true });
  };

  const handlePointerUp = (e: PointerEvent) => {
    if (e.pointerType !== 'mouse') return;
    e.preventDefault();
    clientRef.current?.sendCtl({ t: 'mb', b: e.button, d: false });
  };

  const handleWheel = (e: WheelEvent) => {
    e.preventDefault();
    // Standard browser deltaY > 0 scrolls down -> Windows WHEEL_DELTA is negative for down
    const dy = -Math.sign(e.deltaY) * Math.min(240, Math.max(40, Math.abs(e.deltaY)));
    const dx = Math.sign(e.deltaX) * Math.min(240, Math.max(0, Math.abs(e.deltaX)));
    clientRef.current?.sendCtl({ t: 'wh', dx, dy });
  };

  // Touch handlers delegating to TouchGestureController
  const mapTouches = (list: TouchList): SimpleTouch[] => {
    const out: SimpleTouch[] = [];
    for (let i = 0; i < list.length; i++) {
      out.push({ id: list[i].identifier, clientX: list[i].clientX, clientY: list[i].clientY });
    }
    return out;
  };

  const onTouchStart = (e: TouchEvent) => {
    if (!stageRef.current || !videoElRef.current) return;
    const rect = stageRef.current.getBoundingClientRect();
    touchCtrlRef.current?.onStart(
      mapTouches(e.touches),
      rect,
      videoElRef.current.videoWidth || rect.width,
      videoElRef.current.videoHeight || rect.height,
    );
  };

  const onTouchMove = (e: TouchEvent) => {
    if (!stageRef.current || !videoElRef.current) return;
    e.preventDefault();
    const rect = stageRef.current.getBoundingClientRect();
    touchCtrlRef.current?.onMove(
      mapTouches(e.touches),
      rect,
      videoElRef.current.videoWidth || rect.width,
      videoElRef.current.videoHeight || rect.height,
    );
  };

  const onTouchEnd = (e: TouchEvent) => {
    touchCtrlRef.current?.onEnd(mapTouches(e.touches));
  };

  if (!viewing) {
    return (
      <div style={styles.lobby}>
        <h1 style={{ margin: '0 0 6px 0', fontSize: '1.35rem' }}>MiniRemote — Điều khiển từ xa</h1>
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
                  Kết nối & Điều khiển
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
  const isOpen = rtcState?.ctlState === 'open';
  const modeLabel = touchMode === 'trackpad' ? 'Pad' : touchMode === 'direct' ? 'Chạm' : 'Zoom';

  // Compute virtual cursor pixel position on stage
  let cursorPx: { x: number; y: number } | null = null;
  if (virtualCursor.visible && touchMode === 'trackpad' && stageRef.current && videoElRef.current) {
    const r = stageRef.current.getBoundingClientRect();
    cursorPx = videoNormToStagePx(
      virtualCursor.x,
      virtualCursor.y,
      r.width,
      r.height,
      videoElRef.current.videoWidth || r.width,
      videoElRef.current.videoHeight || r.height,
    );
  }

  return (
    <div style={styles.root}>
      {/* Hidden textarea for mobile virtual keyboard / Vietnamese IME */}
      <textarea
        ref={imeInputRef}
        aria-label="Bàn phím ảo"
        autoCapitalize="off"
        autoCorrect="off"
        spellcheck={false}
        style={{
          position: 'fixed',
          top: -9999,
          left: -9999,
          width: 1,
          height: 1,
          opacity: 0,
        }}
      />

      {rtcState?.relayPrompt && (
        <RelayConsentModal
          prompt={rtcState.relayPrompt}
          onApprove={() => clientRef.current?.approveRelay()}
          onCancel={() => clientRef.current?.cancelRelay()}
          onCopyDiagLog={async () => {
            const text = clientRef.current?.formatDiagLog() ?? '';
            try {
              await navigator.clipboard.writeText(text);
            } catch {
              // ignore
            }
          }}
        />
      )}

      {/* Video interactive stage */}
      <div
        ref={stageRef}
        style={styles.stage}
        onContextMenu={(e) => e.preventDefault()}
        onPointerMove={handlePointerMove}
        onPointerDown={handlePointerDown}
        onPointerUp={handlePointerUp}
        onWheel={handleWheel}
        onTouchStart={onTouchStart}
        onTouchMove={onTouchMove}
        onTouchEnd={onTouchEnd}
      >
        <div
          style={{
            width: '100%',
            height: '100%',
            position: 'relative',
            transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})`,
            transformOrigin: 'center center',
            touchAction: 'none',
          }}
        >
          <video
            ref={videoElRef}
            muted
            autoPlay
            playsInline
            style={{ width: '100%', height: '100%', objectFit: 'contain', display: 'block', pointerEvents: 'none' }}
          />
          {cursorPx && (
            <div
              style={{
                position: 'absolute',
                left: cursorPx.x,
                top: cursorPx.y,
                width: 16,
                height: 16,
                borderRadius: '50%',
                border: '2px solid #fff',
                background: 'rgba(37, 99, 235, 0.55)',
                boxShadow: '0 0 4px rgba(0,0,0,0.9)',
                transform: 'translate(-50%, -50%)',
                pointerEvents: 'none',
              }}
            />
          )}
        </div>
      </div>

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

      {/* Toast notice */}
      {toastMsg && <div style={styles.toast}>{toastMsg}</div>}

      {/* Single-row compact toolbar OR draggable collapsed floating pill */}
      {toolbarCollapsed ? (
        <button
          style={{
            ...styles.floatingPill,
            left: pillPos.x,
            top: pillPos.y,
          }}
          onPointerDown={(e) => {
            pillDragRef.current = {
              dragging: true,
              moved: false,
              startX: e.clientX,
              startY: e.clientY,
              origX: pillPos.x,
              origY: pillPos.y,
            };
            (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
          }}
          onPointerMove={(e) => {
            const d = pillDragRef.current;
            if (!d.dragging) return;
            const dx = e.clientX - d.startX;
            const dy = e.clientY - d.startY;
            if (Math.hypot(dx, dy) > 6) d.moved = true;
            setPillPos({
              x: Math.max(6, Math.min(window.innerWidth - 52, d.origX + dx)),
              y: Math.max(6, Math.min(window.innerHeight - 52, d.origY + dy)),
            });
          }}
          onPointerUp={() => {
            const d = pillDragRef.current;
            d.dragging = false;
            if (!d.moved) setToolbarCollapsed(false);
          }}
        >
          ☰
        </button>
      ) : (
        <div style={styles.toolbar}>
          <button style={styles.toolBtn} onClick={() => setToolbarCollapsed(true)} title="Thu gọn">
            ✕
          </button>
          {isOpen ? (
            rtcState?.isRelay ? (
              <span style={styles.relayBadge}>Trung gian</span>
            ) : (
              <span style={styles.directBadge}>P2P</span>
            )
          ) : (
            <span style={styles.connectingBadge}>…</span>
          )}
          <button style={styles.toolBtn} onClick={cycleTouchMode} title="Chế độ cảm ứng: Pad / Chạm / Zoom">
            {modeLabel}
          </button>
          <button
            style={showKbdBar ? styles.toolBtnActive : styles.toolBtn}
            onClick={toggleVirtualKeyboard}
            title="Bàn phím ảo & phím đặc biệt"
          >
            ⌨
          </button>
          <button
            style={showStats ? styles.toolBtnActive : styles.toolBtn}
            onClick={() => setShowStats((v) => !v)}
            title="Chỉ số"
          >
            📊
          </button>
          <button
            style={latencyActive ? styles.toolBtnActive : styles.toolBtn}
            disabled={!isOpen}
            onClick={() => setLatencyActive((v) => !v)}
            title="Đo độ trễ"
          >
            ⏱
          </button>
          <button style={styles.toolBtn} onClick={() => void toggleFullscreen()} title="Toàn màn hình">
            ⛶
          </button>
          <button style={styles.toolBtnDanger} onClick={disconnectViewer}>
            Ngắt
          </button>
        </div>
      )}

      {/* Horizontal scrollable special keys bar */}
      {showKbdBar && (
        <div style={styles.kbdBar}>
          <button
            style={styles.toolBtnActive}
            onClick={() => imeInputRef.current?.focus()}
          >
            Gõ chữ
          </button>
          {STICKY_MODS.map((m) => (
            <button
              key={m.code}
              style={stickyMods[m.code] ? styles.toolBtnActive : styles.toolBtn}
              onClick={() => setStickyMods((prev) => ({ ...prev, [m.code]: !prev[m.code] }))}
            >
              {m.label}
            </button>
          ))}
          {SPECIAL_KEYS.map((k) => (
            <button key={k.label} style={styles.toolBtn} onClick={() => sendSpecialKey(k)}>
              {k.label}
            </button>
          ))}
        </div>
      )}

      {/* Stats & Latency overlay */}
      {showStats && (
        <div style={{ ...styles.statsOverlay, bottom: showKbdBar ? 58 : 'max(10px, env(safe-area-inset-bottom))' }}>
          <div>
            <strong>
              {!isOpen
                ? 'Đang kết nối...'
                : rtcState?.isRelay
                  ? 'Đang qua trung gian (TURN)'
                  : 'Trực tiếp (P2P)'}
            </strong>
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
            Jitter buffer: <strong>{vStats?.jitterBufferMs ?? '-'} ms</strong>{' '}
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
              Host: cap <strong>{rtcState.hostStats.capMs}</strong> ms (
              <strong>{rtcState.hostStats.backend || 'gdi'}</strong>) · conv{' '}
              <strong>{rtcState.hostStats.convMs}</strong> ms · enc{' '}
              <strong>{rtcState.hostStats.encMs}</strong> ms · fps chụp/mã hoá{' '}
              <strong>
                {rtcState.hostStats.capFps}/{rtcState.hostStats.encFps}
              </strong>{' '}
              · bỏ <strong>{rtcState.hostStats.dropped}</strong> · encoder{' '}
              <strong>{rtcState.hostStats.encoder}</strong>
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
  root: {
    position: 'fixed',
    inset: 0,
    background: '#000',
    overflow: 'hidden',
    userSelect: 'none',
    fontFamily: 'system-ui, -apple-system, sans-serif',
  },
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
    overflow: 'hidden',
    touchAction: 'none',
  },
  toolbar: {
    position: 'fixed',
    top: 'max(8px, env(safe-area-inset-top))',
    left: '50%',
    transform: 'translateX(-50%)',
    display: 'flex',
    flexWrap: 'nowrap',
    alignItems: 'center',
    gap: 5,
    padding: '5px 8px',
    borderRadius: 10,
    background: 'rgba(15, 23, 42, 0.85)',
    backdropFilter: 'blur(6px)',
    border: '1px solid rgba(148, 163, 184, 0.25)',
    zIndex: 50,
    maxWidth: '96vw',
    overflowX: 'auto',
    whiteSpace: 'nowrap',
  },
  floatingPill: {
    position: 'fixed',
    width: 42,
    height: 42,
    borderRadius: '50%',
    background: 'rgba(15, 23, 42, 0.85)',
    color: '#f8fafc',
    border: '1px solid rgba(148, 163, 184, 0.4)',
    fontSize: '1.1rem',
    cursor: 'grab',
    zIndex: 55,
    touchAction: 'none',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
  },
  kbdBar: {
    position: 'fixed',
    bottom: 'max(4px, env(safe-area-inset-bottom))',
    left: 4,
    right: 4,
    display: 'flex',
    flexWrap: 'nowrap',
    gap: 5,
    padding: '6px 8px',
    borderRadius: 10,
    background: 'rgba(15, 23, 42, 0.92)',
    border: '1px solid rgba(148, 163, 184, 0.3)',
    overflowX: 'auto',
    whiteSpace: 'nowrap',
    zIndex: 52,
  },
  toolBtn: {
    background: '#334155',
    color: '#f8fafc',
    border: 'none',
    borderRadius: 6,
    padding: '6px 9px',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
    flexShrink: 0,
  },
  toolBtnActive: {
    background: '#0284c7',
    color: '#fff',
    border: 'none',
    borderRadius: 6,
    padding: '6px 9px',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
    flexShrink: 0,
  },
  toolBtnDanger: {
    background: '#dc2626',
    color: '#fff',
    border: 'none',
    borderRadius: 6,
    padding: '6px 9px',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
    flexShrink: 0,
  },
  relayBadge: {
    background: '#d97706',
    color: '#fff',
    fontSize: '0.72rem',
    fontWeight: 700,
    padding: '3px 6px',
    borderRadius: 6,
    flexShrink: 0,
  },
  directBadge: {
    background: '#16a34a',
    color: '#fff',
    fontSize: '0.72rem',
    fontWeight: 700,
    padding: '3px 6px',
    borderRadius: 6,
    flexShrink: 0,
  },
  connectingBadge: {
    background: '#475569',
    color: '#e2e8f0',
    fontSize: '0.72rem',
    fontWeight: 600,
    padding: '3px 6px',
    borderRadius: 6,
    flexShrink: 0,
  },
  statsOverlay: {
    position: 'fixed',
    left: 10,
    background: 'rgba(2, 6, 23, 0.8)',
    border: '1px solid rgba(148, 163, 184, 0.25)',
    borderRadius: 8,
    padding: '8px 10px',
    fontSize: '0.75rem',
    lineHeight: 1.45,
    color: '#e2e8f0',
    zIndex: 40,
    pointerEvents: 'none',
    maxWidth: '92vw',
  },
  toast: {
    position: 'fixed',
    top: 58,
    left: '50%',
    transform: 'translateX(-50%)',
    background: 'rgba(30, 41, 59, 0.95)',
    color: '#fbbf24',
    border: '1px solid #d97706',
    borderRadius: 8,
    padding: '8px 14px',
    fontSize: '0.84rem',
    fontWeight: 600,
    zIndex: 70,
    maxWidth: '90vw',
    textAlign: 'center',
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
