import type { CandidateInfo, CandidatePairRow } from './stats';

export type AddressSpace = 'loopback' | 'local' | 'public' | 'mdns' | 'unknown';
export type LnaPermissionState = 'granted' | 'denied' | 'prompt' | 'unsupported';

export const DEFAULT_LNA_PROBE_PORT = 48766;
export const LNA_PROMPT_TEXT_VI =
  'Để điều khiển máy trong cùng wifi, trình duyệt cần quyền truy cập mạng cục bộ. Bấm Cho phép ở hộp hỏi tiếp theo.';

export interface LnaPromptState {
  status: 'prompt' | 'denied';
  probeUrls: string[];
}

export interface LnaRequestInit extends RequestInit {
  targetAddressSpace?: 'local' | 'loopback' | 'public';
}

export interface LnaPermissions {
  localNetwork: LnaPermissionState;
  loopbackNetwork: LnaPermissionState;
  legacyLna: LnaPermissionState;
}

export interface ParsedCandidate {
  candidateType: string;
  protocol: string;
  address: string;
  port: number;
  ipVersion: string;
  component: number;
  addressSpace: AddressSpace;
}

export type LnaBlockReason = 'lna_dropped_local' | 'dropped_host_same_network' | 'none';

export interface LnaDiagnosis {
  permissions: LnaPermissions;
  receivedRemoteCandidates: ParsedCandidate[];
  droppedCandidates: ParsedCandidate[];
  droppedLocalCandidates: ParsedCandidate[];
  droppedPublicHostCandidates: ParsedCandidate[];
  sameNetworkDetected: boolean;
  hasHostPair: boolean;
  hasSrflxPair: boolean;
  allSrflxUnanswered: boolean;
  likelyBlockedByLna: boolean;
  reason: LnaBlockReason;
}

export interface AnalyzeLnaInput {
  receivedRemoteCandidates: ParsedCandidate[];
  statsRemoteCandidates: CandidateInfo[];
  statsLocalCandidates: CandidateInfo[];
  localGatheredCandidates?: ParsedCandidate[];
  candidatePairs: CandidatePairRow[];
  permissions: LnaPermissions;
  connectPhase: 'finding' | 'connecting' | 'connected' | 'failed';
  elapsedSinceAnswerMs: number;
  minWaitMs?: number;
}

export const DEFAULT_LNA_PERMISSIONS: LnaPermissions = {
  localNetwork: 'unsupported',
  loopbackNetwork: 'unsupported',
  legacyLna: 'unsupported',
};

function stripBrackets(raw: string): string {
  const s = raw.trim().toLowerCase();
  if (s.startsWith('[') && s.endsWith(']')) {
    return s.slice(1, -1);
  }
  return s;
}

function parseIPv4Octets(addr: string): [number, number, number, number] | null {
  const parts = addr.split('.');
  if (parts.length !== 4) return null;
  const nums: number[] = [];
  for (const p of parts) {
    if (!/^\d{1,3}$/.test(p)) return null;
    const n = Number(p);
    if (n < 0 || n > 255) return null;
    nums.push(n);
  }
  return [nums[0], nums[1], nums[2], nums[3]];
}

function classifyIPv4(octets: [number, number, number, number]): AddressSpace {
  const [a, b, c, d] = octets;
  if (a === 0 && b === 0 && c === 0 && d === 0) return 'unknown';
  if (a === 127) return 'loopback';
  if (a === 10) return 'local';
  if (a === 172 && b >= 16 && b <= 31) return 'local';
  if (a === 192 && b === 168) return 'local';
  if (a === 169 && b === 254) return 'local';
  if (a === 100 && b >= 64 && b <= 127) return 'local';
  return 'public';
}

