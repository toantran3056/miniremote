import { bytesToUtf8, toBase64Url, utf8ToBytes } from '../crypto/encoding';
import { decodePubKey32, type DeviceIdentity, topicFromPubB64 } from '../crypto/identity';
import { markHostKeyRotated, type SavedHost } from '../crypto/store';
import { signDetachedAsync } from '../crypto/webcrypto';
import { buildQualityCommand, type QualityPreset } from '../features/quality';
import { APP_VERSION, isEmbeddedHostApp } from '../features/version';
import { ConnectionLossMonitor } from './connection-loss';
import { JitterRecoveryTracker } from './jitter-recovery';
import {
  analyzeLnaBlock,
  buildLnaErrorMessage,
  candidateDedupeKey,
  DEFAULT_LNA_PERMISSIONS,
  formatLnaDiagLines,
  getEffectiveLnaPromptStatus,
  isChromiumBrowser,
  type LnaDiagnosis,
  type LnaPermissions,
  type LnaPromptState,
  type ParsedCandidate,
  parseSdpCandidateInfo,
  queryLnaPermissions,
  sanitizeLnaProbeUrls,
} from './lna';
import {
  DEFAULT_MQTT_BROKERS,
  DEFAULT_NOSTR_RELAYS,
  mqttTopicControllerIn,
  mqttTopicHostIn,
} from '../signal/defaults';
import { EnvelopeVerifier, sealEnvelopeAsync } from '../signal/envelope';
import { SignalMultiplexer } from '../signal/mux';
import type { EndpointStatus } from '../signal/nostr';
import {
  type CandidateInfo,
  type CandidatePairRow,
  type CandidatePairStats,
  collectIceDiagnostics,
  type VideoInboundStats,
} from './stats';

export interface SetupTimings {
  signalingMs: number | null;
  iceMs: number | null;
  dtlsMs: number | null;
  dcMs: number | null;
  totalMs: number | null;
}

export interface HostPipelineStats {
  capMs: number;
  convMs: number;
  encMs: number;
  writeMs: number;
  avgBytes: number;
  capFps: number;
  encFps: number;
  dropped: number;
  backend: string;
  encoder: string;
  encReason?: string;
  width: number;
  height: number;
  desktop?: string;
  estKbps?: number;
  appliedKbps?: number;
  preset?: string;
  ladderIdx?: number;
  capTargetFps?: number;
}

export interface RemoteTrustedPeer {
  signPub: string;
  boxPub: string;
  deviceName: string;
  pairedAt: number;
  lastConnectedAt?: number;
  lastIp?: string;
  invitedBy?: string;
}

export interface InviteResult {
  ok: boolean;
  code?: string;
  exp?: number;
  qrSvg?: string;
  error?: string;
}

export type ConnectPhase = 'finding' | 'connecting' | 'connected' | 'failed';

export interface RtcStateSnapshot {
  sessionId: string;
  connectPhase: ConnectPhase;
  attempt: number;
  maxAttempts: number;
  errorMessage: string | null;
  signalingState: 'idle' | 'connecting' | 'connected' | 'error';
  iceState: string;
  dtlsState: string;
  ctlState: string;
  mouseState: string;
  candidatePair: CandidatePairStats | null;
  localCandidates: CandidateInfo[];
  remoteCandidates: CandidateInfo[];
  candidatePairs: CandidatePairRow[];
  lnaDiagnosis: LnaDiagnosis | null;
  lnaPrompt: LnaPromptState | null;
  videoStats: VideoInboundStats | null;
  hostStats: HostPipelineStats | null;
  desktopName: string | null;
  desktopSwitching: boolean;
  jitterBufferTargetSupported: boolean | null;
  jbRecoveries: number;
  dcRttMs: number | null;
  timings: SetupTimings;
  endpoints: EndpointStatus[];
}

export interface SpeedTestResult {
  uploadMbps: number;
  downloadMbps: number;
  bytesEachWay: number;
  uploadMs: number;
  downloadMs: number;
}

export interface RtcClientOptions {
  identity: DeviceIdentity;
  host: SavedHost;
  nostrRelays?: string[];
  mqttBrokers?: string[];
  wantVideo?: boolean;
  deferForLnaPrompt?: boolean;
  allowLoopbackProbe?: boolean;
  onVideoStream?: (stream: MediaStream) => void;
  onNotice?: (msg: string) => void;
  onInvited?: (res: InviteResult) => void;
  onPeersList?: (data: { selfPub: string; peers: RemoteTrustedPeer[] }) => void;
  onClipboard?: (text: string) => void;
  onLsResult?: (res: { reqId: string; path: string; entries?: unknown[]; error?: string }) => void;
  onFileControl?: (msg: Record<string, unknown>) => void;
  onFilePush?: (files: Array<{ name: string; path: string; size: number; isDir: boolean; modTime: number }>) => void;
  onCursorPos?: (x: number, y: number) => void;
  onCursorShape?: (shape: { id: string; vis: boolean; w: number; h: number; hx: number; hy: number; png?: string }) => void;
  onHostVersion?: (version: string) => void;
  onUpdateResult?: (res: { ok: boolean; msg: string; pending?: boolean; applying?: boolean }) => void;
  onStateChange: (state: RtcStateSnapshot) => void;
  onLog: (line: string) => void;
}

const ATTEMPT_1_TIMEOUT_MS = 30_000;
const REPEAT_MAX_SILENCE_MS = 2_000;
const ATTEMPT_RETRY_TIMEOUT_MS = 25_000;
const HANDSHAKE_RESEND_MS = 3_000;
const MAX_ATTEMPTS = 3; // 1 initial + 2 automatic retries

export class RtcClient {
  private readonly opts: RtcClientOptions;
  private readonly hostBoxPub: Uint8Array;
  private readonly hostTopic: string;
  private readonly verifier: EnvelopeVerifier;

  private mux: SignalMultiplexer | null = null;
  private pc: RTCPeerConnection | null = null;
  private ctlDC: RTCDataChannel | null = null;
  private mouseDC: RTCDataChannel | null = null;

  private sessionId = '';
  private stopped = false;
  private attempt = 0;
  private welcomeReceived = false;
  private answerReceived = false;
  private lastOfferSdp = '';
  private remoteDescSet = false;
  private pendingRemoteCandidates: RTCIceCandidateInit[] = [];
  private localOfferPromise: Promise<void> | null = null;
  private remoteUfrag: string | null = null;
  private sdpBundledMid: string | null = null;
  private addedRemoteCandKeys = new Set<string>();
  private receivedRemoteCandidates = new Map<string, ParsedCandidate>();
  private localGatheredCandidates = new Map<string, ParsedCandidate>();
  private lnaPermissions: LnaPermissions = { ...DEFAULT_LNA_PERMISSIONS };
  private lnaProbeUrls: string[] = [];
  private pendingStunServers: RTCIceServer[] = [];
  private lnaPromptSkipped = false;
  private lnaWaitingForUser = false;
  private tAnswerSet = 0;
  private bestAttemptDiag: {
    localCandidates: CandidateInfo[];
    remoteCandidates: CandidateInfo[];
    candidatePairs: CandidatePairRow[];
    activePair: CandidatePairStats | null;
  } | null = null;

  private tStart = 0;
  private tWelcome = 0;
  private tIceConn = 0;
  private tDtlsConn = 0;
  private tDcOpen = 0;

  private attemptTimer: ReturnType<typeof setTimeout> | null = null;
  private handshakeTimer: ReturnType<typeof setInterval> | null = null;
  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private statsTimer: ReturnType<typeof setInterval> | null = null;

