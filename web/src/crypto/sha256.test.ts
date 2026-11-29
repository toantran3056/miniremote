import { createHash } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import { Sha256Stream, sha256 } from './sha256';

function hex(u8: Uint8Array): string {
  return Array.from(u8)
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

describe('Sha256Stream NIST vectors and arbitrary chunk splits', () => {
  it('matches official NIST FIPS 180-4 test vectors', () => {
    const vectors: Array<[string, string]> = [
      ['', 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'],
      ['abc', 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad'],
      [
        'abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq',
        '248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1',
      ],
      [
        'abcdefghbcdefghicdefghijdefghijkefghijklfghijklmghijklmnhijklmnoijklmnopjklmnopqklmnopqrlmnopqrsmnopqrstnopqrstu',
        'cf5b16a778af8380036ce59e7b0492370b249b11e8f07a51afac45037afee9d1',
      ],
    ];
    for (const [input, want] of vectors) {
      const bytes = new TextEncoder().encode(input);
      expect(hex(sha256(bytes))).toBe(want);
      const st = new Sha256Stream();
      st.update(bytes);
      expect(st.digestHex()).toBe(want);
    }
  });

  it('matches node:crypto across edge sizes and random unaligned chunk splits', () => {
    const sizes = [0, 1, 55, 56, 63, 64, 65, 127, 128, 129, 65535, 65536, 65537, 1024 * 1024 + 7];
    let seed = 0x12345678;
    const nextByte = () => {
      seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
      return (seed >>> 24) & 0xff;
    };

    for (const sz of sizes) {
      const data = new Uint8Array(sz);
      for (let i = 0; i < sz; i++) data[i] = nextByte();

      const want = createHash('sha256').update(data).digest('hex');

      // Split into deliberately unaligned chunks (e.g. 1, 7, 13, 63, 65, 1021, 16384...)
      const st = new Sha256Stream();
      let off = 0;
      const chunkSteps = [1, 7, 13, 63, 65, 127, 1021, 4093, 16381, 65536];
      let stepIdx = 0;
      while (off < sz) {
        const take = Math.min(sz - off, chunkSteps[stepIdx % chunkSteps.length]);
        // Pass a subarray with non-zero byteOffset to also exercise DataView(buffer, byteOffset, byteLength)
        st.update(data.subarray(off, off + take));
        off += take;
        stepIdx++;
      }
      expect(st.digestHex(), `size=${sz}`).toBe(want);
    }
  });
});
