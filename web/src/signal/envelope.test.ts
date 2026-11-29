import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';
import { bytesToUtf8, fromHex, utf8ToBytes } from '../crypto/encoding';
import { decodePairingCode, encodePairingCode, identityFromSeeds } from '../crypto/identity';
import { type Envelope, EnvelopeError, EnvelopeVerifier, sealEnvelope } from './envelope';

interface ActorVector {
  signSeedHex: string;
  boxSecHex: string;
  signPubB64: string;
  boxPubB64: string;
  hostId: string;
  topic: string;
}

interface VectorFile {
  version: number;
  nowUnix: number;
  host: ActorVector;
  controller: ActorVector;
  stranger: ActorVector;
  validPingPlain: string;
  validPingId: string;
  validPingNonceHex: string;
  validPingEnvelope: Envelope;
  validPairPlain: string;
  validPairEnvelope: Envelope;
  expiredEnvelope: Envelope;
  futureEnvelope: Envelope;
  badSigEnvelope: Envelope;
  untrustedPingEnvelope: Envelope;
}

const vectorPath = resolve(__dirname, '../../../protocol/testvectors/envelope_v1.json');
const vectors: VectorFile = JSON.parse(readFileSync(vectorPath, 'utf8'));

describe('Cross-language Identity & Signaling Envelope (Go <-> TS)', () => {
  const host = identityFromSeeds(
    fromHex(vectors.host.signSeedHex),
    fromHex(vectors.host.boxSecHex),
  );
  const ctrl = identityFromSeeds(
    fromHex(vectors.controller.signSeedHex),
    fromHex(vectors.controller.boxSecHex),
  );

  it('derives identical public keys, Host ID, and topic as Go', () => {
    expect(host.signPubB64).toBe(vectors.host.signPubB64);
    expect(host.boxPubB64).toBe(vectors.host.boxPubB64);
    expect(host.hostId).toBe(vectors.host.hostId);
    expect(host.topic).toBe(vectors.host.topic);

    expect(ctrl.signPubB64).toBe(vectors.controller.signPubB64);
    expect(ctrl.boxPubB64).toBe(vectors.controller.boxPubB64);
    expect(ctrl.topic).toBe(vectors.controller.topic);
  });

  it('seals identical ciphertext and signature byte-for-byte as Go', () => {
    const sealed = sealEnvelope(
      ctrl,
      host.signPubB64,
      host.boxPub,
      utf8ToBytes(vectors.validPingPlain),
      {
        id: vectors.validPingId,
        nonce: fromHex(vectors.validPingNonceHex),
        ts: vectors.nowUnix,
      },
    );
    expect(sealed.box).toBe(vectors.validPingEnvelope.box);
    expect(sealed.sig).toBe(vectors.validPingEnvelope.sig);
    expect(sealed.nonce).toBe(vectors.validPingEnvelope.nonce);
  });

  it('opens valid Go-generated envelope and rejects replay, expiry, bad sig, untrusted', () => {
    const trusted = new Map<string, Uint8Array>([[ctrl.signPubB64, ctrl.boxPub]]);
    const verifier = new EnvelopeVerifier({
      self: host,
      lookupPeerBoxPub: (pub) => trusted.get(pub),
      now: () => vectors.nowUnix * 1000,
    });

    // 1. Valid ping
    const res = verifier.open(vectors.validPingEnvelope);
    expect(res.trusted).toBe(true);
    expect(bytesToUtf8(res.plaintext)).toBe(vectors.validPingPlain);

    // 2. Replay must throw REPLAY
    expect(() => verifier.open(vectors.validPingEnvelope)).toThrow(EnvelopeError);
    try {
      verifier.open(vectors.validPingEnvelope);
    } catch (e) {
      expect((e as EnvelopeError).code).toBe('REPLAY');
    }

    // 3. Expired past timestamp
    try {
      verifier.open(vectors.expiredEnvelope);
      expect.unreachable('should fail');
    } catch (e) {
      expect((e as EnvelopeError).code).toBe('EXPIRED');
    }

    // 4. Future timestamp
    try {
      verifier.open(vectors.futureEnvelope);
      expect.unreachable('should fail');
    } catch (e) {
      expect((e as EnvelopeError).code).toBe('EXPIRED');
    }

    // 5. Tampered signature
    try {
      verifier.open(vectors.badSigEnvelope);
      expect.unreachable('should fail');
    } catch (e) {
      expect((e as EnvelopeError).code).toBe('BAD_SIGNATURE');
    }

    // 6. Untrusted sender sending non-pair message
    try {
      verifier.open(vectors.untrustedPingEnvelope);
      expect.unreachable('should fail');
    } catch (e) {
      expect((e as EnvelopeError).code).toBe('UNTRUSTED');
    }
  });

  it('allows unpaired controller to send valid pair message', () => {
    const verifier = new EnvelopeVerifier({
      self: host,
      lookupPeerBoxPub: () => undefined,
      now: () => vectors.nowUnix * 1000,
    });
    const res = verifier.open(vectors.validPairEnvelope);
    expect(res.trusted).toBe(false);
    expect(bytesToUtf8(res.plaintext)).toBe(vectors.validPairPlain);
  });

  it('round-trips pairing code encode/decode', () => {
    const encoded = encodePairingCode({
      v: 1,
      name: 'My-PC',
      hostSignPub: host.signPubB64,
      hostBoxPub: host.boxPubB64,
      pairToken: 'tok1234567890abc',
      exp: vectors.nowUnix + 600,
    });
    expect(encoded.startsWith('mr1:')).toBe(true);
    const decoded = decodePairingCode(encoded);
    expect(decoded.name).toBe('My-PC');
    expect(decoded.hostSignPub).toBe(host.signPubB64);
  });
});
