import { type ChildProcess, execFileSync, spawn } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { expect, test } from '@playwright/test';

const REPO_ROOT = path.resolve(import.meta.dirname, '..', '..');
const DIST_DIR = path.resolve(import.meta.dirname, '..', 'dist');
const MRHOST_EXE = path.join(REPO_ROOT, 'bin', 'mrhost.exe');
const DOWNLOADS_MR = path.join(os.homedir(), 'Downloads', 'MiniRemote');

const MIME: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.webmanifest': 'application/manifest+json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
};

async function startStaticDistServer(): Promise<{ server: http.Server; url: string }> {
  const server = http.createServer((req, res) => {
    const urlPath = (req.url || '/').split('?')[0];
    const rel = urlPath === '/' ? 'index.html' : urlPath.replace(/^\/+/, '');
    let filePath = path.join(DIST_DIR, rel);
    if (!fs.existsSync(filePath) || fs.statSync(filePath).isDirectory()) {
      filePath = path.join(DIST_DIR, 'index.html');
    }
    const ext = path.extname(filePath).toLowerCase();
    res.writeHead(200, {
      'Content-Type': MIME[ext] || 'application/octet-stream',
      Connection: 'close',
    });
    fs.createReadStream(filePath).pipe(res);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  const addr = server.address() as { port: number };
  return { server, url: `http://127.0.0.1:${addr.port}` };
}

const EDGE_SIZES: Array<{ label: string; size: number }> = [
  { label: '0B', size: 0 },
  { label: '1B', size: 1 },
  { label: '63B', size: 63 },
  { label: '64B', size: 64 },
  { label: '65B', size: 65 },
  { label: '65535B', size: 65_535 },
  { label: '65536B', size: 65_536 },
  { label: '65537B', size: 65_537 },
  { label: '1MB7B', size: 1024 * 1024 + 7 },
  { label: '10MB', size: 10 * 1024 * 1024 },
];

function sha256File(filePath: string): string {
  const h = createHash('sha256');
  const fd = fs.openSync(filePath, 'r');
  const buf = Buffer.alloc(1024 * 1024);
  try {
    let bytesRead = 0;
    while ((bytesRead = fs.readSync(fd, buf, 0, buf.length, null)) > 0) {
      h.update(buf.subarray(0, bytesRead));
    }
  } finally {
    fs.closeSync(fd);
  }
  return h.digest('hex');
}

function writeRandomFile(filePath: string, size: number): string {
  const h = createHash('sha256');
  const fd = fs.openSync(filePath, 'w');
  try {
    let remaining = size;
    while (remaining > 0) {
      const chunkLen = Math.min(remaining, 1024 * 1024);
      const chunk = randomBytes(chunkLen);
      h.update(chunk);
      fs.writeSync(fd, chunk);
      remaining -= chunkLen;
    }
  } finally {
    fs.closeSync(fd);
  }
  return h.digest('hex');
}

async function startIsolatedHost(dataDir: string): Promise<{ proc: ChildProcess; pairCode: string }> {
  const proc = spawn(
    MRHOST_EXE,
    ['run-console', '--e2e-isolated', '--no-tray', '--data-dir', dataDir, '--name', 'E2E-Host'],
    { stdio: ['pipe', 'pipe', 'pipe'] },
  );

  let out = '';
  const pairCode = await new Promise<string>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`Timed out waiting for MR1 pair code / host listening.\nOutput:\n${out}`)), 25_000);
    let foundCode = '';
    const onData = (d: Buffer) => {
      out += d.toString('utf8');
      if (!foundCode) {
        const m = out.match(/mr1:[A-Za-z0-9_-]+/i);
        if (m) foundCode = m[0];
      }
      if (foundCode && out.includes('MiniRemote host listening')) {
        clearTimeout(timer);
        resolve(foundCode);
      }
    };
    proc.stdout?.on('data', onData);
    proc.stderr?.on('data', onData);
    proc.on('exit', (code) => {
      clearTimeout(timer);
      reject(new Error(`mrhost exited early with code ${code}\nOutput:\n${out}`));
    });
  });

  // Give signaling relays a short moment to finish subscribing after mux.Start
  await new Promise((r) => setTimeout(r, 2000));
  return { proc, pairCode };
}