  private lossMonitor = new ConnectionLossMonitor({
    onIceRestart: () => {
      this.log('Mất kết nối tới máy tính — đang nối lại...');
      void this.triggerIceRestart();
    },
    onReconnect: () => {
      this.log('Nối lại nhanh không được — tạo phiên mới...');
      if (this.sessionId) void this.sendSignal({ type: 'bye', sessionId: this.sessionId });
      void this.beginAttempt(1);
    },
  });
  private lastCtlRxAt = 0;
  private lastMouse: { x: number; y: number; at: number } | null = null;

  private pingSeq = 0;
  private pingSentAt = new Map<number, number>();
  private videoReceiver: RTCRtpReceiver | null = null;
  private jbTracker = new JitterRecoveryTracker();
  private lastJbEmitted = 0;
  private attemptSnapshots: Array<{
    attempt: number;
    reason: string;
    iceState: string;
    dtlsState: string;
    timings: SetupTimings;
    activePair: CandidatePairStats | null;
    localCandidates: CandidateInfo[];
    remoteCandidates: CandidateInfo[];
    candidatePairs: CandidatePairRow[];
    lnaDiagnosis: LnaDiagnosis | null;
  }> = [];
  private hostIceDiag: Record<string, unknown> | null = null;
  private liveHostVersion: string | null = null;
  private logLines: string[] = [];

  // Bandwidth test hooks (for debug-rtc)
  private bwUpReadyResolve: (() => void) | null = null;
  private bwUpDoneResolve: ((elapsedMs: number) => void) | null = null;
  private bwDownDoneResolve: ((res: { bytes: number; elapsedMs: number }) => void) | null = null;
  private bwDownReceived = 0;
  private bwDownStart = 0;

  private state: RtcStateSnapshot;

  constructor(opts: RtcClientOptions) {
    this.opts = opts;
    this.hostBoxPub = decodePubKey32(opts.host.hostBoxPub);
    this.hostTopic = topicFromPubB64(opts.host.hostSignPub);
    this.verifier = new EnvelopeVerifier({
      self: opts.identity,
      lookupPeerBoxPub: (pub) => (pub === opts.host.hostSignPub ? this.hostBoxPub : undefined),
    });

    this.state = {
      sessionId: '',
      connectPhase: 'finding',
      attempt: 1,
      maxAttempts: MAX_ATTEMPTS,
      errorMessage: null,
      signalingState: 'idle',
      iceState: 'new',
      dtlsState: 'new',
      ctlState: 'closed',
      mouseState: 'closed',
      candidatePair: null,
      localCandidates: [],
      remoteCandidates: [],
      candidatePairs: [],
      lnaDiagnosis: null,
      lnaPrompt: null,
      videoStats: null,
      hostStats: null,
      desktopName: null,
      desktopSwitching: false,
      jitterBufferTargetSupported: null,
      jbRecoveries: 0,
      dcRttMs: null,
      timings: { signalingMs: null, iceMs: null, dtlsMs: null, dcMs: null, totalMs: null },
      endpoints: [],
    };
  }

  private emitState(): void {
    this.opts.onStateChange({ ...this.state, timings: { ...this.state.timings } });
  }

  private log(msg: string): void {
    const ts = new Date().toISOString().slice(11, 23);
    const entry = `[${ts}] ${msg}`;
    this.logLines.push(entry);
    if (this.logLines.length > 120) {
      this.logLines.shift();
    }
    this.opts.onLog(entry);
  }

  start(): void {
    this.stopped = false;
    this.attempt = 0;
    this.state.errorMessage = null;
    this.state.connectPhase = 'finding';
    this.state.signalingState = 'connecting';
    this.emitState();

    this.mux = new SignalMultiplexer({
      nostrRelays: this.opts.nostrRelays?.length ? this.opts.nostrRelays : DEFAULT_NOSTR_RELAYS,
      mqttBrokers: this.opts.mqttBrokers?.length ? this.opts.mqttBrokers : DEFAULT_MQTT_BROKERS,
      nostrSubTopics: [this.opts.identity.topic, this.hostTopic],
      mqttSubTopics: [mqttTopicControllerIn(this.hostTopic, this.opts.identity.topic)],
      onStatusChange: (statuses) => {
        this.state.endpoints = statuses;
        const anyConn = statuses.some((s) => s.state === 'connected');
        this.state.signalingState = anyConn ? 'connected' : 'connecting';
        this.emitState();
        if (anyConn && this.attempt === 0 && !this.stopped) {
          void this.beginAttempt(1);
        }
      },
      onMessage: (d) => {
        if (this.stopped) return;
        void this.verifier
          .openAsync(d.envelope)
          .then(({ plaintext }) => {
            const msg = JSON.parse(bytesToUtf8(plaintext)) as Record<string, unknown>;
            void this.handleSignalMessage(msg);
          })
          .catch(() => {
            // Ignore invalid or unrelated envelopes silently
          });
      },
    });
    this.mux.start();
  }

  retryNow(): void {
    if (this.stopped) return;
    this.state.errorMessage = null;
    this.lnaPromptSkipped = false;
    this.lnaWaitingForUser = false;
    this.state.lnaPrompt = null;
    if (!this.mux || !this.state.endpoints.some((e) => e.state === 'connected')) {
      this.mux?.stop();
      this.attempt = 0;
      this.start();
      return;
    }
    void this.beginAttempt(1);
  }

  /** Resumes the deferred WebRTC attempt without fetching LNA probe (user skipped or probe unreachable). */
  skipLnaPrompt(): void {
    if (this.stopped || !this.lnaWaitingForUser) return;
    this.lnaWaitingForUser = false;
    this.lnaPromptSkipped = true;
    this.state.lnaPrompt = null;
    this.emitState();
    this.startAttemptTimers(this.attempt);
    void this.setupPeerConnection(this.pendingStunServers);
  }

  /** Records that LNA permission was denied (non-blocking guidance only) and resumes WebRTC attempt. */
  notifyLnaPromptDenied(): void {
    if (this.stopped || !this.lnaWaitingForUser) return;
    this.lnaWaitingForUser = false;
    this.lnaPromptSkipped = true;
    this.state.lnaPrompt = { status: 'denied', probeUrls: this.lnaProbeUrls };
    this.emitState();
    this.startAttemptTimers(this.attempt);
    void this.setupPeerConnection(this.pendingStunServers);
  }

  stop(): void {
    this.stopped = true;
    this.clearTimers();
    if (this.sessionId && this.mux) {
      void this.sendSignal({ type: 'bye', sessionId: this.sessionId, reason: 'user_disconnect' });
    }
    this.teardownPeerConnection();
    this.mux?.stop();
    this.mux = null;
    this.state.signalingState = 'idle';
    this.emitState();
    this.log('Đã ngắt phiên WebRTC và signaling.');
  }

  handleForegroundResume(): void {
    if (this.stopped) return;
    const anySig = this.state.endpoints.some((e) => e.state === 'connected');
    const ice = this.pc?.iceConnectionState;
    const ctlOk = this.ctlDC?.readyState === 'open';
    this.log(`Quay lại foreground: signaling=${anySig}, ice=${ice ?? 'none'}, ctl=${ctlOk}`);

    if (!anySig && this.mux) {
      this.mux.stop();
      this.attempt = 0;
      this.state.connectPhase = 'finding';
      this.emitState();
      this.mux.start();
      return;
    }
    if (!this.pc || ice === 'failed' || ice === 'closed' || this.state.connectPhase === 'failed') {
      void this.beginAttempt(1);
    } else if (ice === 'disconnected' || !ctlOk) {
      void this.triggerIceRestart();
    }
  }

