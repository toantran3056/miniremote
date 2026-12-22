import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  analyzeLnaBlock,
  buildLnaDeniedHint,
  buildLnaErrorMessage,
  classifyCandidateAddressSpace,
  formatLnaDiagLines,
  getEffectiveLnaPromptStatus,
  ipv6Prefix64,
  isChromiumBrowser,
  LNA_PROMPT_TEXT_VI,
  parseSdpCandidateInfo,
  queryLnaPermissions,
  sanitizeLnaProbeUrls,
  triggerLnaProbeFetch,
  watchLnaPermission,
} from './lna';
import type { CandidateInfo, CandidatePairRow } from './stats';

describe('lna address classification', () => {
  it('classifies IPv4, IPv6, CGNAT, ULA, v4-mapped, and mDNS addresses accurately', () => {
    expect(classifyCandidateAddressSpace('127.0.0.1')).toBe('loopback');
    expect(classifyCandidateAddressSpace('::1')).toBe('loopback');
    expect(classifyCandidateAddressSpace('10.0.0.5')).toBe('local');
    expect(classifyCandidateAddressSpace('172.16.5.4')).toBe('local');
    expect(classifyCandidateAddressSpace('172.31.255.254')).toBe('local');
    expect(classifyCandidateAddressSpace('172.32.0.1')).toBe('public');
    expect(classifyCandidateAddressSpace('192.168.1.20')).toBe('local');
    expect(classifyCandidateAddressSpace('169.254.10.2')).toBe('local');
    expect(classifyCandidateAddressSpace('100.64.0.10')).toBe('local');
    expect(classifyCandidateAddressSpace('100.127.255.255')).toBe('local');
    expect(classifyCandidateAddressSpace('100.128.0.1')).toBe('public');
    expect(classifyCandidateAddressSpace('198.51.100.20')).toBe('public');
    expect(classifyCandidateAddressSpace('fe80::1')).toBe('local');
    expect(classifyCandidateAddressSpace('fd00::20')).toBe('local');
    expect(classifyCandidateAddressSpace('fc00::5')).toBe('local');
    expect(classifyCandidateAddressSpace('2001:db8:1::20')).toBe('public');
    expect(classifyCandidateAddressSpace('::ffff:192.168.1.20')).toBe('local');
    expect(classifyCandidateAddressSpace('::ffff:127.0.0.1')).toBe('loopback');
    expect(classifyCandidateAddressSpace('::ffff:198.51.100.20')).toBe('public');
    expect(classifyCandidateAddressSpace('abc-123.local')).toBe('mdns');
    expect(classifyCandidateAddressSpace('ẩn bởi trình duyệt')).toBe('unknown');
  });

  it('extracts normalized /64 prefix for global and ULA IPv6 only', () => {
    expect(ipv6Prefix64('2001:db8:1::20')).toBe('2001:0db8:0001:0000');
    expect(ipv6Prefix64('2001:0db8:0001:0000:abcd:1:2:3')).toBe('2001:0db8:0001:0000');
    expect(ipv6Prefix64('fe80::1')).toBeNull();
    expect(ipv6Prefix64('::1')).toBeNull();
    expect(ipv6Prefix64('::ffff:192.168.1.20')).toBeNull();
    expect(ipv6Prefix64('192.168.1.20')).toBeNull();
  });

  it('parses SDP candidate lines with and without a= / candidate: prefix', () => {
    const c1 = parseSdpCandidateInfo('a=candidate:1001 1 udp 2130706431 192.168.1.20 51250 typ host generation 0');
    expect(c1).toEqual({
      candidateType: 'host',
      protocol: 'UDP',
      address: '192.168.1.20',
      port: 51250,
      ipVersion: 'IPv4',
      component: 1,
      addressSpace: 'local',
    });
    const c2 = parseSdpCandidateInfo('candidate:1002 2 udp 2130706431 [fd00::20] 51251 typ host');
    expect(c2?.component).toBe(2);
    expect(c2?.address).toBe('fd00::20');
    expect(c2?.addressSpace).toBe('local');
  });
});

