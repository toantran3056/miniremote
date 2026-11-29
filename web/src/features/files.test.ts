import { describe, expect, it } from 'vitest';
import { toHex } from '../crypto/encoding';
import { Sha256Stream, sha256 } from '../crypto/sha256';
import {
  type ChunkChannelLike,
  chooseChunkSize,
  decodeChunkFrame,
  detectSaveStrategy,
  encodeChunkFrame,
  HIGH_WATER_BYTES,
  LOW_WATER_BYTES,
  streamFileUpload,
} from './files';

describe('Streaming SHA-256 & File Chunking', () => {
  it('Sha256Stream matches one-shot sha256 across arbitrary chunk splits', () => {
    const data = new Uint8Array(130_000);
    for (let i = 0; i < data.length; i++) data[i] = (i * 31) & 0xff;

    const expected = toHex(sha256(data));
    const stream = new Sha256Stream();
    stream.update(data.subarray(0, 17));
    stream.update(data.subarray(17, 65_555));
    stream.update(data.subarray(65_555));
    expect(stream.digestHex()).toBe(expected);
  });

  it('encodes/decodes binary chunk frames and chooses 64KB vs 16KB by SCTP maxMessageSize', () => {
    const id = '0123456789abcdef0123456789abcdef';
    const payload = new Uint8Array([1, 2, 3, 4, 5]);
    const frame = encodeChunkFrame(id, 42, payload);
    const dec = decodeChunkFrame(frame);
    expect(dec.idHex).toBe(id);
    expect(dec.seq).toBe(42);
    expect(Array.from(dec.payload)).toEqual([1, 2, 3, 4, 5]);

    expect(chooseChunkSize(262144)).toBe(65536);
    expect(chooseChunkSize(32768)).toBe(16384);
  });

  it('streamFileUpload pauses on >4MB backpressure and resumes on bufferedamountlow', async () => {
    const size = 200 * 1024; // 200 KB
    const buf = new Uint8Array(size);
    for (let i = 0; i < size; i++) buf[i] = i & 0xff;
    const blob = new Blob([buf]);
    const id = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';

    const sentFrames: Uint8Array[] = [];
    const listeners = new Set<() => void>();
    let pausedCount = 0;

    const mockDC: ChunkChannelLike = {
      readyState: 'open',
      bufferedAmount: 0,
      bufferedAmountLowThreshold: 0,
      send(data) {
        sentFrames.push(new Uint8Array(data instanceof Uint8Array ? data : new Uint8Array(data)));
        // Simulate buffer filling above 4 MB on chunk 2, then draining asynchronously
        if (sentFrames.length === 2) {
          this.bufferedAmount = HIGH_WATER_BYTES + 1024;
          pausedCount++;
          setTimeout(() => {
            this.bufferedAmount = 0;
            for (const fn of listeners) fn();
          }, 15);
        }
      },
      addEventListener(_type, cb) {
        listeners.add(cb);
      },
      removeEventListener(_type, cb) {
        listeners.delete(cb);
      },
    };

    const res = await streamFileUpload(blob, id, mockDC, 64 * 1024, () => false);
    expect(pausedCount).toBe(1);
    expect(sentFrames.length).toBe(4);
    expect(res.totalBytes).toBe(size);
    expect(res.totalChunks).toBe(4);
    expect(res.sha256).toBe(toHex(sha256(buf)));
  });

  it('detects platform save strategy accurately', () => {
    expect(detectSaveStrategy({ hasShowSaveFilePicker: true, hasOPFS: true, isIOS: false })).toBe('fs-picker');
    expect(detectSaveStrategy({ hasShowSaveFilePicker: false, hasOPFS: true, isIOS: true })).toBe('opfs-share');
    expect(detectSaveStrategy({ hasShowSaveFilePicker: false, hasOPFS: true, isIOS: false })).toBe('opfs-download');
    expect(detectSaveStrategy({ hasShowSaveFilePicker: false, hasOPFS: false, isIOS: false })).toBe('blob');
  });
});