  sendMouseMove(xNorm: number, yNorm: number): void {
    if (this.mouseDC?.readyState !== 'open') return;
    const x = Math.max(0, Math.min(65535, Math.round(xNorm)));
    const y = Math.max(0, Math.min(65535, Math.round(yNorm)));
    const buf = new ArrayBuffer(5);
    const v = new DataView(buf);
    v.setUint8(0, 1);
    v.setUint16(1, x, false);
    v.setUint16(3, y, false);
    this.mouseDC.send(buf);
    this.lastMouse = { x, y, at: performance.now() };
  }

  /**
   * Moves use an unordered, lossy channel while buttons use the ordered one, so a click can overtake
   * (or outlive) the move before it. A click right after a move therefore carries the position too.
   */
  sendMouseButton(button: number, down: boolean): void {
    const m = this.lastMouse;
    const recent = m && performance.now() - m.at < 1000;
    this.sendCtl(recent ? { t: 'mb', b: button, d: down, x: m.x, y: m.y } : { t: 'mb', b: button, d: down });
  }

  /**
   * Sends one auto-repeat of a held key. The ordered channel queues everything while the network is
   * stalled, so repeats are skipped then: a held Backspace must not delete a paragraph on recovery.
   */
  sendRepeat(payload: Record<string, unknown>): void {
    if (this.ctlDC && this.ctlDC.bufferedAmount < 1024 && performance.now() - this.lastCtlRxAt < REPEAT_MAX_SILENCE_MS) {
      this.sendCtl(payload);
    }
  }

  sendCtl(payload: Record<string, unknown>): void {
    if (this.ctlDC?.readyState !== 'open') return;
    this.ctlDC.send(JSON.stringify(payload));
  }

  sendLatencyMarker(ts32: number): void {
    this.sendCtl({ t: 'lmark', ts: ts32 >>> 0 });
  }

  requestKeyframe(): void {
    this.sendCtl({ t: 'kf' });
  }

  sendQuality(preset: QualityPreset): void {
    this.sendCtl(buildQualityCommand(preset));
  }

  requestInvite(): void {
    this.sendCtl({ t: 'invite' });
  }

  requestPeersList(): void {
    this.sendCtl({ t: 'peers_list' });
  }

  revokePeer(pub: string): void {
    this.sendCtl({ t: 'peer_revoke', pub });
  }

  renamePeer(pub: string, name: string): void {
    this.sendCtl({ t: 'peer_rename', pub, name });
  }

  requestHostUpdate(force = false): void {
    this.sendCtl(force ? { t: 'update_now', force: true } : { t: 'update_now' });
  }

  sendClipboard(text: string): void {
    if (!text || text.length > 1024 * 1024) return;
    this.sendCtl({ t: 'clip', text });
  }

  sendClipboardAndPaste(text: string): void {
    if (!text || text.length > 1024 * 1024) return;
    this.sendCtl({ t: 'clip_paste', text });
  }

  listDir(path: string, reqId: string): void {
    this.sendCtl({ t: 'ls', path, reqId });
  }

  setFilePriority(enabled: boolean): void {
    this.sendCtl({ t: 'fprio', enabled });
  }

  createDataChannel(label: string): RTCDataChannel | null {
    if (!this.pc) return null;
    const dc = this.pc.createDataChannel(label, { ordered: true });
    dc.binaryType = 'arraybuffer';
    return dc;
  }

  getMaxMessageSize(): number {
    return this.pc?.sctp?.maxMessageSize ?? 65536;
  }

  formatDiagLog(extraLogs: string[] = []): string {
    const combinedLogs = extraLogs.length > 0 ? extraLogs : this.logLines;
    const lines: string[] = [
      `=== MiniRemote P2P Diagnostics ===`,
      `Controller: v${APP_VERSION} (${typeof navigator !== 'undefined' ? navigator.userAgent : 'unknown'})`,
      `Host: ${this.opts.host.name} (${this.opts.host.hostId}, v${this.liveHostVersion ?? this.opts.host.hostVersion ?? '?'})`,
      `Attempt: ${this.state.attempt}/${this.state.maxAttempts} | Phase: ${this.state.connectPhase}`,
      `States: sig=${this.state.signalingState} ice=${this.state.iceState} dtls=${this.state.dtlsState} ctl=${this.state.ctlState}`,
      `Active Pair: ${JSON.stringify(this.state.candidatePair ?? null)}`,
      `Timings(ms): ${JSON.stringify(this.state.timings)}`,
      ...formatLnaDiagLines(
        this.state.lnaDiagnosis ?? this.attemptSnapshots[this.attemptSnapshots.length - 1]?.lnaDiagnosis ?? null,
        this.state.lnaDiagnosis?.permissions ?? this.lnaPermissions,
      ),
    ];

    if (this.attemptSnapshots.length > 0) {
      for (const snap of this.attemptSnapshots) {
        lines.push(
          `=== Attempt ${snap.attempt}/${this.state.maxAttempts} Snapshot (${snap.reason}) ===`,
          `  ice=${snap.iceState} dtls=${snap.dtlsState} timings=${JSON.stringify(snap.timings)}`,
          `  Local Candidates (${snap.localCandidates.length}):`,
          ...snap.localCandidates.map(
            (c) => `    [local] ${c.candidateType} ${c.protocol} ${c.address}:${c.port} (${c.ipVersion})`,
          ),
          `  Remote Candidates (${snap.remoteCandidates.length}):`,
          ...snap.remoteCandidates.map(
            (c) => `    [remote] ${c.candidateType} ${c.protocol} ${c.address}:${c.port} (${c.ipVersion})`,
          ),
          `  Candidate Pairs (${snap.candidatePairs.length}):`,
          ...snap.candidatePairs.map(
            (p) =>
              `    ${p.selected ? '*' : ' '} ${p.localLabel} <-> ${p.remoteLabel} | state=${p.state} nom=${p.nominated} req=${p.requestsSent} resp=${p.responsesReceived} rtt=${p.rttMs ?? '-'}ms`,
          ),
        );
      }
    } else {
      lines.push(
        `--- Local Candidates (${this.state.localCandidates.length}) ---`,
        ...this.state.localCandidates.map(
          (c) => `  [local] ${c.candidateType} ${c.protocol} ${c.address}:${c.port} (${c.ipVersion})`,
        ),
        `--- Remote Candidates (${this.state.remoteCandidates.length}) ---`,
        ...this.state.remoteCandidates.map(
          (c) => `  [remote] ${c.candidateType} ${c.protocol} ${c.address}:${c.port} (${c.ipVersion})`,
        ),
        `--- Candidate Pairs (${this.state.candidatePairs.length}) ---`,
        ...this.state.candidatePairs.map(
          (p) =>
            `  ${p.selected ? '*' : ' '} ${p.localLabel} <-> ${p.remoteLabel} | state=${p.state} nom=${p.nominated} req=${p.requestsSent} resp=${p.responsesReceived} rtt=${p.rttMs ?? '-'}ms`,
        ),
      );
    }

    if (this.hostIceDiag) {
      lines.push(`--- Host ICE Diagnostics ---`, JSON.stringify(this.hostIceDiag, null, 2));
    } else if (this.state.connectPhase === 'failed') {
      lines.push(
        `--- Host ICE Diagnostics ---`,
        `Host không gửi chẩn đoán (có thể Host đang chạy bản cũ hoặc signaling bị gián đoạn)`,
      );
    }
    if (combinedLogs.length > 0) {
      lines.push('--- Logs ---', ...combinedLogs);
    }
    return lines.join('\n');
  }

  private clearTimers(): void {
    if (this.attemptTimer) {
      clearTimeout(this.attemptTimer);
      this.attemptTimer = null;
    }
    if (this.handshakeTimer) {
      clearInterval(this.handshakeTimer);
      this.handshakeTimer = null;
    }
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    if (this.statsTimer) {
      clearInterval(this.statsTimer);
      this.statsTimer = null;
    }
  }

