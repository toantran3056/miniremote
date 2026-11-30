import nacl from 'tweetnacl';
import { toBase64Url } from './encoding';
import { type DeviceIdentity, hostIdFromPub, topicFromPubB64 } from './identity';

let cachedSupport: boolean | null = null;

/**
 * Feature-detects non-extractable WebCrypto Ed25519 + X25519 support
 * (Chrome 113+ on Windows/Android, Safari 17+ on iOS/macOS, Firefox 130+, Node 22+).
 */
export async function supportsNonExtractableWebCrypto(): Promise<boolean> {
  if (cachedSupport !== null) return cachedSupport;
  try {
    if (typeof crypto === 'undefined' || !crypto.subtle) {
      cachedSupport = false;
      return false;
    }
    const ed = (await crypto.subtle.generateKey('Ed25519', false, ['sign', 'verify'])) as CryptoKeyPair;
    const x = (await crypto.subtle.generateKey('X25519', false, ['deriveBits'])) as CryptoKeyPair;
    if (!ed?.privateKey || !x?.privateKey) {
      cachedSupport = false;
      return false;
    }
    if (ed.privateKey.extractable !== false || x.privateKey.extractable !== false) {
      cachedSupport = false;
      return false;
    }
    // Verify raw public key export works (32 bytes each)
    const edPub = new Uint8Array(await crypto.subtle.exportKey('raw', ed.publicKey));
    const xPub = new Uint8Array(await crypto.subtle.exportKey('raw', x.publicKey));
    cachedSupport = edPub.length === 32 && xPub.length === 32;
    return cachedSupport;
  } catch {
    cachedSupport = false;
    return false;
  }
}

/**
 * Generates a Controller identity whose private keys are non-extractable CryptoKeys.
 * Malicious JS injected later can never export or exfiltrate the raw private key bytes.
 */
export async function generateWebCryptoIdentity(): Promise<DeviceIdentity> {
  const ed = (await crypto.subtle.generateKey('Ed25519', false, ['sign', 'verify'])) as CryptoKeyPair;
  const x = (await crypto.subtle.generateKey('X25519', false, ['deriveBits'])) as CryptoKeyPair;
  const signPub = new Uint8Array(await crypto.subtle.exportKey('raw', ed.publicKey));
  const boxPub = new Uint8Array(await crypto.subtle.exportKey('raw', x.publicKey));
  return buildWebCryptoIdentity(signPub, boxPub, ed.privateKey, x.privateKey);
}

export function buildWebCryptoIdentity(
  signPub: Uint8Array,
  boxPub: Uint8Array,
  signPrivateKey: CryptoKey,
  boxPrivateKey: CryptoKey,
): DeviceIdentity {
  const signPubB64 = toBase64Url(signPub);
  const boxPubB64 = toBase64Url(boxPub);
  return {
    signPub,
    boxPub,
    signPrivateKey,
    boxPrivateKey,
    nonExtractable: true,
    signPubB64,
    boxPubB64,
    topic: topicFromPubB64(signPubB64),
    hostId: hostIdFromPub(signPub),
  };
}

/**
 * Standard NaCl HSalsa20(key32, zero16) used by nacl.box.before to derive the
 * 32-byte XSalsa20-Poly1305 shared key from a raw 32-byte X25519 DH secret.
 * Matches TweetNaCl and Go golang.org/x/crypto/nacl/box bit-for-bit.
 */
