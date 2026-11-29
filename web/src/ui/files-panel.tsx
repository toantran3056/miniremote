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
  initialTab?: 'up' | 'down' | 'queue';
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

function rootVisual(name: string): { icon: string; label: string } {
  const low = name.trim().toLowerCase();
  if (low === 'desktop') return { icon: '🖥️', label: 'Màn hình nền' };
  if (low === 'downloads') return { icon: '⬇️', label: 'Tải về' };
  if (low === 'documents') return { icon: '📄', label: 'Tài liệu' };
  if (low === 'pictures') return { icon: '🖼️', label: 'Ảnh' };
  if (low === 'videos') return { icon: '🎬', label: 'Video' };
  if (low.startsWith('ổ đĩa') || /^[a-z]:\\?$/i.test(low)) {
    return { icon: '💾', label: name };
  }
  return { icon: '📁', label: name };
}

function fileTypeIcon(entry: HostDirEntry): string {
  if (entry.isDir) return '📁';
  const dot = entry.name.lastIndexOf('.');
  const ext = dot >= 0 ? entry.name.slice(dot + 1).toLowerCase() : '';
  if (['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'heic', 'svg'].includes(ext)) return '🖼️';
  if (['mp4', 'mov', 'mkv', 'avi', 'webm', 'm4v'].includes(ext)) return '🎬';
  if (['mp3', 'wav', 'flac', 'm4a', 'aac', 'ogg'].includes(ext)) return '🎵';
  if (['pdf', 'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'txt', 'md', 'csv'].includes(ext)) return '📄';
  if (['zip', 'rar', '7z', 'tar', 'gz'].includes(ext)) return '📦';
  return '📎';
}

function buildBreadcrumbs(dirPath: string): Array<{ label: string; path: string }> {
  const crumbs: Array<{ label: string; path: string }> = [{ label: '🏠 Gốc', path: '' }];
  if (!dirPath) return crumbs;
  const parts = dirPath.split(/[\\/]+/).filter(Boolean);
  let acc = '';
  for (let i = 0; i < parts.length; i++) {
    const seg = parts[i];
    if (i === 0 && seg.endsWith(':')) {
      acc = `${seg}\\`;
    } else if (acc.endsWith('\\')) {
      acc = `${acc}${seg}`;
    } else {
      acc = acc ? `${acc}\\${seg}` : seg;
    }
    crumbs.push({ label: seg, path: acc });
  }
  return crumbs;
}

export function FilesPanel({
  transfers,
  prioritizeFile,
  dirPath,
  dirEntries,
  dirLoading,
  dirError,
  initialTab,
  onTogglePriority,
  onBrowse,
  onUploadFiles,
  onDownloadFiles,
  onCancelTransfer,
  onShareOrSave,
  onClose,
}: FilesPanelProps) {
  const [tab, setTab] = useState<FileTab>(initialTab ?? 'up');
  const [sortBy, setSortBy] = useState<SortBy>('name');
  const [selected, setSelected] = useState<Record<string, boolean>>({});
  const ios = isIOSDevice();

  useEffect(() => {
    if (initialTab) setTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (tab === 'down' && dirEntries.length === 0 && !dirLoading && !dirError) {
      onBrowse(dirPath);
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
  const selectedTotalBytes = selectedList.reduce((acc, e) => acc + (e.size || 0), 0);
  const activeCount = transfers.filter((tr) => tr.status === 'active' || tr.status === 'queued').length;
  const crumbs = buildBreadcrumbs(dirPath);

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
              <div style={{ fontSize: '1.6rem', marginBottom: 6 }}>📤</div>
              <div style={{ fontWeight: 700, fontSize: '0.95rem' }}>Chọn ảnh hoặc tệp để gửi lên máy tính</div>
              <div style={{ fontSize: '0.78rem', color: '#94a3b8', marginTop: 4 }}>
                Hỗ trợ chọn nhiều tệp cùng lúc (trên máy tính có thể kéo-thả thẳng vào màn hình)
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
            {/* Breadcrumb bar + Sort */}
            <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
              <div style={styles.breadcrumbBar}>
                {crumbs.map((c, idx) => (
                  <span key={c.path || 'root'} style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                    {idx > 0 && <span style={{ color: '#64748b' }}>›</span>}
                    <button
                      type="button"
                      style={{
                        ...styles.crumbBtn,
                        color: idx === crumbs.length - 1 ? '#f8fafc' : '#93c5fd',
                        fontWeight: idx === crumbs.length - 1 ? 700 : 500,
                      }}
                      onClick={() => onBrowse(c.path)}
                    >
                      {c.label}
                    </button>
                  </span>
                ))}
              </div>
              {dirPath !== '' && (
                <select
                  style={styles.sortSelect}
                  value={sortBy}
                  onChange={(e) => setSortBy((e.target as HTMLSelectElement).value as SortBy)}
                  title="Sắp xếp"
                >
                  <option value="name">Tên</option>
                  <option value="size">Cỡ</option>
                  <option value="date">Ngày</option>
                </select>
              )}
            </div>

            {dirError && (
              <div style={styles.errorBox}>
                <div>{dirError}</div>
                <button type="button" style={styles.retryBtn} onClick={() => onBrowse(dirPath)}>
                  🔄 Thử lại
                </button>
              </div>
            )}

            {/* Directory Contents */}
            <div style={styles.fileList}>
              {dirLoading ? (
                <div style={styles.emptyMsg}>Đang tải danh sách...</div>
              ) : !dirError && sortedEntries.length === 0 ? (
                <div style={styles.emptyMsg}>Thư mục trống</div>
              ) : dirPath === '' ? (
                /* Home Root Tiles Grid */
                <div style={styles.rootGrid}>
                  {sortedEntries.map((entry) => {
                    const vis = rootVisual(entry.name);
                    return (
                      <button
                        key={entry.path}
                        type="button"
                        style={styles.rootTile}
                        onClick={() => onBrowse(entry.path)}
                      >
                        <span style={{ fontSize: '1.6rem' }}>{vis.icon}</span>
                        <span style={{ fontSize: '0.86rem', fontWeight: 600, color: '#f1f5f9' }}>{vis.label}</span>
                      </button>
                    );
                  })}
                </div>
              ) : (
                /* Folder & File Rows */
                sortedEntries.map((entry) => {
                  const isSel = Boolean(selected[entry.path]);
                  return (
                    <div
                      key={entry.path}
                      style={{
                        ...styles.fileRow,
                        background: isSel ? '#1e3a5f' : '#0f172a',
                        borderColor: isSel ? '#38bdf8' : '#1e293b',
                      }}
                      onClick={() => {
                        if (entry.isDir) {
                          onBrowse(entry.path);
                        } else {
                          setSelected((prev) => ({ ...prev, [entry.path]: !prev[entry.path] }));
                        }
                      }}
                    >
                      {!entry.isDir ? (
                        <input
                          type="checkbox"
                          checked={isSel}
                          onClick={(e) => e.stopPropagation()}
                          onChange={(e) =>
                            setSelected((prev) => ({ ...prev, [entry.path]: (e.target as HTMLInputElement).checked }))
                          }
                          style={{ width: 18, height: 18, flexShrink: 0 }}
                        />
                      ) : (
                        <span style={{ width: 18, textAlign: 'center', flexShrink: 0 }} />
                      )}
                      <span style={{ fontSize: '1.15rem', flexShrink: 0 }}>{fileTypeIcon(entry)}</span>
                      <div style={{ flex: 1, minWidth: 0 }}>
                        <div style={styles.fileName}>{entry.name}</div>
                        {!entry.isDir && (
                          <div style={{ fontSize: '0.72rem', color: '#94a3b8' }}>
                            {formatBytes(entry.size)}
                            {entry.modTime ? ` · ${formatUnixTimestamp(entry.modTime)}` : ''}
                          </div>
                        )}
                      </div>
                      {entry.isDir && <span style={{ color: '#64748b', fontSize: '0.9rem' }}>›</span>}
                    </div>
                  );
                })
              )}
            </div>

            {/* Sticky Bottom Selection Bar */}
            {selectedList.length > 0 && (
              <div style={styles.bottomSelectBar}>
                <div style={{ fontSize: '0.82rem', color: '#e2e8f0' }}>
                  Đã chọn <strong>{selectedList.length}</strong> tệp ({formatBytes(selectedTotalBytes)})
                </div>
                <button type="button" style={styles.primaryBtn} onClick={handleDownloadSelected}>
                  ⬇️ Tải về điện thoại
                </button>
              </div>
            )}
          </div>
        )}

        {/* TAB 3: QUEUE & PROGRESS */}
        {tab === 'queue' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10, marginTop: 10 }}>
            <label style={styles.prioRow}>
              <span>Ưu tiên truyền file (tối đa tốc độ, video có thể giảm mượt)</span>
              <input
                type="checkbox"
                checked={prioritizeFile}
                onChange={(e) => onTogglePriority((e.target as HTMLInputElement).checked)}
                style={{ width: 18, height: 18 }}
              />
            </label>

            <div style={styles.fileList}>
              {transfers.length === 0 ? (
                <div style={styles.emptyMsg}>Chưa có tệp nào trong hàng đợi</div>
              ) : (
                transfers.map((tr) => {
                  const pct = tr.size > 0 ? Math.min(100, Math.round((tr.transferred / tr.size) * 100)) : 100;
                  return (
                    <div key={tr.id} style={styles.queueRow}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                        <div style={styles.fileName}>
                          {tr.dir === 'up' ? '📤' : '📥'} {tr.savedName || tr.name}
                        </div>
                        <div style={{ display: 'flex', gap: 6, flexShrink: 0 }}>
                          {tr.status === 'done' && tr.readyFile && (
                            <button
                              type="button"
                              style={{ ...styles.smallBtn, background: '#16a34a', fontWeight: 700, padding: '6px 12px' }}
                              onClick={() => onShareOrSave(tr)}
                            >
                              💾 Lưu
                            </button>
                          )}
                          {(tr.status === 'active' || tr.status === 'queued') && (
                            <button
                              type="button"
                              style={{ ...styles.smallBtn, background: '#991b1b' }}
                              onClick={() => onCancelTransfer(tr.id)}
                            >
                              Huỷ
                            </button>
                          )}
                        </div>
                      </div>

                      <div style={styles.progressTrack}>
                        <div
                          style={{
                            ...styles.progressFill,
                            width: `${tr.status === 'done' ? 100 : pct}%`,
                            background:
                              tr.status === 'error'
                                ? '#ef4444'
                                : tr.status === 'done'
                                  ? '#22c55e'
                                  : tr.status === 'canceled'
                                    ? '#64748b'
                                    : '#38bdf8',
                          }}
                        />
                      </div>

                      <div style={{ fontSize: '0.73rem', color: '#94a3b8', display: 'flex', justifyContent: 'space-between' }}>
                        <span>
                          {tr.status === 'queued' && 'Đang chờ lượt...'}
                          {tr.status === 'active' &&
                            `${formatBytes(tr.transferred)} / ${formatBytes(tr.size)} (${pct}%)`}
                          {tr.status === 'done' && `Hoàn tất · ${formatBytes(tr.size)}`}
                          {tr.status === 'canceled' && 'Đã huỷ'}
                          {tr.status === 'error' && (
                            <span style={{ color: '#fca5a5' }}>Lỗi: {tr.error || 'Thất bại'}</span>
                          )}
                        </span>
                        {tr.status === 'active' && tr.speedMBps > 0 && (
                          <span>
                            {tr.speedMBps.toFixed(1)} MB/s
                            {tr.etaSec !== null ? ` · còn ~${tr.etaSec}s` : ''}
                          </span>
                        )}
                      </div>
                    </div>
                  );
                })
              )}
            </div>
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
    background: 'rgba(0,0,0,0.68)',
    zIndex: 1300,
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 12,
  },
  card: {
    width: '100%',
    maxWidth: 480,
    maxHeight: '86vh',
    overflowY: 'auto',
    background: '#1e293b',
    border: '1px solid #334155',
    borderRadius: 14,
    padding: 14,
    color: '#e2e8f0',
    boxSizing: 'border-box',
  },
  closeBtn: {
    background: 'transparent',
    border: 'none',
    color: '#94a3b8',
    fontSize: '1.1rem',
    cursor: 'pointer',
    padding: '4px 8px',
  },
  tabs: {
    display: 'grid',
    gridTemplateColumns: '1fr 1fr 1fr',
    gap: 6,
  },
  tabBtn: {
    color: '#f8fafc',
    border: '1px solid #334155',
    borderRadius: 8,
    padding: '8px 6px',
    fontSize: '0.82rem',
    fontWeight: 600,
    cursor: 'pointer',
  },
  uploadBox: {
    display: 'flex',
    flexDirection: 'column',
    alignItems: 'center',
    justifyContent: 'center',
    textAlign: 'center',
    padding: '24px 16px',
    border: '2px dashed #38bdf8',
    borderRadius: 12,
    background: '#0f172a',
    cursor: 'pointer',
  },
  breadcrumbBar: {
    flex: 1,
    display: 'flex',
    flexWrap: 'wrap',
    alignItems: 'center',
    gap: 4,
    background: '#0f172a',
    border: '1px solid #334155',
    borderRadius: 8,
    padding: '6px 8px',
    minHeight: 34,
  },
  crumbBtn: {
    background: 'transparent',
    border: 'none',
    fontSize: '0.8rem',
    cursor: 'pointer',
    padding: '2px 4px',
  },
  sortSelect: {
    background: '#0f172a',
    color: '#e2e8f0',
    border: '1px solid #334155',
    borderRadius: 8,
    padding: '6px',
    fontSize: '0.78rem',
  },
  errorBox: {
    display: 'flex',
    justifyContent: 'space-between',
    alignItems: 'center',
    gap: 10,
    background: '#450a0a',
    border: '1px solid #dc2626',
    color: '#fecaca',
    borderRadius: 8,
    padding: '8px 10px',
    fontSize: '0.82rem',
  },
  retryBtn: {
    background: '#991b1b',
    color: '#fff',
    border: 'none',
    borderRadius: 6,
    padding: '5px 10px',
    fontSize: '0.78rem',
    fontWeight: 600,
    cursor: 'pointer',
    flexShrink: 0,
  },
  fileList: {
    display: 'flex',
    flexDirection: 'column',
    gap: 6,
    maxHeight: '46vh',
    overflowY: 'auto',
  },
  rootGrid: {
    display: 'grid',
    gridTemplateColumns: '1fr 1fr',
    gap: 8,
    padding: '2px 0',
  },
  rootTile: {
    display: 'flex',
    flexDirection: 'column',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
    padding: '16px 10px',
    background: '#0f172a',
    border: '1px solid #334155',
    borderRadius: 10,
    cursor: 'pointer',
  },
  fileRow: {
    display: 'flex',
    alignItems: 'center',
    gap: 8,
    border: '1px solid #1e293b',
    borderRadius: 8,
    padding: '9px 10px',
    cursor: 'pointer',
  },
  fileName: {
    fontSize: '0.84rem',
    color: '#f1f5f9',
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
  },
  bottomSelectBar: {
    display: 'flex',
    justifyContent: 'space-between',
    alignItems: 'center',
    gap: 10,
    background: '#0f172a',
    border: '1px solid #38bdf8',
    borderRadius: 10,
    padding: '10px 12px',
  },
  primaryBtn: {
    background: '#2563eb',
    color: '#fff',
    border: 'none',
    borderRadius: 8,
    padding: '9px 14px',
    fontSize: '0.84rem',
    fontWeight: 700,
    cursor: 'pointer',
    flexShrink: 0,
  },
  smallBtn: {
    background: '#334155',
    color: '#f8fafc',
    border: 'none',
    borderRadius: 6,
    padding: '6px 10px',
    fontSize: '0.78rem',
    cursor: 'pointer',
  },
  prioRow: {
    display: 'flex',
    justifyContent: 'space-between',
    alignItems: 'center',
    gap: 10,
    fontSize: '0.8rem',
    background: '#0f172a',
    border: '1px solid #334155',
    borderRadius: 8,
    padding: '8px 10px',
  },
  queueRow: {
    display: 'flex',
    flexDirection: 'column',
    gap: 6,
    background: '#0f172a',
    border: '1px solid #334155',
    borderRadius: 8,
    padding: '8px 10px',
  },
  progressTrack: {
    width: '100%',
    height: 6,
    background: '#1e293b',
    borderRadius: 99,
    overflow: 'hidden',
  },
  progressFill: {
    height: '100%',
    transition: 'width 0.15s ease',
  },
  emptyMsg: {
    textAlign: 'center',
    color: '#94a3b8',
    fontSize: '0.84rem',
    padding: '22px 10px',
  },
};
