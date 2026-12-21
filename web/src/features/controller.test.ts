import { describe, expect, it } from 'vitest';
import { toBase64Url, utf8ToBytes } from '../crypto/encoding';
import { decodePairingCode, generateIdentity, hostIdFromPub } from '../crypto/identity';
import { deleteHost, listSavedHosts, renameHost, type SavedHost, saveHost } from '../crypto/store';
import { sealEnvelope } from '../signal/envelope';
import { formatUnixTimestamp, suggestDeviceName } from './device-name';
import { clampFabPosition } from './layout';
import { PRESENCE_OFFLINE_MS, PresenceTracker, verifyPresenceEnvelope, verifyPresenceEvent } from './presence';
import { buildQualityCommand, formatQualityOverlayLabel, isQualityPreset, QUALITY_OPTIONS, resolveEffectiveQuality } from './quality';
import { JitterRecoveryTracker } from '../rtc/jitter-recovery';

// Minimal in-memory IndexedDB mock so store.ts CRUD can be tested in Node Vitest.
function installMemoryIndexedDB(): void {
  const stores = new Map<string, Map<string, unknown>>();
  const ensureStore = (name: string) => {
    if (!stores.has(name)) stores.set(name, new Map());
    return stores.get(name)!;
  };
  const makeReq = <T,>(val: T) => {
    const req: { result: T; onsuccess?: () => void; onerror?: () => void; error?: Error } = { result: val };
    queueMicrotask(() => req.onsuccess?.());
    return req;
  };
  const fakeDB = {
    objectStoreNames: { contains: (n: string) => stores.has(n) },
    createObjectStore: (n: string) => ensureStore(n),
    transaction: (storeName: string) => {
      const map = ensureStore(storeName);
      const tx: {
        objectStore: () => unknown;
        oncomplete?: () => void;
        onerror?: () => void;
      } = {
        objectStore: () => ({
          get: (k: string) => makeReq(map.get(k)),
          getAll: () => makeReq(Array.from(map.values())),
          put: (v: Record<string, string>) => {
            const key = v.hostSignPub ?? v.id;
            map.set(key, structuredClone(v));
            queueMicrotask(() => tx.oncomplete?.());
            return makeReq(key);
          },
          delete: (k: string) => {
            map.delete(k);
            queueMicrotask(() => tx.oncomplete?.());
            return makeReq(undefined);
          },
        }),
      };
      return tx;
    },
    close: () => {},
  };

  (globalThis as unknown as { indexedDB: unknown }).indexedDB = {
    open: () => {
      const req: { result: unknown; onupgradeneeded?: () => void; onsuccess?: () => void } = { result: fakeDB };
      queueMicrotask(() => {
        req.onupgradeneeded?.();
        req.onsuccess?.();
      });
      return req;
    },
  };
}

describe('SavedHost storage (save / list / rename / delete)', () => {
  it('persists, sorts by recent, renames, and deletes hosts', async () => {
    installMemoryIndexedDB();
    const id1 = generateIdentity();
    const id2 = generateIdentity();

    const h1: SavedHost = {
      hostSignPub: id1.signPubB64,
      hostBoxPub: id1.boxPubB64,
      hostId: hostIdFromPub(id1.signPub),
      name: 'PC Văn Phòng',
      pairedAt: 1000,
    };
    const h2: SavedHost = {
      hostSignPub: id2.signPubB64,
      hostBoxPub: id2.boxPubB64,
      hostId: hostIdFromPub(id2.signPub),
      name: 'PC Nhà',
      pairedAt: 2000,
    };

    await saveHost(h1);
    await saveHost(h2);
    let list = await listSavedHosts();
    expect(list.map((h) => h.name)).toEqual(['PC Nhà', 'PC Văn Phòng']);

    await renameHost(h1.hostSignPub, 'Laptop Chính');
    list = await listSavedHosts();
    expect(list.find((h) => h.hostSignPub === h1.hostSignPub)?.name).toBe('Laptop Chính');

    await deleteHost(h2.hostSignPub);
    list = await listSavedHosts();
    expect(list).toHaveLength(1);
    expect(list[0].hostSignPub).toBe(h1.hostSignPub);
  });
});