  private teardownPeerConnection(): void {
    this.lossMonitor.reset();
    this.lastMouse = null;
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    if (this.statsTimer) {
      clearInterval(this.statsTimer);
      this.statsTimer = null;
    }
    this.videoReceiver = null;
    this.jbTracker.reset();
    this.lastJbEmitted = 0;
    this.remoteDescSet = false;
    this.pendingRemoteCandidates = [];
    this.seenRemoteCands.clear();
    this.addedRemoteCandKeys.clear();
    this.receivedRemoteCandidates.clear();
    this.localGatheredCandidates.clear();
    this.tAnswerSet = 0;
    this.remoteUfrag = null;
    this.sdpBundledMid = null;
    this.localOfferPromise = null;
    this.bestAttemptDiag = null;
    if (this.ctlDC) {
      try {
        this.ctlDC.close();
      } catch {
        // ignore
      }
      this.ctlDC = null;
    }
    if (this.mouseDC) {
      try {
        this.mouseDC.close();
      } catch {
        // ignore
      }
      this.mouseDC = null;
    }
    if (this.pc) {
      try {
        this.pc.close();
      } catch {
        // ignore
      }
      this.pc = null;
    }
  }

  private async beginAttempt(attemptNum: number): Promise<void> {
    if (this.stopped) return;
    this.clearTimers();
    this.teardownPeerConnection();

    this.attempt = attemptNum;
    this.welcomeReceived = false;
    this.answerReceived = false;
    this.lastOfferSdp = '';
    this.tStart = performance.now();
    this.tWelcome = 0;
    this.tIceConn = 0;
    this.tDtlsConn = 0;
    this.tDcOpen = 0;

    const rnd = new Uint8Array(12);
    crypto.getRandomValues(rnd);
    this.sessionId = `s-${toBase64Url(rnd)}`;

    this.state.sessionId = this.sessionId;
    this.state.attempt = attemptNum;
    this.state.connectPhase = 'finding';
    this.state.errorMessage = null;
    this.state.iceState = 'new';
    this.state.dtlsState = 'new';
    this.state.ctlState = 'closed';
    this.state.mouseState = 'closed';
    this.state.lnaDiagnosis = null;
    this.state.lnaPrompt = null;
    this.lnaWaitingForUser = false;
    this.state.timings = { signalingMs: null, iceMs: null, dtlsMs: null, dcMs: null, totalMs: null };
    this.emitState();

    this.log(`Lần thử ${attemptNum}/${MAX_ATTEMPTS}: gửi hello (${this.sessionId})...`);
    await this.sendHello();

    this.startAttemptTimers(attemptNum);
  }

  private startAttemptTimers(attemptNum: number): void {
    if (this.handshakeTimer) {
      clearInterval(this.handshakeTimer);
      this.handshakeTimer = null;
    }
    if (this.attemptTimer) {
      clearTimeout(this.attemptTimer);
      this.attemptTimer = null;
    }
    // Retransmit hello/offer every 3s if handshake reply hasn't arrived yet (public relay drop protection)
    this.handshakeTimer = setInterval(() => {
      if (this.stopped || this.ctlDC?.readyState === 'open') {
        if (this.handshakeTimer) {
          clearInterval(this.handshakeTimer);
          this.handshakeTimer = null;
        }
        return;
      }
      if (!this.welcomeReceived) {
        this.log('Chưa nhận welcome sau 3s — gửi lại hello...');
        void this.sendHello();
      } else if (!this.answerReceived && this.lastOfferSdp) {
        this.log('Chưa nhận answer sau 3s — gửi lại offer...');
        void this.sendSignal({ type: 'offer', sessionId: this.sessionId, sdp: this.lastOfferSdp });
      }
    }, HANDSHAKE_RESEND_MS);

    // Attempt 1 waits 30s (Host stays alive ~40s), retries wait 25s -> auto-retry up to MAX_ATTEMPTS
    const timeoutMs = attemptNum === 1 ? ATTEMPT_1_TIMEOUT_MS : ATTEMPT_RETRY_TIMEOUT_MS;
    this.attemptTimer = setTimeout(() => {
      if (this.stopped || this.ctlDC?.readyState === 'open') return;
      this.handleAttemptFailure(`hết thời gian chờ kết nối trực tiếp (${Math.round(timeoutMs / 1000)}s)`);
    }, timeoutMs);
  }

  private async captureAttemptSnapshot(reason: string): Promise<void> {
    if (this.pc) {
      try {
        const diag = await collectIceDiagnostics(this.pc);
        const pruned = diag.remoteCandidates.length === 0 && (this.bestAttemptDiag?.remoteCandidates.length ?? 0) > 0;
        this.state.candidatePair = diag.activePair ?? (pruned ? this.bestAttemptDiag!.activePair : null);
        this.state.localCandidates =
          diag.localCandidates.length > 0 ? diag.localCandidates : (this.bestAttemptDiag?.localCandidates ?? []);
        this.state.remoteCandidates = pruned ? this.bestAttemptDiag!.remoteCandidates : diag.remoteCandidates;
        this.state.candidatePairs = pruned ? this.bestAttemptDiag!.candidatePairs : diag.candidatePairs;
        if (pruned) {
          this.log(
            `Lưu ý chẩn đoán: trình duyệt đã xoá remote/pair khỏi getStats khi ICE ${this.state.iceState}; giữ lại snapshot gần nhất lúc checking (${this.state.remoteCandidates.length} remote, ${this.state.candidatePairs.length} pairs).`,
          );
        }
      } catch {
        // ignore stats collection error on closing pc
      }
    } else if (this.bestAttemptDiag) {
      this.state.candidatePair = this.bestAttemptDiag.activePair;
      this.state.localCandidates = this.bestAttemptDiag.localCandidates;
      this.state.remoteCandidates = this.bestAttemptDiag.remoteCandidates;
      this.state.candidatePairs = this.bestAttemptDiag.candidatePairs;
    }
    this.lnaPermissions = await queryLnaPermissions();
    if (this.tAnswerSet > 0 && this.receivedRemoteCandidates.size > 0) {
      this.state.lnaDiagnosis = analyzeLnaBlock({
        receivedRemoteCandidates: Array.from(this.receivedRemoteCandidates.values()),
        statsRemoteCandidates: this.state.remoteCandidates,
        statsLocalCandidates: this.state.localCandidates,
        localGatheredCandidates: Array.from(this.localGatheredCandidates.values()),
        candidatePairs: this.state.candidatePairs,
        permissions: this.lnaPermissions,
        connectPhase: this.state.connectPhase,
        elapsedSinceAnswerMs: performance.now() - this.tAnswerSet,
      });
    }
    this.attemptSnapshots.push({
      attempt: this.attempt,
      reason,
      iceState: this.state.iceState,
      dtlsState: this.state.dtlsState,
      timings: { ...this.state.timings },
      activePair: this.state.candidatePair,
      localCandidates: [...this.state.localCandidates],
      remoteCandidates: [...this.state.remoteCandidates],
      candidatePairs: [...this.state.candidatePairs],
      lnaDiagnosis: this.state.lnaDiagnosis,
    });
  }

