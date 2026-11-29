import { describe, expect, it } from 'vitest';
import { ClipboardSyncState } from './clipboard-sync';

describe('ClipboardSyncState', () => {
  it('queues host clipboard as pending write and clears on gesture success', () => {
    const st = new ClipboardSyncState();
    expect(st.onHostClipboard('Xin chào tiếng Việt', 1000)).toBe(true);
    expect(st.getPendingWrite()).toBe('Xin chào tiếng Việt');

    // Duplicate from host is ignored
    expect(st.onHostClipboard('Xin chào tiếng Việt', 1200)).toBe(false);

    // Gesture writes successfully
    st.markWriteSucceeded('Xin chào tiếng Việt', 1500);
    expect(st.getPendingWrite()).toBeNull();

    // Reading back the exact same text must NOT echo back to Host (loop guard)
    expect(st.acceptLocalRead('Xin chào tiếng Việt', 1600)).toBe(false);
  });

  it('restores pending write if clipboard write fails so next gesture retries', () => {
    const st = new ClipboardSyncState();
    st.onHostClipboard('secret-1', 1000);
    st.markWriteSucceeded('secret-1', 1050);
    st.restorePendingWrite('secret-1');
    expect(st.getPendingWrite()).toBe('secret-1');
  });

  it('triggers foreground read once when enabled and no host write is pending', () => {
    const st = new ClipboardSyncState();
    st.onReturnForeground();
    expect(st.consumeForegroundReadFlag(false)).toBe(false);

    // Blocked while a host write is pending
    st.onHostClipboard('from-host', 1000);
    expect(st.consumeForegroundReadFlag(true)).toBe(false);

    // Once host write completes, foreground read is allowed once
    st.markWriteSucceeded('from-host', 1100);
    expect(st.consumeForegroundReadFlag(true)).toBe(true);
    expect(st.consumeForegroundReadFlag(true)).toBe(false);

    // New local text is accepted and updates loop-guard state
    expect(st.acceptLocalRead('copied-on-iphone', 2000)).toBe(true);
    expect(st.acceptLocalRead('copied-on-iphone', 2100)).toBe(false);
  });
});
