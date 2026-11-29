import { useState } from 'preact/hooks';
import type { RelayPromptState } from '../rtc/session';

export function RelayConsentModal({
  prompt,
  onApprove,
  onCancel,
  onCopyDiagLog,
}: {
  prompt: RelayPromptState;
  onApprove: () => void;
  onCancel: () => void;
  onCopyDiagLog?: () => Promise<void> | void;
}) {
  const [copied, setCopied] = useState(false);
  const usedStr = prompt.usage
    ? `${prompt.usage.usedMB.toFixed(1)} / ${prompt.usage.budgetMB} MB`
    : '0 / 500 MB';

  const handleCopy = async () => {
    if (!onCopyDiagLog) return;
    await onCopyDiagLog();
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  return (
    <div
      style={{
        position: 'fixed',
        inset: 0,
        background: 'rgba(2, 6, 23, 0.78)',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        padding: 16,
        zIndex: 9999,
      }}
    >
      <div
        style={{
          background: '#1e293b',
          border: '1px solid #475569',
          borderRadius: 12,
          padding: 18,
          maxWidth: 440,
          width: '100%',
          color: '#f8fafc',
          boxShadow: '0 20px 50px rgba(0,0,0,0.6)',
        }}
      >
        <h3 style={{ margin: '0 0 10px 0', fontSize: '1.05rem', color: '#fbbf24' }}>
          Không kết nối trực tiếp được với {prompt.hostName}
        </h3>
        <p style={{ margin: '0 0 10px 0', fontSize: '0.92rem', lineHeight: 1.45 }}>
          Bạn có muốn kết nối qua máy chủ trung gian <strong>Metered.ca</strong> không?
        </p>
        <ul style={{ margin: '0 0 16px 18px', padding: 0, fontSize: '0.88rem', color: '#cbd5e1', lineHeight: 1.5 }}>
          <li>Dữ liệu vẫn được mã hoá đầu cuối, máy chủ trung gian không xem được nội dung.</li>
          <li>
            Tốn hạn mức trung gian: đã dùng <strong>{usedStr}</strong> tháng này.
          </li>
        </ul>
        <div style={{ display: 'flex', gap: 8, justifyContent: 'space-between', flexWrap: 'wrap', alignItems: 'center' }}>
          {onCopyDiagLog && (
            <button
              onClick={() => void handleCopy()}
              style={{
                background: '#0f172a',
                color: '#93c5fd',
                border: '1px solid #334155',
                borderRadius: 8,
                padding: '9px 12px',
                fontSize: '0.82rem',
                fontWeight: 600,
                cursor: 'pointer',
              }}
            >
              {copied ? 'Đã copy log!' : 'Copy log chẩn đoán'}
            </button>
          )}
          <div style={{ display: 'flex', gap: 8, marginLeft: 'auto' }}>
            <button
              onClick={onCancel}
              style={{
                background: '#334155',
                color: '#f8fafc',
                border: 'none',
                borderRadius: 8,
                padding: '10px 14px',
                fontWeight: 600,
                cursor: 'pointer',
              }}
            >
              Huỷ
            </button>
            <button
              onClick={onApprove}
              style={{
                background: '#d97706',
                color: '#fff',
                border: 'none',
                borderRadius: 8,
                padding: '10px 14px',
                fontWeight: 600,
                cursor: 'pointer',
              }}
            >
              Tiếp tục qua trung gian
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
