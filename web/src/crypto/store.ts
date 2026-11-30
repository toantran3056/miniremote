import type { QualityPreset } from '../features/quality';
import { fromHex, toHex } from './encoding';
import { type DeviceIdentity, generateIdentity, identityFromSeeds } from './identity';
import {
  buildWebCryptoIdentity,
  generateWebCryptoIdentity,
  supportsNonExtractableWebCrypto,
} from './webcrypto';

const DB_NAME = 'miniremote-v1';
const DB_VERSION = 1;
const STORE_IDENTITY = 'identity';
const STORE_HOSTS = 'hosts';

export interface SavedHost {
  hostSignPub: string;
  hostBoxPub: string;
  hostId: string;
  name: string;
  pairedAt: number;
  lastConnectedAt?: number;
  qualityPreset?: QualityPreset;
  hostVersion?: string;
  keyRotatedTo?: string;
}

interface StoredIdentityRecord {
  id: string;
  kind?: 'webcrypto' | 'legacy';
  // Legacy extractable fields (only used on browsers without WebCrypto Ed25519/X25519)
  signSeedHex?: string;
  boxSecHex?: string;
  // Non-extractable WebCrypto fields (CryptoKey stored natively via IndexedDB structured clone)
  signPubHex?: string;
  boxPubHex?: string;
  signPrivateKey?: CryptoKey;
  boxPrivateKey?: CryptoKey;
  createdAt: number;
}

function openDB(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, DB_VERSION);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains(STORE_IDENTITY)) {
        db.createObjectStore(STORE_IDENTITY, { keyPath: 'id' });
      }
      if (!db.objectStoreNames.contains(STORE_HOSTS)) {
        db.createObjectStore(STORE_HOSTS, { keyPath: 'hostSignPub' });
      }
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error ?? new Error('failed to open IndexedDB'));
  });
}

function idbGet<T>(db: IDBDatabase, store: string, key: string): Promise<T | undefined> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readonly');
    const req = tx.objectStore(store).get(key);
    req.onsuccess = () => resolve(req.result as T | undefined);
    req.onerror = () => reject(req.error);
  });
}

function idbPut(db: IDBDatabase, store: string, value: unknown): Promise<void> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite');
    tx.objectStore(store).put(value);
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });
}

function idbDelete(db: IDBDatabase, store: string, key: string): Promise<void> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite');
    tx.objectStore(store).delete(key);
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });
}

function recordToWebCryptoIdentity(rec: StoredIdentityRecord): DeviceIdentity | null {
  if (rec.kind === 'webcrypto' && rec.signPubHex && rec.boxPubHex && rec.signPrivateKey && rec.boxPrivateKey) {
    return buildWebCryptoIdentity(
      fromHex(rec.signPubHex),
      fromHex(rec.boxPubHex),
      rec.signPrivateKey,
      rec.boxPrivateKey,
    );
  }
  return null;
}

function webCryptoIdentityToRecord(idKey: string, ident: DeviceIdentity): StoredIdentityRecord {
  return {
    id: idKey,
    kind: 'webcrypto',
    signPubHex: toHex(ident.signPub),
    boxPubHex: toHex(ident.boxPub),
    signPrivateKey: ident.signPrivateKey,
    boxPrivateKey: ident.boxPrivateKey,
    createdAt: Date.now(),
  };
}

