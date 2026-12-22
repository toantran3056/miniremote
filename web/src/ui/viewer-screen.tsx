import { createPortal } from 'preact/compat';
import { useEffect, useRef, useState } from 'preact/hooks';
import type { DeviceIdentity } from '../crypto/identity';
import { type SavedHost, saveHost } from '../crypto/store';
import { ClipboardSyncState } from '../features/clipboard-sync';
import { formatBytes, type HostDirEntry, type TransferItem } from '../features/files';
import { t } from '../features/i18n';
import { clampFabPosition, getSafeAreaInsets, getViewportSize } from '../features/layout';
import { isIOSDevice, WakeLockManager } from '../features/pwa';
import { formatQualityOverlayLabel, QUALITY_OPTIONS, type QualityPreset } from '../features/quality';
import type { AppSettings } from '../features/settings';
import { FileTransferController } from '../features/transfer-controller';
import { clientToVideoNorm, videoNormToStagePx } from '../input/coords';
import { attachMobileIme } from '../input/ime';
import { type SimpleTouch, TouchGestureController, type TouchMode } from '../input/touch';
import {
  computeKeyboardLayout,
  type KeyboardMode,
  type KeyboardViewportLayout,
  type ModifierCode,
  resolveInjectedText,
  resolvePhysicalKey,
  StickyModManager,
  splitTextToActions,
} from '../input/virtual-keyboard';
import { wheelEventToHostDelta } from '../input/wheel';
import {
  buildLnaDeniedHint,
  LNA_PROMPT_TEXT_VI,
  triggerLnaProbeFetch,
  watchLnaPermission,
} from '../rtc/lna';
import { RtcClient, type RtcStateSnapshot } from '../rtc/session';
import { ClipboardPanel } from './clipboard-panel';
import { FilesPanel } from './files-panel';
import { PcKeyboard } from './pc-keyboard';

interface LatencyStats {
  current: number | null;
  avg: number | null;
  min: number | null;
  max: number | null;
  samples: number;
}

/** Longest time the LNA dialog stays busy while the probe request is pending. */
const LNA_PROBE_MAX_WAIT_MS = 20_000;
/** Grace period for trailing Android system dialogs / permission state to settle. */
const LNA_SETTLE_MS = 3_000;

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
  { label: 'Ctrl+Shift+Esc', combo: ['ControlLeft', 'ShiftLeft', 'Escape'] },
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

function resolveInitialTouchMode(pref: AppSettings['defaultTouchMode']): TouchMode {
  if (pref === 'trackpad' || pref === 'direct') return pref;
  return window.innerWidth >= 768 ? 'direct' : 'trackpad';
}

export interface ViewerScreenProps {
  identity: DeviceIdentity;
  host: SavedHost;
  settings: AppSettings;
  onChangeQuality: (preset: QualityPreset) => void;
  onChangeSensitivity?: (val: number) => void;
  onHostVersionUpdate?: (ver: string) => void;
  onBack: () => void;
}