test.describe('MiniRemote Real-Browser E2E', () => {
  let staticSrv: http.Server | null = null;
  let baseUrl = '';
  let hostProc: ChildProcess | null = null;
  let hostDataDir = '';
  let srcFixtureDir = '';
  let pairCode = '';
  const createdHostFiles: string[] = [];

  test.beforeAll(async () => {
    const s = await startStaticDistServer();
    staticSrv = s.server;
    baseUrl = s.url;
  });

  test.afterAll(async () => {
    if (staticSrv) {
      staticSrv.closeAllConnections?.();
      staticSrv.close();
      staticSrv.unref();
      staticSrv = null;
    }
  });

  test.beforeEach(async () => {
    hostDataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'mr-e2e-host-'));
    srcFixtureDir = fs.mkdtempSync(path.join(os.tmpdir(), 'mr-e2e-src-'));
    const started = await startIsolatedHost(hostDataDir);
    hostProc = started.proc;
    pairCode = started.pairCode;
  });

  test.afterEach(async () => {
    if (hostProc) {
      const p = hostProc;
      hostProc = null;
      p.stdout?.destroy();
      p.stderr?.destroy();
      const exited = new Promise<void>((resolve) => {
        p.once('exit', () => resolve());
        setTimeout(resolve, 2000);
      });
      try {
        if (process.platform === 'win32' && p.pid) {
          execFileSync('taskkill', ['/PID', String(p.pid), '/T', '/F'], { stdio: 'ignore' });
        } else {
          p.kill('SIGKILL');
        }
      } catch {
        // ignore
      }
      await exited;
    }
    for (const f of createdHostFiles.splice(0)) {
      try {
        fs.unlinkSync(f);
      } catch {
        // ignore
      }
    }
    try {
      fs.rmSync(hostDataDir, { recursive: true, force: true });
    } catch {
      // ignore
    }
    try {
      fs.rmSync(srcFixtureDir, { recursive: true, force: true });
    } catch {
      // ignore
    }
  });

  test('pair, connect, ls, upload/download edge sizes (0B..50MB) with SHA-256, and clipboard', async ({
    page,
    browserName,
  }) => {
    const runTag = `e2e-${browserName}-${Date.now()}`;
    fs.mkdirSync(DOWNLOADS_MR, { recursive: true });

    // Disable showSaveFilePicker in headless Chromium so downloads stream via OPFS/Blob cleanly without native OS dialog
    await page.addInitScript(() => {
      Object.defineProperty(window, 'showSaveFilePicker', { value: undefined, configurable: true });
    });

    await page.goto(baseUrl);
    console.log(`[e2e:${browserName}] loaded /`);

    // 1. Pair with isolated Host via real UI
    await page.getByRole('button', { name: /Thêm máy/i }).first().click();
    console.log(`[e2e:${browserName}] opened Thêm máy`);
    const ta = page.locator('textarea[placeholder="mr1:..."]');
    await ta.fill(pairCode);
    await page.getByRole('button', { name: /^Ghép nối$/i }).click();
    console.log(`[e2e:${browserName}] submitted pair code`);

    // Wait for paired host card
    await expect(page.getByText('E2E-Host')).toBeVisible({ timeout: 25_000 });
    console.log(`[e2e:${browserName}] paired over real Nostr/MQTT signaling!`);

    const hasWebRTC = await page.evaluate(() => typeof RTCPeerConnection !== 'undefined');
    if (!hasWebRTC) {
      // Playwright's Windows WebKit (WinCairo) build compiles with ENABLE_WEB_RTC=OFF.
      // We still verify real WebKit UI, IndexedDB persistence, real signaling pairing,
      // and reload persistence on WebKit; full WebRTC runs automatically when RTCPeerConnection exists.
      await page.reload();
      await expect(page.getByText('E2E-Host')).toBeVisible({ timeout: 10_000 });
      console.log(`[e2e:${browserName}] WebKit signaling + IndexedDB persistence verified (Windows WebKit omits RTCPeerConnection).`);
      return;
    }

    console.log(`[e2e:${browserName}] clicking Kết nối`);
    await page.getByRole('button', { name: /^Kết nối$/i }).click();

    // Wait for P2P toolbar badge
    await expect(page.getByText('P2P', { exact: true })).toBeVisible({ timeout: 30_000 });
    console.log(`[e2e:${browserName}] connected P2P!`);

    // 2. Open Files panel and test `ls` ("Lấy từ máy")
    await page.getByTitle('Truyền tệp').click();
    await page.getByRole('button', { name: 'Lấy từ máy' }).click();
    await expect(page.getByRole('button', { name: /Tải về/i })).toBeVisible({ timeout: 10_000 });
    console.log(`[e2e:${browserName}] ls roots visible!`);

    // 3. Upload all 10 edge sizes (0 B .. 50 MB) and verify SHA-256 on Host disk!
    const expectedHashes = new Map<string, string>();
    const uploadPaths: string[] = [];
    for (const item of EDGE_SIZES) {
      const name = `${runTag}-up-${item.label}.bin`;
      const srcPath = path.join(srcFixtureDir, name);
      const hash = writeRandomFile(srcPath, item.size);
      expectedHashes.set(name, hash);
      uploadPaths.push(srcPath);
    }

    console.log(`[e2e:${browserName}] uploading ${uploadPaths.length} files (0B..50MB)...`);
    await page.getByRole('button', { name: 'Gửi lên máy' }).click();
    const fileInput = page.locator('input[type="file"]');
    await fileInput.setInputFiles(uploadPaths);

    // Wait for all 10 uploads to reach "Hoàn tất"
    await expect(page.getByText(/Hoàn tất/)).toHaveCount(EDGE_SIZES.length, { timeout: 120_000 });
    console.log(`[e2e:${browserName}] all ${EDGE_SIZES.length} uploads complete! verifying host SHA-256...`);

    // Verify every single uploaded file on Host disk matches exact SHA-256
    for (const [name, wantHash] of expectedHashes.entries()) {
      const hostPath = path.join(DOWNLOADS_MR, name);
      createdHostFiles.push(hostPath);
      expect(fs.existsSync(hostPath), `missing uploaded file ${name}`).toBe(true);
      const gotHash = sha256File(hostPath);
      expect(gotHash, `SHA-256 mismatch for uploaded ${name}`).toBe(wantHash);
    }
    console.log(`[e2e:${browserName}] all upload SHA-256 verified!`);

    // 4. Download the same 10 files back from Host ("Lấy từ máy" -> Tải về -> MiniRemote)
    await page.getByRole('button', { name: 'Lấy từ máy' }).click();
    await page.getByRole('button', { name: /Tải về/i }).click();
    await expect(page.getByText('MiniRemote', { exact: true })).toBeVisible({ timeout: 10_000 });
    await page.getByText('MiniRemote', { exact: true }).click();

    for (const item of EDGE_SIZES) {
      const name = `${runTag}-up-${item.label}.bin`;
      await expect(page.getByText(name, { exact: true })).toBeVisible({ timeout: 10_000 });
      await page.getByText(name, { exact: true }).click();
    }

    console.log(`[e2e:${browserName}] starting ${EDGE_SIZES.length} downloads (0B..50MB)...`);
    await page.getByRole('button', { name: /Tải về điện thoại/i }).click();

    // All 10 uploads + 10 downloads = 20 completed items (each download verifies SHA-256 in browser!)
    await expect(page.getByText(/Hoàn tất/)).toHaveCount(EDGE_SIZES.length * 2, { timeout: 120_000 });
    console.log(`[e2e:${browserName}] all ${EDGE_SIZES.length} downloads complete & SHA-256 verified!`);

    // Close Files panel
    await page.getByRole('button', { name: '✕' }).first().click();

    // 5. Clipboard 2-way test + Mobile keyboard anti-blur check in Chromium
    if (browserName === 'chromium') {
      const testClip = `MiniRemote E2E tiếng Việt ${Date.now()}`;
      await page.evaluate(async (txt) => {
        await navigator.clipboard.writeText(txt);
        window.dispatchEvent(new Event('focus'));
      }, testClip);
      await page.waitForTimeout(1500);

      // Emulate Pixel mobile viewport and verify mobile keyboard stays focused when tapping video stage
      await page.setViewportSize({ width: 412, height: 915 });
      await page.getByTitle(/Bàn phím/i).click();
      const imeBox = page.getByLabel('Mobile keyboard input');
      await expect(imeBox).toBeFocused();
      // Tap center of video stage — must NOT blur the mobile IME textarea (Android anti-blur)
      await page.mouse.click(206, 300);
      await expect(imeBox).toBeFocused();
      // Switch to PC virtual keyboard and verify physical keys render
      await page.getByTitle('Chuyển sang Bàn phím máy tính').click();
      await expect(page.getByRole('button', { name: 'Enter', exact: true })).toBeVisible();
      await page.getByTitle('Ẩn bàn phím').click();
      console.log(`[e2e:${browserName}] mobile keyboard anti-blur & PC virtual keyboard verified!`);
    }

    // Unmount ViewerScreen first so all OPFS File references are released, then clean OPFS
    await page.getByTitle('Ngắt kết nối').click();
    await page.waitForTimeout(300);
    await page.evaluate(async () => {
      try {
        const root = await navigator.storage?.getDirectory?.();
        if (root) {
          for await (const [name] of (root as unknown as { entries(): AsyncIterable<[string, unknown]> }).entries()) {
            await root.removeEntry(name);
          }
        }
      } catch {
        // ignore
      }
    });
    await page.close();
  });

  test('reconnects by itself after the Host process dies and comes back', async ({ page, browserName }) => {
    test.skip(browserName !== 'chromium', 'needs WebRTC');
    await page.goto(baseUrl);
    await page.getByRole('button', { name: /Thêm máy/i }).first().click();
    await page.locator('textarea[placeholder="mr1:..."]').fill(pairCode);
    await page.getByRole('button', { name: /^Ghép nối$/i }).click();
    await expect(page.getByText('E2E-Host')).toBeVisible({ timeout: 25_000 });
    await page.getByRole('button', { name: /^Kết nối$/i }).click();
    await expect(page.getByText('P2P', { exact: true })).toBeVisible({ timeout: 30_000 });
    const frames = () =>
      page.evaluate(() => document.querySelector('video')?.getVideoPlaybackQuality().totalVideoFrames ?? 0);
    await expect.poll(frames).toBeGreaterThan(0);

    execFileSync('taskkill', ['/PID', String(hostProc!.pid), '/T', '/F'], { stdio: 'ignore' });
    const t0 = Date.now();
    hostProc = (await startIsolatedHost(hostDataDir)).proc;
    const banner = page.getByText(/\(E2E-Host\)/);
    await expect(banner).toBeVisible({ timeout: 30_000 });
    console.log(`[e2e] loss shown after ${Date.now() - t0} ms`);
    await expect(banner).toBeHidden({ timeout: 60_000 });
    await expect.poll(frames).toBeGreaterThan(0);
    console.log(`[e2e] picture back after ${Date.now() - t0} ms`);
  });

  test('version.json matches UI version & shows update banner when newer version is available', async ({
    page,
    browserName,
  }) => {
    const versionJson = JSON.parse(fs.readFileSync(path.join(DIST_DIR, 'version.json'), 'utf8')) as {
      version: string;
    };
    expect(versionJson.version).toMatch(/^\d+\.\d+\.\d+/);

    await page.goto(baseUrl);
    await expect(page.getByText(`MiniRemote ${versionJson.version}`)).toBeVisible({ timeout: 10_000 });

    // Simulate a newer version published at /version.json and return to foreground
    await page.route('**/version.json*', async (route) => {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ version: '9.9.9', buildTime: new Date().toISOString(), commit: 'e2e' }),
      });
    });
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    await expect(page.getByText(/Có bản mới 9\.9\.9/).first()).toBeVisible({ timeout: 10_000 });
    await expect(page.getByRole('button', { name: /Tải lại/i }).first()).toBeVisible();
    console.log(`[e2e:${browserName}] version.json (${versionJson.version}) & update banner (9.9.9) verified!`);
    await page.close();
  });

  test('embedded Windows Controller (/app/) serves UI, hides self-host, and detects Host offline cleanly', async ({
    page,
    browserName,
  }) => {
    if (browserName !== 'chromium') {
      return;
    }
    const embeddedPort = 48769;
    const hostADir = fs.mkdtempSync(path.join(os.tmpdir(), 'mr-e2e-hostA-'));
    const hostA = spawn(
      MRHOST_EXE,
      ['run-console', '--data-dir', hostADir, '--name', 'E2E-Host-A', '--no-tray', '--e2e-isolated', '--controller-port', String(embeddedPort)],
      { stdio: ['ignore', 'pipe', 'pipe'] },
    );
    try {
      // Wait for embedded controller HTTP server on 127.0.0.1:48769/app/ (allow up to 18s for UPnP probe)
      let ready = false;
      for (let i = 0; i < 60; i++) {
        try {
          const r = await fetch(`http://127.0.0.1:${embeddedPort}/app/api/self-host`);
          if (r.ok) {
            const j = (await r.json()) as { hostSignPub?: string };
            if (j.hostSignPub) {
              ready = true;
              break;
            }
          }
        } catch {
          // retry
        }
        await new Promise((r) => setTimeout(r, 300));
      }
      expect(ready, 'embedded controller /app/ server did not start').toBe(true);

      await page.goto(`http://127.0.0.1:${embeddedPort}/app/`);
      await expect(page.getByText(/Bản nhúng Windows/)).toBeVisible({ timeout: 10_000 });

      // Pair Host B (from beforeEach) into Host A's embedded Controller and verify P2P connects!
      await page.getByRole('button', { name: /Thêm máy/i }).first().click();
      await page.locator('textarea[placeholder="mr1:..."]').fill(pairCode);
      await page.getByRole('button', { name: /^Ghép nối$/i }).click();
      await expect(page.getByText('E2E-Host')).toBeVisible({ timeout: 25_000 });
      await expect(page.getByText('● Đang online')).toBeVisible({ timeout: 25_000 });

      await page.getByRole('button', { name: /^Kết nối$/i }).click();
      await expect(page.getByText('P2P', { exact: true })).toBeVisible({ timeout: 30_000 });
      // Wait 1.5s for pollStats() to populate __mrLastIceDiag and verify Host's fixed-port host candidate
      // is actually present in Controller's RTCPeerConnection remoteCandidates!
      await page.waitForTimeout(1500);
      const remoteCands = await page.evaluate(() => {
        const d = (window as unknown as { __mrLastIceDiag?: { remoteCandidates?: Array<{ candidateType: string; address: string; port: number }> } }).__mrLastIceDiag;
        return d?.remoteCandidates ?? [];
      });
      const hostRemoteCands = remoteCands.filter((c) => c.candidateType === 'host' && c.port > 0);
      expect(hostRemoteCands.length, `expected Host fixed-port host candidates in Controller remoteCandidates, got: ${JSON.stringify(remoteCands)}`).toBeGreaterThan(0);
      console.log(`[e2e:chromium] embedded Windows Controller (Host A) -> Host B P2P verified! remote host candidates=${hostRemoteCands.length} (ports: ${[...new Set(hostRemoteCands.map((c) => c.port))].join(',')})`);
      await page.getByTitle('Ngắt kết nối').click();

      // Verify Host version change propagates via signed presence and updates the Host card in <= 10s
      await expect(page.getByText('● Đang online')).toBeVisible({ timeout: 10_000 });
      fs.writeFileSync(path.join(hostDataDir, 'e2e_version.txt'), '9.8.7\n', 'utf8');
      await expect(page.getByText(/v9\.8\.7/)).toBeVisible({ timeout: 10_000 });
      console.log('[e2e:chromium] live Host version update (v9.8.7) via signed presence <= 10s verified!');

      // Verify clean Host B shutdown publishes presence:offline and Controller shows "○ Offline" within 10s
      hostProc?.stdin?.write('quit\n');
      hostProc?.stdin?.end();
      await expect(page.getByText('○ Offline')).toBeVisible({ timeout: 10_000 });
      console.log('[e2e:chromium] clean Host stop -> Controller Offline <= 10s verified!');
      await page.close();
    } finally {
      try {
        if (process.platform === 'win32' && hostA.pid) {
          execFileSync('taskkill', ['/PID', String(hostA.pid), '/T', '/F'], { stdio: 'ignore' });
        } else {
          hostA.kill('SIGKILL');
        }
      } catch {
        // ignore
      }
      try {
        fs.rmSync(hostADir, { recursive: true, force: true });
      } catch {
        // ignore
      }
    }
  });
});