  private handleAttemptFailure(reason: string): void {
    if (this.stopped || this.ctlDC?.readyState === 'open') return;
    this.log(`Lần thử ${this.attempt}/${MAX_ATTEMPTS} thất bại: ${reason}`);
    const failedSessionId = this.sessionId;
    if (failedSessionId) {
      // Notify Host to close the failed session and immediately return host_ice_diag.
      void this.sendSignal({ type: 'bye', sessionId: failedSessionId });
    }
    void this.captureAttemptSnapshot(reason).then(() => {
      if (this.stopped || this.ctlDC?.readyState === 'open') return;
      if (this.attempt < MAX_ATTEMPTS) {
        void this.beginAttempt(this.attempt + 1);
        return;
      }
      this.clearTimers();
      this.state.connectPhase = 'failed';
      const hostUdpBlocked = this.hostIceDiag?.udpBlocked === true;
      if (hostUdpBlocked) {
        this.state.errorMessage = `Mạng của máy ${this.opts.host.name} đang chặn kết nối trực tiếp (UDP). MiniRemote cần UDP để kết nối.`;
      } else if (this.state.lnaDiagnosis?.likelyBlockedByLna) {
        this.state.errorMessage = buildLnaErrorMessage(this.opts.host.name, this.state.lnaDiagnosis);
      } else {
        this.state.errorMessage = `Không kết nối trực tiếp được tới ${this.opts.host.name}. Kiểm tra máy đang bật và có Internet.`;
      }
      this.emitState();
    });
  }

  private async sendHello(): Promise<void> {
    await this.sendSignal({
      type: 'hello',
      sessionId: this.sessionId,
      caps: {
        video: this.opts.wantVideo ? ['h264'] : [],
      },
    });
  }

  private async sendSignal(payload: Record<string, unknown>): Promise<void> {
    if (!this.mux) return;
    try {
      const env = await sealEnvelopeAsync(
        this.opts.identity,
        this.opts.host.hostSignPub,
        this.hostBoxPub,
        utf8ToBytes(JSON.stringify(payload)),
      );
      await this.mux.publish(this.hostTopic, mqttTopicHostIn(this.hostTopic), env);
    } catch (e) {
      this.log(`Gửi signaling lỗi: ${e instanceof Error ? e.message : String(e)}`);
    }
  }

  private async handleSignalMessage(msg: Record<string, unknown>): Promise<void> {
    if (msg.sessionId !== this.sessionId) return;
    switch (msg.type) {
      case 'welcome': {
        if (this.welcomeReceived) return; // Deduplicate retransmitted welcome
        this.welcomeReceived = true;
        this.tWelcome = performance.now();
        this.state.timings.signalingMs = Math.round(this.tWelcome - this.tStart);
        this.state.connectPhase = 'connecting';
        this.emitState();
        if (typeof msg.hostVersion === 'string' && msg.hostVersion) {
          this.liveHostVersion = msg.hostVersion;
          this.opts.onHostVersion?.(msg.hostVersion);
        }
        const rawServers = (msg.iceServers as RTCIceServer[] | undefined) ?? [];
        const stunOnly = rawServers.filter((s) => {
          const urls = Array.isArray(s.urls) ? s.urls : [s.urls];
          return urls.every((u) => typeof u === 'string' && u.toLowerCase().startsWith('stun:'));
        });
        const probeUrls = sanitizeLnaProbeUrls(msg.lnaProbeUrls, this.opts.allowLoopbackProbe === true);
        this.lnaProbeUrls = probeUrls;
        if (!isEmbeddedHostApp() && isChromiumBrowser() && probeUrls.length > 0 && !this.lnaPromptSkipped) {
          const perms = await queryLnaPermissions();
          if (this.stopped) return;
          this.lnaPermissions = perms;
          const eff = getEffectiveLnaPromptStatus(perms);
          if (eff === 'granted') {
            this.state.lnaPrompt = null;
          } else if (eff === 'denied') {
            this.state.lnaPrompt = { status: 'denied', probeUrls };
            this.log('Quyền mạng cục bộ (LNA) đang bị từ chối — chỉ hiện gợi ý.');
            this.emitState();
          } else if (eff === 'prompt') {
            this.state.lnaPrompt = { status: 'prompt', probeUrls };
            this.log(`Phát hiện ${probeUrls.length} probe LAN và quyền LNA chưa được cấp (prompt).`);
            if (this.opts.deferForLnaPrompt) {
              this.pendingStunServers = stunOnly;
              this.lnaWaitingForUser = true;
              if (this.attemptTimer) {
                clearTimeout(this.attemptTimer);
                this.attemptTimer = null;
              }
              if (this.handshakeTimer) {
                clearInterval(this.handshakeTimer);
                this.handshakeTimer = null;
              }
              this.emitState();
              return;
            }
            this.emitState();
          }
        }
        await this.setupPeerConnection(stunOnly);
        break;
      }
      case 'answer': {
        if (this.answerReceived) return;
        const sdp = String(msg.sdp ?? '');
        if (sdp) {
          this.answerReceived = true;
          await this.handleAnswer(sdp);
        }
        break;
      }
      case 'ice': {
        const cand = msg.candidate as RTCIceCandidateInit | undefined;
        if (cand) await this.handleRemoteIce(cand);
        break;
      }
      case 'session_error': {
        const errText = String(msg.error ?? 'Host từ chối hoặc không tạo được phiên.');
        this.log(`Host báo lỗi phiên: ${errText}`);
        this.clearTimers();
        this.state.connectPhase = 'failed';
        this.state.errorMessage = errText;
        this.emitState();
        break;
      }
      case 'host_ice_diag': {
        if (msg.diag && typeof msg.diag === 'object') {
          this.hostIceDiag = msg.diag as Record<string, unknown>;
          this.log(`Nhận chẩn đoán ICE từ Host: ${JSON.stringify(this.hostIceDiag)}`);
          if (this.hostIceDiag.udpBlocked === true && this.state.connectPhase === 'failed') {
            this.state.errorMessage = `Mạng của máy ${this.opts.host.name} đang chặn kết nối trực tiếp (UDP). MiniRemote cần UDP để kết nối.`;
            this.emitState();
          }
        }
        break;
      }
    }
  }

  private applyLowLatencyJitterTarget(): void {
    const rec = this.videoReceiver as (RTCRtpReceiver & { jitterBufferTarget?: number | null }) | null;
    if (!rec) return;
    if ('jitterBufferTarget' in rec) {
      try {
        rec.jitterBufferTarget = 0;
        this.state.jitterBufferTargetSupported = true;
      } catch {
        this.state.jitterBufferTargetSupported = false;
      }
    } else {
      this.state.jitterBufferTargetSupported = false;
    }
  }

