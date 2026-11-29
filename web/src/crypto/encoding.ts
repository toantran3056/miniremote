// Base64URL (RFC 4648 §5, no padding) and hex utilities matching Go's base64.RawURLEncoding.

const B64_CHARS = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
const B64_LOOKUP = new Uint8Array(128).fill(255);
for (let i = 0; i < B64_CHARS.length; i++) {
  B64_LOOKUP[B64_CHARS.charCodeAt(i)] = i;
}

export function toBase64Url(bytes: Uint8Array): string {
  let out = '';
  let i = 0;
  for (; i + 2 < bytes.length; i += 3) {
    const n = (bytes[i] << 16) | (bytes[i + 1] << 8) | bytes[i + 2];
    out +=
      B64_CHARS[(n >>> 18) & 63] +
      B64_CHARS[(n >>> 12) & 63] +
      B64_CHARS[(n >>> 6) & 63] +
      B64_CHARS[n & 63];
  }
  const rem = bytes.length - i;
  if (rem === 1) {
    const n = bytes[i] << 16;
    out += B64_CHARS[(n >>> 18) & 63] + B64_CHARS[(n >>> 12) & 63];
  } else if (rem === 2) {
    const n = (bytes[i] << 16) | (bytes[i + 1] << 8);
    out +=
      B64_CHARS[(n >>> 18) & 63] +
      B64_CHARS[(n >>> 12) & 63] +
      B64_CHARS[(n >>> 6) & 63];
  }
  return out;
}

export function fromBase64Url(str: string): Uint8Array {
  if (str.length % 4 === 1) {
    throw new Error('invalid base64url length');
  }
  const outLen = Math.floor((str.length * 3) / 4);
  const out = new Uint8Array(outLen);
  let outIdx = 0;
  let i = 0;

  const val = (ch: number): number => {
    if (ch >= 128 || B64_LOOKUP[ch] === 255) {
      throw new Error('invalid base64url character');
    }
    return B64_LOOKUP[ch];
  };

  while (i + 3 < str.length) {
    const n =
      (val(str.charCodeAt(i)) << 18) |
      (val(str.charCodeAt(i + 1)) << 12) |
      (val(str.charCodeAt(i + 2)) << 6) |
      val(str.charCodeAt(i + 3));
    out[outIdx++] = (n >>> 16) & 0xff;
    out[outIdx++] = (n >>> 8) & 0xff;
    out[outIdx++] = n & 0xff;
    i += 4;
  }

  const rem = str.length - i;
  if (rem === 2) {
    const n = (val(str.charCodeAt(i)) << 18) | (val(str.charCodeAt(i + 1)) << 12);
    out[outIdx++] = (n >>> 16) & 0xff;
  } else if (rem === 3) {
    const n =
      (val(str.charCodeAt(i)) << 18) |
      (val(str.charCodeAt(i + 1)) << 12) |
      (val(str.charCodeAt(i + 2)) << 6);
    out[outIdx++] = (n >>> 16) & 0xff;
    out[outIdx++] = (n >>> 8) & 0xff;
  }
  return out;
}

export function toHex(bytes: Uint8Array): string {
  let out = '';
  for (let i = 0; i < bytes.length; i++) {
    out += bytes[i].toString(16).padStart(2, '0');
  }
  return out;
}

export function fromHex(hex: string): Uint8Array {
  if (hex.length % 2 !== 0) {
    throw new Error('invalid hex length');
  }
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < out.length; i++) {
    out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

export function utf8ToBytes(s: string): Uint8Array {
  return textEncoder.encode(s);
}

export function bytesToUtf8(b: Uint8Array): string {
  return textDecoder.decode(b);
}
