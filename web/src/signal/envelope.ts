import nacl from 'tweetnacl';
import { bytesToUtf8, fromBase64Url, toBase64Url, utf8ToBytes } from '../crypto/encoding';
import { decodePubKey32, type DeviceIdentity } from '../crypto/identity';
import { boxOpenAsync, boxSealAsync, signDetachedAsync } from '../crypto/webcrypto';

export const PROTOCOL_VERSION = 1;
export const DEFAULT_MAX_SKEW_SEC = 120;
export const DEFAULT_REPLAY_TTL_MS = 10 * 60 * 1000;

export interface Envelope {
  v: number;
  id: string;
  from: string;
  to: string;
  ts: number;
  nonce: string;
  box: string;
  sig: string;
  fromBox?: string;
}

export type EnvelopeErrorCode =
  | 'BAD_VERSION'
  | 'WRONG_TARGET'
  | 'EXPIRED'
  | 'BAD_SIGNATURE'
  | 'REPLAY'
  | 'UNTRUSTED'
  | 'DECRYPT_FAILED';

export class EnvelopeError extends Error {
  code: EnvelopeErrorCode;
  constructor(code: EnvelopeErrorCode, message: string) {
    super(message);
    this.code = code;
    this.name = 'EnvelopeError';
  }
}

export function canonicalString(env: Pick<Envelope, 'v' | 'id' | 'from' | 'to' | 'ts' | 'nonce' | 'box'>): string {
  return `${env.v}|${env.id}|${env.from}|${env.to}|${env.ts}|${env.nonce}|${env.box}`;
}

export interface SealOptions {
  id?: string;
  nonce?: Uint8Array;
  ts?: number;
  includeFromBox?: boolean;
}

export function sealEnvelope(
  sender: DeviceIdentity,
  recipientSignPubB64: string,
  recipientBoxPub: Uint8Array,
  plaintext: Uint8Array,
  opts?: SealOptions,
): Envelope {
  const id = opts?.id ?? toBase64Url(nacl.randomBytes(16));
  const nonce = opts?.nonce ?? nacl.randomBytes(24);
  if (nonce.length !== 24) {
    throw new Error('nonce must be 24 bytes');
  }
  const ts = opts?.ts ?? Math.floor(Date.now() / 1000);

  if (!sender.boxSec || !sender.signSec) {
    throw new Error('sealEnvelope requires raw keys; use sealEnvelopeAsync for WebCrypto keys');
  }
  const sealed = nacl.box(plaintext, nonce, recipientBoxPub, sender.boxSec);
  const env: Envelope = {
    v: PROTOCOL_VERSION,
    id,
    from: sender.signPubB64,
    to: recipientSignPubB64,
    ts,
    nonce: toBase64Url(nonce),
    box: toBase64Url(sealed),
    sig: '',
  };
  if (opts?.includeFromBox) {
    env.fromBox = sender.boxPubB64;
  }

  const sigBytes = nacl.sign.detached(utf8ToBytes(canonicalString(env)), sender.signSec);
  env.sig = toBase64Url(sigBytes);
  return env;
}

export async function sealEnvelopeAsync(
  sender: DeviceIdentity,
  recipientSignPubB64: string,
  recipientBoxPub: Uint8Array,
  plaintext: Uint8Array,
  opts?: SealOptions,
): Promise<Envelope> {
  const id = opts?.id ?? toBase64Url(nacl.randomBytes(16));
  const nonce = opts?.nonce ?? nacl.randomBytes(24);
  if (nonce.length !== 24) {
    throw new Error('nonce must be 24 bytes');
  }
  const ts = opts?.ts ?? Math.floor(Date.now() / 1000);

  const sealed = await boxSealAsync(sender, plaintext, nonce, recipientBoxPub);
  const env: Envelope = {
    v: PROTOCOL_VERSION,
    id,
    from: sender.signPubB64,
    to: recipientSignPubB64,
    ts,
    nonce: toBase64Url(nonce),
    box: toBase64Url(sealed),
    sig: '',
  };
  if (opts?.includeFromBox) {
    env.fromBox = sender.boxPubB64;
  }

  const sigBytes = await signDetachedAsync(sender, utf8ToBytes(canonicalString(env)));
  env.sig = toBase64Url(sigBytes);
  return env;
}