  private async setupPeerConnection(iceServers: RTCIceServer[]): Promise<void> {
    const pc = new RTCPeerConnection({ iceServers });
    this.pc = pc;
    this.remoteDescSet = false;
    this.pendingRemoteCandidates = [];
    this.seenRemoteCands.clear();
    this.addedRemoteCandKeys.clear();
    this.receivedRemoteCandidates.clear();
    this.localGatheredCandidates.clear();
    this.tAnswerSet = 0;
    this.remoteUfrag = null;
    this.sdpBundledMid = null;
    this.bestAttemptDiag = null;
    void queryLnaPermissions().then((p) => {
      this.lnaPermissions = p;
    });

    if (this.opts.wantVideo) {
      const tr = pc.addTransceiver('video', { direction: 'recvonly' });
      this.videoReceiver = tr.receiver;
      this.applyLowLatencyJitterTarget();
    }

    pc.ontrack = (ev) => {
      if (ev.track.kind === 'video') {
        this.videoReceiver = ev.receiver;
        this.applyLowLatencyJitterTarget();
        ev.track.onunmute = () => this.applyLowLatencyJitterTarget();
        setTimeout(() => this.applyLowLatencyJitterTarget(), 1000);
        const stream = ev.streams[0] ?? new MediaStream([ev.track]);
        this.opts.onVideoStream?.(stream);
      }
    };

    pc.onicecandidate = (ev) => {
      if (!ev.candidate || this.stopped) return;
      const parsedLocal = parseSdpCandidateInfo(ev.candidate.candidate);
      if (parsedLocal && parsedLocal.component === 1) {
        this.localGatheredCandidates.set(candidateDedupeKey(parsedLocal), parsedLocal);
      }
      void this.sendSignal({
        type: 'ice',
        sessionId: this.sessionId,
        candidate: ev.candidate.toJSON(),
      });
    };

    pc.oniceconnectionstatechange = () => {
      if (this.pc !== pc) return;
      const st = pc.iceConnectionState;
      this.state.iceState = st;
      // The data channel stays "open" when the network dies, so loss is detected from ICE.
      if (this.ctlDC?.readyState === 'open' && !this.stopped) this.lossMonitor.update(st);
      if ((st === 'connected' || st === 'completed') && !this.tIceConn) {
        this.tIceConn = performance.now();
        this.state.timings.iceMs = Math.round(this.tIceConn - this.tStart);
        this.applyLowLatencyJitterTarget();
      }
      this.emitState();
      void this.pollStats();
      if (st === 'failed' && this.ctlDC?.readyState !== 'open') {
        this.handleAttemptFailure('ICE failed');
      }
    };

    pc.onconnectionstatechange = () => {
      const cst = pc.connectionState;
      if (cst === 'failed' && this.answerReceived && this.ctlDC?.readyState !== 'open') {
        void this.pollStats().finally(() => {
          this.handleAttemptFailure('WebRTC connection failed');
        });
      }
    };

    // Poll getStats() during ICE checking as well so we preserve remote candidates and candidate pairs
    // before Chromium prunes them on disconnected/failed transitions (~15s).
    if (this.statsTimer) clearInterval(this.statsTimer);
    this.statsTimer = setInterval(() => {
      void this.pollStats();
    }, 1000);

    const ctl = pc.createDataChannel('ctl', { ordered: true });
    this.ctlDC = ctl;
    ctl.bufferedAmountLowThreshold = 512 * 1024;
    ctl.onopen = () => {
      if (this.attemptTimer) {
        clearTimeout(this.attemptTimer);
        this.attemptTimer = null;
      }
      if (this.handshakeTimer) {
        clearInterval(this.handshakeTimer);
        this.handshakeTimer = null;
      }
      this.tDcOpen = performance.now();
      this.state.ctlState = 'open';
      this.state.connectPhase = 'connected';
      this.state.errorMessage = null;
      if (this.state.lnaDiagnosis) {
        this.state.lnaDiagnosis = { ...this.state.lnaDiagnosis, likelyBlockedByLna: false, reason: 'none' };
      }
      this.state.timings.dcMs = Math.round(this.tDcOpen - this.tStart);
      this.state.timings.totalMs = this.state.timings.dcMs;
      this.emitState();
      this.startPingAndStats();
      // Seamless migration: if this paired device still uses legacy extractable keys,
      // rotate to the pending non-extractable WebCrypto keypair over this authenticated channel.
      const nextId = this.opts.identity.pendingUpgrade;
      if (nextId && this.opts.host.keyRotatedTo !== nextId.signPubB64) {
        void (async () => {
          try {
            const proofMsg = utf8ToBytes(
              `mr-rotate:${this.opts.identity.signPubB64}:${nextId.signPubB64}:${nextId.boxPubB64}`,
            );
            const proofSig = toBase64Url(await signDetachedAsync(nextId, proofMsg));
            this.sendCtl({
              t: 'key_rotate',
              newSignPub: nextId.signPubB64,
              newBoxPub: nextId.boxPubB64,
              proofSig,
            });
          } catch {
            // Non-fatal; will retry on next connection
          }
        })();
      }
    };
    ctl.onclose = () => {
      this.state.ctlState = 'closed';
      this.emitState();
    };
    ctl.onmessage = (ev) => this.handleCtlMessage(ev.data);

    const mouse = pc.createDataChannel('mouse', { ordered: false, maxRetransmits: 0 });
    mouse.binaryType = 'arraybuffer';
    this.mouseDC = mouse;
    mouse.onopen = () => {
      this.state.mouseState = 'open';
      this.emitState();
    };
    mouse.onclose = () => {
      this.state.mouseState = 'closed';
      this.emitState();
    };
    mouse.onmessage = (ev) => {
      if (ev.data instanceof ArrayBuffer && ev.data.byteLength >= 5) {
        const v = new DataView(ev.data);
        if (v.getUint8(0) === 2) {
          this.opts.onCursorPos?.(v.getUint16(1, false), v.getUint16(3, false));
        }
      }
    };

    let resolveLocalOffer!: () => void;
    this.localOfferPromise = new Promise<void>((r) => {
      resolveLocalOffer = r;
    });
    try {
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      this.lastOfferSdp = offer.sdp ?? '';
    } finally {
      resolveLocalOffer();
    }
    this.log('Đã gửi SDP offer.');
    await this.sendSignal({
      type: 'offer',
      sessionId: this.sessionId,
      sdp: this.lastOfferSdp,
    });
  }

  private async triggerIceRestart(): Promise<void> {
    if (!this.pc || this.stopped) return;
    try {
      const offer = await this.pc.createOffer({ iceRestart: true });
      await this.pc.setLocalDescription(offer);
      this.lastOfferSdp = offer.sdp ?? '';
      this.answerReceived = false;
      await this.sendSignal({
        type: 'offer',
        sessionId: this.sessionId,
        sdp: this.lastOfferSdp,
      });
      this.log('Đã gửi ICE restart offer.');
    } catch {
      void this.beginAttempt(1);
    }
  }

  private async handleAnswer(sdp: string): Promise<void> {
    if (!this.pc) return;
    if (!sdp.toLowerCase().includes('a=fingerprint:sha-256 ')) {
      this.log('CẢNH BÁO BẢO MẬT: SDP answer thiếu DTLS sha-256 fingerprint! Huỷ kết nối.');
      this.stop();
      return;
    }
    if (this.localOfferPromise) {
      await this.localOfferPromise;
    }
    if (!this.pc || this.stopped) return;
    if (this.pc.signalingState !== 'have-local-offer') {
      this.log(`Bỏ qua SDP answer vì signalingState=${this.pc.signalingState} (chưa ở trạng thái have-local-offer).`);
      return;
    }
    try {
      const ufragMatch = sdp.match(/^a=ice-ufrag:([^\r\n]+)/m);
      this.remoteUfrag = ufragMatch ? ufragMatch[1].trim() : null;
      const bundleMatch = sdp.match(/^a=group:BUNDLE\s+(\S+)/m);
      this.sdpBundledMid = bundleMatch ? bundleMatch[1].trim() : null;

      await this.pc.setRemoteDescription({ type: 'answer', sdp });
      this.remoteDescSet = true;
      this.tAnswerSet = performance.now();
      const sdpCandLines = sdp.match(/^a=candidate:.*$/gm) ?? [];
      for (const line of sdpCandLines) {
        this.addedRemoteCandKeys.add(line.replace(/^a=/, '').trim());
        const parsed = parseSdpCandidateInfo(line);
        if (parsed && parsed.component === 1) {
          this.receivedRemoteCandidates.set(candidateDedupeKey(parsed), parsed);
        }
      }
      const sdpCandCount = sdpCandLines.length;
      const uniq = [...new Set(sdpCandLines.map((l) => summarizeCandidate(l)))];
      this.log(`Candidate của Host trong SDP: ${uniq.join(' | ') || '(không có)'}`);
      const queued = this.pendingRemoteCandidates.splice(0);
      let addedQueued = 0;
      for (const c of queued) {
        try {
          if (await this.applyRemoteCandidate(c)) {
            addedQueued++;
          }
        } catch (ce) {
          this.log(`Bỏ qua remote candidate lỗi: ${ce instanceof Error ? ce.message : String(ce)}`);
        }
      }
      this.log(`Đã áp dụng SDP answer (có ${sdpCandCount} candidate trong SDP, thêm ${addedQueued}/${queued.length} candidate chờ).`);
      void this.pollStats();
    } catch (e) {
      this.log(`Áp dụng answer lỗi: ${e instanceof Error ? e.message : String(e)}`);
    }
  }

