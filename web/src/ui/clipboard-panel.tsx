import { useState } from 'preact/hooks';

export interface ClipboardPanelProps {
  fromHost: string[];
  toHost: string[];
  onSendText: (text: string) => void;
  onCopyLocal: (text: string) => void;
  onClose: () => void;
}

export function ClipboardPanel({ fromHost, toHost, onSendText, onCopyLocal, onClose }: ClipboardPanelProps) {
  const [manualOpen, setManualOpen] = useState(false);
  const [manualText, setManualText] = useState('');
  const [statusMsg, setStatusMsg] = useState('');

  const handleQuickSend = async () => {
    setStatusMsg('');
    try {
      if (navigator.clipboard?.readText) {
        const text = await navigator.clipboard.readText();
        if (text) {
          onSendText(text);
          setStatusMsg('Đã gửi clipboard tới máy Windows (nhấn Ctrl+V để dán).');
          return;
        }
        setStatusMsg('Clipboard hiện đang trống.');
        return;
      }
      setManualOpen(true);
    } catch {
      setManualOpen(true);
      setStatusMsg('Trình duyệt không cho đọc tự động — hãy dán vào ô bên dưới rồi bấm Gửi.');
    }
  };

  return (
    <div style={styles.backdrop} onClick={onClose}>
      <div style={styles.card} onClick={(e) => e.stopPropagation()}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12 }}>
          <strong style={{ fontSize: '1rem' }}>📋 Clipboard</strong>
          <button type="button" style={styles.closeBtn} onClick={onClose}>
            ✕
          </button>
        </div>

        <button type="button" style={styles.primaryBtn} onClick={() => void handleQuickSend()}>
          Gửi clipboard tới máy Windows
        </button>

        <button
          type="button"
          style={{ ...styles.secBtn, marginTop: 8, width: '100%' }}
          onClick={() => setManualOpen((v) => !v)}
        >
          {manualOpen ? 'Ẩn ô nhập thủ công' : 'Dán văn bản thủ công'}
        </button>

        {manualOpen && (
          <div style={{ marginTop: 10 }}>
            <textarea
              rows={3}
              style={styles.textarea}
              placeholder="Dán văn bản vào đây..."
              value={manualText}
              onInput={(e) => setManualText((e.target as HTMLTextAreaElement).value)}
            />
            <button
              type="button"
              style={{ ...styles.primaryBtn, marginTop: 6 }}
              disabled={!manualText}
              onClick={() => {
                onSendText(manualText);
                setManualText('');
                setManualOpen(false);
                setStatusMsg('Đã gửi tới máy Windows.');
              }}
            >
              Gửi
            </button>
          </div>
        )}

        {statusMsg && <div style={styles.notice}>{statusMsg}</div>}

        <div style={styles.sectionTitle}>Từ máy Windows (5 mục gần nhất)</div>
        {fromHost.length === 0 ? (
          <div style={styles.empty}>Chưa có mục nào.</div>
        ) : (
          <div style={styles.list}>
            {fromHost.map((txt, idx) => (
              <div key={idx} style={styles.row}>
                <div style={styles.preview}>{txt}</div>
                <button type="button" style={styles.smallBtn} onClick={() => onCopyLocal(txt)}>
                  Sao chép
                </button>
              </div>
            ))}
          </div>
        )}

        <div style={styles.sectionTitle}>Đã gửi lên máy Windows (5 mục gần nhất)</div>
        {toHost.length === 0 ? (
          <div style={styles.empty}>Chưa có mục nào.</div>
        ) : (
          <div style={styles.list}>
            {toHost.map((txt, idx) => (
              <div key={idx} style={styles.row}>
                <div style={styles.preview}>{txt}</div>
                <button type="button" style={styles.smallBtn} onClick={() => onSendText(txt)}>
                  Gửi lại
                </button>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

const styles: Record<string, Record<string, string | number>> = {
  backdrop: {
    position: 'fixed',
    inset: 0,
    background: 'rgba(0,0,0,0.7)',
    zIndex: 1200,
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 16,
  },
  card: {
    width: 'min(440px, 100%)',
    maxHeight: '85dvh',
    overflowY: 'auto',
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 16,
    padding: 16,
    color: '#f8fafc',
  },
  closeBtn: {
    width: 34,
    height: 34,
    borderRadius: 10,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#e2e8f0',
    cursor: 'pointer',
  },
  primaryBtn: {
    width: '100%',
    minHeight: 44,
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.92rem',
    cursor: 'pointer',
  },
  secBtn: {
    minHeight: 40,
    borderRadius: 10,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#cbd5e1',
    fontWeight: 600,
    fontSize: '0.84rem',
    cursor: 'pointer',
  },
  textarea: {
    width: '100%',
    boxSizing: 'border-box',
    background: '#0f172a',
    color: '#f8fafc',
    border: '1px solid #475569',
    borderRadius: 10,
    padding: 10,
    fontSize: '0.88rem',
  },
  notice: {
    marginTop: 8,
    padding: 8,
    borderRadius: 8,
    background: '#172554',
    color: '#bfdbfe',
    fontSize: '0.8rem',
  },
  sectionTitle: {
    marginTop: 14,
    marginBottom: 6,
    fontSize: '0.82rem',
    fontWeight: 700,
    color: '#94a3b8',
  },
  empty: { fontSize: '0.8rem', color: '#64748b' },
  list: { display: 'flex', flexDirection: 'column', gap: 6 },
  row: {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 8,
    padding: '8px 10px',
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
  },
  preview: {
    flex: 1,
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    fontSize: '0.84rem',
  },
  smallBtn: {
    padding: '6px 10px',
    borderRadius: 8,
    border: '1px solid #475569',
    background: '#1e293b',
    color: '#93c5fd',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
    flexShrink: 0,
  },
};
