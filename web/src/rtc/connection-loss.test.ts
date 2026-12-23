import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ConnectionLossMonitor, ICE_RESTART_WAIT_MS, LOSS_GRACE_MS } from './connection-loss';

describe('ConnectionLossMonitor', () => {
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());
  const make = () => {
    const onIceRestart = vi.fn();
    const onReconnect = vi.fn();
    return { m: new ConnectionLossMonitor({ onIceRestart, onReconnect }), onIceRestart, onReconnect };
  };

  it('ignores a short hiccup', () => {
    const { m, onIceRestart } = make();
    m.update('disconnected');
    vi.advanceTimersByTime(LOSS_GRACE_MS - 1);
    m.update('connected');
    vi.advanceTimersByTime(60_000);
    expect(onIceRestart).not.toHaveBeenCalled();
  });

  it('tries an ICE restart, then a new session, once each', () => {
    const { m, onIceRestart, onReconnect } = make();
    m.update('disconnected');
    vi.advanceTimersByTime(LOSS_GRACE_MS);
    m.update('failed');
    expect(onIceRestart).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(ICE_RESTART_WAIT_MS);
    expect(onReconnect).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(60_000);
    expect(onReconnect).toHaveBeenCalledTimes(1);
  });

  it('does not start a new session when the ICE restart works', () => {
    const { m, onIceRestart, onReconnect } = make();
    m.update('failed');
    expect(onIceRestart).toHaveBeenCalledTimes(1);
    m.update('checking');
    m.update('connected');
    vi.advanceTimersByTime(60_000);
    expect(onReconnect).not.toHaveBeenCalled();
  });
});