  private seenRemoteCands = new Set<string>();

  private async applyRemoteCandidate(cand: RTCIceCandidateInit): Promise<boolean> {
    if (!this.pc) return false;
    const key = (cand.candidate ?? '').trim();
    if (key !== '') {
      if (this.addedRemoteCandKeys.has(key)) {
        return false;
      }
      const candUfragMatch = key.match(/\bufrag\s+(\S+)/);
      const candUfrag = cand.usernameFragment ?? candUfragMatch?.[1] ?? null;
      if (this.remoteUfrag && candUfrag && candUfrag !== this.remoteUfrag) {
        this.log(`Bỏ qua candidate lệch ufrag (${candUfrag} != ${this.remoteUfrag}): ${summarizeCandidate(key)}`);
        return false;
      }
      this.addedRemoteCandKeys.add(key);
    }
    const normalized: RTCIceCandidateInit =
      cand.sdpMid == null && cand.sdpMLineIndex == null && this.sdpBundledMid
        ? { ...cand, sdpMid: this.sdpBundledMid }
        : cand;
    await this.pc.addIceCandidate(normalized);
    return true;
  }

  private async handleRemoteIce(cand: RTCIceCandidateInit): Promise<void> {
    if (!this.pc || !cand) return;
    const key = (cand.candidate ?? '').trim();
    const isNew = key !== '' && !this.seenRemoteCands.has(key);
    if (isNew) {
      this.seenRemoteCands.add(key);
      const parsed = parseSdpCandidateInfo(key);
      if (parsed && parsed.component === 1) {
        this.receivedRemoteCandidates.set(candidateDedupeKey(parsed), parsed);
      }
      this.log(`Nhận candidate từ Host: ${summarizeCandidate(key)}`);
    }
    if (!this.remoteDescSet) {
      this.pendingRemoteCandidates.push(cand);
      return;
    }
    try {
      await this.applyRemoteCandidate(cand);
    } catch (e) {
      if (isNew) this.log(`Không thêm được candidate: ${e instanceof Error ? e.message : String(e)}`);
    }
  }

  private startPingAndStats(): void {
    if (this.pingTimer) clearInterval(this.pingTimer);

    this.pingTimer = setInterval(() => {
      if (this.ctlDC?.readyState !== 'open') return;
      const id = ++this.pingSeq;
      this.pingSentAt.set(id, performance.now());
      if (this.pingSentAt.size > 30) {
        const oldest = this.pingSentAt.keys().next().value;
        if (oldest !== undefined) this.pingSentAt.delete(oldest);
      }
      this.ctlDC.send(JSON.stringify({ t: 'ping', id, ts: Date.now() }));
    }, 1000);

    if (!this.statsTimer) {
      this.statsTimer = setInterval(() => {
        void this.pollStats();
      }, 1000);
    }
    void this.pollStats();
  }

  private async pollStats(): Promise<void> {
    if (!this.pc || this.stopped) return;
    try {
      const diag = await collectIceDiagnostics(this.pc, this.state.videoStats);
      if (typeof window !== 'undefined') {
        (window as unknown as Record<string, unknown>).__mrLastIceDiag = diag;
      }
      if (diag.remoteCandidates.length > 0 || diag.candidatePairs.length > 0) {
        this.bestAttemptDiag = {
          localCandidates: [...diag.localCandidates],
          remoteCandidates: [...diag.remoteCandidates],
          candidatePairs: [...diag.candidatePairs],
          activePair: diag.activePair,
        };
      }
      const useFallback = diag.remoteCandidates.length === 0 && (this.bestAttemptDiag?.remoteCandidates.length ?? 0) > 0;
      this.state.localCandidates =
        diag.localCandidates.length > 0 ? diag.localCandidates : (this.bestAttemptDiag?.localCandidates ?? []);
      this.state.remoteCandidates = useFallback ? this.bestAttemptDiag!.remoteCandidates : diag.remoteCandidates;
      this.state.candidatePairs = useFallback ? this.bestAttemptDiag!.candidatePairs : diag.candidatePairs;
      if (diag.activePair) this.state.candidatePair = diag.activePair;
      if (this.tAnswerSet > 0 && this.receivedRemoteCandidates.size > 0) {
        this.lnaPermissions = await queryLnaPermissions();
        this.state.lnaDiagnosis = analyzeLnaBlock({
          receivedRemoteCandidates: Array.from(this.receivedRemoteCandidates.values()),
          statsRemoteCandidates: this.state.remoteCandidates,
          statsLocalCandidates: this.state.localCandidates,
          localGatheredCandidates: Array.from(this.localGatheredCandidates.values()),
          candidatePairs: this.state.candidatePairs,
          permissions: this.lnaPermissions,
          connectPhase: this.state.connectPhase,
          elapsedSinceAnswerMs: performance.now() - this.tAnswerSet,
        });
      }
      if (diag.video) {
        this.state.videoStats = diag.video;
        const hasNewFrames = diag.video.jitterBufferEmittedTotal > this.lastJbEmitted;
        this.lastJbEmitted = diag.video.jitterBufferEmittedTotal;
        const action = this.jbTracker.step(diag.video.jitterBufferMs, hasNewFrames, Date.now());
        if (action === 'reset_with_keyframe') {
          this.state.jbRecoveries++;
          this.applyLowLatencyJitterTarget();
          this.requestKeyframe();
          this.log(`Tự hồi phục Jitter Buffer (${diag.video.jitterBufferMs} ms): đặt lại target=0 + xin keyframe.`);
        } else if (action === 'reset_only') {
          this.state.jbRecoveries++;
          this.applyLowLatencyJitterTarget();
          this.log(`Tự hồi phục Jitter Buffer (${diag.video.jitterBufferMs} ms): đặt lại target=0.`);
        } else if (action === 'ice_restart') {
          this.state.jbRecoveries++;
          this.log(`Jitter Buffer cao kéo dài (${diag.video.jitterBufferMs} ms): làm mới phiên êm...`);
          void this.triggerIceRestart();
        }
      }
      const dtlsState = this.pc.sctp?.transport?.state;
      if (dtlsState) {
        this.state.dtlsState = dtlsState;
        if (dtlsState === 'connected' && !this.tDtlsConn) {
          this.tDtlsConn = performance.now();
          this.state.timings.dtlsMs = Math.round(this.tDtlsConn - this.tStart);
        }
      }
      this.emitState();
    } catch {
      // ignore transient stats error
    }
  }

