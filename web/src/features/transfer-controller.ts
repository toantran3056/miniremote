import { Sha256Stream } from '../crypto/sha256';
import type { RtcClient } from '../rtc/session';
import {
  chooseChunkSize,
  createStreamingFileSink,
  decodeChunkFrame,
  detectSaveStrategy,
  type HostDirEntry,
  MAX_CONCURRENT_TRANSFERS,
  randomTransferIdHex,
  type StreamingFileSink,
  streamFileUpload,
  type TransferItem,
} from './files';

interface UploadTask {
  id: string;
  file: File;
}

interface DownloadTask {
  id: string;
  entry: HostDirEntry;
  pickerHandle?: FileSystemFileHandle;
}

interface ActiveDownloadState {
  id: string;
  sink: StreamingFileSink;
  hasher: Sha256Stream;
  dc: RTCDataChannel;
  startedAt: number;
  received: number;
  size: number;
  writeChain: Promise<void>;
  canceled: boolean;
}

/**
 * Coordinates queued uploads & downloads (max 2 concurrent) over dedicated per-file
 * WebRTC DataChannels without blocking `ctl` or holding large files in RAM.
 */
export class FileTransferController {
  private readonly getClient: () => RtcClient | null;
  private readonly onChange: (items: TransferItem[]) => void;

  private items = new Map<string, TransferItem>();
  private uploadQueue: UploadTask[] = [];
  private downloadQueue: DownloadTask[] = [];
  private activeCount = 0;

  private uploadReadyResolvers = new Map<string, { resolve: () => void; reject: (e: Error) => void }>();
  private uploadAckResolvers = new Map<string, { resolve: (savedName: string) => void; reject: (e: Error) => void }>();
  private canceledIds = new Set<string>();
  private activeDCs = new Map<string, RTCDataChannel>();
  private activeDownloads = new Map<string, ActiveDownloadState>();

  constructor(getClient: () => RtcClient | null, onChange: (items: TransferItem[]) => void) {
    this.getClient = getClient;
    this.onChange = onChange;
  }

  private emit(): void {
    this.onChange(Array.from(this.items.values()));
  }

  private patchItem(id: string, partial: Partial<TransferItem>): void {
    const cur = this.items.get(id);
    if (!cur) return;
    this.items.set(id, { ...cur, ...partial });
    this.emit();
  }

  enqueueUploads(files: FileList | File[]): void {
    const list = Array.from(files);
    for (const f of list) {
      const id = randomTransferIdHex();
      this.items.set(id, {
        id,
        dir: 'up',
        name: f.name,
        size: f.size,
        transferred: 0,
        status: 'queued',
        speedMBps: 0,
        etaSec: null,
      });
      this.uploadQueue.push({ id, file: f });
    }
    this.emit();
    this.pumpQueue();
  }

  async enqueueDownloads(entries: HostDirEntry[]): Promise<void> {
    const strategy = detectSaveStrategy();
    const pickerFn = (
      window as unknown as {
        showSaveFilePicker?: (opts: { suggestedName: string }) => Promise<FileSystemFileHandle>;
      }
    ).showSaveFilePicker;

    for (const entry of entries) {
      let handle: FileSystemFileHandle | undefined;
      if (strategy === 'fs-picker' && pickerFn) {
        try {
          handle = await pickerFn({ suggestedName: entry.name });
        } catch {
          // User canceled save picker for this file -> skip
          continue;
        }
      }
      const id = randomTransferIdHex();
      this.items.set(id, {
        id,
        dir: 'down',
        name: entry.name,
        remotePath: entry.path,
        size: entry.size,
        transferred: 0,
        status: 'queued',
        speedMBps: 0,
        etaSec: null,
      });
      this.downloadQueue.push({ id, entry, pickerHandle: handle });
    }
    this.emit();
    this.pumpQueue();
  }

