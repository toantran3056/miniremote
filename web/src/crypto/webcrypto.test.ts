import { describe, expect, it } from 'vitest';
import { EnvelopeVerifier, sealEnvelope, sealEnvelopeAsync } from '../signal/envelope';
import { bytesToUtf8, utf8ToBytes } from './encoding';
import { generateIdentity } from './identity';
import {
  generateWebCryptoIdentity,
  hsalsa20ZeroNonce,
  supportsNonExtractableWebCrypto,
} from './webcrypto';
import nacl from 'tweetnacl';

describe('WebCrypto non-extractable Controller keys', () => {
  it('hsalsa20ZeroNonce matches nacl.box.before bit-for-bit', () => {
    const a = nacl.box.keyPair();
    const b = nacl.box.keyPair();
    const rawShared = nacl.scalarMult(a.secretKey, b.publicKey);
    const ours = hsalsa20ZeroNonce(rawShared);
    const ref = nacl.box.before(b.publicKey, a.secretKey);
    expect(ours).toEqual(ref);
  });

  it('generates non-extractable Ed25519 + X25519 keys and interoperates with TweetNaCl/Go wire format', async () => {
    const supported = await supportsNonExtractableWebCrypto();
    expect(supported).toBe(true);

    const ctrl = await generateWebCryptoIdentity();
    expect(ctrl.nonExtractable).toBe(true);
    expect(ctrl.signSec).toBeUndefined();
    expect(ctrl.boxSec).toBeUndefined();
    expect(ctrl.signPrivateKey?.extractable).toBe(false);
    expect(ctrl.boxPrivateKey?.extractable).toBe(false);

    // Attempting to export the private keys must fail!
    await expect(crypto.subtle.exportKey('pkcs8', ctrl.signPrivateKey!)).rejects.toThrow();
    await expect(crypto.subtle.exportKey('pkcs8', ctrl.boxPrivateKey!)).rejects.toThrow();

    // Cross-interop: WebCrypto Controller -> Legacy/Go Host
    const host = generateIdentity();
    const envToHost = await sealEnvelopeAsync(
      ctrl,
      host.signPubB64,
      host.boxPub,
      utf8ToBytes('{"type":"ping","seq":42}'),
    );
    const hostVerifier = new EnvelopeVerifier({
      self: host,
      lookupPeerBoxPub: (pub) => (pub === ctrl.signPubB64 ? ctrl.boxPub : undefined),
    });
    const openedByHost = hostVerifier.open(envToHost);
    expect(openedByHost.trusted).toBe(true);
    expect(bytesToUtf8(openedByHost.plaintext)).toBe('{"type":"ping","seq":42}');

    // Cross-interop: Legacy/Go Host -> WebCrypto Controller
    const envToCtrl = sealEnvelope(
      host,
      ctrl.signPubB64,
      ctrl.boxPub,
      utf8ToBytes('{"type":"pong","seq":42}'),
    );
    const ctrlVerifier = new EnvelopeVerifier({
      self: ctrl,
      lookupPeerBoxPub: (pub) => (pub === host.signPubB64 ? host.boxPub : undefined),
    });
    const openedByCtrl = await ctrlVerifier.openAsync(envToCtrl);
    expect(openedByCtrl.trusted).toBe(true);
    expect(bytesToUtf8(openedByCtrl.plaintext)).toBe('{"type":"pong","seq":42}');
  });
});