describe('queryLnaPermissions', () => {
  const origNav = globalThis.navigator;

  afterEach(() => {
    vi.stubGlobal('navigator', origNav);
  });

  it('falls back to legacy local-network-access when local-network throws', async () => {
    const query = vi.fn(async ({ name }: { name: string }) => {
      if (name === 'local-network') throw new TypeError('unknown');
      if (name === 'loopback-network') return { state: 'prompt' };
      return { state: 'granted' };
    });
    vi.stubGlobal('navigator', { permissions: { query } });

    const perms = await queryLnaPermissions();
    expect(perms).toEqual({
      localNetwork: 'granted',
      loopbackNetwork: 'prompt',
      legacyLna: 'granted',
    });
  });

  it('returns unsupported when permissions API is missing', async () => {
    vi.stubGlobal('navigator', {});
    expect(await queryLnaPermissions()).toEqual({
      localNetwork: 'unsupported',
      loopbackNetwork: 'unsupported',
      legacyLna: 'unsupported',
    });
  });
});

describe('analyzeLnaBlock', () => {
  const makeRemote = (type: string, address: string, port: number): CandidateInfo => ({
    id: `${type}-${address}-${port}`,
    side: 'remote',
    candidateType: type,
    protocol: 'UDP',
    address,
    port,
    ipVersion: address.includes(':') ? 'IPv6' : 'IPv4',
  });

  const makePair = (remoteLabel: string, resp = 0): CandidatePairRow => ({
    id: remoteLabel,
    state: resp > 0 ? 'succeeded' : 'in-progress',
    nominated: resp > 0,
    selected: resp > 0,
    localLabel: 'host hidden:55000',
    remoteLabel,
    requestsSent: 20,
    responsesReceived: resp,
    rttMs: resp > 0 ? 5 : null,
  });

  it('detects dropped private host candidates when permission is prompt', () => {
    const received = [
      parseSdpCandidateInfo('candidate:1 1 udp 100 192.168.1.20 51250 typ host')!,
      parseSdpCandidateInfo('candidate:2 1 udp 100 fd00::20 51250 typ host')!,
      parseSdpCandidateInfo('candidate:3 1 udp 90 198.51.100.20 54321 typ srflx raddr 192.168.1.20 rport 54321')!,
    ];
    const diag = analyzeLnaBlock({
      receivedRemoteCandidates: received,
      statsRemoteCandidates: [makeRemote('srflx', '198.51.100.20', 54321)],
      statsLocalCandidates: [],
      candidatePairs: [makePair('srflx 198.51.100.20:54321', 0)],
      permissions: { localNetwork: 'prompt', loopbackNetwork: 'prompt', legacyLna: 'prompt' },
      connectPhase: 'connecting',
      elapsedSinceAnswerMs: 2000,
    });
    expect(diag.likelyBlockedByLna).toBe(true);
    expect(diag.reason).toBe('lna_dropped_local');
    expect(diag.droppedLocalCandidates).toHaveLength(2);
    const diagText = formatLnaDiagLines(diag, diag.permissions).join('\n');
    expect(diagText).toContain('Likely LNA Block: yes');
    expect(diagText).toContain('Dropped Remote Candidates = 2:');
    expect(diagText).not.toMatch(/Remote Candidates \(\d+\):/);
  });

  it('does not false-positive when connected or when a host pair exists', () => {
    const received = [
      parseSdpCandidateInfo('candidate:1 1 udp 100 192.168.1.20 51250 typ host')!,
      parseSdpCandidateInfo('candidate:2 1 udp 90 198.51.100.20 54321 typ srflx')!,
    ];
    const connectedDiag = analyzeLnaBlock({
      receivedRemoteCandidates: received,
      statsRemoteCandidates: [makeRemote('srflx', '198.51.100.20', 54321)],
      statsLocalCandidates: [],
      candidatePairs: [makePair('srflx 198.51.100.20:54321', 3)],
      permissions: { localNetwork: 'prompt', loopbackNetwork: 'prompt', legacyLna: 'prompt' },
      connectPhase: 'connected',
      elapsedSinceAnswerMs: 5000,
    });
    expect(connectedDiag.likelyBlockedByLna).toBe(false);

    const hostPairDiag = analyzeLnaBlock({
      receivedRemoteCandidates: received,
      statsRemoteCandidates: [makeRemote('host', '192.168.1.20', 51250)],
      statsLocalCandidates: [],
      candidatePairs: [makePair('host 192.168.1.20:51250', 0)],
      permissions: { localNetwork: 'prompt', loopbackNetwork: 'prompt', legacyLna: 'prompt' },
      connectPhase: 'connecting',
      elapsedSinceAnswerMs: 2000,
    });
    expect(hostPairDiag.likelyBlockedByLna).toBe(false);
  });

  it('flags same-network dropped public/IPv6 host candidates even when permission reports granted', () => {
    const received = [
      parseSdpCandidateInfo('candidate:1 1 udp 100 2001:db8:1::20 51250 typ host')!,
      parseSdpCandidateInfo('candidate:2 1 udp 90 2001:db8:1::20 54321 typ srflx')!,
    ];
    const diag = analyzeLnaBlock({
      receivedRemoteCandidates: received,
      statsRemoteCandidates: [makeRemote('srflx', '2001:db8:1::20', 54321)],
      statsLocalCandidates: [],
      localGatheredCandidates: [parseSdpCandidateInfo('candidate:9 1 udp 100 2001:db8:1::99 55000 typ host')!],
      candidatePairs: [makePair('srflx 2001:db8:1::20:54321', 0)],
      permissions: { localNetwork: 'granted', loopbackNetwork: 'granted', legacyLna: 'granted' },
      connectPhase: 'connecting',
      elapsedSinceAnswerMs: 2500,
    });
    expect(diag.sameNetworkDetected).toBe(true);
    expect(diag.droppedPublicHostCandidates).toHaveLength(1);
    expect(diag.likelyBlockedByLna).toBe(true);
    expect(diag.reason).toBe('dropped_host_same_network');

    const msg = buildLnaErrorMessage('Laptop-Test', diag);
    expect(msg).toContain('cùng mạng Wi-Fi/LAN');
    expect(msg).toContain('Thiết bị ở gần');
    expect(msg).toContain('Firefox');
  });

  it('ignores srflx deduplicated against an existing host candidate on the same address:port', () => {
    const received = [
      parseSdpCandidateInfo('candidate:1 1 udp 100 198.51.100.20 51250 typ host')!,
      parseSdpCandidateInfo('candidate:2 1 udp 90 198.51.100.20 51250 typ srflx')!,
    ];
    const diag = analyzeLnaBlock({
      receivedRemoteCandidates: received,
      statsRemoteCandidates: [makeRemote('host', '198.51.100.20', 51250)],
      statsLocalCandidates: [],
      candidatePairs: [makePair('host 198.51.100.20:51250', 0)],
      permissions: { localNetwork: 'prompt', loopbackNetwork: 'prompt', legacyLna: 'prompt' },
      connectPhase: 'connecting',
      elapsedSinceAnswerMs: 2500,
    });
    expect(diag.droppedCandidates).toHaveLength(0);
    expect(diag.likelyBlockedByLna).toBe(false);
  });

  it('waits until minWaitMs after answer before declaring LNA block', () => {
    const received = [parseSdpCandidateInfo('candidate:1 1 udp 100 192.168.1.20 51250 typ host')!];
    const diag = analyzeLnaBlock({
      receivedRemoteCandidates: received,
      statsRemoteCandidates: [makeRemote('srflx', '198.51.100.20', 54321)],
      statsLocalCandidates: [],
      candidatePairs: [makePair('srflx 198.51.100.20:54321', 0)],
      permissions: { localNetwork: 'prompt', loopbackNetwork: 'prompt', legacyLna: 'prompt' },
      connectPhase: 'connecting',
      elapsedSinceAnswerMs: 500,
    });
    expect(diag.likelyBlockedByLna).toBe(false);
  });
});

