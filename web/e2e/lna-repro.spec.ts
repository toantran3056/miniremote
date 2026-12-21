import { type ChildProcess, execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { chromium, expect, test } from '@playwright/test';
import { finalizeEvent, generateSecretKey } from 'nostr-tools/pure';
import { createServer, type ViteDevServer } from 'vite';

const WEB_DIR = path.resolve(import.meta.dirname, '..');
const HOST_DIR = path.resolve(WEB_DIR, '..', 'host');
const GENCERT_GO = path.resolve(import.meta.dirname, 'gencert.go');
const PROBE_PORT = 48766;
const PROBE_URL = `http://127.0.0.1:${PROBE_PORT}/lna-probe`;

interface ProbeServerHandle {
  proc: ChildProcess;
  hits: string[];
  stop: () => void;
}

async function startRealGoProbeServer(binPath: string, allowedOrigin: string): Promise<ProbeServerHandle> {
  const proc = spawn(
    binPath,
    [`127.0.0.1:${PROBE_PORT}`, allowedOrigin],
    { cwd: HOST_DIR, stdio: ['ignore', 'pipe', 'pipe'] },
  );
  const hits: string[] = [];
  let buf = '';
  let stderr = '';

  const ready = await new Promise<boolean>((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error(`lnaprobe-e2e did not start in time. stderr=${stderr}`));
    }, 15_000);
    proc.stdout?.on('data', (chunk: Buffer) => {
      buf += chunk.toString('utf8');
      const lines = buf.split(/\r?\n/);
      buf = lines.pop() ?? '';
      for (const line of lines) {
        if (line.startsWith('LISTENING ')) {
          clearTimeout(timer);
          resolve(true);
        } else if (line.startsWith('PROBE ')) {
          hits.push(line);
        }
      }
    });
    proc.stderr?.on('data', (chunk: Buffer) => {
      stderr += chunk.toString('utf8');
    });
    proc.once('exit', (code) => {
      clearTimeout(timer);
      reject(new Error(`lnaprobe-e2e exited early (code=${code}). stderr=${stderr}`));
    });
  });
  if (!ready) {
    throw new Error('lnaprobe-e2e failed to listen');
  }

  return {
    proc,
    hits,
    stop: () => {
      try {
        proc.kill('SIGTERM');
      } catch {
        // ignore already exited
      }
      if (process.platform === 'win32' && proc.pid && proc.exitCode === null) {
        try {
          execFileSync('taskkill', ['/PID', String(proc.pid), '/T', '/F'], { stdio: 'ignore' });
        } catch {
          // ignore already exited
        }
      }
    },
  };
}

interface ScenarioOptions {
  baseUrl: string;
  port: number;
  initialPermission: 'prompt' | 'granted' | 'denied';
  mode: 'passive' | 'probe_then_grant' | 'real_rtc_probe_grant';
  probeServer?: ProbeServerHandle;
  includeProbeUrl?: boolean;
}