describe('Presence verification & Online/Offline threshold', () => {
  it('verifies signed presence envelope and transitions Online -> Offline after 90s', () => {
    const host = generateIdentity();
    const stranger = generateIdentity();
    const known = new Set([host.signPubB64]);
    const nowMs = 1_750_000_000_000;
    const nowSec = Math.floor(nowMs / 1000);

    const validEnv = sealEnvelope(host, '', host.boxPub, utf8ToBytes('{"type":"presence"}'), { ts: nowSec });
    expect(verifyPresenceEnvelope(validEnv, known, nowMs)).toBe(host.signPubB64);

    // Unknown host is ignored
    const strangerEnv = sealEnvelope(stranger, '', stranger.boxPub, utf8ToBytes('{"type":"presence"}'), {
      ts: nowSec,
    });
    expect(verifyPresenceEnvelope(strangerEnv, known, nowMs)).toBeNull();

    // Tampered signature is rejected
    expect(verifyPresenceEnvelope({ ...validEnv, ts: nowSec + 1 }, known, nowMs)).toBeNull();

    // PresenceTracker 90s window
    const tracker = new PresenceTracker(PRESENCE_OFFLINE_MS);
    expect(tracker.isOnline(host.signPubB64, nowMs)).toBe(false);
    tracker.markSeen(host.signPubB64, nowMs);
    expect(tracker.isOnline(host.signPubB64, nowMs + 30_000)).toBe(true);
    expect(tracker.isOnline(host.signPubB64, nowMs + 90_000)).toBe(true);
    expect(tracker.isOnline(host.signPubB64, nowMs + 90_001)).toBe(false);
    expect(tracker.formatLastSeen(host.signPubB64, nowMs + 30_000, 'vi')).toBe('● Đang online');
    expect(tracker.formatLastSeen(host.signPubB64, nowMs + 180_000, 'vi')).toContain('3 phút trước');

    // Offline presence transitions immediately and rejects older replayed online presence
    const t2 = new PresenceTracker(PRESENCE_OFFLINE_MS);
    const evOn = verifyPresenceEvent(validEnv, known, nowMs)!;
    expect(t2.recordEvent(evOn, nowMs)).toBe(true);
    expect(t2.isOnline(host.signPubB64, nowMs)).toBe(true);
    // Duplicate id rejected
    expect(t2.recordEvent(evOn, nowMs + 1000)).toBe(false);
    // Offline event with newer ts transitions immediately
    const offEnv = sealEnvelope(host, 'presence:offline', host.boxPub, utf8ToBytes('{"type":"presence"}'), {
      ts: nowSec + 5,
    });
    const evOff = verifyPresenceEvent(offEnv, known, nowMs + 5000)!;
    expect(evOff.status).toBe('offline');
    expect(t2.recordEvent(evOff, nowMs + 5000)).toBe(true);
    expect(t2.isOnline(host.signPubB64, nowMs + 5000)).toBe(false);
    // Older replayed online presence (ts < lastTs) must be rejected
    const staleOn = sealEnvelope(host, '', host.boxPub, utf8ToBytes('{"type":"presence"}'), { ts: nowSec + 1 });
    expect(t2.recordEvent(verifyPresenceEvent(staleOn, known, nowMs + 6000)!, nowMs + 6000)).toBe(false);
    expect(t2.isOnline(host.signPubB64, nowMs + 6000)).toBe(false);
    // Paused presence
    const pauseEnv = sealEnvelope(host, 'presence:paused', host.boxPub, utf8ToBytes('{"type":"presence"}'), {
      ts: nowSec + 10,
    });
    expect(t2.recordEvent(verifyPresenceEvent(pauseEnv, known, nowMs + 10_000)!, nowMs + 10_000)).toBe(true);
    expect(t2.isPaused(host.signPubB64, nowMs + 10_000)).toBe(true);
    expect(t2.formatLastSeen(host.signPubB64, nowMs + 10_000, 'vi')).toContain('Tạm ngưng');
  });
});

describe('Pairing code mr1:... parsing', () => {
  it('decodes valid mr1 code and rejects malformed or expired codes', () => {
    const host = generateIdentity();
    const futureExp = Math.floor(Date.now() / 1000) + 600;
    const payload = {
      v: 1,
      name: 'MyWinPC',
      hostSignPub: host.signPubB64,
      hostBoxPub: host.boxPubB64,
      pairToken: 'abc123token',
      exp: futureExp,
    };
    const encoded = 'mr1:' + toBase64Url(utf8ToBytes(JSON.stringify(payload)));
    const decoded = decodePairingCode(encoded);
    expect(decoded.name).toBe('MyWinPC');
    expect(decoded.hostSignPub).toBe(host.signPubB64);
    expect(decoded.pairToken).toBe('abc123token');

    expect(() => decodePairingCode('invalid:xyz')).toThrow();

    const expired = 'mr1:' + toBase64Url(utf8ToBytes(JSON.stringify({ ...payload, exp: 1000 })));
    expect(() => decodePairingCode(expired, { checkExpiry: true })).toThrow();
  });
});