describe('LNA permission prompt helpers', () => {
  it('detects Chromium vs Firefox/iOS Safari accurately', () => {
    expect(isChromiumBrowser({ userAgent: 'Mozilla/5.0 (Linux; Android 14) Chrome/136.0.0.0 Mobile Safari/537.36' })).toBe(true);
    expect(isChromiumBrowser({ userAgent: 'Mozilla/5.0 (Windows NT 10.0) Edg/136.0.0.0' })).toBe(true);
    expect(
      isChromiumBrowser({
        userAgent: 'Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 HeadlessChrome/159.0.0.0 Safari/537.36',
        userAgentData: { brands: [{ brand: 'HeadlessChrome' }] },
      }),
    ).toBe(true);
    expect(isChromiumBrowser({ userAgent: 'Mozilla/5.0 (Android 14; Mobile; rv:138.0) Gecko/138.0 Firefox/138.0' })).toBe(false);
    expect(isChromiumBrowser({ userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_4 like Mac OS X) CriOS/136.0.0.0 Mobile/15E148 Safari/604.1' })).toBe(false);
    expect(isChromiumBrowser({ userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Version/18.4 Safari/605.1.15' })).toBe(false);
  });

  it('sanitizes Host probe URLs strictly and prefers local over loopback', () => {
    const raw = [
      'http://198.51.100.20:48766/lna-probe', // public IPv4 -> rejected
      'https://192.168.1.20:48766/lna-probe', // https -> rejected
      'http://192.168.1.20:48766/other', // wrong path -> rejected
      'http://user:pass@192.168.1.20:48766/lna-probe', // credentials -> rejected
      'http://192.168.1.20:48766/lna-probe?x=1', // query -> rejected
      'http://127.0.0.1:48766/lna-probe', // loopback -> rejected by default
      'http://192.168.1.20:48766/lna-probe',
      'http://10.0.0.5:48766/lna-probe',
      'http://192.168.1.20:48766/lna-probe', // duplicate
    ];
    expect(sanitizeLnaProbeUrls(raw)).toEqual([
      'http://192.168.1.20:48766/lna-probe',
      'http://10.0.0.5:48766/lna-probe',
    ]);
    expect(sanitizeLnaProbeUrls(raw, true)).toEqual([
      'http://192.168.1.20:48766/lna-probe',
      'http://10.0.0.5:48766/lna-probe',
      'http://127.0.0.1:48766/lna-probe',
    ]);
  });

  it('maps effective LNA status and calls first probe fetch synchronously with local targetAddressSpace', async () => {
    expect(getEffectiveLnaPromptStatus({ localNetwork: 'prompt', loopbackNetwork: 'unsupported', legacyLna: 'prompt' })).toBe('prompt');
    expect(getEffectiveLnaPromptStatus({ localNetwork: 'unsupported', loopbackNetwork: 'unsupported', legacyLna: 'granted' })).toBe('granted');
    expect(getEffectiveLnaPromptStatus({ localNetwork: 'unsupported', loopbackNetwork: 'unsupported', legacyLna: 'denied' })).toBe('denied');
    expect(getEffectiveLnaPromptStatus({ localNetwork: 'unsupported', loopbackNetwork: 'unsupported', legacyLna: 'unsupported' })).toBe('unsupported');
    expect(LNA_PROMPT_TEXT_VI).toContain('Bấm Cho phép');
    expect(buildLnaDeniedHint()).toContain('4G/5G');

    const calls: Array<{ url: string; init?: RequestInit & { targetAddressSpace?: string } }> = [];
    const mockFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), init: init as RequestInit & { targetAddressSpace?: string } });
      if (calls.length === 1) throw new TypeError('refused');
      return new Response(null, { status: 204 });
    });

    const p = triggerLnaProbeFetch(
      ['http://192.168.1.20:48766/lna-probe', 'http://10.0.0.5:48766/lna-probe'],
      mockFetch as unknown as typeof fetch,
    );
    // First call MUST already have been issued synchronously before awaiting!
    expect(calls).toHaveLength(1);
    expect(calls[0].init?.mode).toBe('no-cors');
    expect(calls[0].init?.targetAddressSpace).toBe('local');

    const res = await p;
    expect(res).toEqual({ attempted: 2, anyResolved: true, errors: ['refused'] });
    expect(calls[1].url).toBe('http://10.0.0.5:48766/lna-probe');
  });
});