async function runLnaScenario(opts: ScenarioOptions) {
  const origin = `https://public.example.test:${opts.port}`;
  const browser = await chromium.launch({
    headless: true,
    args: [
      '--disable-gpu',
      '--disable-features=CompressionDictionaryTransportBackend,CompressionDictionaryTransport',
      '--disable-application-cache',
      '--host-resolver-rules=MAP public.example.test 127.0.0.1',
      `--ip-address-space-overrides=127.0.0.1:${opts.port}=public,127.0.0.1:${PROBE_PORT}=local`,
      '--enable-features=LocalNetworkAccessChecks,LocalNetworkAccessChecksWebRTC',
    ],
  });
  try {
    const context = await browser.newContext({
      ignoreHTTPSErrors: true,
      permissions: opts.initialPermission === 'denied' ? [] : undefined,
    });
    const consoleErrors: string[] = [];
    if (opts.initialPermission === 'granted') {
      await context.clearPermissions();
      await context.grantPermissions(['local-network-access'], { origin });
    } else if (opts.initialPermission === 'prompt') {
      await context.clearPermissions();
    }
    const page = context.pages()[0] ?? (await context.newPage());
    page.on('console', (msg) => {
      if (msg.type() === 'error' || msg.type() === 'warning') {
        consoleErrors.push(`[${msg.type()}] ${msg.text()}`);
      }
    });

    const fastSubs = new Set<string>();
    const fastSockets = new Set<{ send: (data: string) => void }>();
    const hostNostrSec = generateSecretKey();
    const probeHitsBefore = opts.probeServer?.hits.length ?? 0;

    await page.exposeFunction('__mrGrantLnaPermission', async () => {
      await context.grantPermissions(['local-network-access'], { origin });
    });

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

    await page.routeWebSocket(/wss:\/\/mock-(fast|mqtt)\.test/, (ws) => {
      const url = ws.url();
      if (url.includes('mock-mqtt')) {
        ws.close({ code: 1006, reason: 'disabled in test' });
        return;
      }
      const handle = { send: (data: string) => ws.send(data) };
      fastSockets.add(handle);
      ws.onClose(() => fastSockets.delete(handle));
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
          if (subId) fastSubs.add(subId);
          ws.send(JSON.stringify(['EOSE', subId]));
        } else if (kind === 'CLOSE') {
          fastSubs.delete(String(parsed[1] ?? ''));
        } else if (kind === 'EVENT') {
          const evt = parsed[1] as { id: string; content: string };
          ws.send(JSON.stringify(['OK', evt.id, true, '']));
          void page.evaluate((envJson) => {
            const fn = (window as unknown as { __mrOnClientPublish?: (s: string) => void }).__mrOnClientPublish;
            fn?.(envJson);
          }, evt.content);
        }
      });
    });

    await page.goto(opts.baseUrl, { waitUntil: 'domcontentloaded' });

    const evalRes = await page.evaluate(
      async (params) => {
        const { generateIdentity } = await import('/src/crypto/identity.ts');
        const { bytesToUtf8, utf8ToBytes } = await import('/src/crypto/encoding.ts');
        const { EnvelopeVerifier, sealEnvelopeAsync } = await import('/src/signal/envelope.ts');
        const { RtcClient } = await import('/src/rtc/session.ts');
        const { getEffectiveLnaPromptStatus, queryLnaPermissions, triggerLnaProbeFetch, LNA_PROMPT_TEXT_VI } =
          await import('/src/rtc/lna.ts');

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

        const buildStaticAnswerSdp = (offerSdp: string) => {
          const fpMatch = offerSdp.match(/a=fingerprint:sha-256\s+[0-9A-Fa-f:]+/);
          const fp = fpMatch
            ? fpMatch[0]
            : 'a=fingerprint:sha-256 70:20:47:7A:2D:CD:75:92:75:ED:BB:B5:30:B0:34:10:5B:7B:26:AD:49:50:B8:31:61:8D:B2:67:FD:8F:5D:A1';
          const cands = [
            'a=candidate:1001 1 udp 2130706431 192.168.1.20 51250 typ host ufrag lnaUfrag123 generation 0',
            'a=candidate:1002 1 udp 2130706431 127.0.0.1 51250 typ host ufrag lnaUfrag123 generation 0',
            'a=candidate:1003 1 udp 2130706431 fd00::20 51250 typ host ufrag lnaUfrag123 generation 0',
            'a=candidate:1004 1 udp 1694498815 198.51.100.20 54321 typ srflx raddr 192.168.1.20 rport 54321 ufrag lnaUfrag123 generation 0',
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
              'a=group:BUNDLE 0 1',
              'm=video 9 UDP/TLS/RTP/SAVPF 102',
              'c=IN IP4 0.0.0.0',
              'a=setup:active',
              'a=mid:0',
              'a=ice-ufrag:lnaUfrag123',
              'a=ice-pwd:lnaPasswordValue1234567890',
              'a=rtcp-mux',
              'a=rtpmap:102 H264/90000',
              'a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f',
              'a=sendonly',
              ...cands,
              'm=application 9 UDP/DTLS/SCTP webrtc-datachannel',
              'c=IN IP4 0.0.0.0',
              'a=setup:active',
              'a=mid:1',
              'a=sendrecv',
              'a=sctp-port:5000',
              'a=ice-ufrag:lnaUfrag123',
              'a=ice-pwd:lnaPasswordValue1234567890',
              '',
            ].join('\r\n'),
          };
        };

        let activeHostPc: RTCPeerConnection | null = null;
        const seenMsgIds = new Set<string>();
        (window as unknown as { __mrOnClientPublish?: (s: string) => void }).__mrOnClientPublish = (
          envJson: string,
        ) => {
          void (async () => {
            try {
              const env = JSON.parse(envJson);
              if (!env?.id || seenMsgIds.has(env.id)) return;
              seenMsgIds.add(env.id);
              const { plaintext } = await hostVerifier.openAsync(env);
              const msg = JSON.parse(bytesToUtf8(plaintext)) as {
                type?: string;
                sessionId?: string;
                sdp?: string;
                candidate?: RTCIceCandidateInit;
              };
              if (msg.type === 'hello' && msg.sessionId) {
                const welcome: Record<string, unknown> = {
                  type: 'welcome',
                  sessionId: msg.sessionId,
                  iceServers: [],
                  hostVersion: '1.3.2',
                  screen: { w: 1920, h: 1080 },
                };
                if (params.includeProbeUrl) {
                  welcome.lnaProbeUrls = [params.probeUrl];
                }
                await sendFromHost(welcome);
              } else if (msg.type === 'offer' && msg.sessionId && msg.sdp) {
                if (params.mode === 'real_rtc_probe_grant') {
                  activeHostPc?.close();
                  const hpc = new RTCPeerConnection({ iceServers: [] });
                  activeHostPc = hpc;
                  hpc.onicecandidate = (ev) => {
                    if (!ev.candidate) return;
                    // Real MiniRemote Host uses MulticastDNSModeQueryOnly (real IP candidates, not .local).
                    const candJson = ev.candidate.toJSON();
                    if (typeof candJson.candidate === 'string') {
                      candJson.candidate = candJson.candidate.replace(/\S+\.local\b/g, '127.0.0.1');
                    }
                    void sendFromHost({
                      type: 'ice',
                      sessionId: msg.sessionId!,
                      candidate: candJson,
                    });
                  };
                  await hpc.setRemoteDescription({ type: 'offer', sdp: msg.sdp });
                  const answer = await hpc.createAnswer();
                  await hpc.setLocalDescription(answer);
                  await sendFromHost({
                    type: 'answer',
                    sessionId: msg.sessionId,
                    sdp: answer.sdp ?? '',
                  });
                } else {
                  const { cands, sdp } = buildStaticAnswerSdp(msg.sdp);
                  await sendFromHost({ type: 'answer', sessionId: msg.sessionId, sdp });
                  for (const line of cands) {
                    await sendFromHost({
                      type: 'ice',
                      sessionId: msg.sessionId,
                      candidate: { candidate: line.replace(/^a=/, ''), sdpMid: '0', sdpMLineIndex: 0 },
                    });
                  }
                }
              } else if (msg.type === 'ice' && msg.candidate && activeHostPc) {
                const cand = { ...msg.candidate };
                if (typeof cand.candidate === 'string') {
                  cand.candidate = cand.candidate.replace(/\S+\.local\b/g, '127.0.0.1');
                }
                await activeHostPc.addIceCandidate(cand).catch(() => {});
              }
            } catch {
              // ignore
            }
          })();
        };

        const logs: string[] = [];
        const promptEvents: Array<{ status: string; probeUrls: string[] }> = [];
        let latestState: {
          connectPhase: string;
          ctlState: string;
          remoteCandidates: Array<{ candidateType: string; address: string; port: number }>;
          lnaPrompt?: { status: string; probeUrls: string[] } | null;
          lnaDiagnosis?: {
            likelyBlockedByLna: boolean;
            droppedLocalCandidates: Array<{ address: string; port: number }>;
            hasHostPair: boolean;
            sameNetworkDetected: boolean;
            permissions: { localNetwork: string; loopbackNetwork: string; legacyLna: string };
          } | null;
        } | null = null;

        let resolvePromptWait: ((st: { status: string; probeUrls: string[] }) => void) | null = null;
        const promptShownPromise = new Promise<{ status: string; probeUrls: string[] }>((resolve) => {
          resolvePromptWait = resolve;
        });

        const client = new RtcClient({
          identity: ctrlId,
          host: {
            hostSignPub: hostId.signPubB64,
            hostBoxPub: hostId.boxPubB64,
            hostId: hostId.hostId,
            name: 'SimLanHost',
            pairedAt: Date.now(),
          },
          nostrRelays: ['wss://mock-fast.test'],
          mqttBrokers: ['wss://mock-mqtt.test'],
          wantVideo: true,
          deferForLnaPrompt: params.mode !== 'passive',
          allowLoopbackProbe: true,
          onStateChange: (st) => {
            latestState = st as unknown as typeof latestState;
            if (st.lnaPrompt) {
              promptEvents.push({ status: st.lnaPrompt.status, probeUrls: [...st.lnaPrompt.probeUrls] });
              resolvePromptWait?.({ status: st.lnaPrompt.status, probeUrls: [...st.lnaPrompt.probeUrls] });
              resolvePromptWait = null;
            }
          },
          onLog: (line) => logs.push(line),
        });

        client.start();

        let probeFetchResult: { attempted: number; anyResolved: boolean; errors: string[] } | null = null;
        let promptSawText = '';
        let promptCountBeforeReconnect = 0;

        if (params.mode === 'probe_then_grant' || params.mode === 'real_rtc_probe_grant') {
          const shown = await Promise.race([
            promptShownPromise,
            new Promise<null>((r) => setTimeout(() => r(null), 5000)),
          ]);
          if (shown && shown.status === 'prompt') {
            promptSawText = LNA_PROMPT_TEXT_VI;
            const modal = document.createElement('div');
            modal.id = 'lna-test-modal';
            const btn = document.createElement('button');
            btn.textContent = 'Tiếp tục';
            modal.appendChild(btn);
            document.body.appendChild(modal);

            let firstFetchPromise: Promise<{ attempted: number; anyResolved: boolean; errors: string[] }> | null = null;
            btn.addEventListener('click', () => {
              firstFetchPromise = triggerLnaProbeFetch(shown.probeUrls);
            });
            btn.click();

            // In headless Chromium there is no interactive UI, so the first fetch while permission='prompt'
            // immediately triggers Chromium's LNA gate (auto-denied). Wait for it, then simulate clicking
            // "Cho phép" via grantPermissions and re-issue the probe fetch to confirm the Go 204 endpoint.
            const firstRes = firstFetchPromise
              ? await firstFetchPromise
              : { attempted: 0, anyResolved: false, errors: [] };
            await (
              window as unknown as { __mrGrantLnaPermission: () => Promise<void> }
            ).__mrGrantLnaPermission();
            const grantedRes = await triggerLnaProbeFetch(shown.probeUrls);
            probeFetchResult = {
              attempted: firstRes.attempted + grantedRes.attempted,
              anyResolved: grantedRes.anyResolved,
              errors: [...firstRes.errors, ...grantedRes.errors],
            };
            modal.remove();

            const permsAfter = await queryLnaPermissions();
            if (getEffectiveLnaPromptStatus(permsAfter) === 'granted') {
              promptCountBeforeReconnect = promptEvents.length;
              client.retryNow();
            }
          }
          const deadline = Date.now() + 8000;
          while (Date.now() < deadline) {
            if (params.mode === 'real_rtc_probe_grant' && latestState?.ctlState === 'open') {
              await new Promise((r) => setTimeout(r, 1200));
              break;
            }
            if (
              params.mode === 'probe_then_grant' &&
              latestState?.lnaDiagnosis?.permissions.localNetwork === 'granted' &&
              (latestState?.remoteCandidates.some((c) => c.address === '192.168.1.20') ?? false)
            ) {
              break;
            }
            await new Promise((r) => setTimeout(r, 200));
          }
        } else {
          await new Promise((r) => setTimeout(r, 3200));
        }

        const diagText = client.formatDiagLog();
        const finalState = latestState;
        activeHostPc?.close();
        client.stop();
        const ua = navigator.userAgent;
        const brands = (navigator as Navigator & { userAgentData?: { brands?: Array<{ brand: string }> } }).userAgentData?.brands ?? [];
        const rawPerms = await queryLnaPermissions();
        return {
          isSecureContext: window.isSecureContext,
          ua,
          brands,
          rawPerms,
          connectPhase: finalState?.connectPhase ?? '',
          ctlState: finalState?.ctlState ?? '',
          remoteCands: finalState?.remoteCandidates ?? [],
          lnaPrompt: finalState?.lnaPrompt ?? null,
          promptEvents,
          promptCountBeforeReconnect,
          promptSawText,
          probeFetchResult,
          lnaDiagnosis: finalState?.lnaDiagnosis ?? null,
          diagText,
          logs,
        };
      },
      {
        probeUrl: PROBE_URL,
        includeProbeUrl: opts.includeProbeUrl !== false,
        mode: opts.mode,
      },
    );

    const probeHitsAfter = opts.probeServer?.hits.length ?? 0;
    return {
      ...evalRes,
      consoleErrors,
      newProbeHits: opts.probeServer ? opts.probeServer.hits.slice(probeHitsBefore, probeHitsAfter) : [],
    };
  } finally {
    await browser.close();
  }
}

