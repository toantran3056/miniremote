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
        Điều khiển máy Windows từ xa qua Internet — ưu tiên kết nối trực tiếp P2P, không cần cấu hình modem.
      </p>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, justifyContent: 'center' }}>
        <a
          href="./viewer.html"
          style={{
            background: '#2563eb',
            color: '#fff',
            textDecoration: 'none',
            padding: '12px 22px',
            borderRadius: 10,
            fontWeight: 600,
          }}
        >
          Xem màn hình (Phase 3)
        </a>
        <a
          href="./debug-rtc.html"
          style={{
            background: '#334155',
            color: '#f8fafc',
            textDecoration: 'none',
            padding: '12px 18px',
            borderRadius: 10,
            fontWeight: 600,
          }}
        >
          Debug WebRTC
        </a>
        <a
          href="./debug-signal.html"
          style={{
            background: '#1e293b',
            color: '#cbd5e1',
            textDecoration: 'none',
            padding: '12px 18px',
            borderRadius: 10,
            fontWeight: 600,
            border: '1px solid #334155',
          }}
        >
          Debug Signaling
        </a>
      </div>
    </main>
  );
}
