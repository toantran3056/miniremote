/** ICE often recovers from a short "disconnected" by itself. */
export const LOSS_GRACE_MS = 3_000;
/** Time given to an ICE restart before a completely new session is started. */
export const ICE_RESTART_WAIT_MS = 8_000;

export interface ConnectionLossActions {
  onIceRestart: () => void;
  onReconnect: () => void;
}

/** Recovers an established session whose network path died: ICE restart first, then a new session. */
export class ConnectionLossMonitor {
  private readonly actions: ConnectionLossActions;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private restarted = false;

  constructor(actions: ConnectionLossActions) {
    this.actions = actions;
  }

  reset(): void {
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    this.restarted = false;
  }

  update(iceState: string): void {
    if (iceState === 'connected' || iceState === 'completed') {
      this.reset();
    } else if (iceState === 'disconnected' && !this.timer) {
      this.timer = setTimeout(() => this.restart(), LOSS_GRACE_MS);
    } else if (iceState === 'failed' && !this.restarted) {
      if (this.timer) clearTimeout(this.timer);
      this.restart();
    }
  }

  private restart(): void {
    this.restarted = true;
    this.timer = setTimeout(() => {
      this.reset();
      this.actions.onReconnect();
    }, ICE_RESTART_WAIT_MS);
    this.actions.onIceRestart();
  }
}