test.describe('Chromium LNA WebRTC & lna-probe permission flow (public HTTPS origin)', () => {
  // Note: web/playwright.config.ts sets `permissions: ['clipboard-read', 'clipboard-write']`, which causes
  // Playwright's browser.newContext() to auto-deny unlisted permissions (including LNA) in Chromium 159.
  // Passing `permissions: undefined` resets context defaults so LNA starts in its natural `'prompt'` state.
  test.use({ permissions: undefined });
  let certDir = '';
  let viteSrv: ViteDevServer | null = null;
  let probeSrv: ProbeServerHandle | null = null;
  let baseUrl = '';
  let port = 0;

  test.beforeAll(async ({}, testInfo) => {
    if (testInfo.project.name !== 'chromium') return;
    certDir = fs.mkdtempSync(path.join(os.tmpdir(), 'mr-lna-cert-'));
    execFileSync('go', ['run', GENCERT_GO, certDir], { stdio: 'inherit' });
    const key = fs.readFileSync(path.join(certDir, 'key.pem'));
    const cert = fs.readFileSync(path.join(certDir, 'cert.pem'));
    const probeBin = path.join(certDir, process.platform === 'win32' ? 'lnaprobe-e2e.exe' : 'lnaprobe-e2e');
    execFileSync('go', ['build', '-o', probeBin, './cmd/lnaprobe-e2e'], { cwd: HOST_DIR, stdio: 'inherit' });

    viteSrv = await createServer({
      root: WEB_DIR,
      configFile: false,
      base: '/',
      server: { host: '127.0.0.1', port: 0, strictPort: false, https: { key, cert } },
      logLevel: 'silent',
    });
    await viteSrv.listen();
    const addr = viteSrv.httpServer?.address();
    if (!addr || typeof addr === 'string') {
      throw new Error('Failed to get Vite HTTPS server port');
    }
    port = addr.port;
    baseUrl = `https://public.example.test:${port}`;
    probeSrv = await startRealGoProbeServer(probeBin, baseUrl);
  });

  test.afterAll(async () => {
    probeSrv?.stop();
    probeSrv = null;
    if (viteSrv) {
      await viteSrv.close();
      viteSrv = null;
    }
    if (certDir) {
      try {
        fs.rmSync(certDir, { recursive: true, force: true });
      } catch {
        // ignore
      }
    }
  });

  test('detects silently dropped private host candidates when probe is NOT fetched yet', async ({
    browserName,
  }) => {
    if (browserName !== 'chromium') return;
    test.setTimeout(45_000);

    const res = await runLnaScenario({
      baseUrl,
      port,
      initialPermission: 'prompt',
      mode: 'passive',
      probeServer: probeSrv!,
    });
    expect(res.isSecureContext).toBe(true);
    expect(res.newProbeHits).toHaveLength(0);
    expect(
      res.promptEvents.some((p) => p.status === 'prompt' && p.probeUrls.includes(PROBE_URL)),
      `ua=${res.ua} brands=${JSON.stringify(res.brands)} rawPerms=${JSON.stringify(res.rawPerms)} promptEvents=${JSON.stringify(res.promptEvents)} lnaPrompt=${JSON.stringify(res.lnaPrompt)} diag=\n${res.diagText}`,
    ).toBe(true);

    expect(res.remoteCands.some((c) => c.address === '192.168.1.20')).toBe(false);
    expect(res.remoteCands.some((c) => c.address === '127.0.0.1')).toBe(false);
    expect(res.remoteCands.some((c) => c.address === 'fd00::20')).toBe(false);
    expect(res.remoteCands.some((c) => c.candidateType === 'srflx' && c.address === '198.51.100.20')).toBe(true);

    expect(res.lnaDiagnosis, `Expected lnaDiagnosis to detect LNA block. Diag:\n${res.diagText}`).not.toBeNull();
    expect(res.lnaDiagnosis?.likelyBlockedByLna).toBe(true);
    expect(res.lnaDiagnosis?.droppedLocalCandidates.some((c) => c.address === '192.168.1.20')).toBe(true);
    expect(res.diagText).toContain('LNA Permissions:');
    expect(res.diagText).toContain('Dropped Remote Candidates');
    expect(res.diagText).toContain('Likely LNA Block: yes');
  });

  test('fetches real Go lna-probe via CSP http://*:48766, grants permission, auto-reconnects, and restores host candidates', async ({
    browserName,
  }) => {
    if (browserName !== 'chromium') return;
    test.setTimeout(45_000);

    const res = await runLnaScenario({
      baseUrl,
      port,
      initialPermission: 'prompt',
      mode: 'probe_then_grant',
      probeServer: probeSrv!,
    });
    expect(res.isSecureContext).toBe(true);
    expect(res.promptSawText).toContain('Để điều khiển máy trong cùng wifi');
    expect(
      res.consoleErrors.some((e) => e.includes('local') && e.includes('address space')),
      `Expected Chromium to trigger LNA local address space gate before grant. consoleErrors=${JSON.stringify(res.consoleErrors)}`,
    ).toBe(true);
    expect(
      res.consoleErrors.some((e) => e.includes('Content Security Policy')),
      `Unexpected CSP violation blocking lna-probe: ${JSON.stringify(res.consoleErrors)}`,
    ).toBe(false);
    expect(res.probeFetchResult?.anyResolved).toBe(true);
    expect(
      res.newProbeHits.length,
      `Expected Go lnaprobe server to receive GET /lna-probe. probeFetchResult=${JSON.stringify(res.probeFetchResult)} consoleErrors=${JSON.stringify(res.consoleErrors)}`,
    ).toBeGreaterThan(0);
    expect(res.newProbeHits[0]).toContain('GET /lna-probe');

    expect(res.promptEvents.length).toBe(res.promptCountBeforeReconnect);
    expect(res.remoteCands.some((c) => c.address === '192.168.1.20' && c.candidateType === 'host')).toBe(true);
    expect(res.remoteCands.some((c) => c.address === '127.0.0.1' && c.candidateType === 'host')).toBe(true);
    expect(res.remoteCands.some((c) => c.address === 'fd00::20' && c.candidateType === 'host')).toBe(true);
    expect(res.lnaDiagnosis?.permissions.localNetwork).toBe('granted');
    expect(res.lnaDiagnosis?.likelyBlockedByLna).toBe(false);
  });

  test('connects real WebRTC DataChannel after fetching lna-probe and granting permission', async ({
    browserName,
  }) => {
    if (browserName !== 'chromium') return;
    test.setTimeout(45_000);

    const res = await runLnaScenario({
      baseUrl,
      port,
      initialPermission: 'prompt',
      mode: 'real_rtc_probe_grant',
      probeServer: probeSrv!,
    });
    expect(res.newProbeHits.length).toBeGreaterThan(0);
    expect(res.ctlState, `Expected ctl DataChannel open after probe+grant. Diag:\n${res.diagText}`).toBe('open');
    expect(res.connectPhase).toBe('connected');
  });

  test('skips prompt when already granted and shows guidance only when denied', async ({
    browserName,
  }) => {
    if (browserName !== 'chromium') return;
    test.setTimeout(45_000);

    const grantedRes = await runLnaScenario({
      baseUrl,
      port,
      initialPermission: 'granted',
      mode: 'passive',
      probeServer: probeSrv!,
    });
    expect(grantedRes.promptEvents).toHaveLength(0);
    expect(grantedRes.newProbeHits).toHaveLength(0);
    expect(grantedRes.remoteCands.some((c) => c.address === '192.168.1.20' && c.candidateType === 'host')).toBe(true);
    expect(grantedRes.lnaDiagnosis?.permissions.localNetwork).toBe('granted');
    expect(grantedRes.lnaDiagnosis?.likelyBlockedByLna).toBe(false);

    const deniedRes = await runLnaScenario({
      baseUrl,
      port,
      initialPermission: 'denied',
      mode: 'passive',
      probeServer: probeSrv!,
    });
    expect(deniedRes.promptEvents.every((p) => p.status === 'denied')).toBe(true);
    expect(deniedRes.lnaPrompt?.status).toBe('denied');
    expect(deniedRes.newProbeHits).toHaveLength(0);
  });
});
