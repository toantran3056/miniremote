declare const __APP_VERSION__: string;
declare const __BUILD_TIME__: string;
declare const __GIT_COMMIT__: string;

export const APP_VERSION: string = typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : '1.2.0';
export const BUILD_TIME: string = typeof __BUILD_TIME__ !== 'undefined' ? __BUILD_TIME__ : '';
export const GIT_COMMIT: string = typeof __GIT_COMMIT__ !== 'undefined' ? __GIT_COMMIT__ : '';

export interface VersionInfo {
  version: string;
  buildTime?: string;
  commit?: string;
}

/** True when running inside the Host-embedded Windows Controller app (http://127.0.0.1:48765/app/). */
export function isEmbeddedHostApp(): boolean {
  if (typeof window === 'undefined') return false;
  return (
    (window.location.hostname === '127.0.0.1' || window.location.hostname === 'localhost') &&
    window.location.pathname.startsWith('/app')
  );
}

export function compareSemver(a: string, b: string): number {
  const parse = (s: string) =>
    s
      .trim()
      .replace(/^v/i, '')
      .split('-')[0]
      .split('.')
      .map((n) => Number.parseInt(n, 10) || 0);
  const pa = parse(a);
  const pb = parse(b);
  for (let i = 0; i < 3; i++) {
    const da = pa[i] ?? 0;
    const db = pb[i] ?? 0;
    if (da !== db) return da < db ? -1 : 1;
  }
  return 0;
}

export function isNewerSemver(current: string, candidate: string): boolean {
  return compareSemver(current, candidate) < 0;
}

export async function fetchLatestWebVersion(): Promise<VersionInfo | null> {
  try {
    const res = await fetch(`./version.json?t=${Date.now()}`, { cache: 'no-store' });
    if (!res.ok) return null;
    const data = (await res.json()) as Partial<VersionInfo>;
    if (typeof data.version !== 'string' || !data.version.trim()) return null;
    return {
      version: data.version.trim(),
      buildTime: data.buildTime,
      commit: data.commit,
    };
  } catch {
    return null;
  }
}

export async function applyWebUpdateAndReload(swReload?: (() => void) | null): Promise<void> {
  if (swReload) {
    try {
      swReload();
    } catch {
      // fall through
    }
  }
  if (typeof navigator !== 'undefined' && 'serviceWorker' in navigator) {
    try {
      const regs = await navigator.serviceWorker.getRegistrations();
      for (const reg of regs) {
        await reg.update().catch(() => {});
        if (reg.waiting) {
          reg.waiting.postMessage({ type: 'SKIP_WAITING' });
        }
      }
    } catch {
      // ignore
    }
  }
  window.location.reload();
}