export class ReplayCache {
  private readonly ttlMs: number;
  private readonly seen = new Map<string, number>();

  constructor(ttlMs = DEFAULT_REPLAY_TTL_MS) {
    this.ttlMs = ttlMs;
  }

  checkAndAdd(id: string, nowMs: number): boolean {
    for (const [k, exp] of this.seen.entries()) {
      if (nowMs > exp) {
        this.seen.delete(k);
      }
    }
    if (this.seen.has(id)) {
      return true;
    }
    this.seen.set(id, nowMs + this.ttlMs);
    return false;
  }
}

export interface VerifierOptions {
  self: DeviceIdentity;
  lookupPeerBoxPub?: (senderSignPubB64: string) => Uint8Array | undefined;
  replayCache?: ReplayCache;
  now?: () => number; // epoch ms
  maxClockSkewSec?: number;
  allowUnpairedTypes?: Set<string>;
}

export class EnvelopeVerifier {
  private readonly self: DeviceIdentity;
  private readonly lookupPeerBoxPub?: (senderSignPubB64: string) => Uint8Array | undefined;
  private readonly replay: ReplayCache;
  private readonly now: () => number;
  private readonly maxClockSkewSec: number;
  private readonly allowUnpairedTypes: Set<string>;

  constructor(opts: VerifierOptions) {
    this.self = opts.self;
    this.lookupPeerBoxPub = opts.lookupPeerBoxPub;
    this.replay = opts.replayCache ?? new ReplayCache();
    this.now = opts.now ?? (() => Date.now());
    this.maxClockSkewSec = opts.maxClockSkewSec ?? DEFAULT_MAX_SKEW_SEC;
    this.allowUnpairedTypes =
      opts.allowUnpairedTypes ?? new Set(['pair', 'pwauth', 'pwproof']);
  }

  open(env: Envelope): { plaintext: Uint8Array; trusted: boolean } {
    if (!env || env.v !== PROTOCOL_VERSION) {
      throw new EnvelopeError('BAD_VERSION', 'unsupported envelope version');
    }
    if (env.to !== this.self.signPubB64) {
      throw new EnvelopeError('WRONG_TARGET', 'envelope target mismatch');
    }

    const nowMs = this.now();
    const nowSec = Math.floor(nowMs / 1000);
    if (Math.abs(nowSec - env.ts) > this.maxClockSkewSec) {
      throw new EnvelopeError('EXPIRED', 'envelope timestamp outside allowed window');
    }

    let senderPub: Uint8Array;
    let sigBytes: Uint8Array;
    try {
      senderPub = decodePubKey32(env.from);
      sigBytes = fromBase64Url(env.sig);
    } catch {
      throw new EnvelopeError('BAD_SIGNATURE', 'malformed sender or signature');
    }
    if (sigBytes.length !== nacl.sign.signatureLength) {
      throw new EnvelopeError('BAD_SIGNATURE', 'invalid signature length');
    }
    const sigOk = nacl.sign.detached.verify(
      utf8ToBytes(canonicalString(env)),
      sigBytes,
      senderPub,
    );
    if (!sigOk) {
      throw new EnvelopeError('BAD_SIGNATURE', 'invalid envelope signature');
    }

    if (this.replay.checkAndAdd(env.id, nowMs)) {
      throw new EnvelopeError('REPLAY', 'replayed envelope id');
    }

    let nonce: Uint8Array;
    let cipher: Uint8Array;
    try {
      nonce = fromBase64Url(env.nonce);
      cipher = fromBase64Url(env.box);
    } catch {
      throw new EnvelopeError('DECRYPT_FAILED', 'malformed nonce or box');
    }
    if (nonce.length !== nacl.box.nonceLength) {
      throw new EnvelopeError('DECRYPT_FAILED', 'invalid nonce length');
    }

    let trusted = false;
    let senderBoxPub = this.lookupPeerBoxPub?.(env.from);
    if (senderBoxPub) {
      trusted = true;
    } else {
      if (!env.fromBox) {
        throw new EnvelopeError('UNTRUSTED', 'sender not in allowlist');
      }
      try {
        senderBoxPub = decodePubKey32(env.fromBox);
      } catch {
        throw new EnvelopeError('UNTRUSTED', 'invalid fromBox');
      }
    }

    if (!this.self.boxSec) {
      throw new EnvelopeError('DECRYPT_FAILED', 'open() requires raw keys; use openAsync() for WebCrypto keys');
    }
    const plain = nacl.box.open(cipher, nonce, senderBoxPub, this.self.boxSec);
    if (!plain) {
      throw new EnvelopeError('DECRYPT_FAILED', 'failed to decrypt envelope box');
    }

    if (!trusted) {
      this.checkUnpairedPayload(plain, env.fromBox);
    }

    return { plaintext: plain, trusted };
  }

