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
      <p style={{ color: '#94a3b8', maxWidth: 460, marginBottom: 24 }}>
        Phase 1 (Signaling không server qua Nostr + MQTT). Mở trang kiểm thử dưới đây để quét QR hoặc dán mã từ máy Windows Host.
      </p>
      <a
        href="./debug-signal.html"
        style={{
          background: '#2563eb',
          color: '#fff',
          textDecoration: 'none',
          padding: '12px 20px',
          borderRadius: 10,
          fontWeight: 600,
        }}
      >
        Mở Debug Signaling (Phase 1)
      </a>
    </main>
  );
}