  cancel(id: string): void {
    this.canceledIds.add(id);
    this.uploadQueue = this.uploadQueue.filter((t) => t.id !== id);
    this.downloadQueue = this.downloadQueue.filter((t) => t.id !== id);
    this.getClient()?.sendCtl({ t: 'fcancel', id });

    const dc = this.activeDCs.get(id);
    if (dc) {
      try {
        dc.close();
      } catch {
        // ignore
      }
      this.activeDCs.delete(id);
    }
    const dl = this.activeDownloads.get(id);
    if (dl) {
      dl.canceled = true;
      void dl.sink.abort();
      this.activeDownloads.delete(id);
    }
    const ready = this.uploadReadyResolvers.get(id);
    if (ready) {
      this.uploadReadyResolvers.delete(id);
      ready.reject(new Error('Đã huỷ'));
    }
    const ack = this.uploadAckResolvers.get(id);
    if (ack) {
      this.uploadAckResolvers.delete(id);
      ack.reject(new Error('Đã huỷ'));
    }
    this.patchItem(id, { status: 'canceled', speedMBps: 0, etaSec: null });
  }

  abortAllOnDisconnect(): void {
    for (const [id, item] of this.items.entries()) {
      if (item.status === 'active' || item.status === 'queued') {
        this.canceledIds.add(id);
        const dl = this.activeDownloads.get(id);
        if (dl) {
          dl.canceled = true;
          void dl.sink.abort();
          this.activeDownloads.delete(id);
        }
        this.patchItem(id, { status: 'error', error: 'Mất kết nối giữa chừng', speedMBps: 0, etaSec: null });
      }
    }
    this.uploadQueue = [];
    this.downloadQueue = [];
    this.activeDCs.clear();
  }

  handleControlMessage(msg: Record<string, unknown>): void {
    const id = String(msg.id ?? '');
    if (!id) return;

    switch (msg.t) {
      case 'fready':
      case 'fstart_ok': {
        const res = this.uploadReadyResolvers.get(id);
        if (res) {
          this.uploadReadyResolvers.delete(id);
          res.resolve();
        }
        break;
      }
      case 'fack': {
        const ack = this.uploadAckResolvers.get(id);
        if (ack) {
          this.uploadAckResolvers.delete(id);
          ack.resolve(String(msg.savedName ?? ''));
        }
        break;
      }
      case 'ferror': {
        const errMsg = String(msg.reason ?? msg.msg ?? 'Lỗi truyền tệp');
        const ready = this.uploadReadyResolvers.get(id);
        if (ready) {
          this.uploadReadyResolvers.delete(id);
          ready.reject(new Error(errMsg));
        }
        const ack = this.uploadAckResolvers.get(id);
        if (ack) {
          this.uploadAckResolvers.delete(id);
          ack.reject(new Error(errMsg));
        }
        const dl = this.activeDownloads.get(id);
        if (dl) {
          dl.canceled = true;
          void dl.sink.abort();
          this.activeDownloads.delete(id);
          this.activeCount = Math.max(0, this.activeCount - 1);
          this.pumpQueue();
        }
        this.patchItem(id, { status: 'error', error: errMsg, speedMBps: 0, etaSec: null });
        break;
      }
      case 'fend': {
        const expectedSha = String(msg.sha256 ?? '');
        const dl = this.activeDownloads.get(id);
        if (!dl) return;
        const finishDownload = async () => {
          // Wait for any trailing binary chunks on `fget-<id>` to arrive before finalizing
          const waitStart = Date.now();
          while (!dl.canceled && dl.received < dl.size && Date.now() - waitStart < 15_000) {
            await new Promise((r) => setTimeout(r, 20));
          }
          this.activeDownloads.delete(id);
          await dl.writeChain;
          try {
            if (dl.canceled) return;
            const gotSha = dl.hasher.digestHex();
            if (gotSha.toLowerCase() !== expectedSha.toLowerCase()) {
              await dl.sink.abort();
              this.patchItem(id, {
                status: 'error',
                error: 'Tệp bị lỗi khi truyền, hãy thử lại',
                speedMBps: 0,
                etaSec: null,
              });
            } else {
              const readyFile = await dl.sink.finish();
              this.patchItem(id, {
                status: 'done',
                transferred: dl.size,
                speedMBps: 0,
                etaSec: 0,
                readyFile: readyFile ?? undefined,
              });
            }
          } catch (e) {
            this.patchItem(id, {
              status: 'error',
              error: e instanceof Error ? e.message : String(e),
              speedMBps: 0,
              etaSec: null,
            });
          } finally {
            try {
              dl.dc.close();
            } catch {
              // ignore
            }
            this.activeDCs.delete(id);
            this.activeCount = Math.max(0, this.activeCount - 1);
            this.pumpQueue();
          }
        };
        void finishDownload();
        break;
      }
    }
  }

