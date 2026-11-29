import nacl from 'tweetnacl';
import { bytesToUtf8, toBase64Url, utf8ToBytes } from '../crypto/encoding';
import { decodePubKey32, type DeviceIdentity, topicFromPubB64 } from '../crypto/identity';
import type { SavedHost } from '../crypto/store';
import {
  DEFAULT_MQTT_BROKERS,
  DEFAULT_NOSTR_RELAYS,
  mqttTopicControllerIn,
  mqttTopicHostIn,
  mqttTopicPresence,
} from '../signal/defaults';
import { EnvelopeVerifier, sealEnvelope } from '../signal/envelope';
import { SignalMultiplexer } from '../signal/mux';
import type { Delivery, EndpointStatus } from '../signal/nostr';
import {
  type CandidateInfo,
  type CandidatePairRow,
  type CandidatePairStats,
  collectIceDiagnostics,
  type VideoInboundStats,
} from './stats';

export type RelayPolicy = 'ask' | 'always' | 'never';

const RELAY_POLICY_KEY = 'mr_relay_policy';
const DIRECT_CONNECT_TIMEOUT_MS = 8000;

export function getSavedRelayPolicy(): RelayPolicy {
  try {
    const v = localStorage.getItem(RELAY_POLICY_KEY);
    if (v === 'ask' || v === 'always' || v === 'never') return v;
  } catch {
    // ignore
  }
  return 'ask';
}

export function setSavedRelayPolicy(p: RelayPolicy): void {
  try {
    localStorage.setItem(RELAY_POLICY_KEY, p);
  } catch {
    // ignore
  }
}

export interface TurnUsageSnapshot {
  month: string;
  bytesSent: number;
  bytesRecv: number;
  totalBytes: number;
  usedMB: number;
  budgetMB: number;
  percent: number;
  warning: boolean;
  exceeded: boolean;
}

export interface SetupTimings {
  signalingMs: number | null;
  iceMs: number | null;
  dtlsMs: number | null;
  dcMs: number | null;
  totalMs: number | null;
}

export interface RelayPromptState {
  hostName: string;
  usage: TurnUsageSnapshot | null;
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
  width: number;
  height: number;
}

