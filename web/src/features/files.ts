import { fromHex, toHex } from '../crypto/encoding';
import { Sha256Stream } from '../crypto/sha256';

function isIOSUserAgent(): boolean {
  if (typeof navigator === 'undefined') return false;
  const ua = navigator.userAgent || '';
  if (/iPhone|iPad|iPod/i.test(ua)) return true;
  return navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1;
}

export const CHUNK_HEADER_SIZE = 20; // 16B id + 4B uint32 BE seq
export const CHUNK_SIZE_64K = 64 * 1024;
export const CHUNK_SIZE_16K = 16 * 1024;
export const HIGH_WATER_BYTES = 4 * 1024 * 1024;
export const LOW_WATER_BYTES = 1 * 1024 * 1024;
export const MAX_CONCURRENT_TRANSFERS = 2;
export const IOS_SAFE_FILE_BYTES = 200 * 1024 * 1024; // 200 MB safe threshold on iOS OPFS/Share

export type SaveStrategy = 'fs-picker' | 'opfs-share' | 'opfs-download' | 'blob';

export interface HostDirEntry {
  name: string;
  path: string;
  isDir: boolean;
  size: number;
  modTime: number;
}

export interface TransferItem {
  id: string;
  dir: 'up' | 'down';
  name: string;
  remotePath?: string;
  size: number;
  transferred: number;
  status: 'queued' | 'active' | 'done' | 'error' | 'canceled';
  error?: string;
  speedMBps: number;
  etaSec: number | null;
  savedName?: string;
  readyFile?: File; // Available on iOS/OPFS/Blob for 1-tap Share or Save
}

export interface ChunkChannelLike {
  readyState: string;
  bufferedAmount: number;
  bufferedAmountLowThreshold: number;
  send(data: ArrayBuffer | Uint8Array): void;
  addEventListener(type: string, cb: () => void): void;
  removeEventListener(type: string, cb: () => void): void;
}

export function randomTransferIdHex(): string {
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  return toHex(b);
}

export function chooseChunkSize(maxMessageSize?: number): number {
  if (!maxMessageSize || maxMessageSize >= CHUNK_SIZE_64K + CHUNK_HEADER_SIZE) {
    return CHUNK_SIZE_64K;
  }
  if (maxMessageSize >= CHUNK_SIZE_16K + CHUNK_HEADER_SIZE) {
    return CHUNK_SIZE_16K;
  }
  return Math.max(4096, maxMessageSize - CHUNK_HEADER_SIZE);
}

export function encodeChunkFrame(idHex: string, seq: number, payload: Uint8Array): Uint8Array {
  const idBytes = fromHex(idHex);
  const frame = new Uint8Array(CHUNK_HEADER_SIZE + payload.length);
  frame.set(idBytes.subarray(0, 16), 0);
  const view = new DataView(frame.buffer);
  view.setUint32(16, seq >>> 0, false);
  frame.set(payload, 20);
  return frame;
}

export function decodeChunkFrame(buf: ArrayBuffer | Uint8Array): {
  idHex: string;
  seq: number;
  payload: Uint8Array;
} {
  const bytes = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  if (bytes.length < CHUNK_HEADER_SIZE) {
    throw new Error('file chunk frame too short');
  }
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  return {
    idHex: toHex(bytes.subarray(0, 16)),
    seq: view.getUint32(16, false),
    payload: bytes.subarray(20),
  };
}

export function detectSaveStrategy(env?: {
  hasShowSaveFilePicker?: boolean;
  hasOPFS?: boolean;
  isIOS?: boolean;
}): SaveStrategy {
  const hasPicker =
    env?.hasShowSaveFilePicker ??
    (typeof window !== 'undefined' && typeof (window as unknown as { showSaveFilePicker?: unknown }).showSaveFilePicker === 'function');
  const hasOPFS =
    env?.hasOPFS ??
    (typeof navigator !== 'undefined' && typeof navigator.storage?.getDirectory === 'function');
  const ios = env?.isIOS ?? isIOSUserAgent();

  if (hasPicker && !ios) return 'fs-picker';
  if (hasOPFS) return ios ? 'opfs-share' : 'opfs-download';
  return 'blob';
}

export interface StreamingFileSink {
  write(chunk: Uint8Array): Promise<void>;
  finish(): Promise<File | null>;
  abort(): Promise<void>;
}

/**
 * Creates a platform-appropriate streaming file sink so large downloads never live in RAM.
 */