  private pumpQueue(): void {
    while (this.activeCount < MAX_CONCURRENT_TRANSFERS) {
      if (this.uploadQueue.length > 0) {
        const task = this.uploadQueue.shift()!;
        if (this.canceledIds.has(task.id)) continue;
        this.activeCount++;
        void this.runUpload(task);
      } else if (this.downloadQueue.length > 0) {
        const task = this.downloadQueue.shift()!;
        if (this.canceledIds.has(task.id)) continue;
        this.activeCount++;
        void this.runDownload(task);
      } else {
        break;
      }
    }
  }

  private async runUpload(task: UploadTask): Promise<void> {
    const client = this.getClient();
    if (!client) {
      this.patchItem(task.id, { status: 'error', error: 'Chưa kết nối tới Host' });
      this.activeCount = Math.max(0, this.activeCount - 1);
      this.pumpQueue();
      return;
    }

    const startedAt = performance.now();
    this.patchItem(task.id, { status: 'active' });

    const dc = client.createDataChannel(`file-${task.id}`);
    if (!dc) {
      this.patchItem(task.id, { status: 'error', error: 'Không tạo được kênh truyền tệp' });
      this.activeCount = Math.max(0, this.activeCount - 1);
      this.pumpQueue();
      return;
    }
    this.activeDCs.set(task.id, dc);

    try {
      const openPromise = new Promise<void>((resolve, reject) => {
        if (dc.readyState === 'open') {
          resolve();
          return;
        }
        const tmr = setTimeout(() => reject(new Error('Hết thời gian mở kênh tệp')), 15_000);
        dc.onopen = () => {
          clearTimeout(tmr);
          resolve();
        };
        dc.onerror = () => {
          clearTimeout(tmr);
          reject(new Error('Lỗi mở kênh tệp'));
        };
      });

      const readyPromise = new Promise<void>((resolve, reject) => {
        const tmr = setTimeout(() => {
          this.uploadReadyResolvers.delete(task.id);
          reject(new Error('Host không phản hồi fstart'));
        }, 15_000);
        this.uploadReadyResolvers.set(task.id, {
          resolve: () => {
            clearTimeout(tmr);
            resolve();
          },
          reject: (e) => {
            clearTimeout(tmr);
            reject(e);
          },
        });
      });

      client.sendCtl({ t: 'fstart', id: task.id, name: task.file.name, size: task.file.size });
      await Promise.all([openPromise, readyPromise]);

      const chunkSize = chooseChunkSize(client.getMaxMessageSize());
      let lastUI = 0;
      const uploadRes = await streamFileUpload(
        task.file,
        task.id,
        dc,
        chunkSize,
        () => this.canceledIds.has(task.id),
        (sent) => {
          const now = performance.now();
          if (now - lastUI > 150 || sent === task.file.size) {
            lastUI = now;
            const elapsedSec = Math.max(0.05, (now - startedAt) / 1000);
            const mbps = sent / (1024 * 1024) / elapsedSec;
            const remain = Math.max(0, task.file.size - sent);
            const eta = mbps > 0.01 ? Math.ceil(remain / (mbps * 1024 * 1024)) : null;
            this.patchItem(task.id, { transferred: sent, speedMBps: mbps, etaSec: eta });
          }
        },
      );

      const ackPromise = new Promise<string>((resolve, reject) => {
        const tmr = setTimeout(() => {
          this.uploadAckResolvers.delete(task.id);
          reject(new Error('Hết thời gian xác nhận SHA-256'));
        }, 30_000);
        this.uploadAckResolvers.set(task.id, {
          resolve: (savedName) => {
            clearTimeout(tmr);
            resolve(savedName);
          },
          reject: (e) => {
            clearTimeout(tmr);
            reject(e);
          },
        });
      });

      client.sendCtl({
        t: 'fend',
        id: task.id,
        sha256: uploadRes.sha256,
        bytes: uploadRes.totalBytes,
        chunks: uploadRes.totalChunks,
      });
      const savedName = await ackPromise;
      this.patchItem(task.id, {
        status: 'done',
        transferred: task.file.size,
        savedName: savedName || task.file.name,
        speedMBps: 0,
        etaSec: 0,
      });
    } catch (e) {
      if (!this.canceledIds.has(task.id)) {
        this.patchItem(task.id, {
          status: 'error',
          error: e instanceof Error ? e.message : String(e),
          speedMBps: 0,
          etaSec: null,
        });
      }
    } finally {
      try {
        dc.close();
      } catch {
        // ignore
      }
      this.activeDCs.delete(task.id);
      this.activeCount = Math.max(0, this.activeCount - 1);
      this.pumpQueue();
    }
  }

