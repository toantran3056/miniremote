import nacl from 'tweetnacl';
import { fromBase64Url, utf8ToBytes } from '../crypto/encoding';
import { decodePubKey32 } from '../crypto/identity';
import { canonicalString, DEFAULT_MAX_SKEW_SEC, type Envelope, PROTOCOL_VERSION } from '../signal/envelope';
import type { Lang } from './i18n';

export const PRESENCE_OFFLINE_MS = 90_000;

export type PresenceStatus = 'online' | 'offline' | 'paused';

export interface PresenceEvent {
  hostSignPub: string;
  status: PresenceStatus;
  ts: number; // Host epoch seconds
  id: string;
  hostVersion?: string;
}

/**
 * Verifies a signed presence envelope from a known Host.
 * Supports both legacy `to` ("", "presence:paused", "presence:offline")
 * and signed versioned `to` ("presence:online:v1.2.1", "presence:paused:v1.2.1", "presence:offline:v1.2.1").
 * Rejects any envelope older/newer than DEFAULT_MAX_SKEW_SEC (120s).
 */
export function verifyPresenceEvent(
  env: Envelope,
  knownHostPubs: Set<string>,
  nowMs = Date.now(),
): PresenceEvent | null {
  if (!env || env.v !== PROTOCOL_VERSION) return null;
  let status: PresenceStatus;
  let hostVersion: string | undefined;
  if (env.to === '' || env.to === 'presence:online') {
    status = 'online';
  } else if (env.to.startsWith('presence:online:v')) {
    status = 'online';
    hostVersion = env.to.slice('presence:online:v'.length).trim() || undefined;
  } else if (env.to === 'presence:offline') {
    status = 'offline';
  } else if (env.to.startsWith('presence:offline:v')) {
    status = 'offline';
    hostVersion = env.to.slice('presence:offline:v'.length).trim() || undefined;
  } else if (env.to === 'presence:paused') {
    status = 'paused';
  } else if (env.to.startsWith('presence:paused:v')) {
    status = 'paused';
    hostVersion = env.to.slice('presence:paused:v'.length).trim() || undefined;
  } else {
    return null;
  }
  if (!knownHostPubs.has(env.from)) return null;

  const nowSec = Math.floor(nowMs / 1000);
  if (Math.abs(nowSec - env.ts) > DEFAULT_MAX_SKEW_SEC) return null;

  try {
    const pub = decodePubKey32(env.from);
    const sig = fromBase64Url(env.sig);
    if (sig.length !== 64) return null;
    const ok = nacl.sign.detached.verify(utf8ToBytes(canonicalString(env)), sig, pub);
    if (!ok) return null;
    return {
      hostSignPub: env.from,
      status,
      ts: env.ts,
      id: env.id,
      hostVersion,
    };
  } catch {
    return null;
  }
}

/** Backwards-compatible wrapper returning hostSignPub for online presence. */
export function verifyPresenceEnvelope(
  env: Envelope,
  knownHostPubs: Set<string>,
  nowMs = Date.now(),
): string | null {
  const ev = verifyPresenceEvent(env, knownHostPubs, nowMs);
  return ev && ev.status === 'online' ? ev.hostSignPub : null;
}

interface HostPresenceState {
  seenAtMs: number;
  lastTs: number;
  status: PresenceStatus;
}

export class PresenceTracker {
  private readonly hosts = new Map<string, HostPresenceState>();
  private readonly seenIds = new Map<string, number>(); // env.id -> expiresAtMs
  private readonly offlineThresholdMs: number;

  constructor(offlineThresholdMs = PRESENCE_OFFLINE_MS) {
    this.offlineThresholdMs = offlineThresholdMs;
  }

  /** Records a verified presence event with id deduplication and monotonic timestamp check. */
  recordEvent(ev: PresenceEvent, receivedAtMs = Date.now()): boolean {
    // Prune expired dedupe entries
    for (const [k, exp] of this.seenIds.entries()) {
      if (receivedAtMs > exp) this.seenIds.delete(k);
    }
    if (ev.id && this.seenIds.has(ev.id)) {
      return false;
    }
    const prev = this.hosts.get(ev.hostSignPub);
    if (prev && ev.ts < prev.lastTs) {
      // Reject stale replayed presence from a relay
      return false;
    }
    if (ev.id) {
      this.seenIds.set(ev.id, receivedAtMs + 5 * 60_000);
    }
    this.hosts.set(ev.hostSignPub, {
      seenAtMs: receivedAtMs,
      lastTs: ev.ts,
      status: ev.status,
    });
    return true;
  }

  /** Legacy helper for tests. */
  markSeen(hostSignPub: string, atMs = Date.now()): void {
    const prev = this.hosts.get(hostSignPub);
    if (!prev || atMs >= prev.seenAtMs) {
      this.hosts.set(hostSignPub, {
        seenAtMs: atMs,
        lastTs: Math.floor(atMs / 1000),
        status: 'online',
      });
    }
  }

  getLastSeen(hostSignPub: string): number | null {
    return this.hosts.get(hostSignPub)?.seenAtMs ?? null;
  }

  getStatus(hostSignPub: string, nowMs = Date.now()): PresenceStatus {
    const st = this.hosts.get(hostSignPub);
    if (!st) return 'offline';
    if (st.status === 'offline') return 'offline';
    if (nowMs - st.seenAtMs > this.offlineThresholdMs) return 'offline';
    return st.status;
  }

  isOnline(hostSignPub: string, nowMs = Date.now()): boolean {
    return this.getStatus(hostSignPub, nowMs) === 'online';
  }

  isPaused(hostSignPub: string, nowMs = Date.now()): boolean {
    return this.getStatus(hostSignPub, nowMs) === 'paused';
  }

  formatLastSeen(hostSignPub: string, nowMs = Date.now(), lang: Lang = 'vi'): string {
    const st = this.hosts.get(hostSignPub);
    if (!st) {
      return lang === 'en' ? '○ Offline' : '○ Offline';
    }
    const effective = this.getStatus(hostSignPub, nowMs);
    if (effective === 'online') {
      return lang === 'en' ? '● Online' : '● Đang online';
    }
    if (effective === 'paused') {
      return lang === 'en' ? '⏸ Paused' : '⏸ Tạm ngưng nhận kết nối';
    }
    const diffMs = Math.max(0, nowMs - st.seenAtMs);
    if (diffMs < 60_000) {
      return lang === 'en' ? '○ Offline · just now' : '○ Offline · vừa tắt';
    }
    const mins = Math.max(1, Math.floor(diffMs / 60_000));
    if (mins < 60) {
      return lang === 'en' ? `○ Offline · last seen ${mins}m ago` : `○ Offline · lần cuối ${mins} phút trước`;
    }
    const hrs = Math.floor(mins / 60);
    return lang === 'en' ? `○ Offline · last seen ${hrs}h ago` : `○ Offline · lần cuối ${hrs} giờ trước`;
  }
}
