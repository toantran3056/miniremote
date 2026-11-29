import nacl from 'tweetnacl';
import { fromBase64Url, utf8ToBytes } from '../crypto/encoding';
import { decodePubKey32 } from '../crypto/identity';
import { canonicalString, DEFAULT_MAX_SKEW_SEC, type Envelope, PROTOCOL_VERSION } from '../signal/envelope';
import type { Lang } from './i18n';

export const PRESENCE_OFFLINE_MS = 90_000;

/**
 * Verifies an unencrypted presence heartbeat envelope signed by a known Host.
 * Host publishes presence with `to === ""` and Ed25519 signature over canonicalString.
 * Returns the authenticated hostSignPub if valid and in knownHostPubs, else null.
 */
export function verifyPresenceEnvelope(
  env: Envelope,
  knownHostPubs: Set<string>,
  nowMs = Date.now(),
): string | null {
  if (!env || env.v !== PROTOCOL_VERSION || env.to !== '') return null;
  if (!knownHostPubs.has(env.from)) return null;

  const nowSec = Math.floor(nowMs / 1000);
  if (Math.abs(nowSec - env.ts) > DEFAULT_MAX_SKEW_SEC) return null;

  try {
    const pub = decodePubKey32(env.from);
    const sig = fromBase64Url(env.sig);
    if (sig.length !== 64) return null;
    const ok = nacl.sign.detached.verify(utf8ToBytes(canonicalString(env)), sig, pub);
    return ok ? env.from : null;
  } catch {
    return null;
  }
}

export class PresenceTracker {
  private readonly seenAt = new Map<string, number>();
  private readonly offlineThresholdMs: number;

  constructor(offlineThresholdMs = PRESENCE_OFFLINE_MS) {
    this.offlineThresholdMs = offlineThresholdMs;
  }

  markSeen(hostSignPub: string, atMs = Date.now()): void {
    const prev = this.seenAt.get(hostSignPub) ?? 0;
    if (atMs >= prev) {
      this.seenAt.set(hostSignPub, atMs);
    }
  }

  getLastSeen(hostSignPub: string): number | null {
    return this.seenAt.get(hostSignPub) ?? null;
  }

  isOnline(hostSignPub: string, nowMs = Date.now()): boolean {
    const last = this.seenAt.get(hostSignPub);
    if (last === undefined) return false;
    return nowMs - last <= this.offlineThresholdMs;
  }

  formatLastSeen(hostSignPub: string, nowMs = Date.now(), lang: Lang = 'vi'): string {
    const last = this.seenAt.get(hostSignPub);
    if (last === undefined) {
      return lang === 'en' ? 'Never seen' : 'Chưa thấy tín hiệu';
    }
    const diffMs = Math.max(0, nowMs - last);
    if (diffMs <= this.offlineThresholdMs) {
      const sec = Math.floor(diffMs / 1000);
      if (sec < 10) return lang === 'en' ? 'Online · just now' : 'Online · vừa xong';
      return lang === 'en' ? `Online · ${sec}s ago` : `Online · ${sec} giây trước`;
    }
    const mins = Math.max(1, Math.floor(diffMs / 60_000));
    if (mins < 60) {
      return lang === 'en' ? `Last seen: ${mins}m ago` : `Lần cuối thấy: ${mins} phút trước`;
    }
    const hrs = Math.floor(mins / 60);
    return lang === 'en' ? `Last seen: ${hrs}h ago` : `Lần cuối thấy: ${hrs} giờ trước`;
  }
}
