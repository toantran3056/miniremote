import { execFileSync, spawn } from 'node:child_process';
import path from 'node:path';

const webDir = path.resolve(import.meta.dirname, '..');
const pwCli = path.join(webDir, 'node_modules', '@playwright', 'test', 'cli.js');
const extraArgs = process.argv.slice(2);

function runProject(project) {
  return new Promise((resolve) => {
    const child = spawn(
      process.execPath,
      [pwCli, 'test', '--project', project, '--reporter=list', ...extraArgs],
      { cwd: webDir, stdio: ['ignore', 'pipe', 'pipe'] },
    );

    let expectedTests = 1;
    let passed = 0;
    let failed = 0;
    let skipped = 0;
    let settled = false;
    let killTimer = null;

    const finish = (code) => {
      if (settled) return;
      settled = true;
      if (killTimer) clearTimeout(killTimer);
      resolve(code);
    };

    const check = (chunk) => {
      const txt = chunk.toString('utf8');
      const runMatch = txt.match(/Running\s+(\d+)\s+tests?/);
      if (runMatch) {
        expectedTests = Math.max(1, Number(runMatch[1]));
      }
      const okMatches = txt.match(/^\s*(?:ok|✓)\s+\d+\s+\[/gm);
      if (okMatches) passed += okMatches.length;
      const failMatches = txt.match(/^\s*[x✘×]\s+\d+\s+\[/gm);
      if (failMatches) failed += failMatches.length;
      const skipMatches = txt.match(/^\s*-\s+\d+\s+\[/gm);
      if (skipMatches) skipped += skipMatches.length;

      // If Playwright hangs during Windows temp-dir cleanup after ALL tests finish, force-clean after 5s grace.
      if (passed + failed + skipped >= expectedTests && !killTimer) {
        killTimer = setTimeout(() => {
          try {
            if (process.platform === 'win32' && child.pid) {
              execFileSync('taskkill', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' });
            } else {
              child.kill('SIGKILL');
            }
          } catch {
            // ignore
          }
          finish(failed > 0 ? 1 : 0);
        }, 5000);
      }
    };

    child.stdout.on('data', (d) => {
      process.stdout.write(d);
      check(d);
    });
    child.stderr.on('data', (d) => process.stderr.write(d));
    child.on('exit', (code) => finish(code ?? (failed > 0 ? 1 : 0)));
  });
}

const c1 = await runProject('chromium');
const c2 = await runProject('webkit');
process.exit(c1 !== 0 ? c1 : c2);