export async function loadOrCreateDeviceIdentity(): Promise<DeviceIdentity> {
  const canWebCrypto = await supportsNonExtractableWebCrypto();
  const db = await openDB();
  try {
    const existing = await idbGet<StoredIdentityRecord>(db, STORE_IDENTITY, 'self');

    // Already upgraded to non-extractable WebCrypto
    if (existing) {
      const wc = recordToWebCryptoIdentity(existing);
      if (wc) return wc;
    }

    // Legacy extractable record present
    if (existing?.signSeedHex && existing?.boxSecHex) {
      const legacy = identityFromSeeds(fromHex(existing.signSeedHex), fromHex(existing.boxSecHex));
      if (!canWebCrypto) {
        return legacy;
      }
      // Check if there are any paired hosts; if 0 hosts, upgrade in-place immediately and wipe legacy seeds.
      const hosts = await new Promise<SavedHost[]>((resolve, reject) => {
        const tx = db.transaction(STORE_HOSTS, 'readonly');
        const req = tx.objectStore(STORE_HOSTS).getAll();
        req.onsuccess = () => resolve((req.result as SavedHost[]) ?? []);
        req.onerror = () => reject(req.error);
      });
      if (hosts.length === 0) {
        try {
          const freshWC = await generateWebCryptoIdentity();
          await idbPut(db, STORE_IDENTITY, webCryptoIdentityToRecord('self', freshWC));
          await idbDelete(db, STORE_IDENTITY, 'self-next');
          return freshWC;
        } catch {
          return legacy;
        }
      }
      // Paired hosts exist: prepare/reuse pending non-extractable identity for seamless rotation on next connect.
      try {
        const nextRec = await idbGet<StoredIdentityRecord>(db, STORE_IDENTITY, 'self-next');
        let nextId = nextRec ? recordToWebCryptoIdentity(nextRec) : null;
        if (!nextId) {
          nextId = await generateWebCryptoIdentity();
          await idbPut(db, STORE_IDENTITY, webCryptoIdentityToRecord('self-next', nextId));
        }
        legacy.pendingUpgrade = nextId;
      } catch {
        // Structured-clone of CryptoKey unsupported; stay on legacy.
      }
      return legacy;
    }

    // Brand-new device: prefer non-extractable WebCrypto keys
    if (canWebCrypto) {
      try {
        const freshWC = await generateWebCryptoIdentity();
        await idbPut(db, STORE_IDENTITY, webCryptoIdentityToRecord('self', freshWC));
        return freshWC;
      } catch {
        // Some engines (e.g. WinCairo WebKit) support WebCrypto Ed25519/X25519
        // but cannot structured-clone CryptoKey into IndexedDB; fall back cleanly.
      }
    }

    // Fallback for browsers without WebCrypto Ed25519/X25519
    const fresh = generateIdentity();
    const rec: StoredIdentityRecord = {
      id: 'self',
      kind: 'legacy',
      signSeedHex: toHex(fresh.signSec!.slice(0, 32)),
      boxSecHex: toHex(fresh.boxSec!),
      createdAt: Date.now(),
    };
    await idbPut(db, STORE_IDENTITY, rec);
    return fresh;
  } finally {
    db.close();
  }
}

/**
 * Records that hostSignPub has accepted key rotation to newSignPubB64.
 * Once all saved hosts have rotated, promotes 'self-next' -> 'self' (wiping legacy seeds)
 * and returns true.
 */
export async function markHostKeyRotated(hostSignPub: string, newSignPubB64: string): Promise<boolean> {
  const db = await openDB();
  try {
    const host = await idbGet<SavedHost>(db, STORE_HOSTS, hostSignPub);
    if (host) {
      host.keyRotatedTo = newSignPubB64;
      await idbPut(db, STORE_HOSTS, host);
    }
    const allHosts = await new Promise<SavedHost[]>((resolve, reject) => {
      const tx = db.transaction(STORE_HOSTS, 'readonly');
      const req = tx.objectStore(STORE_HOSTS).getAll();
      req.onsuccess = () => resolve((req.result as SavedHost[]) ?? []);
      req.onerror = () => reject(req.error);
    });
    const allDone = allHosts.length > 0 && allHosts.every((h) => h.keyRotatedTo === newSignPubB64);
    if (!allDone) return false;

    const nextRec = await idbGet<StoredIdentityRecord>(db, STORE_IDENTITY, 'self-next');
    if (nextRec && nextRec.kind === 'webcrypto') {
      await idbPut(db, STORE_IDENTITY, { ...nextRec, id: 'self' });
      await idbDelete(db, STORE_IDENTITY, 'self-next');
      return true;
    }
    return false;
  } finally {
    db.close();
  }
}

export async function listSavedHosts(): Promise<SavedHost[]> {
  const db = await openDB();
  try {
    const list = await new Promise<SavedHost[]>((resolve, reject) => {
      const tx = db.transaction(STORE_HOSTS, 'readonly');
      const req = tx.objectStore(STORE_HOSTS).getAll();
      req.onsuccess = () => resolve((req.result as SavedHost[]) ?? []);
      req.onerror = () => reject(req.error);
    });
    return list.sort((a, b) => (b.lastConnectedAt ?? b.pairedAt) - (a.lastConnectedAt ?? a.pairedAt));
  } finally {
    db.close();
  }
}

export async function saveHost(host: SavedHost): Promise<void> {
  const db = await openDB();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_HOSTS, 'readwrite');
      tx.objectStore(STORE_HOSTS).put(host);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
}

export async function deleteHost(hostSignPub: string): Promise<void> {
  const db = await openDB();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_HOSTS, 'readwrite');
      tx.objectStore(STORE_HOSTS).delete(hostSignPub);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
}

export async function renameHost(hostSignPub: string, newName: string): Promise<void> {
  const trimmed = newName.trim();
  if (!trimmed) return;
  const db = await openDB();
  try {
    const existing = await new Promise<SavedHost | undefined>((resolve, reject) => {
      const tx = db.transaction(STORE_HOSTS, 'readonly');
      const req = tx.objectStore(STORE_HOSTS).get(hostSignPub);
      req.onsuccess = () => resolve(req.result as SavedHost | undefined);
      req.onerror = () => reject(req.error);
    });
    if (!existing) return;
    existing.name = trimmed;
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_HOSTS, 'readwrite');
      tx.objectStore(STORE_HOSTS).put(existing);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
}