function expandIPv6(addr: string): number[] | null {
  const noZone = addr.split('%')[0];
  if (!noZone.includes(':')) return null;

  let working = noZone;
  // Convert trailing dotted IPv4 (e.g. ::ffff:192.168.1.20) into two 16-bit hex groups.
  const lastColon = working.lastIndexOf(':');
  const tail = working.slice(lastColon + 1);
  if (tail.includes('.')) {
    const octets = parseIPv4Octets(tail);
    if (!octets) return null;
    const hi = ((octets[0] << 8) | octets[1]).toString(16);
    const lo = ((octets[2] << 8) | octets[3]).toString(16);
    working = `${working.slice(0, lastColon + 1)}${hi}:${lo}`;
  }

  const dblIdx = working.split('::');
  if (dblIdx.length > 2) return null;

  const left = dblIdx[0] ? dblIdx[0].split(':') : [];
  const right = dblIdx.length === 2 && dblIdx[1] ? dblIdx[1].split(':') : [];
  const missing = 8 - (left.length + right.length);
  if (dblIdx.length === 1 && missing !== 0) return null;
  if (dblIdx.length === 2 && missing < 1) return null;

  const groups = [...left, ...Array<string>(dblIdx.length === 2 ? missing : 0).fill('0'), ...right];
  if (groups.length !== 8) return null;

  const out: number[] = [];
  for (const g of groups) {
    if (!/^[0-9a-f]{1,4}$/i.test(g)) return null;
    out.push(Number.parseInt(g, 16));
  }
  return out;
}

export function normalizeCandidateAddress(rawAddr: string): string {
  const cleaned = stripBrackets(rawAddr);
  if (!cleaned || cleaned === '?' || cleaned === 'ẩn bởi trình duyệt') return '';
  if (cleaned.endsWith('.local')) return cleaned;
  const v4 = parseIPv4Octets(cleaned);
  if (v4) return v4.join('.');
  const v6 = expandIPv6(cleaned);
  if (v6) {
    return v6.map((g) => g.toString(16).padStart(4, '0')).join(':');
  }
  return cleaned;
}

export function classifyCandidateAddressSpace(rawAddr: string): AddressSpace {
  const cleaned = stripBrackets(rawAddr);
  if (!cleaned || cleaned === '?' || cleaned === 'ẩn bởi trình duyệt') return 'unknown';
  if (cleaned.endsWith('.local')) return 'mdns';

  const v4 = parseIPv4Octets(cleaned);
  if (v4) return classifyIPv4(v4);

  const v6 = expandIPv6(cleaned);
  if (!v6) return 'unknown';

  const allZero = v6.every((g) => g === 0);
  if (allZero) return 'unknown';

  const isLoopback = v6[0] === 0 && v6[1] === 0 && v6[2] === 0 && v6[3] === 0 && v6[4] === 0 && v6[5] === 0 && v6[6] === 0 && v6[7] === 1;
  if (isLoopback) return 'loopback';

  // IPv4-mapped IPv6 (::ffff:0:0/96)
  const isV4Mapped =
    v6[0] === 0 && v6[1] === 0 && v6[2] === 0 && v6[3] === 0 && v6[4] === 0 && v6[5] === 0xffff;
  if (isV4Mapped) {
    return classifyIPv4([(v6[6] >> 8) & 0xff, v6[6] & 0xff, (v6[7] >> 8) & 0xff, v6[7] & 0xff]);
  }

  // Link-local fe80::/10
  if ((v6[0] & 0xffc0) === 0xfe80) return 'local';
  // Unique Local Address fc00::/7 (RFC 4193)
  if ((v6[0] & 0xfe00) === 0xfc00) return 'local';

  return 'public';
}

export function ipv6Prefix64(rawAddr: string): string | null {
  const cleaned = stripBrackets(rawAddr);
  const v6 = expandIPv6(cleaned);
  if (!v6) return null;
  if (v6.every((g) => g === 0)) return null;
  const isLoopback = v6.slice(0, 7).every((g) => g === 0) && v6[7] === 1;
  if (isLoopback) return null;
  const isV4Mapped = v6.slice(0, 5).every((g) => g === 0) && v6[5] === 0xffff;
  if (isV4Mapped) return null;
  if ((v6[0] & 0xffc0) === 0xfe80) return null;
  return v6
    .slice(0, 4)
    .map((g) => g.toString(16).padStart(4, '0'))
    .join(':');
}

function candidateIpVersion(addr: string): string {
  if (!addr) return 'unknown';
  if (addr.includes(':')) return 'IPv6';
  if (addr.endsWith('.local')) return 'mDNS';
  return 'IPv4';
}

