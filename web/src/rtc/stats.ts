export interface CandidateInfo {
  id: string;
  side: 'local' | 'remote';
  candidateType: string;
  protocol: string;
  address: string;
  port: number;
  ipVersion: string;
  relayProtocol?: string;
}

export interface CandidatePairRow {
  id: string;
  state: string;
  nominated: boolean;
  selected: boolean;
  localLabel: string;
  remoteLabel: string;
  requestsSent: number;
  responsesReceived: number;
  rttMs: number | null;
}

export interface CandidatePairStats {
  localType: string;
  remoteType: string;
  localAddress: string;
  localPort: number;
  localProtocol: string;
  localIPVersion: string;
  remoteAddress: string;
  remotePort: number;
  remoteProtocol: string;
  remoteIPVersion: string;
  relayProtocol?: string;
  isRelay: boolean;
  rttMs: number | null;
  bytesSent: number;
  bytesReceived: number;
}

export interface VideoInboundStats {
  fps: number;
  bitrateKbps: number;
  width: number;
  height: number;
  framesDecoded: number;
  framesDropped: number;
  avgDecodeMs: number | null;
  jitterBufferMs: number | null;
  jitterBufferDelayTotal: number;
  jitterBufferEmittedTotal: number;
  bytesReceived: number;
  timestampMs: number;
}

export interface IceDiagnostics {
  activePair: CandidatePairStats | null;
  localCandidates: CandidateInfo[];
  remoteCandidates: CandidateInfo[];
  candidatePairs: CandidatePairRow[];
  video: VideoInboundStats | null;
}

const HIDDEN_IP_LABEL = 'ẩn bởi trình duyệt';

function cleanAddress(raw: unknown): string {
  const s = typeof raw === 'string' ? raw.trim() : '';
  if (!s || s === '?') return HIDDEN_IP_LABEL;
  return s;
}

function ipVersion(addr: string): string {
  if (!addr || addr === HIDDEN_IP_LABEL) return HIDDEN_IP_LABEL;
  if (addr.includes(':')) return 'IPv6';
  if (addr.endsWith('.local')) return 'mDNS';
  return 'IPv4';
}

