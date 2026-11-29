/**
 * Pure state machine for near-automatic 2-way clipboard synchronization
 * across desktop (auto) and mobile iOS/Android (piggybacked on user gestures),
 * with echo/loop suppression.
 */
export class ClipboardSyncState {
  private pendingHostWrite: string | null = null;
  private lastSyncedText = '';
  private lastHostWriteAt = 0;
  private needsForegroundRead = false;

  /** Called when Host sends a new clipboard update. */
  onHostClipboard(text: string, nowMs = Date.now()): boolean {
    if (!text || text === this.lastSyncedText) {
      return false;
    }
    this.lastSyncedText = text;
    this.lastHostWriteAt = nowMs;
    this.pendingHostWrite = text;
    return true;
  }

  /** Returns the pending text waiting to be written to device clipboard, if any. */
  getPendingWrite(): string | null {
    return this.pendingHostWrite;
  }

  /** Clears pending write once navigator.clipboard.writeText succeeds (or starts). */
  markWriteSucceeded(text: string, nowMs = Date.now()): void {
    if (this.pendingHostWrite === text) {
      this.pendingHostWrite = null;
    }
    this.lastSyncedText = text;
    this.lastHostWriteAt = nowMs;
  }

  /** Restores pending write if navigator.clipboard.writeText was rejected. */
  restorePendingWrite(text: string): void {
    if (this.pendingHostWrite === null && this.lastSyncedText === text) {
      this.pendingHostWrite = text;
    }
  }

  /** Marks that the app just returned to foreground (user may have copied text in another app). */
  onReturnForeground(): void {
    this.needsForegroundRead = true;
  }

  /**
   * Returns true if the current user gesture should attempt readText() for
   * foreground-return sync. Never reads when a Host-to-device write is still pending.
   */
  consumeForegroundReadFlag(autoReadEnabled: boolean): boolean {
    if (!autoReadEnabled || !this.needsForegroundRead || this.pendingHostWrite !== null) {
      return false;
    }
    this.needsForegroundRead = false;
    return true;
  }

  /** Restores foreground read flag if an earlier event (e.g. pointerup) was rejected before click. */
  restoreForegroundReadFlag(): void {
    this.needsForegroundRead = true;
  }

  /**
   * Evaluates local text read from device clipboard; returns true iff it should
   * be forwarded to Host (non-empty, changed, and not an echo of a recent Host write).
   */
  acceptLocalRead(text: string, nowMs = Date.now(), suppressWindowMs = 2500): boolean {
    if (!text) return false;
    if (text === this.lastSyncedText) {
      return false;
    }
    if (nowMs - this.lastHostWriteAt < suppressWindowMs && text === this.pendingHostWrite) {
      return false;
    }
    this.lastSyncedText = text;
    return true;
  }
}