  private handleCtlMessage(data: unknown): void {
    if (data instanceof ArrayBuffer) {
      this.bwDownReceived += data.byteLength;
      return;
    }
    if (typeof data !== 'string') return;
    let msg: Record<string, unknown>;
    try {
      msg = JSON.parse(data) as Record<string, unknown>;
    } catch {
      return;
    }

    switch (msg.t) {
      case 'pong': {
        this.lastCtlRxAt = performance.now();
        const id = Number(msg.id);
        const sent = this.pingSentAt.get(id);
        if (sent !== undefined) {
          this.pingSentAt.delete(id);
          this.state.dcRttMs = Math.round(performance.now() - sent);
          this.emitState();
        }
        break;
      }
      case 'hstats': {
        this.state.hostStats = {
          capMs: Number(msg.capMs ?? 0),
          convMs: Number(msg.convMs ?? 0),
          encMs: Number(msg.encMs ?? 0),
          writeMs: Number(msg.writeMs ?? 0),
          avgBytes: Number(msg.avgBytes ?? 0),
          capFps: Number(msg.capFps ?? 0),
          encFps: Number(msg.encFps ?? 0),
          dropped: Number(msg.dropped ?? 0),
          backend: String(msg.backend ?? '?'),
          encoder: String(msg.encoder ?? '?'),
          encReason: msg.encReason ? String(msg.encReason) : undefined,
          width: Number(msg.width ?? 0),
          height: Number(msg.height ?? 0),
          desktop: msg.desktop ? String(msg.desktop) : undefined,
          estKbps: msg.estKbps ? Number(msg.estKbps) : undefined,
          appliedKbps: msg.appliedKbps ? Number(msg.appliedKbps) : undefined,
          preset: msg.preset ? String(msg.preset) : undefined,
          ladderIdx: typeof msg.ladderIdx === 'number' ? msg.ladderIdx : undefined,
          capTargetFps: msg.capTargetFps ? Number(msg.capTargetFps) : undefined,
        };
        if (msg.desktop) {
          this.state.desktopName = String(msg.desktop);
        }
        this.emitState();
        break;
      }
      case 'desktop': {
        if (typeof msg.name === 'string' && msg.name) {
          this.state.desktopName = msg.name;
        }
        this.state.desktopSwitching = Boolean(msg.switching);
        this.emitState();
        break;
      }
      case 'notice':
        if (msg.msg) this.opts.onNotice?.(String(msg.msg));
        break;
      case 'update_res':
        this.opts.onUpdateResult?.({
          ok: Boolean(msg.ok),
          msg: String(msg.msg ?? ''),
          pending: Boolean(msg.pending),
          applying: Boolean(msg.applying),
        });
        break;
      case 'key_rotated': {
        const nextId = this.opts.identity.pendingUpgrade;
        if (msg.ok && nextId) {
          void markHostKeyRotated(this.opts.host.hostSignPub, nextId.signPubB64).then((promoted) => {
            if (promoted) {
              this.opts.onNotice?.('Đã nâng cấp khoá bảo mật thiết bị (không thể trích xuất).');
            }
          });
        }
        break;
      }
      case 'invited':
        this.opts.onInvited?.({
          ok: Boolean(msg.ok),
          code: msg.code ? String(msg.code) : undefined,
          exp: msg.exp ? Number(msg.exp) : undefined,
          qrSvg: msg.qrSvg ? String(msg.qrSvg) : undefined,
          error: msg.error ? String(msg.error) : undefined,
        });
        break;
      case 'peers':
        this.opts.onPeersList?.({
          selfPub: String(msg.selfPub ?? ''),
          peers: Array.isArray(msg.peers) ? (msg.peers as RemoteTrustedPeer[]) : [],
        });
        break;
      case 'clip':
        if (typeof msg.text === 'string') {
          this.opts.onClipboard?.(msg.text);
        }
        break;
      case 'ls_res':
        this.opts.onLsResult?.({
          reqId: String(msg.reqId ?? ''),
          path: String(msg.path ?? ''),
          entries: Array.isArray(msg.entries) ? msg.entries : undefined,
          error: msg.error ? String(msg.error) : undefined,
        });
        break;
      case 'fready':
      case 'fstart_ok':
      case 'fack':
      case 'fstart':
      case 'fend':
      case 'ferror':
        this.opts.onFileControl?.(msg);
        break;
      case 'fpush':
        if (Array.isArray(msg.files)) {
          this.opts.onFilePush?.(
            msg.files as Array<{ name: string; path: string; size: number; isDir: boolean; modTime: number }>,
          );
        }
        break;
      case 'cur':
        this.opts.onCursorShape?.({
          id: String(msg.id ?? ''),
          vis: Boolean(msg.vis),
          w: Number(msg.w ?? 32),
          h: Number(msg.h ?? 32),
          hx: Number(msg.hx ?? 0),
          hy: Number(msg.hy ?? 0),
          png: typeof msg.png === 'string' && msg.png ? msg.png : undefined,
        });
        break;
      case 'bw_up_ready':
        this.bwUpReadyResolve?.();
        this.bwUpReadyResolve = null;
        break;
      case 'bw_up_done':
        this.bwUpDoneResolve?.(Number(msg.elapsedMs ?? 1));
        this.bwUpDoneResolve = null;
        break;
      case 'bw_down_done': {
        const elapsed = Math.max(1, performance.now() - this.bwDownStart);
        this.bwDownDoneResolve?.({ bytes: this.bwDownReceived, elapsedMs: elapsed });
        this.bwDownDoneResolve = null;
        break;
      }
    }
  }

  async runSpeedTest(
    bytesEachWay = 2 * 1024 * 1024,
    onProgress?: (phase: 'upload' | 'download', pct: number) => void,
  ): Promise<SpeedTestResult> {
    const dc = this.ctlDC;
    if (!dc || dc.readyState !== 'open') {
      throw new Error('DataChannel ctl chưa mở');
    }
    const testId = `bw-${Date.now()}`;
    const chunkSize = 64 * 1024;
    const highWater = 4 * 1024 * 1024;
    const chunk = new Uint8Array(chunkSize);
    for (let i = 0; i < chunk.length; i++) chunk[i] = i & 0xff;

    const readyPromise = new Promise<void>((resolve) => {
      this.bwUpReadyResolve = resolve;
    });
    const upDonePromise = new Promise<number>((resolve) => {
      this.bwUpDoneResolve = resolve;
    });
    dc.send(JSON.stringify({ t: 'bw_up_start', id: testId, bytes: bytesEachWay }));
    await readyPromise;

    const upStart = performance.now();
    let sent = 0;
    while (sent < bytesEachWay) {
      if (dc.readyState !== 'open') throw new Error('DataChannel đóng giữa chừng');
      if (dc.bufferedAmount > highWater) {
        await new Promise<void>((resolve) => {
          const onLow = () => {
            dc.removeEventListener('bufferedamountlow', onLow);
            resolve();
          };
          dc.addEventListener('bufferedamountlow', onLow);
        });
      }
      const n = Math.min(chunkSize, bytesEachWay - sent);
      dc.send(n === chunkSize ? chunk : chunk.subarray(0, n));
      sent += n;
      if (onProgress && sent % (512 * 1024) === 0) {
        onProgress('upload', Math.min(100, Math.round((sent / bytesEachWay) * 100)));
      }
    }
    await upDonePromise;
    const uploadMs = Math.max(1, Math.round(performance.now() - upStart));
    const uploadMbps = (bytesEachWay * 8) / (uploadMs * 1000);
    onProgress?.('upload', 100);

    this.bwDownReceived = 0;
    this.bwDownStart = performance.now();
    const downProgressTimer = setInterval(() => {
      onProgress?.('download', Math.min(99, Math.round((this.bwDownReceived / bytesEachWay) * 100)));
    }, 200);
    const downDonePromise = new Promise<{ bytes: number; elapsedMs: number }>((resolve) => {
      this.bwDownDoneResolve = resolve;
    });
    dc.send(JSON.stringify({ t: 'bw_down_start', id: testId, bytes: bytesEachWay }));
    const downRes = await downDonePromise;
    clearInterval(downProgressTimer);
    const downloadMs = Math.max(1, Math.round(downRes.elapsedMs));
    const downloadMbps = (downRes.bytes * 8) / (downloadMs * 1000);
    onProgress?.('download', 100);

    return { uploadMbps, downloadMbps, bytesEachWay, uploadMs, downloadMs };
  }
}


/** Short human-readable form of an ICE candidate line: "host udp 192.168.1.5:46651". */
export function summarizeCandidate(line: string): string {
  const parts = line.replace(/^a=/, '').replace(/^candidate:/, '').trim().split(/\s+/);
  // foundation component transport priority address port "typ" type ...
  if (parts.length < 8) return line.slice(0, 80);
  const [, , transport, , address, port, , typ] = parts;
  return `${typ} ${transport.toLowerCase()} ${address}:${port}`;
}
