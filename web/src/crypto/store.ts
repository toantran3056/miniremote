import type { QualityPreset } from '../features/quality';
import { fromHex, toHex } from './encoding';
import { type DeviceIdentity, generateIdentity, identityFromSeeds } from './identity';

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
}

interface StoredIdentityRecord {
  id: string;
  signSeedHex: string;
  boxSecHex: string;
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

export async function loadOrCreateDeviceIdentity(): Promise<DeviceIdentity> {
  const db = await openDB();
  try {
    const existing = await new Promise<StoredIdentityRecord | undefined>((resolve, reject) => {
      const tx = db.transaction(STORE_IDENTITY, 'readonly');
      const req = tx.objectStore(STORE_IDENTITY).get('self');
      req.onsuccess = () => resolve(req.result as StoredIdentityRecord | undefined);
      req.onerror = () => reject(req.error);
    });

    if (existing?.signSeedHex && existing?.boxSecHex) {
      return identityFromSeeds(fromHex(existing.signSeedHex), fromHex(existing.boxSecHex));
    }

    const fresh = generateIdentity();
    const rec: StoredIdentityRecord = {
      id: 'self',
      signSeedHex: toHex(fresh.signSec.slice(0, 32)),
      boxSecHex: toHex(fresh.boxSec),
      createdAt: Date.now(),
    };
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_IDENTITY, 'readwrite');
      tx.objectStore(STORE_IDENTITY).put(rec);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
    return fresh;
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
