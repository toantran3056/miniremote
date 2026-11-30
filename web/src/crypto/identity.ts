import nacl from 'tweetnacl';
import { bytesToUtf8, fromBase64Url, toBase64Url, toHex, utf8ToBytes } from './encoding';
import { sha256 } from './sha256';

export interface DeviceIdentity {
  signPub: Uint8Array; // 32 bytes
  signSec?: Uint8Array; // 64 bytes (only present on legacy fallback)
  boxPub: Uint8Array;  // 32 bytes
  boxSec?: Uint8Array;  // 32 bytes (only present on legacy fallback)
  signPrivateKey?: CryptoKey; // non-extractable Ed25519 CryptoKey
  boxPrivateKey?: CryptoKey;  // non-extractable X25519 CryptoKey
  nonExtractable?: boolean;
  /** When migrating a paired legacy device, holds the target non-extractable identity. */
  pendingUpgrade?: DeviceIdentity;
  signPubB64: string;
  boxPubB64: string;
  topic: string;
  hostId: string;
}

export function generateIdentity(): DeviceIdentity {
  const signSeed = nacl.randomBytes(32);
  const boxSec = nacl.randomBytes(32);
  return identityFromSeeds(signSeed, boxSec);
}

export function identityFromSeeds(signSeed: Uint8Array, boxSec: Uint8Array): DeviceIdentity {
  if (signSeed.length !== 32 || boxSec.length !== 32) {
    throw new Error('seeds must be 32 bytes');
  }
  const signKp = nacl.sign.keyPair.fromSeed(signSeed);
  const boxKp = nacl.box.keyPair.fromSecretKey(boxSec);
  const signPubB64 = toBase64Url(signKp.publicKey);
  const boxPubB64 = toBase64Url(boxKp.publicKey);
  return {
    signPub: signKp.publicKey,
    signSec: signKp.secretKey,
    boxPub: boxKp.publicKey,
    boxSec: boxKp.secretKey,
    signPubB64,
    boxPubB64,
    topic: topicFromPubB64(signPubB64),
    hostId: hostIdFromPub(signKp.publicKey),
  };
}

export function hostIdFromPub(signPub: Uint8Array): string {
  const digest = sha256(signPub);
  const view = new DataView(digest.buffer, digest.byteOffset, digest.byteLength);
  const num = view.getUint32(0, false) % 1_000_000_000;
  const s = num.toString().padStart(9, '0');
  return `${s.slice(0, 3)} ${s.slice(3, 6)} ${s.slice(6, 9)}`;
}

export function topicFromPub(signPub: Uint8Array): string {
  return topicFromPubB64(toBase64Url(signPub));
}

export function topicFromPubB64(signPubB64: string): string {
  const digest = sha256(utf8ToBytes(`miniremote/v1/${signPubB64}`));
  return toHex(digest.slice(0, 16));
}

export function decodePubKey32(b64: string): Uint8Array {
  const raw = fromBase64Url(b64);
  if (raw.length !== 32) {
    throw new Error(`invalid key length: got ${raw.length}, want 32`);
  }
  return raw;
}

export interface PairingCode {
  v: number;
  name: string;
  hostSignPub: string;
  hostBoxPub: string;
  pairToken: string;
  exp: number;
}

export function encodePairingCode(code: PairingCode): string {
  const payload = { ...code, v: code.v || 1 };
  return 'mr1:' + toBase64Url(utf8ToBytes(JSON.stringify(payload)));
}

export function decodePairingCode(
  input: string,
  opts?: { checkExpiry?: boolean; nowSec?: number },
): PairingCode {
  const trimmed = input.trim().replace(/^mr1:/, '');
  const raw = fromBase64Url(trimmed);
  const parsed = JSON.parse(bytesToUtf8(raw)) as PairingCode;
  if (
    parsed.v !== 1 ||
    !parsed.hostSignPub ||
    !parsed.hostBoxPub ||
    !parsed.pairToken
  ) {
    throw new Error('incomplete pairing code');
  }
  if (opts?.checkExpiry && parsed.exp) {
    const nowSec = opts.nowSec ?? Math.floor(Date.now() / 1000);
    if (nowSec > parsed.exp) {
      throw new Error('pairing code expired');
    }
  }
  return parsed;
}