  async openAsync(env: Envelope): Promise<{ plaintext: Uint8Array; trusted: boolean }> {
    if (!env || env.v !== PROTOCOL_VERSION) {
      throw new EnvelopeError('BAD_VERSION', 'unsupported envelope version');
    }
    if (env.to !== this.self.signPubB64) {
      throw new EnvelopeError('WRONG_TARGET', 'envelope target mismatch');
    }

    const nowMs = this.now();
    const nowSec = Math.floor(nowMs / 1000);
    if (Math.abs(nowSec - env.ts) > this.maxClockSkewSec) {
      throw new EnvelopeError('EXPIRED', 'envelope timestamp outside allowed window');
    }

    let senderPub: Uint8Array;
    let sigBytes: Uint8Array;
    try {
      senderPub = decodePubKey32(env.from);
      sigBytes = fromBase64Url(env.sig);
    } catch {
      throw new EnvelopeError('BAD_SIGNATURE', 'malformed sender or signature');
    }
    if (sigBytes.length !== nacl.sign.signatureLength) {
      throw new EnvelopeError('BAD_SIGNATURE', 'invalid signature length');
    }
    const sigOk = nacl.sign.detached.verify(
      utf8ToBytes(canonicalString(env)),
      sigBytes,
      senderPub,
    );
    if (!sigOk) {
      throw new EnvelopeError('BAD_SIGNATURE', 'invalid envelope signature');
    }

    if (this.replay.checkAndAdd(env.id, nowMs)) {
      throw new EnvelopeError('REPLAY', 'replayed envelope id');
    }

    let nonce: Uint8Array;
    let cipher: Uint8Array;
    try {
      nonce = fromBase64Url(env.nonce);
      cipher = fromBase64Url(env.box);
    } catch {
      throw new EnvelopeError('DECRYPT_FAILED', 'malformed nonce or box');
    }
    if (nonce.length !== nacl.box.nonceLength) {
      throw new EnvelopeError('DECRYPT_FAILED', 'invalid nonce length');
    }

    let trusted = false;
    let senderBoxPub = this.lookupPeerBoxPub?.(env.from);
    if (senderBoxPub) {
      trusted = true;
    } else {
      if (!env.fromBox) {
        throw new EnvelopeError('UNTRUSTED', 'sender not in allowlist');
      }
      try {
        senderBoxPub = decodePubKey32(env.fromBox);
      } catch {
        throw new EnvelopeError('UNTRUSTED', 'invalid fromBox');
      }
    }

    const plain = await boxOpenAsync(this.self, cipher, nonce, senderBoxPub);
    if (!plain) {
      throw new EnvelopeError('DECRYPT_FAILED', 'failed to decrypt envelope box');
    }

    if (!trusted) {
      this.checkUnpairedPayload(plain, env.fromBox);
    }

    return { plaintext: plain, trusted };
  }

  private checkUnpairedPayload(plain: Uint8Array, fromBox?: string): void {
    let parsed: { type?: string; ctrlBoxPub?: string };
    try {
      parsed = JSON.parse(bytesToUtf8(plain));
    } catch {
      throw new EnvelopeError('UNTRUSTED', 'unpaired payload not valid JSON');
    }
    if (!parsed.type || !this.allowUnpairedTypes.has(parsed.type) || parsed.ctrlBoxPub !== fromBox) {
      throw new EnvelopeError('UNTRUSTED', 'unpaired message type not permitted');
    }
  }
}