export function hsalsa20ZeroNonce(key32: Uint8Array): Uint8Array {
  if (key32.length !== 32) {
    throw new Error('hsalsa20 key must be 32 bytes');
  }
  const dv = new DataView(key32.buffer, key32.byteOffset, 32);
  let x0 = 0x61707865; // "expa"
  let x1 = dv.getUint32(0, true);
  let x2 = dv.getUint32(4, true);
  let x3 = dv.getUint32(8, true);
  let x4 = dv.getUint32(12, true);
  let x5 = 0x3320646e; // "nd 3"
  let x6 = 0;
  let x7 = 0;
  let x8 = 0;
  let x9 = 0;
  let x10 = 0x79622d32; // "2-by"
  let x11 = dv.getUint32(16, true);
  let x12 = dv.getUint32(20, true);
  let x13 = dv.getUint32(24, true);
  let x14 = dv.getUint32(28, true);
  let x15 = 0x6b206574; // "te k"

  const rotl = (v: number, c: number) => (v << c) | (v >>> (32 - c));

  for (let i = 0; i < 10; i++) {
    // Column rounds
    x4 ^= rotl((x0 + x12) | 0, 7);
    x8 ^= rotl((x4 + x0) | 0, 9);
    x12 ^= rotl((x8 + x4) | 0, 13);
    x0 ^= rotl((x12 + x8) | 0, 18);

    x9 ^= rotl((x5 + x1) | 0, 7);
    x13 ^= rotl((x9 + x5) | 0, 9);
    x1 ^= rotl((x13 + x9) | 0, 13);
    x5 ^= rotl((x1 + x13) | 0, 18);

    x14 ^= rotl((x10 + x6) | 0, 7);
    x2 ^= rotl((x14 + x10) | 0, 9);
    x6 ^= rotl((x2 + x14) | 0, 13);
    x10 ^= rotl((x6 + x2) | 0, 18);

    x3 ^= rotl((x15 + x11) | 0, 7);
    x7 ^= rotl((x3 + x15) | 0, 9);
    x11 ^= rotl((x7 + x3) | 0, 13);
    x15 ^= rotl((x11 + x7) | 0, 18);

    // Row rounds
    x1 ^= rotl((x0 + x3) | 0, 7);
    x2 ^= rotl((x1 + x0) | 0, 9);
    x3 ^= rotl((x2 + x1) | 0, 13);
    x0 ^= rotl((x3 + x2) | 0, 18);

    x6 ^= rotl((x5 + x4) | 0, 7);
    x7 ^= rotl((x6 + x5) | 0, 9);
    x4 ^= rotl((x7 + x6) | 0, 13);
    x5 ^= rotl((x4 + x7) | 0, 18);

    x11 ^= rotl((x10 + x9) | 0, 7);
    x8 ^= rotl((x11 + x10) | 0, 9);
    x9 ^= rotl((x8 + x11) | 0, 13);
    x10 ^= rotl((x9 + x8) | 0, 18);

    x12 ^= rotl((x15 + x14) | 0, 7);
    x13 ^= rotl((x12 + x15) | 0, 9);
    x14 ^= rotl((x13 + x12) | 0, 13);
    x15 ^= rotl((x14 + x13) | 0, 18);
  }

  const out = new Uint8Array(32);
  const outDv = new DataView(out.buffer);
  outDv.setUint32(0, x0, true);
  outDv.setUint32(4, x5, true);
  outDv.setUint32(8, x10, true);
  outDv.setUint32(12, x15, true);
  outDv.setUint32(16, x6, true);
  outDv.setUint32(20, x7, true);
  outDv.setUint32(24, x8, true);
  outDv.setUint32(28, x9, true);
  return out;
}

async function deriveSharedBoxKey(myBoxPrivateKey: CryptoKey, peerBoxPub32: Uint8Array): Promise<Uint8Array> {
  const peerCopy = new Uint8Array(peerBoxPub32);
  const peerKey = await crypto.subtle.importKey('raw', peerCopy, 'X25519', false, []);
  const rawSecret = new Uint8Array(
    await crypto.subtle.deriveBits({ name: 'X25519', public: peerKey }, myBoxPrivateKey, 256),
  );
  return hsalsa20ZeroNonce(rawSecret);
}

export async function signDetachedAsync(identity: DeviceIdentity, data: Uint8Array): Promise<Uint8Array> {
  if (identity.signPrivateKey) {
    const copy = new Uint8Array(data);
    const sig = await crypto.subtle.sign('Ed25519', identity.signPrivateKey, copy);
    return new Uint8Array(sig);
  }
  if (!identity.signSec) {
    throw new Error('identity has neither WebCrypto signPrivateKey nor raw signSec');
  }
  return nacl.sign.detached(data, identity.signSec);
}

export async function boxSealAsync(
  identity: DeviceIdentity,
  plaintext: Uint8Array,
  nonce: Uint8Array,
  recipientBoxPub: Uint8Array,
): Promise<Uint8Array> {
  if (identity.boxPrivateKey) {
    const shared = await deriveSharedBoxKey(identity.boxPrivateKey, recipientBoxPub);
    return nacl.box.after(plaintext, nonce, shared);
  }
  if (!identity.boxSec) {
    throw new Error('identity has neither WebCrypto boxPrivateKey nor raw boxSec');
  }
  return nacl.box(plaintext, nonce, recipientBoxPub, identity.boxSec);
}

export async function boxOpenAsync(
  identity: DeviceIdentity,
  cipher: Uint8Array,
  nonce: Uint8Array,
  senderBoxPub: Uint8Array,
): Promise<Uint8Array | null> {
  if (identity.boxPrivateKey) {
    const shared = await deriveSharedBoxKey(identity.boxPrivateKey, senderBoxPub);
    return nacl.box.open.after(cipher, nonce, shared);
  }
  if (!identity.boxSec) {
    throw new Error('identity has neither WebCrypto boxPrivateKey nor raw boxSec');
  }
  return nacl.box.open(cipher, nonce, senderBoxPub, identity.boxSec);
}
