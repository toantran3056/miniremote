export type JitterRecoveryAction = 'none' | 'reset_only' | 'reset_with_keyframe' | 'ice_restart';

export const JB_HIGH_THRESHOLD_MS = 150;
export const JB_RECOVERY_COOLDOWN_MS = 5000;
export const JB_KEYFRAME_COOLDOWN_MS = 15000;
export const JB_ICE_RESTART_PERSIST_MS = 6000;

/**
 * Rate-limited jitter buffer recovery tracker.
 * Prevents endless keyframe/ICE-restart loops by enforcing at most 1 recovery action
 * every 5 seconds and at most 1 keyframe request every 15 seconds.
 */
export class JitterRecoveryTracker {
  private highSinceMs: number | null = null;
  private consecutiveHigh = 0;
  private lastRecoveryMs = 0;
  private lastKeyframeMs = 0;

  reset(): void {
    this.highSinceMs = null;
    this.consecutiveHigh = 0;
    this.lastRecoveryMs = 0;
    this.lastKeyframeMs = 0;
  }

  step(jitterBufferMs: number | null, hasNewFrames: boolean, nowMs: number): JitterRecoveryAction {
    if (jitterBufferMs === null || jitterBufferMs <= JB_HIGH_THRESHOLD_MS) {
      this.highSinceMs = null;
      this.consecutiveHigh = 0;
      return 'none';
    }
    if (!hasNewFrames) {
      return 'none';
    }

    this.consecutiveHigh++;
    if (this.highSinceMs === null) {
      this.highSinceMs = nowMs;
    }
    if (this.consecutiveHigh < 2) {
      return 'none';
    }

    if (this.lastRecoveryMs !== 0 && nowMs - this.lastRecoveryMs < JB_RECOVERY_COOLDOWN_MS) {
      return 'none';
    }

    if (nowMs - this.highSinceMs >= JB_ICE_RESTART_PERSIST_MS) {
      this.lastRecoveryMs = nowMs;
      this.highSinceMs = null;
      this.consecutiveHigh = 0;
      return 'ice_restart';
    }

    this.lastRecoveryMs = nowMs;
    if (this.lastKeyframeMs === 0 || nowMs - this.lastKeyframeMs >= JB_KEYFRAME_COOLDOWN_MS) {
      this.lastKeyframeMs = nowMs;
      return 'reset_with_keyframe';
    }
    return 'reset_only';
  }
}