export function candidateDedupeKey(c: {
  candidateType: string;
  protocol: string;
  address: string;
  port: number;
}): string {
  return `${c.candidateType.toLowerCase()}|${c.protocol.toUpperCase()}|${normalizeCandidateAddress(c.address)}|${c.port}`;
}

function addrPortKey(c: { protocol: string; address: string; port: number }): string {
  return `${c.protocol.toUpperCase()}|${normalizeCandidateAddress(c.address)}|${c.port}`;
}

export function parseSdpCandidateInfo(rawLine: string): ParsedCandidate | null {
  const trimmed = rawLine.replace(/^a=/i, '').replace(/^candidate:/i, '').trim();
  if (!trimmed) return null;
  const parts = trimmed.split(/\s+/);
  // foundation component transport priority address port "typ" type ...
  if (parts.length < 8 || parts[6].toLowerCase() !== 'typ') return null;
  const component = Number.parseInt(parts[1], 10);
  const port = Number.parseInt(parts[5], 10);
  if (!Number.isFinite(component) || !Number.isFinite(port)) return null;
  const address = stripBrackets(parts[4]);
  return {
    candidateType: parts[7].toLowerCase(),
    protocol: parts[2].toUpperCase(),
    address,
    port,
    ipVersion: candidateIpVersion(address),
    component,
    addressSpace: classifyCandidateAddressSpace(address),
  };
}

async function queryOnePermission(name: string): Promise<LnaPermissionState> {
  if (typeof navigator === 'undefined' || typeof navigator.permissions?.query !== 'function') {
    return 'unsupported';
  }
  try {
    const status = await navigator.permissions.query({ name: name as PermissionName });
    if (status.state === 'granted' || status.state === 'denied' || status.state === 'prompt') {
      return status.state;
    }
    return 'unsupported';
  } catch {
    return 'unsupported';
  }
}

export async function queryLnaPermissions(): Promise<LnaPermissions> {
  const [localNetworkRaw, loopbackNetwork, legacyLna] = await Promise.all([
    queryOnePermission('local-network'),
    queryOnePermission('loopback-network'),
    queryOnePermission('local-network-access'),
  ]);
  const localNetwork = localNetworkRaw !== 'unsupported' ? localNetworkRaw : legacyLna;
  return {
    localNetwork,
    loopbackNetwork,
    legacyLna,
  };
}

export function getEffectiveLnaPromptStatus(perms: LnaPermissions): LnaPermissionState {
  if (perms.legacyLna === 'granted' || perms.localNetwork === 'granted') return 'granted';
  if (perms.legacyLna === 'denied' || perms.localNetwork === 'denied') return 'denied';
  if (perms.legacyLna === 'prompt' || perms.localNetwork === 'prompt') return 'prompt';
  return 'unsupported';
}