export interface RtcStateSnapshot {
  sessionId: string;
  signalingState: 'idle' | 'connecting' | 'connected' | 'error';
  iceState: string;
  dtlsState: string;
  ctlState: string;
  mouseState: string;
  isRelay: boolean;
  hostReportedRelay: boolean | null;
  candidatePair: CandidatePairStats | null;
  localCandidates: CandidateInfo[];
  remoteCandidates: CandidateInfo[];
  candidatePairs: CandidatePairRow[];
  videoStats: VideoInboundStats | null;
  hostStats: HostPipelineStats | null;
  jitterBufferTargetSupported: boolean | null;
  dcRttMs: number | null;
  timings: SetupTimings;
  turnUsage: TurnUsageSnapshot | null;
  endpoints: EndpointStatus[];
  relayPrompt: RelayPromptState | null;
  cancelledDirect: boolean;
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
  forceRelay?: boolean;
  relayPolicy?: RelayPolicy;
  nostrRelays?: string[];
  mqttBrokers?: string[];
  wantVideo?: boolean;
  onVideoStream?: (stream: MediaStream) => void;
  onNotice?: (msg: string) => void;
  onStateChange: (state: RtcStateSnapshot) => void;
  onLog: (line: string) => void;
}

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
  private helloSent = false;
  private allowRelayThisSession = false;
  private remoteDescSet = false;
  private pendingRemoteCandidates: RTCIceCandidateInit[] = [];

  private tStart = 0;
  private tWelcome = 0;
  private tIceConn = 0;
  private tDtlsConn = 0;
  private tDcOpen = 0;

  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private statsTimer: ReturnType<typeof setInterval> | null = null;
  private disconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private directTimeoutTimer: ReturnType<typeof setTimeout> | null = null;
  private pingSeq = 0;
  private pingSentAt = new Map<number, number>();

  private bwUpReadyResolve: (() => void) | null = null;
  private bwUpDoneResolve: ((elapsedMs: number) => void) | null = null;
  private bwDownDoneResolve: ((res: { bytes: number; elapsedMs: number }) => void) | null = null;
  private bwDownReceived = 0;
  private bwDownStart = 0;

  private videoReceiver: RTCRtpReceiver | null = null;
  private onNotice?: (msg: string) => void;

  private state: RtcStateSnapshot;

  constructor(opts: RtcClientOptions) {
    this.opts = opts;
    this.onNotice = opts.onNotice;
    this.hostBoxPub = decodePubKey32(opts.host.hostBoxPub);
    this.hostTopic = topicFromPubB64(opts.host.hostSignPub);
    this.verifier = new EnvelopeVerifier({
      self: opts.identity,
      lookupPeerBoxPub: (pub) => (pub === opts.host.hostSignPub ? this.hostBoxPub : undefined),
    });

    this.state = {
      sessionId: '',
      signalingState: 'idle',
      iceState: 'new',
      dtlsState: 'new',
      ctlState: 'closed',
      mouseState: 'closed',
      isRelay: false,
      hostReportedRelay: null,
      candidatePair: null,
      localCandidates: [],
      remoteCandidates: [],
      candidatePairs: [],
      videoStats: null,
      hostStats: null,
      jitterBufferTargetSupported: null,
      dcRttMs: null,
      timings: { signalingMs: null, iceMs: null, dtlsMs: null, dcMs: null, totalMs: null },
      turnUsage: null,
      endpoints: [],
      relayPrompt: null,
      cancelledDirect: false,
    };
  }

  private emitState(): void {
    this.opts.onStateChange({ ...this.state, timings: { ...this.state.timings } });
  }

  private log(msg: string): void {
    this.opts.onLog(msg);
  }

  start(): void {
    this.stopped = false;
    this.helloSent = false;
    this.state.relayPrompt = null;
    this.state.cancelledDirect = false;
    const policy = this.opts.relayPolicy ?? getSavedRelayPolicy();
    this.allowRelayThisSession = Boolean(this.opts.forceRelay) || policy === 'always';

    this.state.signalingState = 'connecting';
    this.emitState();

    this.mux = new SignalMultiplexer({
      nostrRelays: this.opts.nostrRelays?.length ? this.opts.nostrRelays : DEFAULT_NOSTR_RELAYS,
      mqttBrokers: this.opts.mqttBrokers?.length ? this.opts.mqttBrokers : DEFAULT_MQTT_BROKERS,
      nostrSubTopics: [this.opts.identity.topic, this.hostTopic],
      mqttSubTopics: [
        mqttTopicControllerIn(this.hostTopic, this.opts.identity.topic),
        mqttTopicPresence(this.hostTopic),
      ],
      onMessage: (d) => this.handleSignalDelivery(d),
      onStatusChange: (endpoints) => {
        this.state.endpoints = endpoints;
        const anyConn = endpoints.some((e) => e.state === 'connected');
        this.state.signalingState = anyConn ? 'connected' : 'connecting';
        this.emitState();

        if (anyConn && !this.helloSent && !this.stopped) {
          this.helloSent = true;
          void this.startNewWebRtcSession(this.allowRelayThisSession);
        }
      },
    });
    this.mux.start();
    this.log(`Đang kết nối signaling tới Host ${this.opts.host.name} (${this.opts.host.hostId})...`);
  }

  /** User clicked "Tiếp tục qua trung gian" in the A1 TURN consent modal. */
  approveRelay(): void {
    if (this.stopped) return;
    this.state.relayPrompt = null;
    this.state.cancelledDirect = false;
    this.allowRelayThisSession = true;
    this.emitState();
    this.log('Người dùng đồng ý dùng máy chủ trung gian Metered.ca -> tạo phiên mới (allowRelay=true)...');
    void this.startNewWebRtcSession(true);
  }

  /** User clicked "Huỷ" in the A1 TURN consent modal. */
  cancelRelay(): void {
    this.state.relayPrompt = null;
    this.state.cancelledDirect = true;
    this.teardownPeerConnection();
    this.emitState();
    this.log('Đã huỷ kết nối qua trung gian theo yêu cầu người dùng.');
  }

  /** Retry direct connection from cancelled state. */
  retryDirect(): void {
    this.state.cancelledDirect = false;
    this.state.relayPrompt = null;
    this.emitState();
    if (!this.mux) {
      this.start();
    } else {
      const policy = this.opts.relayPolicy ?? getSavedRelayPolicy();
      void this.startNewWebRtcSession(Boolean(this.opts.forceRelay) || policy === 'always');
    }
  }

  stop(): void {
    this.stopped = true;
    this.state.relayPrompt = null;
    if (this.sessionId) {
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
    if (this.stopped || this.state.relayPrompt || this.state.cancelledDirect) return;
    const anySig = this.state.endpoints.some((e) => e.state === 'connected');
    const ice = this.pc?.iceConnectionState;
    const ctlOk = this.ctlDC?.readyState === 'open';
    this.log(`Quay lại foreground: signaling=${anySig}, ice=${ice ?? 'none'}, ctl=${ctlOk}`);

    if (!anySig && this.mux) {
      this.mux.stop();
      this.helloSent = false;
      this.mux.start();
      return;
    }
    if (!this.pc || ice === 'failed' || ice === 'closed') {
      void this.startNewWebRtcSession(this.allowRelayThisSession);
    } else if (ice === 'disconnected' || !ctlOk) {
      void this.triggerIceRestart();
    }
  }

  /** Sends binary absolute mouse move [u8 type=1][u16 x][u16 y] on unreliable `mouse` channel. */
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
  }

  /** Sends a JSON control/input command on reliable `ctl` channel. */
  sendCtl(payload: Record<string, unknown>): void {
    if (this.ctlDC?.readyState !== 'open') return;
    this.ctlDC.send(JSON.stringify(payload));
  }

  /** Formats full diagnostic text (candidates, candidate pairs, timings) for Copy Log. */
  formatDiagLog(extraLogs: string[] = []): string {
    return [
      `=== MiniRemote ICE Diagnostics ===`,
      `Host: ${this.opts.host.name} (${this.opts.host.hostId})`,
      `States: sig=${this.state.signalingState} ice=${this.state.iceState} dtls=${this.state.dtlsState} ctl=${this.state.ctlState}`,
      `Active Pair: ${JSON.stringify(this.state.candidatePair ?? null)}`,
      `Timings(ms): ${JSON.stringify(this.state.timings)}`,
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
      ...(extraLogs.length > 0 ? ['--- Logs ---', ...extraLogs] : []),
    ].join('\n');
  }

  /** Sends a latency timestamp marker on ctl DataChannel for Phase 3 B6 glass-to-glass measurement. */
  sendLatencyMarker(ts32: number): void {
    if (this.ctlDC?.readyState !== 'open') return;
    this.ctlDC.send(JSON.stringify({ t: 'lmark', ts: ts32 >>> 0 }));
  }

  requestKeyframe(): void {
    if (this.ctlDC?.readyState !== 'open') return;
    this.ctlDC.send(JSON.stringify({ t: 'kf' }));
  }

  private async sendSignal(payload: Record<string, unknown>): Promise<void> {
    if (!this.mux) return;
    try {
      const env = sealEnvelope(
        this.opts.identity,
        this.opts.host.hostSignPub,
        this.hostBoxPub,
        utf8ToBytes(JSON.stringify(payload)),
      );
      await this.mux.publish(this.hostTopic, mqttTopicHostIn(this.hostTopic), env);
    } catch (e) {
      this.log(`Gửi signaling (${String(payload.type)}) lỗi: ${e instanceof Error ? e.message : String(e)}`);
    }
  }

  private clearDirectTimer(): void {
    if (this.directTimeoutTimer) {
      clearTimeout(this.directTimeoutTimer);
      this.directTimeoutTimer = null;
    }
  }

  private teardownPeerConnection(): void {
    this.clearDirectTimer();
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    if (this.statsTimer) {
      clearInterval(this.statsTimer);
      this.statsTimer = null;
    }
    if (this.disconnectTimer) {
      clearTimeout(this.disconnectTimer);
      this.disconnectTimer = null;
    }
    try {
      this.ctlDC?.close();
      this.mouseDC?.close();
      this.pc?.close();
    } catch {
      // ignore
    }
    this.ctlDC = null;
    this.mouseDC = null;
    this.pc = null;
    this.remoteDescSet = false;
    this.pendingRemoteCandidates = [];
  }

  private async startNewWebRtcSession(allowRelay: boolean): Promise<void> {
    if (this.stopped) return;
    this.teardownPeerConnection();
    this.allowRelayThisSession = allowRelay;

    this.sessionId = toBase64Url(nacl.randomBytes(16));
    this.tStart = performance.now();
    this.tWelcome = 0;
    this.tIceConn = 0;
    this.tDtlsConn = 0;
    this.tDcOpen = 0;

    this.state.sessionId = this.sessionId;
    this.state.iceState = 'new';
    this.state.dtlsState = 'new';
    this.state.ctlState = 'connecting';
    this.state.mouseState = 'connecting';
    this.state.candidatePair = null;
    this.state.localCandidates = [];
    this.state.remoteCandidates = [];
    this.state.candidatePairs = [];
    this.state.timings = { signalingMs: null, iceMs: null, dtlsMs: null, dcMs: null, totalMs: null };
    this.emitState();

    // A1: If trying direct P2P only, enforce an 8-second timeout instead of waiting ~30s for ICE failed
    if (!allowRelay) {
      const attemptSid = this.sessionId;
      this.directTimeoutTimer = setTimeout(() => {
        if (this.stopped || this.sessionId !== attemptSid) return;
        if (this.ctlDC?.readyState === 'open') return;
        void this.pollStats().finally(() => {
          this.handleDirectConnectTimeout();
        });
      }, DIRECT_CONNECT_TIMEOUT_MS);
    }

    const forceRelay = Boolean(this.opts.forceRelay) && allowRelay;
    this.log(
      `Bắt đầu phiên ${this.sessionId.slice(0, 8)}... (allowRelay=${allowRelay}, forceRelay=${forceRelay}, video=${Boolean(this.opts.wantVideo)})`,
    );
    await this.sendSignal({
      type: 'hello',
      sessionId: this.sessionId,
      caps: {
        video: this.opts.wantVideo ? ['h264'] : [],
        allowRelay,
        forceRelay,
      },
    });
  }

  private handleDirectConnectTimeout(): void {
    const policy = this.opts.relayPolicy ?? getSavedRelayPolicy();
    this.log(`Không kết nối trực tiếp được sau ${DIRECT_CONNECT_TIMEOUT_MS / 1000} giây (chính sách trung gian: ${policy}).`);
    this.teardownPeerConnection();

    if (policy === 'never') {
      this.state.cancelledDirect = true;
      this.emitState();
      return;
    }
    if (policy === 'always') {
      void this.startNewWebRtcSession(true);
      return;
    }
    // policy === 'ask': show modal prompt
    this.state.relayPrompt = {
      hostName: this.opts.host.name,
      usage: this.state.turnUsage,
    };
    this.emitState();
  }

  private handleSignalDelivery(d: Delivery): void {
    if (d.envelope.to !== this.opts.identity.signPubB64) return;
    let msg: Record<string, unknown>;
    try {
      const { plaintext } = this.verifier.open(d.envelope);
      msg = JSON.parse(bytesToUtf8(plaintext)) as Record<string, unknown>;
    } catch (e) {
      this.log(`Bỏ qua gói signaling lỗi: ${e instanceof Error ? e.message : String(e)}`);
      return;
    }

    const sid = String(msg.sessionId ?? '');
    if (sid && sid !== this.sessionId) return;

    switch (msg.type) {
      case 'welcome':
        void this.handleWelcome(
          (msg.iceServers as RTCIceServer[]) ?? [],
          (msg.turnUsage as TurnUsageSnapshot) ?? null,
        );
        break;
      case 'answer':
        void this.handleAnswer(String(msg.sdp ?? ''));
        break;
      case 'ice':
        void this.handleRemoteIce(msg.candidate as RTCIceCandidateInit);
        break;
      case 'bye':
        this.log('Host đóng phiên (bye).');
        this.teardownPeerConnection();
        break;
    }
  }

  private async handleWelcome(
    iceServers: RTCIceServer[],
    turnUsage: TurnUsageSnapshot | null,
  ): Promise<void> {
    this.tWelcome = performance.now();
    this.state.timings.signalingMs = Math.round(this.tWelcome - this.tStart);
    this.state.turnUsage = turnUsage;
    this.emitState();

    const turnCount = iceServers.filter((s) => {
      const list = Array.isArray(s.urls) ? s.urls : [s.urls];
      return list.some((u) => u.startsWith('turn:') || u.startsWith('turns:'));
    }).length;
    this.log(
      `Nhận welcome (${this.state.timings.signalingMs} ms): ${iceServers.length} iceServers (${turnCount} TURN).`,
    );

    const forceRelay = Boolean(this.opts.forceRelay) && this.allowRelayThisSession;
    const pc = new RTCPeerConnection({
      iceServers,
      iceTransportPolicy: forceRelay ? 'relay' : 'all',
    });
    this.pc = pc;
    this.remoteDescSet = false;
    this.pendingRemoteCandidates = [];

    if (this.opts.wantVideo) {
      pc.addTransceiver('video', { direction: 'recvonly' });
      pc.ontrack = (ev) => {
        this.videoReceiver = ev.receiver;
        const applyLowJitter = () => {
          const receiver = ev.receiver as unknown as Record<string, unknown>;
          let jbtSupported = false;
          try {
            if ('jitterBufferTarget' in receiver) {
              receiver.jitterBufferTarget = 0;
              jbtSupported = true;
            } else if ('playoutDelayHint' in receiver) {
              receiver.playoutDelayHint = 0;
              jbtSupported = true;
            }
          } catch {
            jbtSupported = false;
          }
          this.state.jitterBufferTargetSupported = jbtSupported;
          this.emitState();
        };
        applyLowJitter();
        ev.track.onunmute = () => applyLowJitter();
        setTimeout(() => applyLowJitter(), 1000);
        const stream = ev.streams?.[0] ?? new MediaStream([ev.track]);
        this.log('Đã nhận video track từ Host.');
        this.opts.onVideoStream?.(stream);
      };
    }

    pc.onicecandidate = (ev) => {
      if (ev.candidate && !this.stopped) {
        void this.sendSignal({
          type: 'ice',
          sessionId: this.sessionId,
          candidate: ev.candidate.toJSON(),
        });
      }
    };

    pc.oniceconnectionstatechange = () => {
      const st = pc.iceConnectionState;
      this.state.iceState = st;
      this.log(`ICE state -> ${st}`);

      if (st === 'connected' || st === 'completed') {
        this.clearDirectTimer();
        if (this.disconnectTimer) {
          clearTimeout(this.disconnectTimer);
          this.disconnectTimer = null;
        }
        if (this.videoReceiver) {
          try {
            const r = this.videoReceiver as unknown as Record<string, unknown>;
            if ('jitterBufferTarget' in r) r.jitterBufferTarget = 0;
            else if ('playoutDelayHint' in r) r.playoutDelayHint = 0;
          } catch {
            // ignore
          }
        }
        if (!this.tIceConn) {
          this.tIceConn = performance.now();
          this.state.timings.iceMs = Math.round(this.tIceConn - this.tStart);
        }
        void this.pollStats();
      } else if (st === 'disconnected') {
        if (!this.disconnectTimer) {
          this.disconnectTimer = setTimeout(() => {
            this.disconnectTimer = null;
            if (this.pc === pc && pc.iceConnectionState === 'disconnected') {
              this.log('ICE disconnected > 3 giây -> tự động ICE restart...');
              void this.triggerIceRestart();
            }
          }, 3000);
        }
      } else if (st === 'failed') {
        if (this.disconnectTimer) {
          clearTimeout(this.disconnectTimer);
          this.disconnectTimer = null;
        }
        if (!this.allowRelayThisSession) {
          this.clearDirectTimer();
          void this.pollStats().finally(() => this.handleDirectConnectTimeout());
          return;
        }
        this.log('ICE failed -> tự tạo lại phiên mới...');
        setTimeout(() => {
          if (!this.stopped && this.pc === pc) {
            void this.startNewWebRtcSession(this.allowRelayThisSession);
          }
        }, 1000);
      }
      this.emitState();
    };

    pc.onconnectionstatechange = () => {
      const st = pc.connectionState;
      this.state.dtlsState = st;
      if (st === 'connected' && !this.tDtlsConn) {
        this.tDtlsConn = performance.now();
        this.state.timings.dtlsMs = Math.round(this.tDtlsConn - this.tStart);
      }
      this.emitState();
    };

    const ctl = pc.createDataChannel('ctl', { ordered: true });
    ctl.binaryType = 'arraybuffer';
    ctl.bufferedAmountLowThreshold = 1024 * 1024;
    this.ctlDC = ctl;

    const mouse = pc.createDataChannel('mouse', { ordered: false, maxRetransmits: 0 });
    mouse.binaryType = 'arraybuffer';
    this.mouseDC = mouse;

    ctl.onopen = () => {
      this.clearDirectTimer();
      this.state.ctlState = 'open';
      if (!this.tDcOpen) {
        this.tDcOpen = performance.now();
        this.state.timings.dcMs = Math.round(this.tDcOpen - this.tStart);
        this.state.timings.totalMs = this.state.timings.dcMs;
      }
      this.log(`DataChannel ctl OPEN (tổng thời gian thiết lập: ${this.state.timings.totalMs} ms)`);
      this.emitState();
      this.startPingAndStats();
    };
    ctl.onclose = () => {
      this.state.ctlState = 'closed';
      this.emitState();
    };
    ctl.onmessage = (ev) => this.handleCtlMessage(ev.data);

    mouse.onopen = () => {
      this.state.mouseState = 'open';
      this.emitState();
    };
    mouse.onclose = () => {
      this.state.mouseState = 'closed';
      this.emitState();
    };

    const offer = await pc.createOffer();
    await pc.setLocalDescription(offer);
    await this.sendSignal({
      type: 'offer',
      sessionId: this.sessionId,
      sdp: offer.sdp,
    });
    this.log('Đã gửi SDP offer.');
  }

  private async triggerIceRestart(): Promise<void> {
    if (!this.pc || this.stopped) return;
    try {
      const offer = await this.pc.createOffer({ iceRestart: true });
      await this.pc.setLocalDescription(offer);
      await this.sendSignal({
        type: 'offer',
        sessionId: this.sessionId,
        sdp: offer.sdp,
      });
      this.log('Đã gửi ICE restart offer.');
    } catch (e) {
      this.log(`ICE restart lỗi: ${e instanceof Error ? e.message : String(e)} -> tạo phiên mới`);
      void this.startNewWebRtcSession(this.allowRelayThisSession);
    }
  }

  private async handleAnswer(sdp: string): Promise<void> {
    if (!this.pc) return;
    if (!sdp.toLowerCase().includes('a=fingerprint:sha-256 ')) {
      this.log('CẢNH BÁO BẢO MẬT: SDP answer thiếu DTLS sha-256 fingerprint! Huỷ kết nối.');
      this.stop();
      return;
    }
    try {
      await this.pc.setRemoteDescription({ type: 'answer', sdp });
      this.remoteDescSet = true;
      for (const c of this.pendingRemoteCandidates) {
        await this.pc.addIceCandidate(c);
      }
      this.pendingRemoteCandidates = [];
      this.log('Đã áp dụng SDP answer (DTLS fingerprint xác thực qua envelope).');
    } catch (e) {
      this.log(`Áp dụng answer lỗi: ${e instanceof Error ? e.message : String(e)}`);
    }
  }

  private async handleRemoteIce(cand: RTCIceCandidateInit): Promise<void> {
    if (!this.pc || !cand) return;
    if (!this.remoteDescSet) {
      this.pendingRemoteCandidates.push(cand);
      return;
    }
    try {
      await this.pc.addIceCandidate(cand);
    } catch {
      // ignore stale candidate
    }
  }

  private startPingAndStats(): void {
    if (this.pingTimer) clearInterval(this.pingTimer);
    if (this.statsTimer) clearInterval(this.statsTimer);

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

    this.statsTimer = setInterval(() => {
      void this.pollStats();
    }, 1000);
    void this.pollStats();
  }

  private async pollStats(): Promise<void> {
    if (!this.pc) return;
    try {
      const diag = await collectIceDiagnostics(this.pc, this.state.videoStats);
      this.state.localCandidates = diag.localCandidates;
      this.state.remoteCandidates = diag.remoteCandidates;
      this.state.candidatePairs = diag.candidatePairs;
      if (diag.activePair) {
        this.state.candidatePair = diag.activePair;
        this.state.isRelay = diag.activePair.isRelay || this.state.hostReportedRelay === true;
      }
      if (diag.video) {
        this.state.videoStats = diag.video;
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
        const id = Number(msg.id);
        const sent = this.pingSentAt.get(id);
        if (sent !== undefined) {
          this.pingSentAt.delete(id);
          this.state.dcRttMs = Math.round(performance.now() - sent);
          this.emitState();
        }
        break;
      }
      case 'net': {
        const isRel = Boolean(msg.isRelay);
        this.state.hostReportedRelay = isRel;
        this.state.isRelay = isRel || Boolean(this.state.candidatePair?.isRelay);
        if (msg.usage) {
          this.state.turnUsage = msg.usage as TurnUsageSnapshot;
        }
        this.emitState();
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
          width: Number(msg.width ?? 0),
          height: Number(msg.height ?? 0),
        };
        this.emitState();
        break;
      }
      case 'notice': {
        if (msg.msg) this.onNotice?.(String(msg.msg));
        break;
      }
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
    bytesEachWay = 20 * 1024 * 1024,
    onProgress?: (phase: 'upload' | 'download', pct: number) => void,
  ): Promise<SpeedTestResult> {
    const dc = this.ctlDC;
    if (!dc || dc.readyState !== 'open') {
      throw new Error('DataChannel ctl chưa mở.');
    }

    const testId = `bw-${Date.now()}`;
    const chunkSize = 64 * 1024;
    const highWater = 4 * 1024 * 1024;
    const chunk = new Uint8Array(chunkSize);
    for (let i = 0; i < chunk.length; i++) chunk[i] = i & 0xff;

    this.log(`Bắt đầu đo tốc độ Upload (${Math.round(bytesEachWay / 1048576)} MB)...`);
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
    this.log(`Upload xong: ${uploadMbps.toFixed(2)} Mbps (${uploadMs} ms)`);

    this.log(`Bắt đầu đo tốc độ Download (${Math.round(bytesEachWay / 1048576)} MB)...`);
    this.bwDownReceived = 0;
    this.bwDownStart = performance.now();
    const downProgressTimer = setInterval(() => {
      if (onProgress) {
        onProgress('download', Math.min(99, Math.round((this.bwDownReceived / bytesEachWay) * 100)));
      }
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
    this.log(`Download xong: ${downloadMbps.toFixed(2)} Mbps (${downloadMs} ms)`);

    return { uploadMbps, downloadMbps, bytesEachWay, uploadMs, downloadMs };
  }

  sendQuality(preset: 'auto' | 'smooth' | 'sharp' | 'saver'): void {
    if (this.ctlDC?.readyState === 'open') {
      try {
        this.ctlDC.send(JSON.stringify({ t: 'quality', preset }));
      } catch {
        // ignore
      }
    }
  }
}
