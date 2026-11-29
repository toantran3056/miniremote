import { describe, expect, it } from 'vitest';
import { toBase64Url, utf8ToBytes } from '../crypto/encoding';
import { decodePairingCode, generateIdentity, hostIdFromPub } from '../crypto/identity';
import { deleteHost, listSavedHosts, renameHost, type SavedHost, saveHost } from '../crypto/store';
import { sealEnvelope } from '../signal/envelope';
import { clampFabPosition } from './layout';
import { PRESENCE_OFFLINE_MS, PresenceTracker, verifyPresenceEnvelope } from './presence';
import { buildQualityCommand, isQualityPreset, QUALITY_OPTIONS } from './quality';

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
    expect(tracker.formatLastSeen(host.signPubB64, nowMs + 180_000, 'vi')).toContain('3 phút trước');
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
  it('validates all 4 presets and builds ctl commands', () => {
    expect(QUALITY_OPTIONS.map((o) => o.id)).toEqual(['auto', 'smooth', 'sharp', 'saver']);
    for (const opt of QUALITY_OPTIONS) {
      expect(isQualityPreset(opt.id)).toBe(true);
      expect(buildQualityCommand(opt.id)).toEqual({ t: 'quality', preset: opt.id });
    }
    expect(isQualityPreset('ultra')).toBe(false);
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