export async function createStreamingFileSink(
  fileName: string,
  strategy: SaveStrategy,
  preOpenedPickerHandle?: FileSystemFileHandle,
): Promise<StreamingFileSink> {
  if (strategy === 'fs-picker' && preOpenedPickerHandle) {
    const writable = await preOpenedPickerHandle.createWritable();
    return {
      async write(chunk) {
        await writable.write(chunk as unknown as BufferSource);
      },
      async finish() {
        await writable.close();
        return null;
      },
      async abort() {
        try {
          await writable.abort();
        } catch {
          // ignore
        }
      },
    };
  }

  if ((strategy === 'opfs-share' || strategy === 'opfs-download') && navigator.storage?.getDirectory) {
    const root = await navigator.storage.getDirectory();
    const tmpName = `mr-${Date.now()}-${Math.random().toString(16).slice(2, 8)}-${fileName.replace(/[^\w.-]/g, '_')}`;
    const handle = await root.getFileHandle(tmpName, { create: true });
    const writable = await handle.createWritable();
    return {
      async write(chunk) {
        await writable.write(chunk as unknown as BufferSource);
      },
      async finish() {
        await writable.close();
        const rawFile = await handle.getFile();
        return new File([rawFile], fileName, { type: rawFile.type || 'application/octet-stream' });
      },
      async abort() {
        try {
          await writable.abort();
        } catch {
          // ignore
        }
        try {
          await root.removeEntry(tmpName);
        } catch {
          // ignore
        }
      },
    };
  }

  // Fallback for environments without OPFS / File System Access API
  const parts: BlobPart[] = [];
  return {
    async write(chunk) {
      parts.push(new Uint8Array(chunk));
    },
    async finish() {
      return new File(parts, fileName, { type: 'application/octet-stream' });
    },
    async abort() {
      parts.length = 0;
    },
  };
}

export interface UploadStreamResult {
  sha256: string;
  totalBytes: number;
  totalChunks: number;
}

/**
 * Streams a File over a dedicated DataChannel with 4 MB high-water / 1 MB low-water backpressure
 * and incremental SHA-256 hashing (zero full-file RAM buffering).
 * Always hashes the exact bytes sent in order and drains bufferedAmount before resolving.
 */
export async function streamFileUpload(
  file: Blob,
  idHex: string,
  dc: ChunkChannelLike,
  chunkSize: number,
  isCanceled: () => boolean,
  onProgress?: (sentBytes: number) => void,
): Promise<UploadStreamResult> {
  dc.bufferedAmountLowThreshold = LOW_WATER_BYTES;
  const hasher = new Sha256Stream();
  let offset = 0;
  let seq = 0;
  let totalBytes = 0;

  while (offset < file.size) {
    if (isCanceled()) throw new Error('Đã huỷ truyền tệp');
    if (dc.readyState !== 'open') throw new Error('Kênh truyền tệp đã đóng');

    if (dc.bufferedAmount > HIGH_WATER_BYTES) {
      await new Promise<void>((resolve, reject) => {
        const timer = setInterval(() => {
          if (isCanceled() || dc.readyState !== 'open') {
            cleanup();
            reject(new Error('Truyền tệp bị ngắt'));
          } else if (dc.bufferedAmount <= LOW_WATER_BYTES) {
            cleanup();
            resolve();
          }
        }, 50);
        const onLow = () => {
          cleanup();
          resolve();
        };
        const cleanup = () => {
          clearInterval(timer);
          dc.removeEventListener('bufferedamountlow', onLow);
        };
        dc.addEventListener('bufferedamountlow', onLow);
      });
    }

    const end = Math.min(file.size, offset + chunkSize);
    const sliceBuf = await file.slice(offset, end).arrayBuffer();
    const bytes = new Uint8Array(sliceBuf);
    if (bytes.length === 0) {
      break;
    }
    hasher.update(bytes);
    const frame = encodeChunkFrame(idHex, seq, bytes);
    dc.send(frame);
    offset += bytes.length;
    totalBytes += bytes.length;
    seq++;
    onProgress?.(totalBytes);
  }

  // Drain the DataChannel send buffer before signaling `fend` on `ctl`
  const drainStart = Date.now();
  while (dc.bufferedAmount > 0 && dc.readyState === 'open' && !isCanceled() && Date.now() - drainStart < 15_000) {
    await new Promise((r) => setTimeout(r, 20));
  }

  return {
    sha256: hasher.digestHex(),
    totalBytes,
    totalChunks: seq,
  };
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}