export function ViewerScreen({
  identity,
  host,
  settings,
  onChangeQuality,
  onChangeSensitivity,
  onHostVersionUpdate,
  onBack,
}: ViewerScreenProps) {
  const [rtcState, setRtcState] = useState<RtcStateSnapshot | null>(null);
  const [reconnecting, setReconnecting] = useState(false);
  const [qualityMenuOpen, setQualityMenuOpen] = useState(false);
  const [quality, setQuality] = useState<QualityPreset>(host.qualityPreset ?? settings.qualityPreset);
  const [sensitivity, setSensitivity] = useState<number>(settings.trackpadSensitivity);
  const [toastMsg, setToastMsg] = useState('');
  const [diagModalText, setDiagModalText] = useState<string | null>(null);
  const [lnaBusy, setLnaBusy] = useState(false);
  const lnaProbeRef = useRef<ReturnType<typeof triggerLnaProbeFetch> | null>(null);

  // Phase 7A / 8.1: Near-automatic 2-way clipboard state (in-memory only, max 5 items each direction)
  const [clipPanelOpen, setClipPanelOpen] = useState(false);
  const [clipFromHost, setClipFromHost] = useState<string[]>([]);
  const [clipToHost, setClipToHost] = useState<string[]>([]);
  const [clipToastText, setClipToastText] = useState<string | null>(null);
  const clipSyncRef = useRef<ClipboardSyncState>(new ClipboardSyncState());
  const autoReadClipRef = useRef<boolean>(settings.autoReadClipboardOnReturn);
  autoReadClipRef.current = settings.autoReadClipboardOnReturn;

  // Phase 7B / 8.3: File Transfer & SendTo Push state
  const [filesPanelOpen, setFilesPanelOpen] = useState(false);
  const [filesInitialTab, setFilesInitialTab] = useState<'up' | 'down' | 'queue' | undefined>(undefined);
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const [pushedFiles, setPushedFiles] = useState<HostDirEntry[] | null>(null);
  const [transfers, setTransfers] = useState<TransferItem[]>([]);
  const [prioritizeFile, setPrioritizeFile] = useState(false);
  const [dirPath, setDirPath] = useState('');
  const [dirEntries, setDirEntries] = useState<HostDirEntry[]>([]);
  const [dirLoading, setDirLoading] = useState(false);
  const [dirError, setDirError] = useState('');
  const lsReqIdRef = useRef<string>('');
  const lsTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const isMobileDevice = isIOSDevice() || /Android/i.test(navigator.userAgent);
  const fileCtrlRef = useRef<FileTransferController | null>(null);
  if (!fileCtrlRef.current) {
    fileCtrlRef.current = new FileTransferController(
      () => rtcRef.current,
      (items) => setTransfers(items),
    );
  }
  const [touchDebug, setTouchDebug] = useState<{
    x: number;
    y: number;
    scrollX: number;
    scrollY: number;
    vvOffsetTop: number;
    vvPageTop: number;
    vvScale: number;
    innerW: number;
    innerH: number;
  } | null>(null);

  const [showOverlay, setShowOverlay] = useState(false);
  const [toolbarCollapsed, setToolbarCollapsed] = useState(false);
  const [fabPos, setFabPos] = useState(() =>
    clampFabPosition({ x: 12, y: 54 }, getViewportSize(), getSafeAreaInsets()),
  );
  const fabDragRef = useRef<{
    active: boolean;
    moved: boolean;
    startX: number;
    startY: number;
    origX: number;
    origY: number;
  }>({ active: false, moved: false, startX: 0, startY: 0, origX: 12, origY: 54 });

  const [touchMode, setTouchMode] = useState<TouchMode>(() =>
    resolveInitialTouchMode(settings.defaultTouchMode),
  );
  const [viewTransform, setViewTransform] = useState({ scale: 1, panX: 0, panY: 0 });
  const [virtualCursor, setVirtualCursor] = useState<{ x: number; y: number; visible: boolean }>({
    x: 32768,
    y: 32768,
    visible: false,
  });
  const [hostCursor, setHostCursor] = useState<{
    x: number;
    y: number;
    vis: boolean;
    url: string;
    w: number;
    h: number;
    hx: number;
    hy: number;
  } | null>(null);
  const cursorShapeCacheRef = useRef(new Map<string, { url: string; w: number; h: number; hx: number; hy: number }>());
  const lastLocalPadMoveRef = useRef<number>(0);
  const [imeOpen, setImeOpen] = useState(false);
  const [kbMode, setKbMode] = useState<KeyboardMode>(() => {
    try {
      return localStorage.getItem('miniremote.kbMode.v1') === 'pc' ? 'pc' : 'mobile';
    } catch {
      return 'mobile';
    }
  });
  const [kbMenuOpen, setKbMenuOpen] = useState(false);
  const [pcKbHeight, setPcKbHeight] = useState(0);
  const [kbViewport, setKbViewport] = useState<KeyboardViewportLayout>(() => {
    const h = typeof window !== 'undefined' ? window.visualViewport?.height ?? window.innerHeight : 800;
    const ot = typeof window !== 'undefined' ? window.visualViewport?.offsetTop ?? 0 : 0;
    const ih = typeof window !== 'undefined' ? window.innerHeight : 800;
    return computeKeyboardLayout(h, ot, ih, 44);
  });
  const imeOpenRef = useRef(imeOpen);
  imeOpenRef.current = imeOpen;
  const imeComposingRef = useRef(false);
  const kbModeRef = useRef(kbMode);
  kbModeRef.current = kbMode;
  const pcStickyMgrRef = useRef(new StickyModManager());
  const [pcMods, setPcMods] = useState(() => pcStickyMgrRef.current.snapshot());
  const [stickyMods, setStickyMods] = useState<Record<string, boolean>>({});
  const stickyModsRef = useRef<Record<string, boolean>>({});
  stickyModsRef.current = stickyMods;

  const [latencyActive, setLatencyActive] = useState(false);
  const [latencyStats, setLatencyStats] = useState<LatencyStats>({
    current: null,
    avg: null,
    min: null,
    max: null,
    samples: 0,
  });

  const videoElRef = useRef<HTMLVideoElement | null>(null);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const imeInputRef = useRef<HTMLTextAreaElement | null>(null);
  const rtcRef = useRef<RtcClient | null>(null);
  const rtcStateRef = useRef<RtcStateSnapshot | null>(null);
  rtcStateRef.current = rtcState;
  const mediaStreamRef = useRef<MediaStream | null>(null);
  const touchCtrlRef = useRef<TouchGestureController | null>(null);
  const lastAppliedQualityRef = useRef<QualityPreset>(quality);
  const qualityRef = useRef<QualityPreset>(quality);
  qualityRef.current = quality;

  const pendingMouseRef = useRef<{ x: number; y: number } | null>(null);
  const mouseRafRef = useRef<number | null>(null);

  const latencyCanvasRef = useRef<HTMLCanvasElement | null>(null);
  const latencySamplesRef = useRef<number[]>([]);
  const latencyLoopRef = useRef<number | null>(null);
  const lastDecodedMarkerRef = useRef<number>(0);

  const showToast = (msg: string, durationMs = 3500) => {
    setToastMsg(msg);
    setTimeout(() => {
      setToastMsg((prev) => (prev === msg ? '' : prev));
    }, durationMs);
  };

  const handleLnaContinue = () => {
    const urls = rtcState?.lnaPrompt?.probeUrls ?? [];
    if (urls.length === 0) {
      rtcRef.current?.skipLnaPrompt();
      return;
    }
    // MUST invoke fetch() synchronously inside this user gesture handler so Chrome shows the LNA prompt.
    setLnaBusy(true);
    const probe = triggerLnaProbeFetch(urls);
    lnaProbeRef.current = probe;
    // Granted/denied is handled by the permission watcher below. Here we only cover "probe finished
    // (or hung) but the browser still reports 'prompt'", so the dialog can never stay stuck.
    const giveUp = new Promise<null>((resolve) => setTimeout(() => resolve(null), LNA_PROBE_MAX_WAIT_MS));
    void Promise.race([probe, giveUp]).then(async (res) => {
      if (res) await new Promise((resolve) => setTimeout(resolve, LNA_SETTLE_MS));
      if (lnaProbeRef.current !== probe) return; // already decided, or viewer closed
      lnaProbeRef.current = null;
      setLnaBusy(false);
      if (!res) return; // still pending: give the buttons back, the watcher keeps running
      if (!res.anyResolved) {
        showToast('Không chạm tới địa chỉ LAN của máy tính — tiếp tục thử kết nối qua Internet.');
      }
      rtcRef.current?.skipLnaPrompt();
    });
  };

  // While the LNA dialog is open, follow the permission itself and continue as soon as it is decided.
  const lnaPromptOpen = rtcState?.lnaPrompt?.status === 'prompt';
  useEffect(() => {
    if (!lnaPromptOpen) return;
    let cancelled = false;
    const stopWatch = watchLnaPermission((decision) => {
      void (async () => {
        const probe = lnaProbeRef.current;
        if (decision === 'granted' && probe) {
          // Android may still be showing its own system dialog: let the probe settle briefly.
          await Promise.race([probe, new Promise((resolve) => setTimeout(resolve, LNA_SETTLE_MS))]);
        }
        if (cancelled) return;
        lnaProbeRef.current = null;
        setLnaBusy(false);
        if (decision === 'granted') {
          setReconnecting(false);
          rtcRef.current?.retryNow();
        } else {
          rtcRef.current?.notifyLnaPromptDenied();
        }
      })();
    });
    return () => {
      cancelled = true;
      stopWatch();
      lnaProbeRef.current = null;
      setLnaBusy(false);
    };
  }, [lnaPromptOpen]);

  // Start / restart RTC client helper
  const startRtcClient = (isReconnect: boolean) => {
    rtcRef.current?.stop();
    rtcRef.current = null;
    if (isReconnect) setReconnecting(true);
    setRtcState(null);

    const client = new RtcClient({
      identity,
      host,
      nostrRelays: settings.nostrRelays,
      mqttBrokers: settings.mqttBrokers,
      wantVideo: true,
      deferForLnaPrompt: true,
      onVideoStream: (stream) => {
        mediaStreamRef.current = stream;
        if (videoElRef.current) {
          videoElRef.current.srcObject = stream;
          void videoElRef.current.play().catch(() => {});
        }
      },
      onNotice: (msg) => showToast(msg),
      onHostVersion: (ver) => {
        if (ver) {
          void saveHost({ ...host, hostVersion: ver });
          onHostVersionUpdate?.(ver);
        }
      },
      onClipboard: (text) => {
        if (!clipSyncRef.current.onHostClipboard(text)) return;
        setClipFromHost((prev) => [text, ...prev.filter((x) => x !== text)].slice(0, 5));
        const mobile = isIOSDevice() || /Android/i.test(navigator.userAgent);
        if (!mobile && document.hasFocus() && navigator.clipboard?.writeText) {
          clipSyncRef.current.markWriteSucceeded(text);
          void navigator.clipboard.writeText(text).then(
            () => showToast('Đã chép từ máy tính', 1500),
            () => clipSyncRef.current.restorePendingWrite(text),
          );
        }
        // On mobile (iOS/Android), keep text pending in clipSyncRef so the very next
        // user touch/click writes it synchronously inside that gesture's activation!
      },
      onLsResult: (res) => {
        if (lsTimerRef.current) {
          clearTimeout(lsTimerRef.current);
          lsTimerRef.current = null;
        }
        setDirLoading(false);
        if (res.error) {
          setDirError(res.error);
        } else {
          setDirError('');
          setDirPath(res.path);
          setDirEntries((res.entries as HostDirEntry[] | undefined) ?? []);
        }
      },
      onFileControl: (msg) => {
        fileCtrlRef.current?.handleControlMessage(msg);
      },
      onFilePush: (files) => {
        if (files.length > 0) {
          setPushedFiles(files);
        }
      },
      onCursorPos: (x, y) => {
        setHostCursor((prev) =>
          prev
            ? { ...prev, x, y }
            : { x, y, vis: true, url: '', w: 32, h: 32, hx: 0, hy: 0 },
        );
        // Reconcile Pad virtual cursor with Host position when user isn't actively dragging (>200ms idle)
        if (performance.now() - lastLocalPadMoveRef.current > 200) {
          setVirtualCursor((v) => (v.visible ? { ...v, x, y } : v));
        }
      },
      onCursorShape: (sh) => {
        if (!sh.vis) {
          setHostCursor((prev) => (prev ? { ...prev, vis: false } : null));
          return;
        }
        let cached = cursorShapeCacheRef.current.get(sh.id);
        if (!cached && sh.png) {
          cached = {
            url: `data:image/png;base64,${sh.png}`,
            w: sh.w || 32,
            h: sh.h || 32,
            hx: sh.hx || 0,
            hy: sh.hy || 0,
          };
          cursorShapeCacheRef.current.set(sh.id, cached);
        }
        if (cached) {
          const c = cached;
          setHostCursor((prev) => ({
            x: prev?.x ?? 32768,
            y: prev?.y ?? 32768,
            vis: true,
            url: c.url,
            w: c.w,
            h: c.h,
            hx: c.hx,
            hy: c.hy,
          }));
        }
      },
      onStateChange: (st) => {
        setRtcState(st);
        if (st.ctlState === 'closed' && rtcStateRef.current?.ctlState === 'open') {
          fileCtrlRef.current?.abortAllOnDisconnect();
        }
        if (st.ctlState === 'open') {
          setReconnecting(false);
          if (lastAppliedQualityRef.current !== qualityRef.current) {
            client.sendQuality(qualityRef.current);
            lastAppliedQualityRef.current = qualityRef.current;
          }
        }
      },
      onLog: () => {},
    });
    rtcRef.current = client;
    client.start();
  };

  // Mount: lock body viewport for iOS PWA rotation stability, start RTC, acquire Screen Wake Lock
  useEffect(() => {
    document.body.classList.add('mr-viewing');
    window.scrollTo(0, 0);
    lastAppliedQualityRef.current = '' as QualityPreset;
    void saveHost({ ...host, lastConnectedAt: Date.now() });
    startRtcClient(false);

    const wakeLock = new WakeLockManager();
    wakeLock.start();

    return () => {
      document.body.classList.remove('mr-viewing');
      wakeLock.stop();
      rtcRef.current?.sendCtl({ t: 'release' });
      rtcRef.current?.stop();
      rtcRef.current = null;
      if (mouseRafRef.current !== null) cancelAnimationFrame(mouseRafRef.current);
    };
  }, [host.hostSignPub]);

  // Debug touch point overlay (Cài đặt > Nâng cao > Hiện điểm chạm)
  useEffect(() => {
    if (!settings.showTouchDebug) {
      setTouchDebug(null);
      return;
    }
    const record = (x: number, y: number) => {
      const vv = window.visualViewport;
      setTouchDebug({
        x: Math.round(x),
        y: Math.round(y),
        scrollX: Math.round(window.scrollX),
        scrollY: Math.round(window.scrollY),
        vvOffsetTop: Math.round(vv?.offsetTop ?? 0),
        vvPageTop: Math.round(vv?.pageTop ?? 0),
        vvScale: Number((vv?.scale ?? 1).toFixed(2)),
        innerW: Math.round(window.innerWidth),
        innerH: Math.round(window.innerHeight),
      });
    };
    const onTouch = (e: TouchEvent) => {
      const tt = e.touches[0] ?? e.changedTouches[0];
      if (tt) record(tt.clientX, tt.clientY);
    };
    const onPtr = (e: PointerEvent) => record(e.clientX, e.clientY);
    window.addEventListener('touchstart', onTouch, { capture: true, passive: true });
    window.addEventListener('touchmove', onTouch, { capture: true, passive: true });
    window.addEventListener('pointerdown', onPtr, { capture: true, passive: true });
    return () => {
      window.removeEventListener('touchstart', onTouch, { capture: true });
      window.removeEventListener('touchmove', onTouch, { capture: true });
      window.removeEventListener('pointerdown', onPtr, { capture: true });
    };
  }, [settings.showTouchDebug]);

  // Foreground resume auto-reconnect + orientation/resize refit
  useEffect(() => {
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') {
        rtcRef.current?.sendCtl({ t: 'release' });
        return;
      }
      if (document.visibilityState === 'visible') {
        const st = rtcStateRef.current;
        // Browser/system permission dialogs hide the page: do not restart the session mid-prompt.
        if (st?.lnaPrompt?.status === 'prompt') return;
        const needsReconnect =
          !st ||
          st.ctlState !== 'open' ||
          st.iceState === 'disconnected' ||
          st.iceState === 'failed' ||
          st.iceState === 'closed';
        if (needsReconnect) {
          setReconnecting(true);
          rtcRef.current?.handleForegroundResume();
        } else {
          rtcRef.current?.requestKeyframe();
          if (videoElRef.current && mediaStreamRef.current) {
            videoElRef.current.srcObject = mediaStreamRef.current;
            void videoElRef.current.play().catch(() => {});
          }
        }
      }
    };

    const syncViewportLayout = () => {
      // Reset any phantom iOS PWA scroll offset & zoom/pan after rotation
      window.scrollTo(0, 0);
      setViewTransform({ scale: 1, panX: 0, panY: 0 });
      const vp = getViewportSize();
      const safe = getSafeAreaInsets();
      setFabPos((p) => clampFabPosition(p, vp, safe));
    };

    const onOrientChange = () => {
      syncViewportLayout();
      // iOS WebKit settles visualViewport and safe-area-inset asynchronously after rotation
      setTimeout(syncViewportLayout, 150);
      setTimeout(syncViewportLayout, 350);
    };

    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('orientationchange', onOrientChange);
    window.addEventListener('resize', syncViewportLayout);
    window.visualViewport?.addEventListener('resize', syncViewportLayout);
    return () => {
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('orientationchange', onOrientChange);
      window.removeEventListener('resize', syncViewportLayout);
      window.visualViewport?.removeEventListener('resize', syncViewportLayout);
    };
  }, []);

  // Re-attach video stream when element mounts
  useEffect(() => {
    if (videoElRef.current && mediaStreamRef.current) {
      videoElRef.current.srcObject = mediaStreamRef.current;
      void videoElRef.current.play().catch(() => {});
    }
  }, [rtcState?.ctlState]);

  // Initialize touch gesture controller
  useEffect(() => {
    const ctrl = new TouchGestureController({
      onMove: (normX, normY) => {
        lastLocalPadMoveRef.current = performance.now();
        setVirtualCursor({ x: normX, y: normY, visible: true });
        rtcRef.current?.sendMouseMove(normX, normY);
      },
      onButton: (btn, down) => {
        rtcRef.current?.sendCtl({ t: 'mb', b: btn, d: down });
      },
      onWheel: (dx, dy) => {
        rtcRef.current?.sendCtl({ t: 'wh', dx, dy });
      },
      onZoomPan: (scale, panX, panY) => {
        setViewTransform({ scale, panX, panY });
      },
    });
    ctrl.setMode(touchMode);
    touchCtrlRef.current = ctrl;
  }, []);

  useEffect(() => {
    touchCtrlRef.current?.setMode(touchMode);
    if (touchMode !== 'trackpad') {
      setVirtualCursor((v) => ({ ...v, visible: false }));
    }
  }, [touchMode]);

  useEffect(() => {
    touchCtrlRef.current?.setSensitivity(sensitivity);
  }, [sensitivity]);

  // Event-driven 2-way clipboard (ZERO polling!):
  // - Desktop (Windows Chrome/Edge): ONLY read once when window regains focus/visibility during an
  //   active connected session, or when the user presses Ctrl+V inside the viewer.
  // - Mobile (iPhone/Android): write pending Host clip synchronously on next user gesture;
  //   on returning from background, optionally read phone clipboard on first gesture (no auto-paste).
  useEffect(() => {
    const mobile = isIOSDevice() || /Android/i.test(navigator.userAgent);

    const readAndSendLocalClip = (source: string, restoreOnDeny: boolean) => {
      if (rtcStateRef.current?.ctlState !== 'open' || !navigator.clipboard?.readText) return;
      console.debug('[clip] attempting readText', { source });
      void navigator.clipboard.readText().then(
        (text) => {
          console.debug('[clip] readText ok', { source, hasText: Boolean(text) });
          if (text && clipSyncRef.current.acceptLocalRead(text)) {
            rtcRef.current?.sendClipboard(text);
            setClipToHost((prev) => [text, ...prev.filter((x) => x !== text)].slice(0, 5));
            if (mobile) {
              showToast('Đã gửi clipboard sang máy tính', 1500);
            }
          }
        },
        (err) => {
          console.debug('[clip] readText denied/failed', { source, name: (err as Error)?.name });
          if (restoreOnDeny) {
            clipSyncRef.current.restoreForegroundReadFlag();
          }
        },
      );
    };

    const onGestureCapture = (ev: Event) => {
      // 1. Flush any pending Host -> device clipboard write synchronously inside user gesture
      const pending = clipSyncRef.current.getPendingWrite();
      if (pending && navigator.clipboard?.writeText) {
        clipSyncRef.current.markWriteSucceeded(pending);
        console.debug('[clip] flushing pending host write', { ev: ev.type });
        try {
          let p: Promise<void>;
          if (typeof ClipboardItem !== 'undefined' && navigator.clipboard.write) {
            const blob = new Blob([pending], { type: 'text/plain' });
            p = navigator.clipboard.write([new ClipboardItem({ 'text/plain': blob })]).catch(() =>
              navigator.clipboard.writeText(pending),
            );
          } else {
            p = navigator.clipboard.writeText(pending);
          }
          void p.then(
            () => showToast('Đã chép từ máy tính', 1500),
            () => clipSyncRef.current.restorePendingWrite(pending),
          );
        } catch {
          clipSyncRef.current.restorePendingWrite(pending);
        }
        return;
      }

      // 2. On mobile, trigger readText ONLY on pointerup/click (NOT touchend, which iOS may not treat as activation)
      if (
        mobile &&
        (ev.type === 'pointerup' || ev.type === 'click') &&
        clipSyncRef.current.consumeForegroundReadFlag(autoReadClipRef.current)
      ) {
        readAndSendLocalClip(ev.type, ev.type === 'pointerup');
      }
    };

    const onVisibility = () => {
      if (document.visibilityState === 'visible') {
        console.debug('[clip] visibilitychange -> visible');
        if (mobile) {
          clipSyncRef.current.onReturnForeground();
        } else {
          readAndSendLocalClip('visibility', false);
        }
      }
    };

    const onPageShow = () => {
      console.debug('[clip] pageshow');
      if (mobile) {
        clipSyncRef.current.onReturnForeground();
      } else {
        readAndSendLocalClip('pageshow', false);
      }
    };

    const onFocus = () => {
      console.debug('[clip] focus');
      if (mobile) {
        clipSyncRef.current.onReturnForeground();
      } else {
        readAndSendLocalClip('focus', false);
      }
    };

    document.addEventListener('touchend', onGestureCapture, { capture: true, passive: true });
    document.addEventListener('pointerup', onGestureCapture, { capture: true, passive: true });
    document.addEventListener('click', onGestureCapture, { capture: true, passive: true });
    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('pageshow', onPageShow);
    window.addEventListener('focus', onFocus);

    return () => {
      document.removeEventListener('touchend', onGestureCapture, true);
      document.removeEventListener('pointerup', onGestureCapture, true);
      document.removeEventListener('click', onGestureCapture, true);
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('pageshow', onPageShow);
      window.removeEventListener('focus', onFocus);
    };
  }, []);

  const handleOneTapPaste = () => {
    if (!navigator.clipboard?.readText) {
      setClipPanelOpen(true);
      return;
    }
    void navigator.clipboard.readText().then(
      (text) => {
        if (!text) {
          setClipPanelOpen(true);
          return;
        }
        clipSyncRef.current.acceptLocalRead(text);
        setClipToHost((prev) => [text, ...prev.filter((x) => x !== text)].slice(0, 5));
        rtcRef.current?.sendClipboardAndPaste(text);
        showToast('Đã dán vào máy tính', 1500);
      },
      () => {
        // Permission denied -> fall back to manual paste box / history panel
        setClipPanelOpen(true);
      },
    );
  };

  // Physical keyboard capture (including fallback for Android BT keyboards & while hidden IME box is focused)
  useEffect(() => {
    const isOtherEditable = (target: EventTarget | null) => {
      if (!(target instanceof HTMLElement)) return false;
      if (target === imeInputRef.current) return false;
      return target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable;
    };
    const synthesizedCombos = new Set<string>();

    const onKeyDown = (e: KeyboardEvent) => {
      if (isOtherEditable(e.target)) return;
      const inImeBox = e.target === imeInputRef.current;
      // The phone-keyboard box has its own text pipeline (Telex/VNI composition, ASCII->scancode);
      // intercepting keydown here would break iOS soft-keyboard composition.
      if (inImeBox) return;
      const injected = resolveInjectedText(e);
      if (injected !== null) {
        e.preventDefault();
        rtcRef.current?.sendCtl({ t: 'text', s: injected });
        return;
      }
      const resolved = resolvePhysicalKey(e, { inImeBox, imeComposing: imeComposingRef.current });
      if (!resolved || resolved.code === 'F11') return;
      e.preventDefault();
      if (e.repeat) return;
      // On desktop Ctrl+V inside an active viewer session: read local clipboard once (no polling)
      // and sync it to Host right before sending the V keystroke.
      if (
        (e.ctrlKey || e.metaKey) &&
        !e.altKey &&
        resolved.code === 'KeyV' &&
        rtcStateRef.current?.ctlState === 'open' &&
        navigator.clipboard?.readText
      ) {
        void navigator.clipboard.readText().then(
          (text) => {
            if (text && clipSyncRef.current.acceptLocalRead(text)) {
              rtcRef.current?.sendClipboard(text);
              setClipToHost((prev) => [text, ...prev.filter((x) => x !== text)].slice(0, 5));
            }
            rtcRef.current?.sendCtl({ t: 'key', code: resolved.code, d: true });
          },
          () => {
            rtcRef.current?.sendCtl({ t: 'key', code: resolved.code, d: true });
          },
        );
        return;
      }
      if (resolved.shift && !e.shiftKey) {
        synthesizedCombos.add(resolved.code);
        rtcRef.current?.sendCtl({ t: 'combo', keys: ['ShiftLeft', resolved.code] });
        return;
      }
      rtcRef.current?.sendCtl({ t: 'key', code: resolved.code, d: true });
    };
    const onKeyUp = (e: KeyboardEvent) => {
      if (isOtherEditable(e.target)) return;
      const inImeBox = e.target === imeInputRef.current;
      // The phone-keyboard box has its own text pipeline (Telex/VNI composition, ASCII->scancode);
      // intercepting keydown here would break iOS soft-keyboard composition.
      if (inImeBox) return;
      if (resolveInjectedText(e) !== null) {
        e.preventDefault();
        return;
      }
      const resolved = resolvePhysicalKey(e, { inImeBox, imeComposing: imeComposingRef.current });
      if (!resolved || resolved.code === 'F11') return;
      e.preventDefault();
      if (synthesizedCombos.delete(resolved.code)) return;
      rtcRef.current?.sendCtl({ t: 'key', code: resolved.code, d: false });
    };
    const onBlur = () => {
      synthesizedCombos.clear();
      rtcRef.current?.sendCtl({ t: 'release' });
    };
    const onFullscreenChange = () => {
      const nav = navigator as Navigator & { keyboard?: { lock?: () => Promise<void>; unlock?: () => void } };
      if (document.fullscreenElement) {
        void nav.keyboard?.lock?.().catch(() => {});
      } else {
        nav.keyboard?.unlock?.();
      }
    };

    window.addEventListener('keydown', onKeyDown, { capture: true, passive: false });
    window.addEventListener('keyup', onKeyUp, { capture: true, passive: false });
    window.addEventListener('blur', onBlur);
    document.addEventListener('fullscreenchange', onFullscreenChange);
    return () => {
      window.removeEventListener('keydown', onKeyDown, { capture: true });
      window.removeEventListener('keyup', onKeyUp, { capture: true });
      window.removeEventListener('blur', onBlur);
      document.removeEventListener('fullscreenchange', onFullscreenChange);
    };
  }, []);

  // Track visualViewport for mobile system keyboard bar positioning & video stage resize
  useEffect(() => {
    const updateVV = () => {
      const vv = window.visualViewport;
      const vvH = vv?.height ?? window.innerHeight;
      const vvOT = vv?.offsetTop ?? 0;
      setKbViewport(computeKeyboardLayout(vvH, vvOT, window.innerHeight, 44));
    };
    updateVV();
    const vv = window.visualViewport;
    vv?.addEventListener('resize', updateVV);
    vv?.addEventListener('scroll', updateVV);
    window.addEventListener('resize', updateVV);
    return () => {
      vv?.removeEventListener('resize', updateVV);
      vv?.removeEventListener('scroll', updateVV);
      window.removeEventListener('resize', updateVV);
    };
  }, []);

  // Auto-switch to PC physical-scancode keyboard when Host enters Winlogon (lock / login screen)
  const isWinlogonDesktop = (rtcState?.desktopName ?? '').toLowerCase() === 'winlogon';
  const prevWinlogonRef = useRef(false);
  useEffect(() => {
    if (isWinlogonDesktop && !prevWinlogonRef.current && isMobileDevice) {
      imeInputRef.current?.blur();
      setKbMode('pc');
      setImeOpen(true);
      setKbMenuOpen(false);
    }
    prevWinlogonRef.current = isWinlogonDesktop;
  }, [isWinlogonDesktop]);

  const persistKbMode = (m: KeyboardMode) => {
    setKbMode(m);
    try {
      localStorage.setItem('miniremote.kbMode.v1', m);
    } catch {
      // ignore
    }
  };

  // Synchronous focus helper for iOS Safari/PWA (must be called directly inside click/tap handler!)
  const openKeyboardModeSync = (mode: KeyboardMode) => {
    persistKbMode(mode);
    setKbMenuOpen(false);
    setImeOpen(true);
    if (mode === 'mobile') {
      imeInputRef.current?.focus({ preventScroll: true });
    } else {
      imeInputRef.current?.blur();
    }
  };

  const closeKeyboard = () => {
    setKbMenuOpen(false);
    setImeOpen(false);
    imeInputRef.current?.blur();
    for (const cmd of pcStickyMgrRef.current.releaseAll()) {
      rtcRef.current?.sendCtl({ t: 'key', code: cmd.code, d: cmd.down });
    }
    setPcMods(pcStickyMgrRef.current.snapshot());
    clearStickyMods();
  };

  // Always attach mobile IME listener to the persistent in-viewport <textarea>
  useEffect(() => {
    if (!imeInputRef.current) return;
    const el = imeInputRef.current;
    const detach = attachMobileIme(el, {
      onComposingChange: (c) => {
        imeComposingRef.current = c;
      },
      onText: (text) => {
        if (!imeOpenRef.current || kbModeRef.current !== 'mobile') return;
        const activeMods = Object.entries(stickyModsRef.current)
          .filter(([, on]) => on)
          .map(([code]) => code);
        if (activeMods.length > 0 && text.length === 1) {
          const ch = text.toUpperCase();
          if (ch >= 'A' && ch <= 'Z') {
            rtcRef.current?.sendCtl({ t: 'combo', keys: [...activeMods, `Key${ch}`] });
            clearStickyMods();
            return;
          }
        }
        // Send ASCII characters as physical scancodes (with Shift if needed) and non-ASCII as Unicode
        const actions = splitTextToActions(text);
        for (const act of actions) {
          if (act.kind === 'text') {
            rtcRef.current?.sendCtl({ t: 'text', s: act.text });
          } else if (act.shift) {
            rtcRef.current?.sendCtl({ t: 'combo', keys: ['ShiftLeft', act.code] });
          } else {
            rtcRef.current?.sendCtl({ t: 'key', code: act.code, d: true });
            rtcRef.current?.sendCtl({ t: 'key', code: act.code, d: false });
          }
        }
      },
      onKey: (code) => {
        if (!imeOpenRef.current || kbModeRef.current !== 'mobile') return;
        const activeMods = Object.entries(stickyModsRef.current)
          .filter(([, on]) => on)
          .map(([c]) => c);
        if (activeMods.length > 0) {
          rtcRef.current?.sendCtl({ t: 'combo', keys: [...activeMods, code] });
          clearStickyMods();
        } else {
          rtcRef.current?.sendCtl({ t: 'key', code, d: true });
          rtcRef.current?.sendCtl({ t: 'key', code, d: false });
        }
      },
    });
    return () => detach();
  }, []);

  // Latency measurement loop
  useEffect(() => {
    if (!latencyActive) {
      rtcRef.current?.sendLatencyMarker(0);
      if (latencyLoopRef.current !== null) {
        clearInterval(latencyLoopRef.current);
        latencyLoopRef.current = null;
      }
      return;
    }

    if (!latencyCanvasRef.current) {
      latencyCanvasRef.current = document.createElement('canvas');
    }
    latencySamplesRef.current = [];
    lastDecodedMarkerRef.current = 0;
    setLatencyStats({ current: null, avg: null, min: null, max: null, samples: 0 });

    const emitMarker = () => {
      const nowMs = Math.floor(performance.now()) >>> 0;
      rtcRef.current?.sendLatencyMarker(nowMs === 0 ? 1 : nowMs);
    };
    emitMarker();
    const sendTimer = setInterval(emitMarker, 500);

    const processFrame = () => {
      if (!videoElRef.current || !latencyCanvasRef.current) return;
      const decoded = decodeLatencyBarcode(videoElRef.current, latencyCanvasRef.current);
      if (decoded !== null && decoded !== lastDecodedMarkerRef.current) {
        const nowMs = Math.floor(performance.now()) >>> 0;
        const rtt = (nowMs - decoded) >>> 0;
        if (rtt > 0 && rtt < 5000) {
          lastDecodedMarkerRef.current = decoded;
          const arr = latencySamplesRef.current;
          arr.push(rtt);
          if (arr.length > 40) arr.shift();
          const sum = arr.reduce((a, b) => a + b, 0);
          setLatencyStats({
            current: rtt,
            avg: Math.round(sum / arr.length),
            min: Math.min(...arr),
            max: Math.max(...arr),
            samples: arr.length,
          });
        }
      }
    };

    const vid = videoElRef.current as
      | (HTMLVideoElement & {
          requestVideoFrameCallback?: (cb: () => void) => number;
          cancelVideoFrameCallback?: (id: number) => void;
        })
      | null;
    let rvfcId: number | null = null;
    let stopped = false;

    if (vid && typeof vid.requestVideoFrameCallback === 'function') {
      const onFrame = () => {
        if (stopped) return;
        processFrame();
        rvfcId = vid.requestVideoFrameCallback!(onFrame);
      };
      rvfcId = vid.requestVideoFrameCallback(onFrame);
    } else {
      latencyLoopRef.current = window.setInterval(processFrame, 33);
    }

    return () => {
      stopped = true;
      clearInterval(sendTimer);
      if (rvfcId !== null && vid && typeof vid.cancelVideoFrameCallback === 'function') {
        vid.cancelVideoFrameCallback(rvfcId);
      }
      if (latencyLoopRef.current !== null) {
        clearInterval(latencyLoopRef.current);
        latencyLoopRef.current = null;
      }
      rtcRef.current?.sendLatencyMarker(0);
    };
  }, [latencyActive]);

  const clearStickyMods = () => {
    for (const [code, on] of Object.entries(stickyModsRef.current)) {
      if (on) rtcRef.current?.sendCtl({ t: 'key', code, d: false });
    }
    setStickyMods({});
  };

  const toggleStickyMod = (code: string) => {
    setStickyMods((prev) => {
      const next = !prev[code];
      rtcRef.current?.sendCtl({ t: 'key', code, d: next });
      return { ...prev, [code]: next };
    });
  };

  const handleSpecialKey = (item: (typeof SPECIAL_KEYS)[number]) => {
    if (item.sas) {
      rtcRef.current?.sendCtl({ t: 'sas' });
      return;
    }
    if (item.combo) {
      rtcRef.current?.sendCtl({ t: 'combo', keys: item.combo });
      return;
    }
    if (item.code) {
      const activeMods = Object.entries(stickyModsRef.current)
        .filter(([, on]) => on)
        .map(([c]) => c);
      if (activeMods.length > 0) {
        rtcRef.current?.sendCtl({ t: 'combo', keys: [...activeMods, item.code] });
        clearStickyMods();
      } else {
        rtcRef.current?.sendCtl({ t: 'key', code: item.code, d: true });
        rtcRef.current?.sendCtl({ t: 'key', code: item.code, d: false });
      }
    }
  };

  const selectQuality = (preset: QualityPreset) => {
    setQuality(preset);
    setQualityMenuOpen(false);
    onChangeQuality(preset);
    void saveHost({ ...host, qualityPreset: preset });
    rtcRef.current?.sendQuality(preset);
    lastAppliedQualityRef.current = preset;
    const opt = QUALITY_OPTIONS.find((o) => o.id === preset);
    if (opt) {
      showToast(`${t(settings.lang, 'quality')}: ${settings.lang === 'en' ? opt.labelEn : opt.labelVi}`);
    }
  };

  const handleDisconnect = () => {
    setShowOverlay(false);
    setLatencyActive(false);
    setImeOpen(false);
    clearStickyMods();
    rtcRef.current?.sendCtl({ t: 'release' });
    rtcRef.current?.stop();
    rtcRef.current = null;
    onBack();
  };

  const toggleFullscreen = async () => {
    try {
      if (!document.fullscreenElement) {
        await document.documentElement.requestFullscreen();
      } else {
        await document.exitFullscreen();
      }
    } catch {
      // iOS Safari may not support fullscreen API on non-video elements
    }
  };

  const cycleTouchMode = () => {
    setTouchMode((prev) => {
      const next: TouchMode = prev === 'trackpad' ? 'direct' : prev === 'direct' ? 'zoom' : 'trackpad';
      if (next === 'trackpad') {
        showToast(settings.lang === 'en' ? 'Trackpad mode' : 'Chế độ Trackpad');
      } else if (next === 'direct') {
        showToast(settings.lang === 'en' ? 'Direct touch mode' : 'Chế độ Chạm trực tiếp');
      } else {
        showToast(settings.lang === 'en' ? 'Zoom / Pan mode' : 'Chế độ Phóng to / Kéo xem');
      }
      return next;
    });
  };

  // Desktop mouse pointer handlers
  const scheduleMouseMove = (clientX: number, clientY: number) => {
    const stage = stageRef.current;
    const vid = videoElRef.current;
    if (!stage || !vid) return;
    const norm = clientToVideoNorm(
      clientX,
      clientY,
      stage.getBoundingClientRect(),
      vid.videoWidth,
      vid.videoHeight,
      viewTransform.scale,
      viewTransform.panX,
      viewTransform.panY,
    );
    if (!norm) return;
    pendingMouseRef.current = { x: norm.x, y: norm.y };
    if (mouseRafRef.current === null) {
      mouseRafRef.current = requestAnimationFrame(() => {
        mouseRafRef.current = null;
        if (pendingMouseRef.current) {
          rtcRef.current?.sendMouseMove(pendingMouseRef.current.x, pendingMouseRef.current.y);
          pendingMouseRef.current = null;
        }
      });
    }
  };

  const onPointerMove = (e: PointerEvent) => {
    if (e.pointerType !== 'mouse') return;
    scheduleMouseMove(e.clientX, e.clientY);
  };
  const onPointerDown = (e: PointerEvent) => {
    if (e.pointerType !== 'mouse') return;
    e.preventDefault();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    scheduleMouseMove(e.clientX, e.clientY);
    rtcRef.current?.sendCtl({ t: 'mb', b: e.button, d: true });
  };
  const onPointerUp = (e: PointerEvent) => {
    if (e.pointerType !== 'mouse') return;
    e.preventDefault();
    rtcRef.current?.sendCtl({ t: 'mb', b: e.button, d: false });
  };
  const onWheel = (e: WheelEvent) => {
    e.preventDefault();
    const { dx, dy } = wheelEventToHostDelta(e);
    if (dx !== 0 || dy !== 0) {
      rtcRef.current?.sendCtl({ t: 'wh', dx, dy });
    }
  };

  const mapTouches = (tl: TouchList): SimpleTouch[] => {
    const out: SimpleTouch[] = [];
    for (let i = 0; i < tl.length; i++) {
      const tt = tl.item(i);
      if (tt) out.push({ id: tt.identifier, clientX: tt.clientX, clientY: tt.clientY });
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

  const isOpen = rtcState?.ctlState === 'open';
  const vStats = rtcState?.videoStats;
  const currentQualityOpt = QUALITY_OPTIONS.find((o) => o.id === quality) ?? QUALITY_OPTIONS[0];

  let cursorPx: { x: number; y: number } | null = null;
  let hostCursorPx: { x: number; y: number } | null = null;
  if (stageRef.current && videoElRef.current) {
    const rect = stageRef.current.getBoundingClientRect();
    const vw = videoElRef.current.videoWidth || rect.width;
    const vh = videoElRef.current.videoHeight || rect.height;
    if (virtualCursor.visible) {
      cursorPx = videoNormToStagePx(virtualCursor.x, virtualCursor.y, rect.width, rect.height, vw, vh);
    }
    if (hostCursor && hostCursor.vis && !isWinlogonDesktop) {
      // In Pad mode while actively moving, draw cursor at instant local Pad coords; otherwise at Host coords
      const useLocal = touchMode === 'trackpad' && virtualCursor.visible && performance.now() - lastLocalPadMoveRef.current <= 200;
      const cx = useLocal ? virtualCursor.x : hostCursor.x;
      const cy = useLocal ? virtualCursor.y : hostCursor.y;
      hostCursorPx = videoNormToStagePx(cx, cy, rect.width, rect.height, vw, vh);
    }
  }

  return (
    <div style={styles.root}>
      {/* Persistent in-viewport textarea for iOS/Android system keyboard (never display:none, font-size>=16px) */}
      <textarea
        ref={imeInputRef}
        aria-label="Mobile keyboard input"
        autoCapitalize="off"
        autoCorrect="off"
        autoComplete="off"
        spellcheck={false}
        inputMode="text"
        style={styles.hiddenIme}
        onBlur={(e) => {
          // Android anti-blur: keep system keyboard open when user taps video/toolbar
          if (imeOpenRef.current && kbModeRef.current === 'mobile') {
            (e.currentTarget as HTMLTextAreaElement).focus({ preventScroll: true });
          }
        }}
      />

      {/* Video Stage (shrinks cleanly above open PC or mobile keyboard so video & coords stay accurate) */}
      <div
        ref={stageRef}
        style={{
          ...styles.stage,
          ...(imeOpen && kbMode === 'pc' && pcKbHeight > 0
            ? { bottom: `${pcKbHeight}px` }
            : imeOpen && kbMode === 'mobile'
              ? { bottom: 'auto', height: `${kbViewport.stageHeightPx}px` }
              : {}),
        }}
        onContextMenu={(e) => e.preventDefault()}
        onMouseDown={(e) => {
          if (imeOpen && kbMode === 'mobile') e.preventDefault();
        }}
        onDragOver={(e) => e.preventDefault()}
        onDrop={(e) => {
          e.preventDefault();
          const fl = e.dataTransfer?.files;
          if (fl && fl.length > 0) {
            fileCtrlRef.current?.enqueueUploads(fl);
            setFilesPanelOpen(true);
          }
        }}
        onPointerMove={onPointerMove}
        onPointerDown={(e) => {
          if (imeOpen && kbMode === 'mobile') e.preventDefault();
          onPointerDown(e);
        }}
        onPointerUp={onPointerUp}
        onWheel={onWheel}
        onTouchStart={onTouchStart}
        onTouchMove={onTouchMove}
        onTouchEnd={onTouchEnd}
        onTouchCancel={onTouchEnd}
      >
        <video
          ref={videoElRef}
          autoPlay
          playsInline
          muted
          style={{
            ...styles.video,
            transform: `translate(${viewTransform.panX}px, ${viewTransform.panY}px) scale(${viewTransform.scale})`,
            transformOrigin: '0 0',
          }}
        />
        {hostCursorPx && hostCursor?.url ? (
          <img
            src={hostCursor.url}
            alt=""
            style={{
              position: 'fixed',
              left: `${hostCursorPx.x - hostCursor.hx}px`,
              top: `${hostCursorPx.y - hostCursor.hy}px`,
              width: `${hostCursor.w}px`,
              height: `${hostCursor.h}px`,
              pointerEvents: 'none',
              zIndex: 26,
            }}
          />
        ) : (
          cursorPx && <div style={{ ...styles.virtualCursor, left: `${cursorPx.x}px`, top: `${cursorPx.y}px` }} />
        )}
      </div>

      {/* Connecting / Reconnecting progress banner */}
      {(!isOpen || reconnecting) && rtcState?.connectPhase !== 'failed' && (
        <div style={styles.connectingBanner}>
          <div>
            {reconnecting
              ? t(settings.lang, 'reconnecting')
              : rtcState?.connectPhase === 'connecting'
                ? t(settings.lang, 'phaseConnecting')
                : t(settings.lang, 'phaseFinding')}{' '}
            ({host.name})
          </div>
          {rtcState && rtcState.attempt > 1 && (
            <div style={{ fontSize: '0.76rem', color: '#93c5fd', marginTop: 4 }}>
              Lần thử {rtcState.attempt}/{rtcState.maxAttempts}
            </div>
          )}
          {rtcState?.lnaPrompt?.status === 'denied' && (
            <div
              style={{
                marginTop: 8,
                padding: '8px 10px',
                borderRadius: 8,
                background: 'rgba(245, 158, 11, 0.14)',
                border: '1px solid rgba(245, 158, 11, 0.45)',
                color: '#fde68a',
                fontSize: '0.76rem',
                lineHeight: 1.45,
                maxWidth: 320,
                textAlign: 'left',
              }}
            >
              {buildLnaDeniedHint()}
            </div>
          )}
          {rtcState?.lnaPrompt?.status !== 'denied' &&
            rtcState?.connectPhase === 'connecting' &&
            rtcState.lnaDiagnosis?.likelyBlockedByLna && (
            <div
              style={{
                marginTop: 8,
                padding: '8px 10px',
                borderRadius: 8,
                background: 'rgba(245, 158, 11, 0.14)',
                border: '1px solid rgba(245, 158, 11, 0.45)',
                color: '#fde68a',
                fontSize: '0.76rem',
                lineHeight: 1.45,
                maxWidth: 320,
                textAlign: 'left',
              }}
            >
              Trình duyệt đang chặn kết nối mạng cục bộ tới {host.name}. Bấm &ldquo;Xem log&rdquo; để kiểm tra hoặc cấp quyền mạng cục bộ / thiết bị ở gần.
            </div>
          )}
          <div style={{ display: 'flex', gap: 8, justifyContent: 'center', marginTop: 10 }}>
            <button
              type="button"
              style={{
                padding: '6px 10px',
                borderRadius: 8,
                border: '1px solid #475569',
                background: '#0f172a',
                color: '#cbd5e1',
                fontSize: '0.76rem',
                cursor: 'pointer',
              }}
              onClick={() => {
                const txt = rtcRef.current?.formatDiagLog() || `Đang khởi tạo kết nối tới ${host.name}...`;
                setDiagModalText(txt);
              }}
            >
              👁 Xem log
            </button>
            <button
              type="button"
              style={{
                padding: '6px 10px',
                borderRadius: 8,
                border: '1px solid #475569',
                background: '#0f172a',
                color: '#cbd5e1',
                fontSize: '0.76rem',
                cursor: 'pointer',
              }}
              onClick={handleDisconnect}
            >
              Huỷ
            </button>
          </div>
        </div>
      )}

      {/* Local Network Access (LNA) explanation modal before triggering browser prompt */}
      {!isOpen && rtcState?.connectPhase !== 'failed' && rtcState?.lnaPrompt?.status === 'prompt' && (
        <div style={styles.errorModalBackdrop}>
          <div style={styles.errorModalCard}>
            <div style={{ fontWeight: 700, fontSize: '1rem', marginBottom: 8 }}>
              Cần quyền truy cập mạng cục bộ
            </div>
            <div
              style={{
                fontSize: '0.88rem',
                color: '#cbd5e1',
                lineHeight: 1.5,
                marginBottom: 14,
              }}
            >
              {LNA_PROMPT_TEXT_VI}
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <button
                type="button"
                disabled={lnaBusy}
                style={{ ...styles.modalPrimaryBtn, opacity: lnaBusy ? 0.7 : 1 }}
                onClick={handleLnaContinue}
              >
                {lnaBusy ? 'Đang xin quyền...' : 'Tiếp tục'}
              </button>
              <button
                type="button"
                disabled={lnaBusy}
                style={styles.modalSecondaryBtn}
                onClick={() => rtcRef.current?.skipLnaPrompt()}
              >
                Bỏ qua
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Friendly final connection error modal (A3) */}
      {rtcState?.connectPhase === 'failed' && (
        <div style={styles.errorModalBackdrop}>
          <div style={styles.errorModalCard}>
            <div style={{ fontWeight: 700, fontSize: '1rem', marginBottom: 8 }}>
              Không kết nối được
            </div>
            <div
              style={{
                fontSize: '0.88rem',
                color: '#cbd5e1',
                lineHeight: 1.5,
                marginBottom: 14,
                whiteSpace: 'pre-line',
              }}
            >
              {rtcState.errorMessage ||
                `Không kết nối trực tiếp được tới ${host.name}. Kiểm tra máy đang bật và có Internet.`}
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <button
                type="button"
                style={styles.modalPrimaryBtn}
                onClick={() => {
                  setReconnecting(false);
                  rtcRef.current?.retryNow();
                }}
              >
                ↻ {t(settings.lang, 'retry')}
              </button>
              <button
                type="button"
                style={styles.modalSecondaryBtn}
                onClick={() => {
                  const txt = rtcRef.current?.formatDiagLog() || `Không có dữ liệu chẩn đoán cho ${host.name}.`;
                  if (navigator.clipboard?.writeText) {
                    navigator.clipboard.writeText(txt).then(
                      () => showToast(t(settings.lang, 'copiedDiagLog')),
                      () => setDiagModalText(txt),
                    );
                  } else {
                    setDiagModalText(txt);
                  }
                }}
              >
                📋 {t(settings.lang, 'copyDiagLog')}
              </button>
              <button
                type="button"
                style={styles.modalSecondaryBtn}
                onClick={() => {
                  const txt = rtcRef.current?.formatDiagLog() || `Không có dữ liệu chẩn đoán cho ${host.name}.`;
                  setDiagModalText(txt);
                }}
              >
                👁 Xem log
              </button>
              <button type="button" style={styles.modalSecondaryBtn} onClick={handleDisconnect}>
                ← {t(settings.lang, 'back')}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Diagnostic log viewer modal (also used as iOS clipboard fallback) */}
      {diagModalText !== null && (
        <div style={styles.errorModalBackdrop} onClick={() => setDiagModalText(null)}>
          <div style={{ ...styles.errorModalCard, width: 'min(540px, 94vw)' }} onClick={(e) => e.stopPropagation()}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 8 }}>
              <div style={{ fontWeight: 700, fontSize: '0.96rem' }}>Log chẩn đoán kết nối</div>
              <button
                type="button"
                style={{
                  border: '1px solid #475569',
                  background: '#0f172a',
                  color: '#e2e8f0',
                  borderRadius: 8,
                  padding: '4px 10px',
                  cursor: 'pointer',
                }}
                onClick={() => setDiagModalText(null)}
              >
                ✕
              </button>
            </div>
            <textarea
              readOnly
              rows={14}
              value={diagModalText}
              onFocus={(e) => (e.target as HTMLTextAreaElement).select()}
              style={{
                width: '100%',
                boxSizing: 'border-box',
                background: '#0f172a',
                color: '#cbd5e1',
                border: '1px solid #334155',
                borderRadius: 10,
                padding: 10,
                fontFamily: 'monospace',
                fontSize: '0.72rem',
                lineHeight: 1.4,
              }}
            />
            <div style={{ display: 'flex', gap: 8, marginTop: 10 }}>
              <button
                type="button"
                style={{ ...styles.modalPrimaryBtn, flex: 1 }}
                onClick={() => {
                  navigator.clipboard?.writeText(diagModalText).then(
                    () => showToast(t(settings.lang, 'copiedDiagLog')),
                    () => showToast('Hãy chạm giữ vào ô văn bản để chọn và sao chép.'),
                  );
                }}
              >
                📋 Copy
              </button>
              <button
                type="button"
                style={{ ...styles.modalSecondaryBtn, flex: 1 }}
                onClick={() => setDiagModalText(null)}
              >
                Đóng
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Toast */}
      {toastMsg && <div style={styles.toast}>{toastMsg}</div>}

      {/* Mobile 1-tap clipboard copy toast (Phase 7A) */}
      {clipToastText !== null && (
        <div style={styles.clipToast}>
          <span style={{ fontSize: '0.82rem' }}>Máy tính vừa copy văn bản</span>
          <button
            type="button"
            style={styles.clipToastBtn}
            onClick={async () => {
              const txt = clipToastText;
              setClipToastText(null);
              try {
                await navigator.clipboard.writeText(txt);
                showToast('Đã sao chép vào thiết bị');
              } catch {
                setClipPanelOpen(true);
              }
            }}
          >
            Sao chép
          </button>
          <button
            type="button"
            style={{ background: 'transparent', border: 'none', color: '#94a3b8', cursor: 'pointer' }}
            onClick={() => setClipToastText(null)}
          >
            ✕
          </button>
        </div>
      )}

      {/* Clipboard Panel (Phase 7A) */}
      {clipPanelOpen && (
        <ClipboardPanel
          fromHost={clipFromHost}
          toHost={clipToHost}
          onSendText={(text) => {
            clipSyncRef.current.acceptLocalRead(text);
            rtcRef.current?.sendClipboard(text);
            setClipToHost((prev) => [text, ...prev.filter((x) => x !== text)].slice(0, 5));
          }}
          onCopyLocal={async (text) => {
            try {
              await navigator.clipboard.writeText(text);
              showToast('Đã sao chép vào thiết bị');
            } catch {
              showToast('Không tự sao chép được');
            }
          }}
          onClose={() => setClipPanelOpen(false)}
        />
      )}

      {/* SendTo Push Offer Card (Windows Right-Click -> Send to -> MiniRemote) */}
      {pushedFiles && pushedFiles.length > 0 && (
        <div
          style={{
            position: 'fixed',
            bottom: 'calc(env(safe-area-inset-bottom, 0px) + 18px)',
            left: '50%',
            transform: 'translateX(-50%)',
            width: 'min(92vw, 420px)',
            background: '#1e293b',
            border: '1px solid #38bdf8',
            borderRadius: 12,
            padding: '12px 14px',
            color: '#f1f5f9',
            zIndex: 1350,
            boxShadow: '0 8px 28px rgba(0,0,0,0.65)',
          }}
        >
          <div style={{ fontWeight: 700, fontSize: '0.9rem', marginBottom: 4 }}>
            📥{' '}
            {pushedFiles.length === 1
              ? `Máy tính gửi ${pushedFiles[0].name} (${formatBytes(pushedFiles[0].size)})`
              : `Máy tính gửi ${pushedFiles.length} tệp (${formatBytes(
                  pushedFiles.reduce((s, f) => s + (f.size || 0), 0),
                )})`}
          </div>
          {pushedFiles.length > 1 && (
            <div style={{ fontSize: '0.76rem', color: '#94a3b8', marginBottom: 8 }}>
              {pushedFiles
                .slice(0, 3)
                .map((f) => f.name)
                .join(', ')}
              {pushedFiles.length > 3 ? ` và ${pushedFiles.length - 3} tệp khác` : ''}
            </div>
          )}
          <div style={{ display: 'flex', gap: 8, marginTop: 8 }}>
            <button
              type="button"
              style={{
                flex: 1,
                background: '#2563eb',
                color: '#fff',
                border: 'none',
                borderRadius: 8,
                padding: '9px 12px',
                fontWeight: 700,
                cursor: 'pointer',
              }}
              onClick={() => {
                const list = pushedFiles;
                setPushedFiles(null);
                void fileCtrlRef.current?.enqueueDownloads(list);
                setFilesInitialTab('queue');
                setFilesPanelOpen(true);
              }}
            >
              ⬇️ Nhận
            </button>
            <button
              type="button"
              style={{
                background: '#334155',
                color: '#e2e8f0',
                border: 'none',
                borderRadius: 8,
                padding: '9px 14px',
                cursor: 'pointer',
              }}
              onClick={() => setPushedFiles(null)}
            >
              Bỏ qua
            </button>
          </div>
        </div>
      )}

      {/* Files Panel (Phase 7B / 8.3) */}
      {filesPanelOpen && (
        <FilesPanel
          transfers={transfers}
          prioritizeFile={prioritizeFile}
          dirPath={dirPath}
          dirEntries={dirEntries}
          dirLoading={dirLoading}
          dirError={dirError}
          initialTab={filesInitialTab}
          onTogglePriority={(en) => {
            setPrioritizeFile(en);
            rtcRef.current?.setFilePriority(en);
          }}
          onBrowse={(p) => {
            if (lsTimerRef.current) {
              clearTimeout(lsTimerRef.current);
              lsTimerRef.current = null;
            }
            if (rtcStateRef.current?.ctlState !== 'open') {
              setDirLoading(false);
              setDirError('Chưa kết nối tới máy tính');
              return;
            }
            const reqId = `ls-${Date.now()}`;
            lsReqIdRef.current = reqId;
            setDirLoading(true);
            setDirError('');
            rtcRef.current?.listDir(p, reqId);
            lsTimerRef.current = setTimeout(() => {
              if (lsReqIdRef.current === reqId) {
                setDirLoading(false);
                setDirError('Hết thời gian tải danh sách thư mục (5 giây). Hãy thử lại.');
              }
            }, 5000);
          }}
          onUploadFiles={(fl) => fileCtrlRef.current?.enqueueUploads(fl)}
          onDownloadFiles={(entries) => void fileCtrlRef.current?.enqueueDownloads(entries)}
          onCancelTransfer={(id) => fileCtrlRef.current?.cancel(id)}
          onShareOrSave={async (item) => {
            if (!item.readyFile) return;
            const nav = navigator as Navigator & { canShare?: (data: { files: File[] }) => boolean };
            if (nav.share && (!nav.canShare || nav.canShare({ files: [item.readyFile] }))) {
              try {
                await nav.share({ files: [item.readyFile], title: item.name });
                return;
              } catch {
                // fallback to anchor download
              }
            }
            const url = URL.createObjectURL(item.readyFile);
            const a = document.createElement('a');
            a.href = url;
            a.download = item.name;
            a.click();
            setTimeout(() => URL.revokeObjectURL(url), 5000);
          }}
          onClose={() => {
            setFilesPanelOpen(false);
            setFilesInitialTab(undefined);
          }}
        />
      )}

      {/* Quality Selector Popover */}
      {qualityMenuOpen && (
        <div style={styles.qualityBackdrop} onClick={() => setQualityMenuOpen(false)}>
          <div style={styles.qualityPopover} onClick={(e) => e.stopPropagation()}>
            <div style={{ fontWeight: 700, fontSize: '0.9rem', marginBottom: 8 }}>
              {t(settings.lang, 'quality')}
            </div>
            {QUALITY_OPTIONS.map((opt) => {
              const active = opt.id === quality;
              return (
                <button
                  key={opt.id}
                  type="button"
                  style={{
                    ...styles.qualityItem,
                    background: active ? '#1e3a8a' : '#0f172a',
                    borderColor: active ? '#38bdf8' : '#334155',
                  }}
                  onClick={() => selectQuality(opt.id)}
                >
                  <div style={{ fontWeight: 600, fontSize: '0.86rem' }}>
                    {settings.lang === 'en' ? opt.labelEn : opt.labelVi} {active ? '✓' : ''}
                  </div>
                  <div style={{ fontSize: '0.73rem', color: '#94a3b8', marginTop: 2 }}>
                    {settings.lang === 'en' ? opt.descEn : opt.descVi}
                  </div>
                </button>
              );
            })}
            <div style={{ borderTop: '1px solid #334155', marginTop: 6, paddingTop: 10 }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: '0.82rem', marginBottom: 4 }}>
                <span>Độ nhạy chuột (Pad)</span>
                <strong>{sensitivity.toFixed(1)}×</strong>
              </div>
              <input
                type="range"
                min="0.5"
                max="3.0"
                step="0.1"
                value={sensitivity}
                onInput={(e) => {
                  const v = Number((e.target as HTMLInputElement).value);
                  setSensitivity(v);
                  onChangeSensitivity?.(v);
                }}
                style={{ width: '100%' }}
              />
            </div>
          </div>
        </div>
      )}

      {/* Top Toolbar or Draggable FAB — portaled directly to document.body (zero transformed ancestors for iOS PWA) */}
      {createPortal(
        toolbarCollapsed ? (
          <button
            type="button"
            style={{ ...styles.fab, left: `${fabPos.x}px`, top: `${fabPos.y}px` }}
            onTouchStart={(e) => e.stopPropagation()}
            onPointerDown={(e) => {
              e.stopPropagation();
              (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
              fabDragRef.current = {
                active: true,
                moved: false,
                startX: e.clientX,
                startY: e.clientY,
                origX: fabPos.x,
                origY: fabPos.y,
              };
            }}
            onPointerMove={(e) => {
              if (!fabDragRef.current.active) return;
              const dx = e.clientX - fabDragRef.current.startX;
              const dy = e.clientY - fabDragRef.current.startY;
              if (Math.hypot(dx, dy) > 6) fabDragRef.current.moved = true;
              setFabPos(
                clampFabPosition(
                  { x: fabDragRef.current.origX + dx, y: fabDragRef.current.origY + dy },
                  getViewportSize(),
                  getSafeAreaInsets(),
                ),
              );
            }}
            onPointerUp={(e) => {
              e.stopPropagation();
              const wasMoved = fabDragRef.current.moved;
              fabDragRef.current.active = false;
              if (!wasMoved) setToolbarCollapsed(false);
            }}
            title="Mở thanh công cụ"
          >
            ☰
          </button>
        ) : (
          <div style={styles.toolbarWrap}>
            <div
              style={styles.toolbar}
              onTouchStart={(e) => e.stopPropagation()}
              onPointerDown={(e) => e.stopPropagation()}
            >
              <span
                style={{
                  ...styles.badge,
                  background: !isOpen ? '#334155' : '#14532d',
                  color: !isOpen ? '#e2e8f0' : '#86efac',
                }}
              >
                {!isOpen ? '...' : 'P2P'}
              </span>

              {isOpen &&
                rtcState?.desktopName &&
                rtcState.desktopName.toLowerCase() !== 'default' && (
                  <span
                    style={{
                      ...styles.badge,
                      background: '#7c2d12',
                      color: '#fed7aa',
                    }}
                    title={`Desktop: ${rtcState.desktopName}`}
                  >
                    {rtcState.desktopName.toLowerCase() === 'winlogon'
                      ? 'Bảo mật'
                      : rtcState.desktopName.toLowerCase() === 'screen-saver'
                        ? 'Màn hình chờ'
                        : rtcState.desktopName}
                  </span>
                )}

              <button type="button" style={styles.tbBtn} onClick={cycleTouchMode}>
                {touchMode === 'trackpad' ? 'Pad' : touchMode === 'direct' ? 'Chạm' : 'Zoom'}
              </button>

              <button
                type="button"
                style={{ ...styles.tbBtn, background: qualityMenuOpen ? '#0284c7' : '#334155' }}
                onClick={() => setQualityMenuOpen((v) => !v)}
              >
                {settings.lang === 'en' ? currentQualityOpt.shortEn : currentQualityOpt.shortVi}
              </button>

              <button
                type="button"
                style={{ ...styles.tbBtn, background: imeOpen || kbMenuOpen ? '#0284c7' : '#334155' }}
                onPointerDown={(e) => {
                  if (imeOpen && kbMode === 'mobile') e.preventDefault();
                }}
                onClick={() => {
                  if (!imeOpen) {
                    // Direct 1-tap open into remembered mode (or PC mode on Winlogon) — synchronous focus for iOS!
                    const targetMode: KeyboardMode = isWinlogonDesktop ? 'pc' : kbMode;
                    openKeyboardModeSync(targetMode);
                  } else {
                    setKbMenuOpen((v) => !v);
                  }
                }}
                title="Bàn phím (chạm để mở / đổi chế độ)"
              >
                ⌨
              </button>

              <button
                type="button"
                style={{ ...styles.tbBtn, background: filesPanelOpen ? '#0284c7' : '#334155' }}
                onClick={() => {
                  setMoreMenuOpen(false);
                  setFilesInitialTab(undefined);
                  setFilesPanelOpen((v) => !v);
                }}
                title="Truyền tệp"
              >
                📁
              </button>

              {isMobileDevice && (
                <button
                  type="button"
                  style={{ ...styles.tbBtn, background: moreMenuOpen ? '#0284c7' : '#334155' }}
                  onClick={() => setMoreMenuOpen((v) => !v)}
                  title="Thêm (Dán, Lịch sử clipboard)"
                >
                  ⋯
                </button>
              )}

              <button
                type="button"
                style={{ ...styles.tbBtn, background: showOverlay ? '#0284c7' : '#334155' }}
                onClick={() => {
                  const next = !showOverlay;
                  setShowOverlay(next);
                  setLatencyActive(next);
                }}
                title="Thông số"
              >
                Thông số
              </button>

              <button type="button" style={styles.tbBtn} onClick={() => void toggleFullscreen()} title="Toàn màn hình">
                ⛶
              </button>

              <button type="button" style={styles.tbBtn} onClick={() => setToolbarCollapsed(true)} title="Thu gọn">
                ▴
              </button>

              <button
                type="button"
                style={{ ...styles.tbBtn, background: '#991b1b' }}
                onClick={handleDisconnect}
                title="Ngắt kết nối"
              >
                ✕
              </button>
            </div>
            {kbMenuOpen && (
              <div
                style={{
                  marginTop: 6,
                  background: 'rgba(15, 23, 42, 0.96)',
                  border: '1px solid #334155',
                  borderRadius: 10,
                  padding: 6,
                  display: 'flex',
                  gap: 6,
                  flexWrap: 'wrap',
                  justifyContent: 'center',
                  pointerEvents: 'auto',
                }}
                onTouchStart={(e) => e.stopPropagation()}
                onPointerDown={(e) => {
                  e.preventDefault();
                  e.stopPropagation();
                }}
              >
                <button
                  type="button"
                  style={{ ...styles.tbBtn, background: kbMode === 'pc' && imeOpen ? '#0284c7' : '#334155' }}
                  onClick={() => openKeyboardModeSync('pc')}
                >
                  🖥️ Bàn phím máy tính
                </button>
                <button
                  type="button"
                  style={{ ...styles.tbBtn, background: kbMode === 'mobile' && imeOpen ? '#0284c7' : '#334155' }}
                  onClick={() => openKeyboardModeSync('mobile')}
                >
                  📱 Bàn phím điện thoại
                </button>
                <button
                  type="button"
                  style={{ ...styles.tbBtn, background: '#991b1b' }}
                  onClick={closeKeyboard}
                >
                  Ẩn bàn phím
                </button>
              </div>
            )}
            {isMobileDevice && moreMenuOpen && (
              <div
                style={{
                  marginTop: 6,
                  background: 'rgba(15, 23, 42, 0.96)',
                  border: '1px solid #334155',
                  borderRadius: 10,
                  padding: 6,
                  display: 'flex',
                  gap: 6,
                  pointerEvents: 'auto',
                }}
                onTouchStart={(e) => e.stopPropagation()}
                onPointerDown={(e) => e.stopPropagation()}
              >
                <button
                  type="button"
                  style={styles.tbBtn}
                  onClick={() => {
                    setMoreMenuOpen(false);
                    handleOneTapPaste();
                  }}
                >
                  📋 Dán vào máy tính
                </button>
                <button
                  type="button"
                  style={styles.tbBtn}
                  onClick={() => {
                    setMoreMenuOpen(false);
                    setClipPanelOpen(true);
                  }}
                >
                  🕘 Lịch sử clipboard
                </button>
              </div>
            )}
          </div>
        ),
        document.body,
      )}

      {isOpen && rtcState?.desktopSwitching && (
        <div style={{ ...styles.connectingBanner, pointerEvents: 'none' }}>Đang chuyển màn hình...</div>
      )}

      {/* Touch Debug Point Overlay (Cài đặt > Nâng cao > Hiện điểm chạm) */}
      {settings.showTouchDebug &&
        touchDebug &&
        createPortal(
          <>
            <div
              style={{
                position: 'fixed',
                left: `${touchDebug.x - 10}px`,
                top: `${touchDebug.y - 10}px`,
                width: 20,
                height: 20,
                borderRadius: '50%',
                background: 'rgba(239, 68, 68, 0.85)',
                border: '2px solid #fff',
                pointerEvents: 'none',
                zIndex: 2000,
              }}
            />
            <div
              style={{
                position: 'fixed',
                bottom: 'calc(env(safe-area-inset-bottom, 0px) + 8px)',
                left: 'calc(env(safe-area-inset-left, 0px) + 8px)',
                background: 'rgba(0,0,0,0.82)',
                color: '#fca5a5',
                padding: '4px 8px',
                borderRadius: 6,
                fontSize: '0.72rem',
                fontFamily: 'monospace',
                pointerEvents: 'none',
                zIndex: 2000,
              }}
            >
              touch({touchDebug.x},{touchDebug.y}) · scroll({touchDebug.scrollX},{touchDebug.scrollY}) · vv(offTop=
              {touchDebug.vvOffsetTop},pageTop={touchDebug.vvPageTop},scale={touchDebug.vvScale}) · inner(
              {touchDebug.innerW}×{touchDebug.innerH})
            </div>
          </>,
          document.body,
        )}

      {/* Virtual PC Keyboard (Mode 1: physical scancodes) */}
      {imeOpen &&
        kbMode === 'pc' &&
        createPortal(
          <PcKeyboard
            mods={pcMods}
            isWinlogon={isWinlogonDesktop}
            onToggleModifier={(mod: ModifierCode) => {
              for (const cmd of pcStickyMgrRef.current.toggleModifier(mod)) {
                rtcRef.current?.sendCtl({ t: 'key', code: cmd.code, d: cmd.down });
              }
              setPcMods(pcStickyMgrRef.current.snapshot());
            }}
            onToggleCaps={() => {
              for (const cmd of pcStickyMgrRef.current.toggleCapsLock()) {
                rtcRef.current?.sendCtl({ t: 'key', code: cmd.code, d: cmd.down });
              }
              setPcMods(pcStickyMgrRef.current.snapshot());
            }}
            onPressKey={(code) => {
              for (const cmd of pcStickyMgrRef.current.pressKey(code)) {
                rtcRef.current?.sendCtl({ t: 'key', code: cmd.code, d: cmd.down });
              }
              setPcMods(pcStickyMgrRef.current.snapshot());
            }}
            onSendCombo={(keys) => rtcRef.current?.sendCtl({ t: 'combo', keys })}
            onSendSas={() => rtcRef.current?.sendCtl({ t: 'sas' })}
            onSwitchToMobile={() => openKeyboardModeSync('mobile')}
            onHide={closeKeyboard}
            onHeightChange={setPcKbHeight}
          />,
          document.body,
        )}

      {/* Mobile Special Keys Bar positioned via visualViewport directly above system keyboard */}
      {imeOpen &&
        kbMode === 'mobile' &&
        createPortal(
          <div
            style={{
              ...styles.keyBar,
              bottom: 'auto',
              top: `${kbViewport.barTopPx}px`,
              zIndex: 1150,
            }}
            onTouchStart={(e) => e.stopPropagation()}
            onPointerDown={(e) => {
              e.preventDefault();
              e.stopPropagation();
            }}
          >
            <button
              type="button"
              style={{ ...styles.keyChip, borderColor: '#3b82f6', color: '#93c5fd' }}
              onPointerDown={(e) => {
                e.preventDefault();
                openKeyboardModeSync('pc');
              }}
              title="Chuyển sang Bàn phím máy tính"
            >
              🖥️ PC
            </button>
            {STICKY_MODS.map((m) => (
              <button
                key={m.code}
                type="button"
                style={{
                  ...styles.keyChip,
                  background: stickyMods[m.code] ? '#2563eb' : '#1e293b',
                  borderColor: stickyMods[m.code] ? '#60a5fa' : '#475569',
                }}
                onPointerDown={(e) => {
                  e.preventDefault();
                  toggleStickyMod(m.code);
                }}
              >
                {m.label}
              </button>
            ))}
            {SPECIAL_KEYS.map((item) => (
              <button
                key={item.label}
                type="button"
                style={styles.keyChip}
                onPointerDown={(e) => {
                  e.preventDefault();
                  handleSpecialKey(item);
                }}
              >
                {item.label}
              </button>
            ))}
            <button
              type="button"
              style={{ ...styles.keyChip, background: '#991b1b', borderColor: '#ef4444' }}
              onPointerDown={(e) => {
                e.preventDefault();
                closeKeyboard();
              }}
              title="Ẩn bàn phím"
            >
              ⌄
            </button>
          </div>,
          document.body,
        )}

      {/* Stats Overlay */}
      {showOverlay && (
        <div style={styles.overlay}>
          <div>
            <strong>
              {!isOpen
                ? reconnecting
                  ? t(settings.lang, 'reconnecting')
                  : rtcState?.connectPhase === 'connecting'
                    ? t(settings.lang, 'phaseConnecting')
                    : t(settings.lang, 'phaseFinding')
                : 'Trực tiếp (P2P)'}
            </strong>
            {' · '}
            {vStats?.width ? `${vStats.width}×${vStats.height}` : 'đang chờ hình...'}
          </div>
          <div style={{ color: '#93c5fd' }}>
            {formatQualityOverlayLabel(quality, rtcState?.hostStats?.height || vStats?.height, settings.lang)}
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
            Jitter buffer: <strong>{vStats?.jitterBufferMs ?? '-'} ms</strong> · tự hồi phục:{' '}
            <strong>{rtcState?.jbRecoveries ?? 0}</strong> (target:{' '}
            {rtcState?.jitterBufferTargetSupported === null
              ? '...'
              : rtcState?.jitterBufferTargetSupported
                ? 'hỗ trợ'
                : 'không'}
            )
          </div>
          {rtcState?.hostStats && (
            <div style={{ color: '#a5f3fc' }}>
              Host: cap <strong>{rtcState.hostStats.capMs}</strong> ms (
              <strong>{rtcState.hostStats.backend || 'gdi'}</strong>
              {rtcState.hostStats.desktop ? ` · ${rtcState.hostStats.desktop}` : ''}) · conv{' '}
              <strong>{rtcState.hostStats.convMs}</strong> ms · enc{' '}
              <strong>{rtcState.hostStats.encMs}</strong> ms · fps chụp/mã hoá{' '}
              <strong>
                {rtcState.hostStats.capFps}/{rtcState.hostStats.encFps}
              </strong>{' '}
              · bỏ <strong>{rtcState.hostStats.dropped}</strong> ·{' '}
              <strong>{rtcState.hostStats.encoder}</strong>
              {rtcState.hostStats.encReason ? ` (${rtcState.hostStats.encReason})` : ''}
              {rtcState.hostStats.estKbps ? ` · BWE ${rtcState.hostStats.estKbps} kbps` : ''}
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
    WebkitUserSelect: 'none',
    fontFamily: 'system-ui, -apple-system, sans-serif',
  },
  stage: {
    position: 'fixed',
    inset: 0,
    overflow: 'hidden',
    touchAction: 'none',
    background: '#000',
    zIndex: 1,
  },
  video: {
    width: '100%',
    height: '100%',
    objectFit: 'contain',
    background: '#000',
    display: 'block',
    pointerEvents: 'none',
  },
  virtualCursor: {
    position: 'fixed',
    width: 14,
    height: 14,
    marginLeft: -7,
    marginTop: -7,
    borderRadius: '50%',
    border: '2px solid #fff',
    background: 'rgba(37, 99, 235, 0.78)',
    boxShadow: '0 0 6px rgba(0,0,0,0.8)',
    pointerEvents: 'none',
    zIndex: 25,
  },
  hiddenIme: {
    position: 'fixed',
    top: 4,
    left: 4,
    width: 2,
    height: 20,
    opacity: 0.01,
    fontSize: 16,
    border: 'none',
    outline: 'none',
    background: 'transparent',
    color: 'transparent',
    pointerEvents: 'none',
    zIndex: 10,
  },
  connectingBanner: {
    position: 'fixed',
    top: '50%',
    left: '50%',
    transform: 'translate(-50%, -50%)',
    background: 'rgba(15, 23, 42, 0.92)',
    border: '1px solid #334155',
    color: '#e2e8f0',
    padding: '12px 18px',
    borderRadius: 12,
    fontSize: '0.9rem',
    textAlign: 'center',
    zIndex: 500,
    // Must accept clicks: the banner hosts the "Xem log" and "Huỷ" buttons.
    pointerEvents: 'auto',
  },
  toolbarWrap: {
    position: 'fixed',
    top: 0,
    left: 0,
    right: 0,
    paddingTop: 'calc(env(safe-area-inset-top, 0px) + 8px)',
    paddingLeft: 'calc(env(safe-area-inset-left, 0px) + 8px)',
    paddingRight: 'calc(env(safe-area-inset-right, 0px) + 8px)',
    display: 'flex',
    justifyContent: 'center',
    pointerEvents: 'none',
    zIndex: 1000,
  },
  toolbar: {
    position: 'relative',
    display: 'flex',
    flexWrap: 'nowrap',
    alignItems: 'center',
    gap: 5,
    maxWidth: '100%',
    overflowX: 'auto',
    background: 'rgba(15, 23, 42, 0.92)',
    padding: '5px 8px',
    borderRadius: 999,
    border: '1px solid #334155',
    pointerEvents: 'auto',
    touchAction: 'manipulation',
    zIndex: 1001,
  },
  badge: {
    fontSize: '0.72rem',
    fontWeight: 700,
    padding: '3px 7px',
    borderRadius: 999,
    whiteSpace: 'nowrap',
  },
  tbBtn: {
    padding: '6px 9px',
    borderRadius: 999,
    border: 'none',
    background: '#334155',
    color: '#f8fafc',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
    whiteSpace: 'nowrap',
    flexShrink: 0,
  },
  fab: {
    position: 'fixed',
    width: 44,
    height: 44,
    borderRadius: '50%',
    border: '1px solid #475569',
    background: 'rgba(15, 23, 42, 0.92)',
    color: '#f8fafc',
    fontSize: '1.15rem',
    cursor: 'grab',
    zIndex: 1000,
    pointerEvents: 'auto',
    touchAction: 'none',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
  },
  errorModalBackdrop: {
    position: 'fixed',
    inset: 0,
    background: 'rgba(0, 0, 0, 0.72)',
    zIndex: 1200,
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 16,
  },
  errorModalCard: {
    width: 'min(420px, 100%)',
    maxHeight: '88vh',
    overflowY: 'auto',
    background: '#1e293b',
    border: '1px solid #475569',
    borderRadius: 16,
    padding: 18,
    color: '#f8fafc',
  },
  modalPrimaryBtn: {
    minHeight: 46,
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.94rem',
    cursor: 'pointer',
  },
  modalSecondaryBtn: {
    minHeight: 44,
    borderRadius: 10,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#e2e8f0',
    fontWeight: 600,
    fontSize: '0.88rem',
    cursor: 'pointer',
  },
  keyBar: {
    position: 'fixed',
    left: 0,
    right: 0,
    bottom: 'env(safe-area-inset-bottom, 0px)',
    display: 'flex',
    flexWrap: 'nowrap',
    overflowX: 'auto',
    gap: 6,
    padding: '8px 10px',
    background: 'rgba(15, 23, 42, 0.94)',
    borderTop: '1px solid #334155',
    zIndex: 45,
  },
  keyChip: {
    padding: '8px 11px',
    borderRadius: 8,
    border: '1px solid #475569',
    background: '#1e293b',
    color: '#f8fafc',
    fontSize: '0.8rem',
    fontWeight: 600,
    whiteSpace: 'nowrap',
    flexShrink: 0,
    cursor: 'pointer',
  },
  overlay: {
    position: 'fixed',
    top: 'calc(env(safe-area-inset-top, 0px) + 56px)',
    left: 'calc(env(safe-area-inset-left, 0px) + 12px)',
    background: 'rgba(15, 23, 42, 0.85)',
    border: '1px solid #334155',
    borderRadius: 10,
    padding: '8px 12px',
    fontSize: '0.78rem',
    lineHeight: 1.5,
    color: '#e2e8f0',
    zIndex: 35,
    pointerEvents: 'none',
    maxWidth: 'calc(100vw - 24px)',
  },
  toast: {
    position: 'fixed',
    bottom: 'calc(env(safe-area-inset-bottom, 0px) + 58px)',
    left: '50%',
    transform: 'translateX(-50%)',
    background: 'rgba(30, 41, 59, 0.95)',
    border: '1px solid #475569',
    color: '#f8fafc',
    padding: '8px 14px',
    borderRadius: 999,
    fontSize: '0.82rem',
    zIndex: 50,
    whiteSpace: 'nowrap',
    pointerEvents: 'none',
  },
  clipToast: {
    position: 'fixed',
    bottom: 'calc(env(safe-area-inset-bottom, 0px) + 18px)',
    left: '50%',
    transform: 'translateX(-50%)',
    display: 'flex',
    alignItems: 'center',
    gap: 10,
    background: 'rgba(15, 23, 42, 0.96)',
    border: '1px solid #38bdf8',
    color: '#f8fafc',
    padding: '8px 12px',
    borderRadius: 999,
    zIndex: 1150,
    whiteSpace: 'nowrap',
  },
  clipToastBtn: {
    padding: '5px 10px',
    borderRadius: 999,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 700,
    fontSize: '0.8rem',
    cursor: 'pointer',
  },
  qualityBackdrop: {
    position: 'fixed',
    inset: 0,
    background: 'rgba(0,0,0,0.45)',
    zIndex: 55,
    display: 'flex',
    alignItems: 'flex-start',
    justifyContent: 'center',
    paddingTop: 'calc(env(safe-area-inset-top, 0px) + 58px)',
  },
  qualityPopover: {
    width: 'min(320px, calc(100vw - 32px))',
    background: '#1e293b',
    border: '1px solid #475569',
    borderRadius: 14,
    padding: 12,
    color: '#f8fafc',
    display: 'flex',
    flexDirection: 'column',
    gap: 8,
  },
  qualityItem: {
    textAlign: 'left',
    padding: '10px 12px',
    borderRadius: 10,
    border: '1px solid #334155',
    color: '#f8fafc',
    cursor: 'pointer',
  },
};
