import path from 'node:path';
import { expect, test } from '@playwright/test';
import { finalizeEvent, generateSecretKey } from 'nostr-tools/pure';
import { createServer, type ViteDevServer } from 'vite';

const WEB_DIR = path.resolve(import.meta.dirname, '..');

test.describe('Chromium ICE stats & SDP ordering reproduction', () => {
  let viteSrv: ViteDevServer | null = null;
  let baseUrl = '';

  test.beforeAll(async () => {
    viteSrv = await createServer({
      root: WEB_DIR,
      configFile: false,
      base: '/',
      server: { host: '127.0.0.1', port: 0, strictPort: false },
      logLevel: 'silent',
    });
    await viteSrv.listen();
    const addr = viteSrv.httpServer?.address();
    if (!addr || typeof addr === 'string') {
      throw new Error('Failed to get Vite dev server port');
    }
    baseUrl = `http://127.0.0.1:${addr.port}`;
  });

  test.afterAll(async () => {
    if (viteSrv) {
      await viteSrv.close();
      viteSrv = null;
    }
  });

  test('preserves remote candidates & candidate pairs in attempt snapshot and logs offer before answer', async ({
    page,
    browserName,
  }) => {
    if (browserName !== 'chromium') {
      return;
    }
    test.setTimeout(60_000);

    const fastSubs = new Set<string>();
    const fastSockets = new Set<{ send: (data: string) => void }>();
    const hostNostrSec = generateSecretKey();

    await page.exposeFunction('__mrHostSendToRelay', (payload: { topic: string; envJson: string }) => {
      const evt = finalizeEvent(
        {
          kind: 25050,
          created_at: Math.floor(Date.now() / 1000),
          tags: [['t', payload.topic]],
          content: payload.envJson,
        },
        hostNostrSec,
      );
      for (const ws of fastSockets) {
        for (const subId of fastSubs) {
          try {
            ws.send(JSON.stringify(['EVENT', subId, evt]));
          } catch {
            // ignore closed socket
          }
        }
      }
    });

    await page.routeWebSocket(/wss:\/\/mock-(fast|slow|mqtt)\.test/, (ws) => {
      const url = ws.url();
      if (url.includes('mock-mqtt')) {
        ws.close({ code: 1006, reason: 'disabled in test' });
        return;
      }

      const isFast = url.includes('mock-fast');
      const handle = { send: (data: string) => ws.send(data) };
      if (isFast) {
        fastSockets.add(handle);
      }
      ws.onClose(() => {
        fastSockets.delete(handle);
      });

      ws.onMessage((raw) => {
        const msgStr = typeof raw === 'string' ? raw : raw.toString('utf8');
        let parsed: unknown[];
        try {
          parsed = JSON.parse(msgStr) as unknown[];
        } catch {
          return;
        }
        const kind = parsed[0];
        if (kind === 'REQ') {
          const subId = String(parsed[1] ?? '');
          if (isFast && subId) {
            fastSubs.add(subId);
          }
          ws.send(JSON.stringify(['EOSE', subId]));
        } else if (kind === 'CLOSE') {
          const subId = String(parsed[1] ?? '');
          if (isFast) fastSubs.delete(subId);
        } else if (kind === 'EVENT') {
          const evt = parsed[1] as { id: string; content: string };
          const ack = JSON.stringify(['OK', evt.id, true, '']);
          if (!isFast) {
            // Slow relay delays publish ACK by 1500ms while fast relay delivers Host answer immediately.
            setTimeout(() => {
              try {
                ws.send(ack);
              } catch {
                // ignore
              }
            }, 1500);
          } else {
            ws.send(ack);
            void page.evaluate((envJson) => {
              const fn = (window as unknown as { __mrOnClientPublish?: (s: string) => void }).__mrOnClientPublish;
              fn?.(envJson);
            }, evt.content);
          }
        }
      });
    });

    await page.goto(baseUrl, { waitUntil: 'domcontentloaded' });

    const result = await page.evaluate(async () => {
      const { generateIdentity } = await import('/src/crypto/identity.ts');
      const { bytesToUtf8, utf8ToBytes } = await import('/src/crypto/encoding.ts');
      const { EnvelopeVerifier, sealEnvelopeAsync } = await import('/src/signal/envelope.ts');
      const { RtcClient } = await import('/src/rtc/session.ts');

      const ctrlId = await generateIdentity();
      const hostId = await generateIdentity();

      const hostVerifier = new EnvelopeVerifier({
        self: hostId,
        lookupPeerBoxPub: (pub) => (pub === ctrlId.signPubB64 ? ctrlId.boxPub : undefined),
      });

      const sendFromHost = async (payload: Record<string, unknown>) => {
        const env = await sealEnvelopeAsync(
          hostId,
          ctrlId.signPubB64,
          ctrlId.boxPub,
          utf8ToBytes(JSON.stringify(payload)),
        );
        await (
          window as unknown as {
            __mrHostSendToRelay: (p: { topic: string; envJson: string }) => Promise<void>;
          }
        ).__mrHostSendToRelay({
          topic: ctrlId.topic,
          envJson: JSON.stringify(env),
        });
      };

      const buildPionAnswerSdp = (offerSdp: string) => {
        const fpMatch = offerSdp.match(/a=fingerprint:sha-256\s+[0-9A-Fa-f:]+/);
        const fp = fpMatch
          ? fpMatch[0]
          : 'a=fingerprint:sha-256 70:20:47:7A:2D:CD:75:92:75:ED:BB:B5:30:B0:34:10:5B:7B:26:AD:49:50:B8:31:61:8D:B2:67:FD:8F:5D:A1';
        const cands = [
          'a=candidate:2446095827 1 udp 2130706431 192.0.2.16 60369 typ host ufrag testUfrag123 generation 0',
          'a=candidate:2446095827 2 udp 2130706431 192.0.2.16 60369 typ host ufrag testUfrag123 generation 0',
          'a=candidate:2828144948 1 udp 2130706431 2001:db8:1::10 60372 typ host ufrag testUfrag123 generation 0',
          'a=candidate:2828144948 2 udp 2130706431 2001:db8:1::10 60372 typ host ufrag testUfrag123 generation 0',
          'a=candidate:3807409393 1 udp 2130706431 2001:db8:1::11 60373 typ host ufrag testUfrag123 generation 0',
          'a=candidate:3807409393 2 udp 2130706431 2001:db8:1::11 60373 typ host ufrag testUfrag123 generation 0',
          'a=candidate:3060766806 1 udp 1694498815 198.51.100.16 60374 typ srflx raddr 192.0.2.16 rport 60369 ufrag testUfrag123 generation 0',
          'a=candidate:3060766806 2 udp 1694498815 198.51.100.16 60374 typ srflx raddr 192.0.2.16 rport 60369 ufrag testUfrag123 generation 0',
          'a=candidate:1999018638 1 udp 2130706431 2001:db8:2::20 60375 typ host ufrag testUfrag123 generation 0',
          'a=candidate:1999018638 2 udp 2130706431 2001:db8:2::20 60375 typ host ufrag testUfrag123 generation 0',
          'a=candidate:4094718954 1 udp 2130706431 2001:db8:2::21 60376 typ host ufrag testUfrag123 generation 0',
          'a=candidate:4094718954 2 udp 2130706431 2001:db8:2::21 60376 typ host ufrag testUfrag123 generation 0',
        ];
        return {
          cands,
          sdp: [
            'v=0',
            'o=- 2430557460796271969 1797815750 IN IP4 0.0.0.0',
            's=-',
            't=0 0',
            'a=msid-semantic:WMS *',
            fp,
            'a=extmap-allow-mixed',
            'a=group:BUNDLE 0 1',
            'm=video 9 UDP/TLS/RTP/SAVPF 96',
            'c=IN IP4 0.0.0.0',
            'a=setup:active',
            'a=mid:0',
            'a=ice-ufrag:testUfrag123',
            'a=ice-pwd:testPasswordValue1234567890',
            'a=rtcp-mux',
            'a=rtcp-rsize',
            'a=rtpmap:96 H264/90000',
            'a=fmtp:96 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f',
            'a=sendonly',
            ...cands,
            'a=end-of-candidates',
            'm=application 9 UDP/DTLS/SCTP webrtc-datachannel',
            'c=IN IP4 0.0.0.0',
            'a=setup:active',
            'a=mid:1',
            'a=sendrecv',
            'a=sctp-port:5000',
            'a=max-message-size:1073741823',
            'a=ice-ufrag:testUfrag123',
            'a=ice-pwd:testPasswordValue1234567890',
            '',
          ].join('\r\n'),
        };
      };

      const seenMsgIds = new Set<string>();
      (window as unknown as { __mrOnClientPublish?: (s: string) => void }).__mrOnClientPublish = (envJson: string) => {
        void (async () => {
          try {
            const env = JSON.parse(envJson);
            if (!env?.id || seenMsgIds.has(env.id)) return;
            seenMsgIds.add(env.id);
            const { plaintext } = await hostVerifier.openAsync(env);
            const msg = JSON.parse(bytesToUtf8(plaintext)) as { type?: string; sessionId?: string; sdp?: string };
            if (msg.type === 'hello' && msg.sessionId) {
              await sendFromHost({
                type: 'welcome',
                sessionId: msg.sessionId,
                iceServers: [],
                hostVersion: '1.3.1',
                screen: { w: 1920, h: 1080 },
              });
            } else if (msg.type === 'offer' && msg.sessionId && msg.sdp) {
              const { cands, sdp } = buildPionAnswerSdp(msg.sdp);
              await sendFromHost({
                type: 'answer',
                sessionId: msg.sessionId,
                sdp,
              });
              for (const line of cands) {
                const bare = line.replace(/^a=/, '');
                await sendFromHost({
                  type: 'ice',
                  sessionId: msg.sessionId,
                  candidate: { candidate: bare, sdpMid: '0', sdpMLineIndex: 0, usernameFragment: null },
                });
              }
              setTimeout(() => {
                void (async () => {
                  for (const line of cands) {
                    const bare = line.replace(/^a=/, '');
                    await sendFromHost({
                      type: 'ice',
                      sessionId: msg.sessionId,
                      candidate: { candidate: bare, sdpMid: null, sdpMLineIndex: 0, usernameFragment: null },
                    });
                  }
                })();
              }, 3000);
            }
          } catch {
            // ignore
          }
        })();
      };

      const logs: string[] = [];
      let attempt2Seen = false;
      let doneResolve!: () => void;
      const attempt1Done = new Promise<void>((r) => {
        doneResolve = r;
      });

      const client = new RtcClient({
        identity: ctrlId,
        host: {
          hostSignPub: hostId.signPubB64,
          hostBoxPub: hostId.boxPubB64,
          hostId: hostId.hostId,
          name: 'SimHost',
          pairedAt: Date.now(),
        },
        nostrRelays: ['wss://mock-fast.test', 'wss://mock-slow.test'],
        mqttBrokers: ['wss://mock-mqtt.test'],
        wantVideo: true,
        onStateChange: (st) => {
          if (st.attempt >= 2 && !attempt2Seen) {
            attempt2Seen = true;
            // Small tick so attemptSnapshots.push + beginAttempt(2) settle
            setTimeout(() => doneResolve(), 50);
          }
        },
        onLog: (line) => {
          logs.push(line);
        },
      });

      client.start();
      await Promise.race([attempt1Done, new Promise<void>((r) => setTimeout(r, 38_000))]);
      const diagText = client.formatDiagLog();
      client.stop();
      return { logs, diagText, attempt2Seen };
    });

    expect(result.attempt2Seen, `Attempt 1 did not finish in time. Logs:\n${result.logs.join('\n')}`).toBe(true);

    // 1. Offer log must appear BEFORE "Đã áp dụng SDP answer"
    const offerIdx = result.logs.findIndex((l) => l.includes('Đã gửi SDP offer') || l.includes('Đang gửi SDP offer'));
    const answerIdx = result.logs.findIndex((l) => l.includes('Đã áp dụng SDP answer'));
    expect(offerIdx, `Missing offer log:\n${result.logs.join('\n')}`).toBeGreaterThanOrEqual(0);
    expect(answerIdx, `Missing answer log:\n${result.logs.join('\n')}`).toBeGreaterThan(offerIdx);

    // 2. Attempt 1 snapshot MUST preserve remote candidates & candidate pairs (not 0 after Chromium prunes on disconnect/fail)
    const rcMatch = result.diagText.match(/Remote Candidates \((\d+)\):/);
    const cpMatch = result.diagText.match(/Candidate Pairs \((\d+)\):/);
    expect(rcMatch, `Missing Remote Candidates in diag:\n${result.diagText}`).not.toBeNull();
    expect(cpMatch, `Missing Candidate Pairs in diag:\n${result.diagText}`).not.toBeNull();
    expect(Number(rcMatch?.[1] ?? 0), `Expected >0 Remote Candidates in snapshot:\n${result.diagText}`).toBeGreaterThan(0);
    expect(Number(cpMatch?.[1] ?? 0), `Expected >0 Candidate Pairs in snapshot:\n${result.diagText}`).toBeGreaterThan(0);
  });
});