  private async runDownload(task: DownloadTask): Promise<void> {
    const client = this.getClient();
    if (!client) {
      this.patchItem(task.id, { status: 'error', error: 'Chưa kết nối tới Host' });
      this.activeCount = Math.max(0, this.activeCount - 1);
      this.pumpQueue();
      return;
    }

    this.patchItem(task.id, { status: 'active' });
    const strategy = detectSaveStrategy();
    let sink: StreamingFileSink;
    try {
      sink = await createStreamingFileSink(task.entry.name, strategy, task.pickerHandle);
    } catch (e) {
      this.patchItem(task.id, { status: 'error', error: e instanceof Error ? e.message : String(e) });
      this.activeCount = Math.max(0, this.activeCount - 1);
      this.pumpQueue();
      return;
    }

    const dc = client.createDataChannel(`fget-${task.id}`);
    if (!dc) {
      await sink.abort();
      this.patchItem(task.id, { status: 'error', error: 'Không tạo được kênh tải tệp' });
      this.activeCount = Math.max(0, this.activeCount - 1);
      this.pumpQueue();
      return;
    }
    this.activeDCs.set(task.id, dc);

    const state: ActiveDownloadState = {
      id: task.id,
      sink,
      hasher: new Sha256Stream(),
      dc,
      startedAt: performance.now(),
      received: 0,
      size: task.entry.size,
      writeChain: Promise.resolve(),
      canceled: false,
    };
    this.activeDownloads.set(task.id, state);

    let lastUI = 0;
    dc.onmessage = (ev) => {
      if (state.canceled || !(ev.data instanceof ArrayBuffer)) return;
      try {
        const { payload } = decodeChunkFrame(ev.data);
        const copy = new Uint8Array(payload);
        state.hasher.update(copy);
        state.received += copy.length;
        state.writeChain = state.writeChain.then(() => state.sink.write(copy));

        const now = performance.now();
        if (now - lastUI > 150 || state.received >= state.size) {
          lastUI = now;
          const elapsedSec = Math.max(0.05, (now - state.startedAt) / 1000);
          const mbps = state.received / (1024 * 1024) / elapsedSec;
          const remain = Math.max(0, state.size - state.received);
          const eta = mbps > 0.01 ? Math.ceil(remain / (mbps * 1024 * 1024)) : null;
          this.patchItem(task.id, { transferred: state.received, speedMBps: mbps, etaSec: eta });
        }
      } catch (e) {
        state.canceled = true;
        void state.sink.abort();
        this.patchItem(task.id, { status: 'error', error: e instanceof Error ? e.message : String(e) });
      }
    };

    client.sendCtl({ t: 'fget', id: task.id, path: task.entry.path });
  }
}
