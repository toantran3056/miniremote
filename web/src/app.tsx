export function App() {
  return (
    <main
      style={{
        fontFamily: 'system-ui, -apple-system, sans-serif',
        background: '#0f172a',
        color: '#e2e8f0',
        minHeight: '100vh',
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'center',
        padding: 24,
        textAlign: 'center',
      }}
    >
      <h1 style={{ marginBottom: 8 }}>MiniRemote Controller</h1>
      <p style={{ color: '#94a3b8', maxWidth: 480, marginBottom: 24 }}>
        Điều khiển Windows từ xa qua Internet không cần server riêng. Chọn trang kiểm thử theo giai đoạn:
      </p>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, justifyContent: 'center' }}>
        <a
          href="./debug-rtc.html"
          style={{
            background: '#2563eb',
            color: '#fff',
            textDecoration: 'none',
            padding: '12px 20px',
            borderRadius: 10,
            fontWeight: 600,
          }}
        >
          Debug WebRTC P2P / TURN (Phase 2)
        </a>
        <a
          href="./debug-signal.html"
          style={{
            background: '#334155',
            color: '#f8fafc',
            textDecoration: 'none',
            padding: '12px 20px',
            borderRadius: 10,
            fontWeight: 600,
          }}
        >
          Debug Signaling (Phase 1)
        </a>
      </div>
    </main>
  );
}