describe('Quality preset switching', () => {
  it('validates all 5 presets and resolves auto by screen size', () => {
    expect(QUALITY_OPTIONS.map((o) => o.id)).toEqual(['auto', 'ultra', 'fast', 'balanced', 'sharp']);
    for (const opt of QUALITY_OPTIONS) {
      expect(isQualityPreset(opt.id)).toBe(true);
    }
    expect(resolveEffectiveQuality('auto', 390)).toBe('fast');
    expect(resolveEffectiveQuality('auto', 820)).toBe('balanced');
    expect(resolveEffectiveQuality('auto', 1440)).toBe('sharp');
    expect(buildQualityCommand('fast')).toEqual({ t: 'quality', preset: 'fast' });
    expect(buildQualityCommand('auto', 390)).toEqual({ t: 'quality', preset: 'auto', ceiling: 'fast' });
    expect(buildQualityCommand('auto', 820)).toEqual({ t: 'quality', preset: 'auto', ceiling: 'balanced' });
    expect(buildQualityCommand('auto', 1440)).toEqual({ t: 'quality', preset: 'auto', ceiling: 'sharp' });
    expect(formatQualityOverlayLabel('sharp', 1080, 'vi')).toBe('Thủ công: 1080p30 · 4 Mbps');
    expect(formatQualityOverlayLabel('auto', 720, 'vi')).toBe('Tự động: đang ở 720p');
    expect(isQualityPreset('bogus')).toBe(false);
  });
});

describe('JitterRecoveryTracker rate limiting', () => {
  it('enforces max 1 recovery per 5s, avoids repeated keyframes, and triggers ICE restart after >6s', () => {
    const tr = new JitterRecoveryTracker();
    // 1s high JB -> wait for 2nd consecutive sample
    expect(tr.step(200, true, 1000)).toBe('none');
    // 2s high JB -> reset + keyframe
    expect(tr.step(200, true, 2000)).toBe('reset_with_keyframe');
    // 3s..6s within 5s cooldown -> none
    expect(tr.step(220, true, 3000)).toBe('none');
    expect(tr.step(220, true, 4000)).toBe('none');
    expect(tr.step(220, true, 5000)).toBe('none');
    expect(tr.step(220, true, 6000)).toBe('none');
    // 7s (>= 5s cooldown and >= 6s since 1000ms) -> ice_restart
    expect(tr.step(220, true, 7000)).toBe('ice_restart');
    // Static screen (hasNewFrames=false) must not trigger
    expect(tr.step(220, false, 15000)).toBe('none');
    // New episode: keyframe still rate-limited within 15s of t=2000ms
    expect(tr.step(200, true, 13000)).toBe('none');
    expect(tr.step(200, true, 14000)).toBe('reset_only');
    // After recovery to normal jitter, a new episode >15s after t=2000ms allows keyframe again
    expect(tr.step(25, true, 18000)).toBe('none');
    expect(tr.step(200, true, 19000)).toBe('none');
    expect(tr.step(200, true, 20000)).toBe('reset_with_keyframe');
  });
});

describe('Device naming & Unix timestamp formatting (Phase 6.1)', () => {
  it('suggests clear device names from userAgent and standalone flag', () => {
    const iphoneUA = 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1';
    expect(suggestDeviceName(iphoneUA, true)).toBe('iPhone – PWA');
    expect(suggestDeviceName(iphoneUA, false)).toBe('iPhone – Safari');

    const winEdgeUA = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36 Edg/130.0.0.0';
    expect(suggestDeviceName(winEdgeUA, false)).toBe('Windows – Edge');
  });

  it('formats Unix seconds without 1970 bug', () => {
    const sec2026 = 1795950000; // Nov 2026 in seconds
    const out = formatUnixTimestamp(sec2026, 'vi');
    expect(out).toContain('2026');
    expect(out).not.toContain('1970');
  });
});

describe('Rotation & FAB clamping (A1)', () => {
  it('clamps FAB into portrait viewport with iOS safe-area after rotating from landscape', () => {
    // FAB was near right edge in landscape (844x390), then rotated to portrait (390x844) with iPhone notch
    const clamped = clampFabPosition(
      { x: 780, y: 12 },
      { width: 390, height: 844 },
      { top: 59, right: 0, bottom: 34, left: 0 },
      44,
      8,
    );
    expect(clamped.x).toBe(390 - 44 - 8); // 338
    expect(clamped.y).toBe(59 + 8); // 67 (below Dynamic Island / notch)
  });

  it('clamps FAB into landscape viewport with side safe-area after rotating from portrait', () => {
    // FAB was near bottom in portrait (390x844), then rotated to landscape (844x390) with side safe-area
    const clamped = clampFabPosition(
      { x: 4, y: 760 },
      { width: 844, height: 390 },
      { top: 0, right: 47, bottom: 21, left: 47 },
      44,
      8,
    );
    expect(clamped.x).toBe(47 + 8); // 55
    expect(clamped.y).toBe(390 - 21 - 44 - 8); // 317
  });
});
