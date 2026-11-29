import { useEffect, useState } from 'preact/hooks';
import { formatUnixTimestamp } from '../features/device-name';
import { formatBytes, type HostDirEntry, IOS_SAFE_FILE_BYTES, type TransferItem } from '../features/files';
import { isIOSDevice } from '../features/pwa';

export interface FilesPanelProps {
  transfers: TransferItem[];
  prioritizeFile: boolean;
  dirPath: string;
  dirEntries: HostDirEntry[];
  dirLoading: boolean;
  dirError: string;
  onTogglePriority: (enabled: boolean) => void;
  onBrowse: (path: string) => void;
  onUploadFiles: (files: FileList | File[]) => void;
  onDownloadFiles: (entries: HostDirEntry[]) => void;
  onCancelTransfer: (id: string) => void;
  onShareOrSave: (item: TransferItem) => void;
  onClose: () => void;
}

type FileTab = 'up' | 'down' | 'queue';
type SortBy = 'name' | 'size' | 'date';

export function FilesPanel({
  transfers,
  prioritizeFile,
  dirPath,
  dirEntries,
  dirLoading,
  dirError,
  onTogglePriority,
  onBrowse,
  onUploadFiles,
  onDownloadFiles,
  onCancelTransfer,
  onShareOrSave,
  onClose,
}: FilesPanelProps) {
  const [tab, setTab] = useState<FileTab>('up');
  const [sortBy, setSortBy] = useState<SortBy>('name');
  const [selected, setSelected] = useState<Record<string, boolean>>({});
  const ios = isIOSDevice();

  useEffect(() => {
    if (tab === 'down' && dirEntries.length === 0 && !dirLoading) {
      onBrowse('');
    }
  }, [tab]);

  useEffect(() => {
    setSelected({});
  }, [dirPath]);

  const sortedEntries = [...dirEntries].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    if (sortBy === 'size') return b.size - a.size;
    if (sortBy === 'date') return b.modTime - a.modTime;
    return a.name.localeCompare(b.name);
  });

  const selectedList = sortedEntries.filter((e) => !e.isDir && selected[e.path]);
  const activeCount = transfers.filter((tr) => tr.status === 'active' || tr.status === 'queued').length;

  const goParent = () => {
    if (!dirPath) return;
    const trimmed = dirPath.replace(/[\\/]+$/, '');
    const idx = Math.max(trimmed.lastIndexOf('\\'), trimmed.lastIndexOf('/'));
    if (idx <= 2) {
      onBrowse('');
      return;
    }
    onBrowse(trimmed.slice(0, idx));
  };

  const handleDownloadSelected = () => {
    if (selectedList.length === 0) return;
    if (ios) {
      const large = selectedList.find((e) => e.size > IOS_SAFE_FILE_BYTES);
      if (large) {
        const ok = window.confirm(
          `Tệp "${large.name}" (${formatBytes(large.size)}) lớn hơn mức khuyến nghị 200 MB trên iOS Safari/PWA và có thể bị hệ thống giới hạn bộ nhớ. Bạn vẫn muốn tải về?`,
        );
        if (!ok) return;
      }
    }
    onDownloadFiles(selectedList);
    setSelected({});
    setTab('queue');
  };

  return (
    <div style={styles.backdrop} onClick={onClose}>
      <div style={styles.card} onClick={(e) => e.stopPropagation()}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10 }}>
          <strong style={{ fontSize: '1rem' }}>📁 Truyền tệp</strong>
          <button type="button" style={styles.closeBtn} onClick={onClose}>
            ✕
          </button>
        </div>

        {/* 3 Tabs */}
        <div style={styles.tabs}>
          <button
            type="button"
            style={{ ...styles.tabBtn, background: tab === 'up' ? '#2563eb' : '#0f172a' }}
            onClick={() => setTab('up')}
          >
            Gửi lên máy
          </button>
          <button
            type="button"
            style={{ ...styles.tabBtn, background: tab === 'down' ? '#2563eb' : '#0f172a' }}
            onClick={() => setTab('down')}
          >
            Lấy từ máy
          </button>
          <button
            type="button"
            style={{ ...styles.tabBtn, background: tab === 'queue' ? '#2563eb' : '#0f172a' }}
            onClick={() => setTab('queue')}
          >
            Đang truyền {activeCount > 0 ? `(${activeCount})` : ''}
          </button>
        </div>

        {/* TAB 1: UPLOAD */}
        {tab === 'up' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12, marginTop: 12 }}>
            <label style={styles.uploadBox}>
              <div style={{ fontSize: '1.4rem', marginBottom: 6 }}>📤</div>
              <div style={{ fontWeight: 700, fontSize: '0.94rem' }}>Chọn tệp hoặc ảnh để gửi lên Windows</div>
              <div style={{ fontSize: '0.78rem', color: '#94a3b8', marginTop: 4 }}>
                Hỗ trợ chọn nhiều tệp (trên máy tính có thể kéo-thả thẳng vào màn hình)
              </div>
              <input
                type="file"
                multiple
                style={{ display: 'none' }}
                onChange={(e) => {
                  const files = (e.target as HTMLInputElement).files;
                  if (files && files.length > 0) {
                    onUploadFiles(files);
                    (e.target as HTMLInputElement).value = '';
                    setTab('queue');
                  }
                }}
              />
            </label>
            <div style={{ fontSize: '0.78rem', color: '#94a3b8' }}>
              Tệp nhận được sẽ lưu vào <code>Downloads\MiniRemote\</code> trên máy Windows.
            </div>
          </div>
        )}

        {/* TAB 2: BROWSE & DOWNLOAD */}
        {tab === 'down' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginTop: 10 }}>
            <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
              <button type="button" style={styles.smallBtn} disabled={!dirPath} onClick={goParent}>
                ↑ Lên
              </button>
              <button type="button" style={styles.smallBtn} onClick={() => onBrowse('')}>
                Thư mục gốc
              </button>
              <select
                style={styles.sortSelect}
                value={sortBy}
                onChange={(e) => setSortBy((e.target as HTMLSelectElement).value as SortBy)}
              >
                <option value="name">Tên</option>
                <option value="size">Kích thước</option>
                <option value="date">Ngày sửa</option>
              </select>
            </div>

            <div style={styles.pathBar}>{dirPath || 'Thư mục gốc được phép'}</div>
            {dirError && <div style={styles.errBox}>{dirError}</div>}

            <div style={styles.dirList}>
              {dirLoading ? (
                <div style={{ padding: 12, color: '#94a3b8', fontSize: '0.84rem' }}>Đang tải...</div>
              ) : sortedEntries.length === 0 ? (
                <div style={{ padding: 12, color: '#94a3b8', fontSize: '0.84rem' }}>Thư mục trống.</div>
              ) : (
                sortedEntries.map((ent) => (
                  <div
                    key={ent.path}
                    style={styles.dirRow}
                    onClick={() => {
                      if (ent.isDir) {
                        onBrowse(ent.path);
                      } else {
                        setSelected((prev) => ({ ...prev, [ent.path]: !prev[ent.path] }));
                      }
                    }}
                  >
                    {!ent.isDir ? (
                      <input
                        type="checkbox"
                        checked={Boolean(selected[ent.path])}
                        onClick={(e) => e.stopPropagation()}
                        onChange={(e) =>
                          setSelected((prev) => ({
                            ...prev,
                            [ent.path]: (e.target as HTMLInputElement).checked,
                          }))
                        }
                      />
                    ) : (
                      <span>📂</span>
                    )}
                    <div style={{ flex: 1, minWidth: 0 }}>
                      <div style={{ fontSize: '0.86rem', fontWeight: ent.isDir ? 700 : 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {ent.name}
                      </div>
                      {!ent.isDir && (
                        <div style={{ fontSize: '0.73rem', color: '#94a3b8' }}>
                          {formatBytes(ent.size)} · {formatUnixTimestamp(ent.modTime)}
                        </div>
                      )}
                    </div>
                  </div>
                ))
              )}
            </div>

            {selectedList.length > 0 && (
              <button type="button" style={styles.primaryBtn} onClick={handleDownloadSelected}>
                Tải {selectedList.length} tệp đã chọn (
                {formatBytes(selectedList.reduce((s, e) => s + e.size, 0))})
              </button>
            )}
          </div>
        )}

        {/* TAB 3: TRANSFERS QUEUE */}
        {tab === 'queue' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10, marginTop: 10 }}>
            <label style={styles.prioToggle}>
              <span>Ưu tiên truyền file (tắt giảm tốc theo video)</span>
              <input
                type="checkbox"
                checked={prioritizeFile}
                onChange={(e) => onTogglePriority((e.target as HTMLInputElement).checked)}
              />
            </label>

            {transfers.length === 0 ? (
              <div style={{ color: '#94a3b8', fontSize: '0.84rem', padding: 8 }}>Chưa có tệp nào đang truyền.</div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8, maxHeight: '50dvh', overflowY: 'auto' }}>
                {transfers.map((tr) => {
                  const pct = tr.size > 0 ? Math.min(100, Math.round((tr.transferred / tr.size) * 100)) : 100;
                  return (
                    <div key={tr.id} style={styles.trCard}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'center' }}>
                        <div style={{ fontWeight: 600, fontSize: '0.86rem', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                          {tr.dir === 'up' ? '↑ ' : '↓ '}
                          {tr.savedName || tr.name}
                        </div>
                        <span style={{ fontSize: '0.75rem', color: '#93c5fd', flexShrink: 0 }}>{pct}%</span>
                      </div>
                      <div style={styles.barBg}>
                        <div style={{ ...styles.barFill, width: `${pct}%` }} />
                      </div>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '0.74rem', color: '#94a3b8', marginTop: 4 }}>
                        <span>
                          {tr.status === 'active'
                            ? `${formatBytes(tr.transferred)} / ${formatBytes(tr.size)} · ${tr.speedMBps.toFixed(1)} MB/s${tr.etaSec !== null ? ` · còn ${tr.etaSec}s` : ''}`
                            : tr.status === 'queued'
                              ? 'Đang xếp hàng...'
                              : tr.status === 'done'
                                ? `Hoàn tất (${formatBytes(tr.size)})`
                                : tr.status === 'canceled'
                                  ? 'Đã huỷ'
                                  : `Lỗi: ${tr.error || 'không rõ'}`}
                        </span>
                        <div style={{ display: 'flex', gap: 6 }}>
                          {(tr.status === 'active' || tr.status === 'queued') && (
                            <button type="button" style={styles.dangerSmallBtn} onClick={() => onCancelTransfer(tr.id)}>
                              Huỷ
                            </button>
                          )}
                          {tr.status === 'done' && tr.readyFile && (
                            <button type="button" style={styles.smallBtn} onClick={() => onShareOrSave(tr)}>
                              {ios ? 'Lưu / Chia sẻ' : 'Tải về'}
                            </button>
                          )}
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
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
    background: 'rgba(0,0,0,0.72)',
    zIndex: 1200,
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 14,
  },
  card: {
    width: 'min(480px, 100%)',
    maxHeight: '86dvh',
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
  tabs: { display: 'flex', gap: 6 },
  tabBtn: {
    flex: 1,
    minHeight: 38,
    borderRadius: 10,
    border: '1px solid #334155',
    color: '#f8fafc',
    fontWeight: 600,
    fontSize: '0.82rem',
    cursor: 'pointer',
  },
  uploadBox: {
    display: 'flex',
    flexDirection: 'column',
    alignItems: 'center',
    justifyContent: 'center',
    padding: '24px 16px',
    borderRadius: 12,
    border: '2px dashed #475569',
    background: '#0f172a',
    textAlign: 'center',
    cursor: 'pointer',
  },
  pathBar: {
    fontSize: '0.76rem',
    fontFamily: 'monospace',
    color: '#93c5fd',
    background: '#0f172a',
    padding: '6px 10px',
    borderRadius: 8,
    overflowX: 'auto',
    whiteSpace: 'nowrap',
  },
  dirList: {
    maxHeight: '42dvh',
    overflowY: 'auto',
    background: '#0f172a',
    border: '1px solid #334155',
    borderRadius: 10,
  },
  dirRow: {
    display: 'flex',
    alignItems: 'center',
    gap: 10,
    padding: '9px 10px',
    borderBottom: '1px solid #1e293b',
    cursor: 'pointer',
  },
  sortSelect: {
    marginLeft: 'auto',
    background: '#0f172a',
    color: '#e2e8f0',
    border: '1px solid #475569',
    borderRadius: 8,
    padding: '5px 8px',
    fontSize: '0.78rem',
  },
  smallBtn: {
    padding: '6px 10px',
    borderRadius: 8,
    border: '1px solid #475569',
    background: '#0f172a',
    color: '#93c5fd',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  dangerSmallBtn: {
    padding: '5px 9px',
    borderRadius: 8,
    border: '1px solid #991b1b',
    background: '#450a0a',
    color: '#fecaca',
    fontSize: '0.76rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  primaryBtn: {
    minHeight: 44,
    borderRadius: 10,
    border: 'none',
    background: '#2563eb',
    color: '#fff',
    fontWeight: 600,
    fontSize: '0.9rem',
    cursor: 'pointer',
  },
  errBox: {
    padding: 8,
    borderRadius: 8,
    background: '#450a0a',
    color: '#fecaca',
    fontSize: '0.8rem',
  },
  prioToggle: {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 8,
    padding: '8px 10px',
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
    fontSize: '0.8rem',
  },
  trCard: {
    padding: 10,
    borderRadius: 10,
    background: '#0f172a',
    border: '1px solid #334155',
  },
  barBg: {
    height: 6,
    borderRadius: 99,
    background: '#1e293b',
    marginTop: 6,
    overflow: 'hidden',
  },
  barFill: {
    height: '100%',
    background: '#38bdf8',
    transition: 'width 150ms linear',
  },
};