export function isChromiumBrowser(nav?: {
  userAgent?: string;
  userAgentData?: { brands?: Array<{ brand: string }> };
}): boolean {
  const n =
    nav ??
    (typeof navigator !== 'undefined'
      ? (navigator as Navigator & { userAgentData?: { brands?: Array<{ brand: string }> } })
      : undefined);
  if (!n) return false;
  const ua = n.userAgent ?? '';
  // iOS browsers (Safari, CriOS, EdgiOS, FxiOS) all use WebKit, not Chromium Blink.
  if (/CriOS|EdgiOS|FxiOS|OPiOS|iPhone|iPad|iPod/i.test(ua)) return false;
  if (/Firefox\//i.test(ua)) return false;
  const brands = n.userAgentData?.brands;
  if (Array.isArray(brands) && brands.length > 0) {
    return brands.some((b) =>
      /Chromium|Google Chrome|HeadlessChrome|Microsoft Edge|Samsung Internet|Opera|Brave/i.test(b.brand),
    );
  }
  return /Chrome\/|Chromium\/|HeadlessChrome\/|Edg\/|SamsungBrowser\/|OPR\//i.test(ua);
}

/**
 * Validates Host-supplied LNA probe URLs strictly:
 * http:// scheme, exact /lna-probe pathname, no credentials/query/hash, valid port,
 * and private/local IP address space (loopback only allowed when allowLoopback=true for E2E).
 */
export function sanitizeLnaProbeUrls(raw: unknown, allowLoopback = false): string[] {
  if (!Array.isArray(raw)) return [];
  const localUrls: string[] = [];
  const loopbackUrls: string[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (typeof item !== 'string') continue;
    let parsed: URL;
    try {
      parsed = new URL(item.trim());
    } catch {
      continue;
    }
    if (parsed.protocol !== 'http:') continue;
    if (parsed.pathname !== '/lna-probe') continue;
    if (parsed.username || parsed.password || parsed.search || parsed.hash) continue;
    if (parsed.port) {
      const p = Number.parseInt(parsed.port, 10);
      if (!Number.isInteger(p) || p < 1 || p > 65535) continue;
    }
    const space = classifyCandidateAddressSpace(parsed.hostname);
    if (space !== 'local' && !(allowLoopback && space === 'loopback')) continue;
    const normalized = parsed.toString();
    if (seen.has(normalized)) continue;
    seen.add(normalized);
    if (space === 'local') {
      localUrls.push(normalized);
    } else {
      loopbackUrls.push(normalized);
    }
  }
  return [...localUrls, ...loopbackUrls].slice(0, 8);
}

/**
 * Triggers a Local Network Access permission prompt by calling fetch() on the first
 * probe URL SYNCHRONOUSLY inside the caller's user gesture handler, then falling back
 * to subsequent probe URLs if the first fails.
 */
export function triggerLnaProbeFetch(
  probeUrls: string[],
  fetchImpl: typeof fetch = fetch,
): Promise<{ attempted: number; anyResolved: boolean; errors: string[] }> {
  if (probeUrls.length === 0) {
    return Promise.resolve({ attempted: 0, anyResolved: false, errors: [] });
  }
  const errors: string[] = [];
  const startOne = (url: string) =>
    fetchImpl(url, {
      mode: 'no-cors',
      targetAddressSpace: 'local',
    } as LnaRequestInit);

  let firstPromise: Promise<Response>;
  try {
    firstPromise = startOne(probeUrls[0]);
  } catch (e) {
    errors.push(e instanceof Error ? e.message : String(e));
    return Promise.resolve({ attempted: 1, anyResolved: false, errors });
  }

  return (async () => {
    try {
      await firstPromise;
      return { attempted: 1, anyResolved: true, errors };
    } catch (e) {
      errors.push(e instanceof Error ? e.message : String(e));
    }
    for (let i = 1; i < probeUrls.length; i++) {
      try {
        await startOne(probeUrls[i]);
        return { attempted: i + 1, anyResolved: true, errors };
      } catch (e) {
        errors.push(e instanceof Error ? e.message : String(e));
      }
    }
    return { attempted: probeUrls.length, anyResolved: false, errors };
  })();
}

/**
 * Watches the LNA permission itself (polling) and reports the first final decision once.
 * The probe fetch() cannot be relied on for this: on Android it may stay pending for minutes
 * after the user already accepted the browser/system dialogs. Returns a cancel function.
 */
export function watchLnaPermission(
  onDecision: (state: 'granted' | 'denied') => void,
  opts: { query?: () => Promise<LnaPermissions>; intervalMs?: number } = {},
): () => void {
  const query = opts.query ?? queryLnaPermissions;
  const intervalMs = opts.intervalMs ?? 500;
  let done = false;
  let timer: ReturnType<typeof setTimeout> | null = null;
  const tick = async () => {
    let st: LnaPermissionState = 'unsupported';
    try {
      st = getEffectiveLnaPromptStatus(await query());
    } catch {
      // keep polling
    }
    if (done) return;
    if (st === 'granted' || st === 'denied') {
      done = true;
      onDecision(st);
      return;
    }
    timer = setTimeout(() => void tick(), intervalMs);
  };
  void tick();
  return () => {
    done = true;
    if (timer) clearTimeout(timer);
  };
}

export function buildLnaDeniedHint(): string {
  return 'Quyền truy cập mạng cục bộ đang bị từ chối. Bấm biểu tượng cài đặt trang trên thanh địa chỉ → cho phép "Mạng cục bộ" (Android 16+: Cài đặt → Ứng dụng → Chrome → Quyền → Thiết bị ở gần → Cho phép). Bạn cũng có thể chuyển sang 4G/5G để kết nối.';
}

export function analyzeLnaBlock(input: AnalyzeLnaInput): LnaDiagnosis {
  const minWaitMs = input.minWaitMs ?? 1500;
  const dedupedReceivedMap = new Map<string, ParsedCandidate>();
  for (const c of input.receivedRemoteCandidates) {
    if (c.component !== 1) continue;
    // Skip RFC 6544 TCP passive/active placeholder port 9 candidates.
    if (c.protocol === 'TCP' && c.port === 9) continue;
    dedupedReceivedMap.set(candidateDedupeKey(c), c);
  }
  const receivedRemoteCandidates = Array.from(dedupedReceivedMap.values());

  const statsExactKeys = new Set<string>();
  const statsAddrPortKeys = new Set<string>();
  for (const c of input.statsRemoteCandidates) {
    statsExactKeys.add(candidateDedupeKey(c));
    statsAddrPortKeys.add(addrPortKey(c));
  }

  const droppedCandidates: ParsedCandidate[] = [];
  for (const c of receivedRemoteCandidates) {
    const exactMatch = statsExactKeys.has(candidateDedupeKey(c));
    // ICE legitimately deduplicates srflx when a host candidate shares the exact same transport address & port.
    const mergedSrflx = c.candidateType === 'srflx' && statsAddrPortKeys.has(addrPortKey(c));
    if (!exactMatch && !mergedSrflx) {
      droppedCandidates.push(c);
    }
  }

  const droppedLocalCandidates = droppedCandidates.filter(
    (c) => c.addressSpace === 'local' || c.addressSpace === 'loopback',
  );
  const droppedPublicHostCandidates = droppedCandidates.filter(
    (c) => c.candidateType === 'host' && c.addressSpace === 'public',
  );

  // Detect same network via local srflx IP equality or global IPv6 /64 prefix match.
  const remotePublicAddrs = new Set<string>();
  const remoteV6Prefixes = new Set<string>();
  for (const c of receivedRemoteCandidates) {
    if (c.addressSpace === 'public') {
      const norm = normalizeCandidateAddress(c.address);
      if (norm) remotePublicAddrs.add(norm);
    }
    const p64 = ipv6Prefix64(c.address);
    if (p64) remoteV6Prefixes.add(p64);
  }
  const localSources: Array<{ candidateType: string; address: string; addressSpace: AddressSpace }> = [
    ...input.statsLocalCandidates.map((c) => ({
      candidateType: c.candidateType.toLowerCase(),
      address: c.address,
      addressSpace: classifyCandidateAddressSpace(c.address),
    })),
    ...(input.localGatheredCandidates ?? []).map((c) => ({
      candidateType: c.candidateType.toLowerCase(),
      address: c.address,
      addressSpace: c.addressSpace,
    })),
  ];
  let sameNetworkDetected = false;
  for (const loc of localSources) {
    if (loc.candidateType === 'srflx' && loc.addressSpace === 'public') {
      const norm = normalizeCandidateAddress(loc.address);
      if (norm && remotePublicAddrs.has(norm)) {
        sameNetworkDetected = true;
        break;
      }
    }
    if (loc.addressSpace === 'public') {
      const p64 = ipv6Prefix64(loc.address);
      if (p64 && remoteV6Prefixes.has(p64)) {
        sameNetworkDetected = true;
        break;
      }
    }
  }

  const hasHostPair = input.candidatePairs.some((p) => p.remoteLabel.startsWith('host '));
  const srflxPairs = input.candidatePairs.filter((p) => p.remoteLabel.startsWith('srflx '));
  const hasSrflxPair = srflxPairs.length > 0;
  const allSrflxUnanswered = hasSrflxPair && srflxPairs.every((p) => p.responsesReceived === 0);

  let likelyBlockedByLna = false;
  let reason: LnaBlockReason = 'none';

  const statsReady =
    input.statsRemoteCandidates.length > 0 || input.candidatePairs.length > 0 || input.elapsedSinceAnswerMs >= 3000;

  if (
    input.connectPhase !== 'connected' &&
    input.elapsedSinceAnswerMs >= minWaitMs &&
    statsReady &&
    !hasHostPair
  ) {
    if (droppedLocalCandidates.length > 0 && input.permissions.localNetwork !== 'granted') {
      likelyBlockedByLna = true;
      reason = 'lna_dropped_local';
    } else if (sameNetworkDetected && droppedPublicHostCandidates.length > 0 && (!hasSrflxPair || allSrflxUnanswered)) {
      likelyBlockedByLna = true;
      reason = 'dropped_host_same_network';
    }
  }

  return {
    permissions: input.permissions,
    receivedRemoteCandidates,
    droppedCandidates,
    droppedLocalCandidates,
    droppedPublicHostCandidates,
    sameNetworkDetected,
    hasHostPair,
    hasSrflxPair,
    allSrflxUnanswered,
    likelyBlockedByLna,
    reason,
  };
}

export function buildLnaErrorMessage(hostName: string, diag: LnaDiagnosis): string {
  const lines: string[] = [];
  if (diag.sameNetworkDetected) {
    lines.push(
      `Trình duyệt đang chặn kết nối mạng cục bộ tới ${hostName} (hai máy có vẻ cùng mạng Wi-Fi/LAN).`,
    );
  } else {
    lines.push(
      `Trình duyệt đã bỏ ${diag.droppedLocalCandidates.length} địa chỉ nội bộ của ${hostName} khi thiết lập kết nối trực tiếp (Local Network Access).`,
    );
  }
  if (diag.droppedPublicHostCandidates.length > 0) {
    lines.push(
      `Lưu ý: trình duyệt cũng bỏ ${diag.droppedPublicHostCandidates.length} candidate kiểu host có địa chỉ public/IPv6.`,
    );
  }
  lines.push('');
  lines.push('Cách khắc phục:');
  lines.push(
    '1. Cấp quyền trên trình duyệt: bấm biểu tượng cài đặt trang trên thanh địa chỉ → cho phép "Mạng cục bộ" (nếu hiển thị). Trên Android 16+, mở Cài đặt → Ứng dụng → Chrome / Samsung Internet → Quyền → Thiết bị ở gần → Cho phép.',
  );
  lines.push('2. Chuyển điện thoại sang 4G/5G hoặc mở bằng Firefox (không áp dụng chặn LNA của Chromium).');
  lines.push('3. Trên Windows, mở ứng dụng MiniRemote đi kèm (bản nhúng trên máy, không bị hạn chế LNA).');
  lines.push('4. Tuỳ chọn nâng cao: kiểm tra mục chrome://flags/#local-network-access-check trên Chrome.');
  return lines.join('\n');
}

export function formatLnaDiagLines(diag: LnaDiagnosis | null, permissions: LnaPermissions): string[] {
  const lines: string[] = [
    `LNA Permissions: local-network=${permissions.localNetwork}, loopback-network=${permissions.loopbackNetwork}, local-network-access=${permissions.legacyLna}`,
  ];
  if (!diag) return lines;
  lines.push(`Received Remote Candidates (component=1) = ${diag.receivedRemoteCandidates.length}`);
  if (diag.droppedCandidates.length > 0) {
    const items = diag.droppedCandidates.map(
      (c) => `${c.candidateType} ${c.protocol.toLowerCase()} ${c.address}:${c.port} [${c.addressSpace}]`,
    );
    lines.push(`Dropped Remote Candidates = ${diag.droppedCandidates.length}: ${items.join(' | ')}`);
  } else {
    lines.push('Dropped Remote Candidates = 0: none');
  }
  lines.push(
    `Same Network: ${diag.sameNetworkDetected ? 'yes' : 'no'} | Has Host Pair: ${diag.hasHostPair ? 'yes' : 'no'} | Has Srflx Pair: ${diag.hasSrflxPair ? 'yes' : 'no'}`,
  );
  lines.push(`Likely LNA Block: ${diag.likelyBlockedByLna ? 'yes' : 'no'} (reason=${diag.reason})`);
  return lines;
}
