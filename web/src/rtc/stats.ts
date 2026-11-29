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

function ipVersion(addr: string | undefined): string {
  if (!addr) return '?';
  if (addr.includes(':')) return 'IPv6';
  if (addr.endsWith('.local')) return 'mDNS';
  return 'IPv4';
}

export async function collectCandidatePairStats(
  pc: RTCPeerConnection,
): Promise<CandidatePairStats | null> {
  const report = await pc.getStats();
  let selectedPairId: string | undefined;

  report.forEach((stat) => {
    if (stat.type === 'transport' && stat.selectedCandidatePairId) {
      selectedPairId = stat.selectedCandidatePairId as string;
    }
  });

  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  let activePair: any = selectedPairId ? report.get(selectedPairId) : undefined;
  if (!activePair) {
    report.forEach((stat) => {
      if (
        stat.type === 'candidate-pair' &&
        (stat.selected || (stat.nominated && stat.state === 'succeeded'))
      ) {
        activePair = stat;
      }
    });
  }
  if (!activePair) return null;

  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const local: any = report.get(activePair.localCandidateId);
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const remote: any = report.get(activePair.remoteCandidateId);

  const localType = String(local?.candidateType ?? '?');
  const remoteType = String(remote?.candidateType ?? '?');
  const localAddr = String(local?.address ?? local?.ip ?? '?');
  const remoteAddr = String(remote?.address ?? remote?.ip ?? '?');
  const relayProto = local?.relayProtocol ? String(local.relayProtocol).toUpperCase() : undefined;

  return {
    localType,
    remoteType,
    localAddress: localAddr,
    localPort: Number(local?.port ?? 0),
    localProtocol: String(local?.protocol ?? '?').toUpperCase(),
    localIPVersion: ipVersion(localAddr),
    remoteAddress: remoteAddr,
    remotePort: Number(remote?.port ?? 0),
    remoteProtocol: String(remote?.protocol ?? '?').toUpperCase(),
    remoteIPVersion: ipVersion(remoteAddr),
    relayProtocol: relayProto,
    isRelay: localType === 'relay' || remoteType === 'relay',
    rttMs:
      typeof activePair.currentRoundTripTime === 'number'
        ? Math.round(activePair.currentRoundTripTime * 1000)
        : null,
    bytesSent: Number(activePair.bytesSent ?? 0),
    bytesReceived: Number(activePair.bytesReceived ?? 0),
  };
}
