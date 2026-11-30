import { useEffect, useRef, useState } from 'preact/hooks';
import type QrScanner from 'qr-scanner';
import { bytesToUtf8, utf8ToBytes } from '../crypto/encoding';
import {
  decodePairingCode,
  decodePubKey32,
  type DeviceIdentity,
  hostIdFromPub,
  topicFromPubB64,
} from '../crypto/identity';
import { type SavedHost, saveHost } from '../crypto/store';
import { suggestDeviceName } from '../features/device-name';
import { t } from '../features/i18n';
import { isStandaloneMode } from '../features/pwa';
import type { AppSettings } from '../features/settings';
import { mqttTopicControllerIn, mqttTopicHostIn } from '../signal/defaults';
import { EnvelopeVerifier, sealEnvelopeAsync } from '../signal/envelope';
import { SignalMultiplexer } from '../signal/mux';

export interface AddHostScreenProps {
  identity: DeviceIdentity;
  settings: AppSettings;
  onAdded: (host: SavedHost) => void;
  onCancel: () => void;
}

export function AddHostScreen({ identity, settings, onAdded, onCancel }: AddHostScreenProps) {
  const [deviceName, setDeviceName] = useState(() => suggestDeviceName(navigator.userAgent, isStandaloneMode()));
  const [pairCodeInput, setPairCodeInput] = useState('');
  const [pairingBusy, setPairingBusy] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  const qrVideoRef = useRef<HTMLVideoElement | null>(null);
  const qrScannerRef = useRef<QrScanner | null>(null);

  useEffect(() => {
    return () => {
      qrScannerRef.current?.stop();
      qrScannerRef.current?.destroy();
      qrScannerRef.current = null;
    };
  }, []);

  const stopScan = () => {
    qrScannerRef.current?.stop();
    qrScannerRef.current?.destroy();
    qrScannerRef.current = null;
    setScanning(false);
  };

  const startScan = async () => {
    setErrorMsg('');
    setScanning(true);
    setTimeout(async () => {
      if (!qrVideoRef.current) return;
      try {
        const { default: QrScannerCtor } = await import('qr-scanner');
        const scanner = new QrScannerCtor(
          qrVideoRef.current,
          (res) => {
            if (res.data.trim().startsWith('mr1:')) {
              setPairCodeInput(res.data.trim());
              stopScan();
              void pairWithCode(res.data.trim());
            }
          },
          { preferredCamera: 'environment', highlightScanRegion: true },
        );
        qrScannerRef.current = scanner;
        await scanner.start();
      } catch (e) {
        setErrorMsg(`Camera: ${(e as Error).message}`);
        stopScan();
      }
    }, 60);
  };

  const pairWithCode = async (raw: string) => {
    setErrorMsg('');
    setPairingBusy(true);
    let mux: SignalMultiplexer | null = null;
    try {
      const code = decodePairingCode(raw.trim(), { checkExpiry: true });
      const hostBoxPub = decodePubKey32(code.hostBoxPub);
      const hostTopic = topicFromPubB64(code.hostSignPub);

      const verifier = new EnvelopeVerifier({
        self: identity,
        lookupPeerBoxPub: (pub) => (pub === code.hostSignPub ? hostBoxPub : undefined),
      });

      const pairedPromise = new Promise<string>((resolve, reject) => {
        const timer = setTimeout(
          () =>
            reject(
              new Error(
                settings.lang === 'en'
                  ? 'Pairing timed out (15s). Is mrhost.exe running on Windows?'
                  : 'Hết thời gian ghép nối (15s). Kiểm tra mrhost.exe đang chạy trên Windows.',
              ),
            ),
          15_000,
        );
        mux = new SignalMultiplexer({
          nostrRelays: settings.nostrRelays,
          mqttBrokers: settings.mqttBrokers,
          nostrSubTopics: [identity.topic],
          mqttSubTopics: [mqttTopicControllerIn(hostTopic, identity.topic)],
          onMessage: (d) => {
            void verifier
              .openAsync(d.envelope)
              .then(({ plaintext }) => {
                const msg = JSON.parse(bytesToUtf8(plaintext)) as { type?: string; ok?: boolean; hostName?: string };
                if (msg.type === 'paired' && msg.ok) {
                  clearTimeout(timer);
                  resolve(msg.hostName || code.name);
                }
              })
              .catch(() => {
                // ignore unrelated envelopes
              });
          },
        });
        mux.start();
      });

      const pairPayload = utf8ToBytes(
        JSON.stringify({
          type: 'pair',
          pairToken: code.pairToken,
          deviceName: deviceName.trim() || suggestDeviceName(navigator.userAgent, isStandaloneMode()),
          ctrlBoxPub: identity.boxPubB64,
        }),
      );
      const env = await sealEnvelopeAsync(identity, code.hostSignPub, hostBoxPub, pairPayload, { includeFromBox: true });
      await mux!.publish(hostTopic, mqttTopicHostIn(hostTopic), env);
      const confirmedName = await pairedPromise;

      const saved: SavedHost = {
        hostSignPub: code.hostSignPub,
        hostBoxPub: code.hostBoxPub,
        hostId: hostIdFromPub(decodePubKey32(code.hostSignPub)),
        name: confirmedName || code.name,
        pairedAt: Date.now(),
      };
      await saveHost(saved);
      setPairCodeInput('');
      onAdded(saved);
    } catch (e) {
      setErrorMsg((e as Error).message);
    } finally {
      (mux as SignalMultiplexer | null)?.stop();
      setPairingBusy(false);
    }
  };

  return (
    <div style={styles.wrap}>
      <h2 style={styles.h2}>{t(settings.lang, 'addTitle')}</h2>

      <div style={styles.card}>
        <label style={{ ...styles.label, marginTop: 0 }}>
          {settings.lang === 'en' ? 'This device name' : 'Tên thiết bị này'}
        </label>
        <input
          type="text"
          style={{ ...styles.textarea, fontFamily: 'inherit', marginBottom: 12 }}
          value={deviceName}
          onInput={(e) => setDeviceName((e.target as HTMLInputElement).value)}
        />

        <button
          type="button"
          style={styles.primaryBtn}
          disabled={pairingBusy}
          onClick={() => (scanning ? stopScan() : void startScan())}
        >
          {scanning ? t(settings.lang, 'addStopScan') : `📷 ${t(settings.lang, 'addScanQr')}`}
        </button>

        {scanning && <video ref={qrVideoRef} style={styles.qrVideo} playsInline muted />}

        <label style={styles.label}>{t(settings.lang, 'addPasteLabel')}</label>
        <textarea
          rows={3}
          style={styles.textarea}
          placeholder="mr1:..."
          value={pairCodeInput}
          onInput={(e) => setPairCodeInput((e.target as HTMLTextAreaElement).value)}
        />

        {errorMsg && <div style={styles.errBox}>{errorMsg}</div>}

        <div style={{ display: 'flex', gap: 8, marginTop: 12 }}>
          <button
            type="button"
            style={{ ...styles.primaryBtn, flex: 1 }}
            disabled={pairingBusy || !pairCodeInput.trim()}
            onClick={() => void pairWithCode(pairCodeInput)}
          >
            {pairingBusy ? t(settings.lang, 'addPairing') : t(settings.lang, 'addPairBtn')}
          </button>
          <button type="button" style={styles.secondaryBtn} onClick={onCancel}>
            {t(settings.lang, 'cancel')}
          </button>
        </div>
      </div>

      <div style={styles.hintCard}>{t(settings.lang, 'addHint')}</div>
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  wrap: { display: 'flex', flexDirection: 'column', gap: 14 },
  h2: { margin: 0, fontSize: '1.15rem', fontWeight: 700 },
  card: {
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 14,
    padding: 16,
    display: 'flex',
    flexDirection: 'column',
  },
  label: { fontSize: '0.84rem', color: '#cbd5e1', marginTop: 14, marginBottom: 6 },
  textarea: {
    width: '100%',
    boxSizing: 'border-box',
    background: '#0f172a',
    color: '#f8fafc',
    border: '1px solid #475569',
    borderRadius: 10,
    padding: 12,
    fontFamily: 'monospace',
    fontSize: '0.85rem',
  },
  qrVideo: {
    width: '100%',
    maxHeight: 280,
    borderRadius: 10,
    marginTop: 12,
    background: '#000',
    objectFit: 'cover',
  },
  primaryBtn: {
    minHeight: 46,
    padding: '10px 16px',
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.95rem',
    cursor: 'pointer',
  },
  secondaryBtn: {
    minHeight: 46,
    padding: '10px 16px',
    borderRadius: 10,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#e2e8f0',
    fontWeight: 600,
    fontSize: '0.92rem',
    cursor: 'pointer',
  },
  errBox: {
    marginTop: 10,
    padding: 10,
    borderRadius: 8,
    background: '#450a0a',
    border: '1px solid #991b1b',
    color: '#fecaca',
    fontSize: '0.84rem',
  },
  hintCard: {
    background: '#0f172a',
    border: '1px solid #334155',
    borderRadius: 12,
    padding: 12,
    fontSize: '0.82rem',
    lineHeight: 1.5,
    color: '#94a3b8',
  },
};