describe('watchLnaPermission', () => {
  const perms = (st: 'prompt' | 'granted' | 'denied') => ({
    localNetwork: st,
    loopbackNetwork: st,
    legacyLna: st,
  });

  it('reports granted once the user accepts, without any probe fetch completing', async () => {
    vi.useFakeTimers();
    let st: 'prompt' | 'granted' = 'prompt';
    const seen: string[] = [];
    watchLnaPermission((d) => seen.push(d), { query: async () => perms(st), intervalMs: 500 });
    await vi.advanceTimersByTimeAsync(5_000);
    expect(seen).toEqual([]);
    st = 'granted';
    await vi.advanceTimersByTimeAsync(600);
    expect(seen).toEqual(['granted']);
    await vi.advanceTimersByTimeAsync(5_000);
    expect(seen).toEqual(['granted']);
    vi.useRealTimers();
  });

  it('reports denied, and stays silent after cancel', async () => {
    vi.useFakeTimers();
    const seen: string[] = [];
    watchLnaPermission((d) => seen.push(d), { query: async () => perms('denied') });
    await vi.advanceTimersByTimeAsync(10);
    expect(seen).toEqual(['denied']);
    let st: 'prompt' | 'granted' = 'prompt';
    const cancel = watchLnaPermission((d) => seen.push(d), { query: async () => perms(st) });
    await vi.advanceTimersByTimeAsync(600);
    cancel();
    st = 'granted';
    await vi.advanceTimersByTimeAsync(2_000);
    expect(seen).toEqual(['denied']);
    vi.useRealTimers();
  });
});
