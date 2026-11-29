import type { RelayPromptState } from '../rtc/session';

export function RelayConsentModal({
  prompt,
  onApprove,
  onCancel,
}: {
  prompt: RelayPromptState;
  onApprove: () => void;
  onCancel: () => void;
}) {
  const usedStr = prompt.usage
    ? `${prompt.usage.usedMB.toFixed(1)} / ${prompt.usage.budgetMB} MB`
    : '0 / 500 MB';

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
        <div style={{ display: 'flex', gap: 10, justifyContent: 'flex-end', flexWrap: 'wrap' }}>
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
  );
}
