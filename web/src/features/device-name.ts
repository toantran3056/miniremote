import type { Lang } from './i18n';

/**
 * Generates a human-friendly device name suggestion from userAgent + standalone PWA state,
 * avoiding duplicate "Mobile Browser" labels across iPhone/Android/Desktop devices.
 */
export function suggestDeviceName(
  ua = typeof navigator !== 'undefined' ? navigator.userAgent : '',
  standalone = false,
): string {
  const isIPhone = /iPhone/i.test(ua);
  const isIPad = /iPad/i.test(ua) || (/Macintosh/i.test(ua) && typeof navigator !== 'undefined' && navigator.maxTouchPoints > 1);
  const isAndroid = /Android/i.test(ua);
  const isWin = /Windows/i.test(ua);
  const isMac = /Macintosh|Mac OS X/i.test(ua) && !isIPad;

  const os = isIPhone
    ? 'iPhone'
    : isIPad
      ? 'iPad'
      : isAndroid
        ? 'Android'
        : isWin
          ? 'Windows'
          : isMac
            ? 'macOS'
            : 'Thiết bị';

  if (standalone) return `${os} – PWA`;
  if (/Edg\//i.test(ua)) return `${os} – Edge`;
  if (/CriOS|Chrome/i.test(ua)) return `${os} – Chrome`;
  if (/FxiOS|Firefox/i.test(ua)) return `${os} – Firefox`;
  if (/Safari/i.test(ua)) return `${os} – Safari`;
  return os;
}

/**
 * Safely formats a Unix timestamp that may be in seconds (Go int64) or milliseconds (JS Date.now).
 * Prevents the 1970 date display bug.
 */
export function formatUnixTimestamp(ts: number | string | undefined | null, lang: Lang = 'vi'): string {
  if (ts === undefined || ts === null || ts === '' || ts === 0) {
    return lang === 'en' ? 'Never' : 'Chưa có';
  }
  const num = typeof ts === 'number' ? ts : Number(ts);
  if (Number.isFinite(num) && num > 0) {
    const ms = num < 1e12 ? num * 1000 : num;
    return new Date(ms).toLocaleString(lang === 'en' ? 'en-US' : 'vi-VN', {
      day: '2-digit',
      month: '2-digit',
      year: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    });
  }
  const d = new Date(String(ts));
  if (!Number.isNaN(d.getTime())) {
    return d.toLocaleString(lang === 'en' ? 'en-US' : 'vi-VN');
  }
  return lang === 'en' ? 'Never' : 'Chưa có';
}