export async function collectIceDiagnostics(
  pc: RTCPeerConnection,
  prevVideo?: VideoInboundStats | null,
): Promise<IceDiagnostics> {
  const report = await pc.getStats();
  let selectedPairId: string | undefined;

  const localMap = new Map<string, CandidateInfo>();
  const remoteMap = new Map<string, CandidateInfo>();
  const candidatePairs: CandidatePairRow[] = [];
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  let activePairRaw: any = null;
  let video: VideoInboundStats | null = null;

  report.forEach((stat) => {
    if (stat.type === 'transport' && stat.selectedCandidatePairId) {
      selectedPairId = stat.selectedCandidatePairId as string;
    } else if (stat.type === 'local-candidate' || stat.type === 'remote-candidate') {
      const addr = cleanAddress(stat.address ?? stat.ip);
      const info: CandidateInfo = {
        id: stat.id,
        side: stat.type === 'local-candidate' ? 'local' : 'remote',
        candidateType: String(stat.candidateType ?? 'unknown'),
        protocol: String(stat.protocol ?? 'udp').toUpperCase(),
        address: addr,
        port: Number(stat.port ?? 0),
        ipVersion: ipVersion(addr),
        relayProtocol: stat.relayProtocol ? String(stat.relayProtocol).toUpperCase() : undefined,
      };
      if (info.side === 'local') localMap.set(stat.id, info);
      else remoteMap.set(stat.id, info);
    } else if (stat.type === 'inbound-rtp' && stat.kind === 'video') {
      const bytes = Number(stat.bytesReceived ?? 0);
      const ts = Number(stat.timestamp ?? Date.now());
      const framesDecoded = Number(stat.framesDecoded ?? 0);
      const totalDecodeTime = Number(stat.totalDecodeTime ?? 0);
      const jbDelay = Number(stat.jitterBufferDelay ?? 0);
      const jbEmitted = Number(stat.jitterBufferEmittedCount ?? 0);
      let bitrateKbps = 0;
      if (prevVideo && ts > prevVideo.timestampMs && bytes >= prevVideo.bytesReceived) {
        const dtSec = (ts - prevVideo.timestampMs) / 1000;
        bitrateKbps = Math.round(((bytes - prevVideo.bytesReceived) * 8) / (dtSec * 1000));
      }
      let jitterBufferMs: number | null = null;
      if (prevVideo && jbEmitted > prevVideo.jitterBufferEmittedTotal) {
        const dDelay = jbDelay - prevVideo.jitterBufferDelayTotal;
        const dCount = jbEmitted - prevVideo.jitterBufferEmittedTotal;
        jitterBufferMs = Number(((dDelay / dCount) * 1000).toFixed(1));
      } else if (!prevVideo && jbEmitted > 0) {
        jitterBufferMs = Number(((jbDelay / jbEmitted) * 1000).toFixed(1));
      } else if (prevVideo) {
        jitterBufferMs = prevVideo.jitterBufferMs;
      }
      video = {
        fps: Number(stat.framesPerSecond ?? 0),
        bitrateKbps,
        width: Number(stat.frameWidth ?? 0),
        height: Number(stat.frameHeight ?? 0),
        framesDecoded,
        framesDropped: Number(stat.framesDropped ?? 0),
        avgDecodeMs: framesDecoded > 0 ? Number(((totalDecodeTime / framesDecoded) * 1000).toFixed(1)) : null,
        jitterBufferMs,
        jitterBufferDelayTotal: jbDelay,
        jitterBufferEmittedTotal: jbEmitted,
        bytesReceived: bytes,
        timestampMs: ts,
      };
    }
  });

  report.forEach((stat) => {
    if (stat.type !== 'candidate-pair') return;
    const isSel = stat.id === selectedPairId || Boolean(stat.selected);
    if (isSel || (!activePairRaw && stat.nominated && stat.state === 'succeeded')) {
      activePairRaw = stat;
    }
    const loc = localMap.get(stat.localCandidateId);
    const rem = remoteMap.get(stat.remoteCandidateId);
    candidatePairs.push({
      id: stat.id,
      state: String(stat.state ?? '?'),
      nominated: Boolean(stat.nominated),
      selected: isSel,
      localLabel: loc ? `${loc.candidateType} ${loc.address}:${loc.port}` : String(stat.localCandidateId),
      remoteLabel: rem ? `${rem.candidateType} ${rem.address}:${rem.port}` : String(stat.remoteCandidateId),
      requestsSent: Number(stat.requestsSent ?? 0),
      responsesReceived: Number(stat.responsesReceived ?? 0),
      rttMs: typeof stat.currentRoundTripTime === 'number' ? Math.round(stat.currentRoundTripTime * 1000) : null,
    });
  });

  let activePair: CandidatePairStats | null = null;
  if (activePairRaw) {
    const loc = localMap.get(activePairRaw.localCandidateId);
    const rem = remoteMap.get(activePairRaw.remoteCandidateId);
    const localType = loc?.candidateType ?? 'unknown';
    const remoteType = rem?.candidateType ?? 'unknown';
    activePair = {
      localType,
      remoteType,
      localAddress: loc?.address ?? HIDDEN_IP_LABEL,
      localPort: loc?.port ?? 0,
      localProtocol: loc?.protocol ?? 'UDP',
      localIPVersion: loc?.ipVersion ?? HIDDEN_IP_LABEL,
      remoteAddress: rem?.address ?? HIDDEN_IP_LABEL,
      remotePort: rem?.port ?? 0,
      remoteProtocol: rem?.protocol ?? 'UDP',
      remoteIPVersion: rem?.ipVersion ?? HIDDEN_IP_LABEL,
      relayProtocol: loc?.relayProtocol,
      isRelay: localType === 'relay' || remoteType === 'relay',
      rttMs:
        typeof activePairRaw.currentRoundTripTime === 'number'
          ? Math.round(activePairRaw.currentRoundTripTime * 1000)
          : null,
      bytesSent: Number(activePairRaw.bytesSent ?? 0),
      bytesReceived: Number(activePairRaw.bytesReceived ?? 0),
    };
  }

  return {
    activePair,
    localCandidates: Array.from(localMap.values()),
    remoteCandidates: Array.from(remoteMap.values()),
    candidatePairs,
    video,
  };
}
