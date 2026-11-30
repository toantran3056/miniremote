import { registerSW } from 'virtual:pwa-register';
import { isEmbeddedHostApp } from './version';

export function isStandaloneMode(): boolean {
  if (typeof window === 'undefined') return false;
  const nav = navigator as Navigator & { standalone?: boolean };
  return window.matchMedia?.('(display-mode: standalone)').matches || nav.standalone === true;
}

export function isIOSDevice(): boolean {
  if (typeof navigator === 'undefined') return false;
  const ua = navigator.userAgent || '';
  if (/iPhone|iPad|iPod/i.test(ua)) return true;
  // iPadOS 13+ reports MacIntel with touch points
  return navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1;
}

export interface BeforeInstallPromptEvent extends Event {
  prompt: () => Promise<void>;
  userChoice: Promise<{ outcome: 'accepted' | 'dismissed' }>;
}

/**
 * Acquires Screen Wake Lock while active and automatically re-acquires it
 * when the page returns to the foreground (visibilityState === 'visible').
 */
export class WakeLockManager {
  private sentinel: WakeLockSentinel | null = null;
  private active = false;
  private boundVisHandler: (() => void) | null = null;

  start(): void {
    if (this.active) return;
    this.active = true;
    void this.request();
    this.boundVisHandler = () => {
      if (this.active && document.visibilityState === 'visible') {
        void this.request();
      }
    };
    document.addEventListener('visibilitychange', this.boundVisHandler);
  }

  private async request(): Promise<void> {
    if (!this.active || typeof navigator === 'undefined') return;
    const wl = (navigator as Navigator & { wakeLock?: { request(type: 'screen'): Promise<WakeLockSentinel> } })
      .wakeLock;
    if (!wl) return;
    try {
      if (this.sentinel && !this.sentinel.released) return;
      this.sentinel = await wl.request('screen');
      this.sentinel.addEventListener('release', () => {
        this.sentinel = null;
      });
    } catch {
      // Ignore (battery saver / unsupported browser / not visible)
    }
  }

  stop(): void {
    this.active = false;
    if (this.boundVisHandler) {
      document.removeEventListener('visibilitychange', this.boundVisHandler);
      this.boundVisHandler = null;
    }
    if (this.sentinel) {
      const s = this.sentinel;
      this.sentinel = null;
      void s.release().catch(() => {});
    }
  }
}

export function initServiceWorker(onNeedRefresh: (doReload: () => void) => void): void {
  if (typeof window === 'undefined' || !('serviceWorker' in navigator)) return;
  if (isEmbeddedHostApp()) return; // Embedded Windows Controller updates together with Host binary.
  try {
    const updateSW = registerSW({
      immediate: true,
      onNeedRefresh() {
        onNeedRefresh(() => {
          void updateSW(true);
        });
      },
    });
  } catch {
    // ignore in non-SW environments
  }
}
