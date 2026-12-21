package localui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"

	"miniremote/host/internal/config"
)

// Backend connects localui HTTP handlers to the running Host state.
type Backend struct {
	HostName       func() string
	HostID         func() string
	Version        func() string
	OpenH264Status func() string
	UDPMuxStatus   func() any
	UpdateStatus   func() any
	CheckUpdate    func() (any, error)
	ActiveDevice   func() string
	ListPeers      func() []config.TrustedPeer
	RecentLogs     func() []string
	CreatePair     func() (code string, exp int64, err error)
	RevokePeer     func(signPub string) error
	RenamePeer     func(signPub, newName string) error
	DisconnectNow  func()
	RenameHost     func(newName string) error
	// ApplyUpdateNow installs an already-downloaded update immediately (drops active sessions).
	ApplyUpdateNow func() error
	// IsPaused / SetPaused control "Cho phép truy cập máy này" (accept remote connections or not).
	IsPaused  func() bool
	SetPaused func(paused bool)
}

// Server serves the local-only management web UI on 127.0.0.1:<random-port>
// protected by a random per-launch token, strict Host header check, and Origin check.
type Server struct {
	backend Backend
	token   string
	ln      net.Listener
	addr    string
	srv     *http.Server
	api     *http.ServeMux
	mu      sync.Mutex
}

func Start(backend Backend) (*Server, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw[:])

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("localui listen: %w", err)
	}
	s := &Server{
		backend: backend,
		token:   tok,
		ln:      ln,
		addr:    ln.Addr().String(),
	}
	api := http.NewServeMux()
	api.HandleFunc("/api/status", s.handleStatus)
	api.HandleFunc("/api/pair", s.handlePair)
	api.HandleFunc("/api/revoke", s.handleRevoke)
	api.HandleFunc("/api/peer-rename", s.handlePeerRename)
	api.HandleFunc("/api/disconnect", s.handleDisconnect)
	api.HandleFunc("/api/rename", s.handleRename)
	api.HandleFunc("/api/check-update", s.handleCheckUpdate)
	api.HandleFunc("/api/update-now", s.handleUpdateNow)
	api.HandleFunc("/api/pause", s.handlePause)
	s.api = api

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.Handle("/api/", api)

	s.srv = &http.Server{
		Handler:           s.securityMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

func (s *Server) Addr() string  { return s.addr }
func (s *Server) Token() string { return s.token }
func (s *Server) URL() string   { return fmt.Sprintf("http://%s/?token=%s", s.addr, s.token) }

// APIHandler exposes the management API (paths /api/...) for mounting inside the unified
// MiniRemote app served by the embedded controller server on 127.0.0.1. The caller is responsible
// for Host/Origin checks; this handler enforces the per-launch bearer token (X-MR-Token).
func (s *Server) APIHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTok := r.Header.Get("X-MR-Token")
		if len(gotTok) == 0 || subtle.ConstantTimeCompare([]byte(gotTok), []byte(s.token)) != 1 {
			http.Error(w, "Forbidden: invalid token", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		s.api.ServeHTTP(w, r)
	})
}

func (s *Server) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Strict Host header check (prevents DNS rebinding)
		if r.Host != s.addr {
			http.Error(w, "Forbidden: invalid Host header", http.StatusForbidden)
			return
		}
		// 2. Origin check if present (prevents cross-origin CSRF)
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+s.addr {
			http.Error(w, "Forbidden: invalid Origin", http.StatusForbidden)
			return
		}
		// 3. Bearer token check (query param for GET /, X-MR-Token header for /api/*)
		gotTok := r.Header.Get("X-MR-Token")
		if gotTok == "" && r.URL.Path == "/" {
			gotTok = r.URL.Query().Get("token")
		}
		if len(gotTok) == 0 || subtle.ConstantTimeCompare([]byte(gotTok), []byte(s.token)) != 1 {
			http.Error(w, "Forbidden: invalid token", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := strings.ReplaceAll(indexHTML, "__MR_TOKEN__", s.token)
	_, _ = w.Write([]byte(page))
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	resp := map[string]any{
		"hostName":     s.backend.HostName(),
		"hostId":       s.backend.HostID(),
		"activeDevice": s.backend.ActiveDevice(),
		"peers":        s.backend.ListPeers(),
		"logs":         s.backend.RecentLogs(),
	}
	if s.backend.Version != nil {
		resp["version"] = s.backend.Version()
	}
	if s.backend.OpenH264Status != nil {
		resp["openh264"] = s.backend.OpenH264Status()
	}
	if s.backend.UDPMuxStatus != nil {
		resp["udpMux"] = s.backend.UDPMuxStatus()
	}
	if s.backend.UpdateStatus != nil {
		resp["update"] = s.backend.UpdateStatus()
	}
	if s.backend.IsPaused != nil {
		resp["paused"] = s.backend.IsPaused()
	}
	writeJSON(w, resp)
}

func (s *Server) handleUpdateNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.backend.ApplyUpdateNow == nil {
		http.Error(w, "update-now not available", http.StatusNotImplemented)
		return
	}
	if err := s.backend.ApplyUpdateNow(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.backend.SetPaused == nil {
		http.Error(w, "pause not available", http.StatusNotImplemented)
		return
	}
	var body struct {
		Paused bool `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.backend.SetPaused(body.Paused)
	writeJSON(w, map[string]any{"ok": true, "paused": body.Paused})
}

func (s *Server) handleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.backend.CheckUpdate == nil {
		http.Error(w, "update check not available", http.StatusNotImplemented)
		return
	}
	res, err := s.backend.CheckUpdate()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "update": res})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "update": res})
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	code, exp, err := s.backend.CreatePair()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	svg, _ := RenderQRSVG(code)
	writeJSON(w, map[string]any{
		"code":  code,
		"exp":   exp,
		"qrSvg": svg,
	})
}

func (s *Server) handlePeerRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		SignPub string `json:"signPub"`
		Name    string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SignPub == "" || strings.TrimSpace(body.Name) == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if s.backend.RenamePeer != nil {
		if err := s.backend.RenamePeer(body.SignPub, strings.TrimSpace(body.Name)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		SignPub string `json:"signPub"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SignPub == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.backend.RevokePeer(body.SignPub); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	s.backend.DisconnectNow()
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.backend.RenameHost(strings.TrimSpace(body.Name)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// RenderQRSVG generates an inline SVG QR code for text using rsc.io/qr.
func RenderQRSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return "", err
	}
	size := code.Size
	quiet := 4
	total := size + quiet*2
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="220" height="220" shape-rendering="crispEdges">`, total, total)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	b.WriteString(`<path fill="#000000" d="`)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

const indexHTML = `<!doctype html>
<html lang="vi">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<title>MiniRemote — Quản lý Host</title>
<style>
  body{margin:0;background:#0f172a;color:#f8fafc;font-family:system-ui,-apple-system,sans-serif;padding:20px}
  .wrap{max-width:760px;margin:0 auto;display:flex;flex-direction:column;gap:16px}
  .card{background:#1e293b;border:1px solid #334155;border-radius:14px;padding:16px}
  h1{margin:0 0 4px 0;font-size:1.35rem} h2{margin:0 0 10px 0;font-size:1rem}
  .row{display:flex;gap:10px;align-items:center;flex-wrap:wrap}
  input{background:#0f172a;color:#f8fafc;border:1px solid #475569;border-radius:8px;padding:8px 10px;font-size:0.9rem}
  button{background:#2563eb;color:#fff;border:none;border-radius:8px;padding:9px 14px;font-weight:600;cursor:pointer}
  button.sec{background:#0f172a;border:1px solid #475569;color:#e2e8f0}
  button.danger{background:#991b1b}
  .peer{display:flex;justify-content:space-between;align-items:center;padding:10px;border-radius:10px;background:#0f172a;border:1px solid #334155;margin-top:8px}
  .mono{font-family:monospace;font-size:0.82rem;color:#94a3b8}
  pre{background:#0f172a;border:1px solid #334155;border-radius:10px;padding:10px;overflow:auto;max-height:220px;font-size:0.78rem;color:#cbd5e1}
  .qrBox{display:flex;gap:16px;align-items:center;flex-wrap:wrap;margin-top:12px;background:#0f172a;padding:14px;border-radius:12px;border:1px solid #1d4ed8}
  textarea{width:100%;box-sizing:border-box;background:#0f172a;color:#93c5fd;border:1px solid #334155;border-radius:8px;padding:8px;font-family:monospace;font-size:0.76rem}
</style>
</head>
<body>
<div class="wrap">
  <div class="card">
    <h1>MiniRemote Host <span id="verBadge" class="mono" style="font-size:0.9rem;color:#38bdf8"></span></h1>
    <div class="row" style="margin-top:8px">
      <div>Phiên bản: <strong id="verText">...</strong></div>
      <div>· Host ID: <strong id="hostId" class="mono">...</strong></div>
      <div id="activeBadge" style="font-size:0.86rem;color:#4ade80"></div>
      <button id="discBtn" class="danger" style="display:none" onclick="disconnectNow()">Ngắt kết nối ngay</button>
    </div>
    <div class="row" style="margin-top:12px">
      <input id="nameInput" placeholder="Tên máy"/>
      <button class="sec" onclick="renameHost()">Đổi tên máy</button>
    </div>
    <div class="row" style="margin-top:10px;justify-content:space-between">
      <div class="mono" id="sysInfo"></div>
      <button id="chkUpdBtn" onclick="checkUpdate()">Kiểm tra cập nhật ngay</button>
    </div>
    <div id="updMsg" class="mono" style="margin-top:6px;color:#38bdf8"></div>
  </div>

  <div class="card" id="pair">
    <h2>Ghép nối thiết bị mới</h2>
    <button onclick="createPair()">Tạo mã ghép nối (QR + mr1)</button>
    <div id="qrArea" style="display:none" class="qrBox">
      <div id="qrSvg"></div>
      <div style="flex:1;min-width:220px">
        <div id="countdown" style="font-weight:700;color:#38bdf8;margin-bottom:8px"></div>
        <textarea id="pairCode" rows="4" readonly></textarea>
        <button class="sec" style="margin-top:8px" onclick="copyCode()">Copy mã mr1</button>
      </div>
    </div>
  </div>

  <div class="card" id="devices">
    <h2>Thiết bị tin cậy</h2>
    <div id="peersList" class="mono">Đang tải...</div>
  </div>

  <div class="card">
    <h2>Nhật ký phiên gần đây</h2>
    <pre id="logsBox">Chưa có phiên nào.</pre>
  </div>
</div>
<script>
const TOKEN = "__MR_TOKEN__";
let expTimer = null;
async function api(path, method='GET', body=null){
  const res = await fetch(path, {
    method,
    headers: {'X-MR-Token': TOKEN, ...(body ? {'Content-Type':'application/json'} : {})},
    body: body ? JSON.stringify(body) : null
  });
  if(!res.ok) throw new Error(await res.text());
  return res.json();
}
function fmtTs(v){
  if(!v) return '';
  const ms = v < 1e12 ? v * 1000 : v;
  return new Date(ms).toLocaleString();
}
async function refresh(){
  const st = await api('/api/status');
  document.getElementById('hostId').textContent = st.hostId;
  if(st.version){
    document.getElementById('verBadge').textContent = 'v' + st.version;
    document.getElementById('verText').textContent = st.version;
  }
  const infoParts = [];
  if(st.openh264) infoParts.push('OpenH264: ' + st.openh264);
  if(st.udpMux){
    if(st.udpMux.active){
      infoParts.push('UDP cố định: cổng ' + st.udpMux.port);
    } else {
      infoParts.push('⚠ UDP cố định cổng ' + (st.udpMux.port || '?') + ' lỗi (' + (st.udpMux.error || 'không rõ') + ') — dùng cổng ngẫu nhiên');
    }
  }
  if(st.update){
    const u = st.update;
    const lastChk = u.lastCheckUnix ? fmtTs(u.lastCheckUnix) : 'chưa kiểm tra';
    infoParts.push('Cập nhật (' + (u.autoUpdate ? 'tự động' : 'thủ công') + '): ' + lastChk);
    const um = document.getElementById('updMsg');
    if(u.state === 'pending_idle' && u.availableVersion){
      um.innerHTML = 'Đã tải bản v' + esc(u.availableVersion) + ' — sẽ tự cài khi phiên điều khiển kết thúc. <button id="updNowBtn" onclick="updateNow()" style="margin-left:8px;padding:5px 10px">Cập nhật ngay</button>';
    } else if(u.availableVersion){
      um.textContent = 'Có bản mới v' + u.availableVersion + (u.availableNotes ? (' — ' + u.availableNotes) : '');
    } else if(u.lastError){
      um.textContent = 'Trạng thái cập nhật: ' + u.lastError;
    } else if(u.state === 'up_to_date'){
      um.textContent = 'Đang ở phiên bản mới nhất.';
    }
  }
  document.getElementById('sysInfo').textContent = infoParts.join(' · ');
  const ni = document.getElementById('nameInput');
  if(document.activeElement !== ni) ni.value = st.hostName;
  const ab = document.getElementById('activeBadge');
  const db = document.getElementById('discBtn');
  if(st.activeDevice){
    ab.textContent = 'Đang bị điều khiển bởi: ' + st.activeDevice;
    db.style.display = 'inline-block';
  } else {
    ab.textContent = 'Sẵn sàng (không có phiên)';
    db.style.display = 'none';
  }
  const pl = document.getElementById('peersList');
  if(!st.peers || st.peers.length === 0){
    pl.innerHTML = 'Chưa có thiết bị nào được ghép nối.';
  } else {
    const nowSec = Math.floor(Date.now()/1000);
    const staleSec = 90 * 24 * 3600;
    pl.innerHTML = st.peers.map(p => {
      const paired = fmtTs(p.pairedAt) || '-';
      const last = fmtTs(p.lastConnectedAt) || 'Chưa kết nối';
      const ipStr = p.lastIp ? (' · IP: ' + esc(p.lastIp)) : '';
      const inv = p.invitedBy ? (' · Mời bởi: ' + esc(p.invitedBy)) : '';
      const refTs = p.lastConnectedAt || p.pairedAt || 0;
      const stale = refTs > 0 && (nowSec - refTs) > staleSec;
      const staleBadge = stale ? ' <span style="background:#78350f;color:#fde68a;padding:2px 6px;border-radius:6px;font-size:0.72rem;margin-left:6px">Lâu không dùng (&gt;90 ngày) — gợi ý thu hồi</span>' : '';
      return '<div class="peer"><div><strong>' + esc(p.deviceName||'Thiết bị') + '</strong>' + staleBadge + '<div class="mono">Ghép: ' + paired + ' · Gần nhất: ' + last + ipStr + inv + '</div></div><div class="row"><button class="sec" onclick="renamePeer(\'' + esc(p.signPub) + '\',\'' + esc(p.deviceName||'') + '\')">Đổi tên</button><button class="danger" onclick="revokePeer(\'' + esc(p.signPub) + '\')">Thu hồi</button></div></div>';
    }).join('');
  }
  const lb = document.getElementById('logsBox');
  lb.textContent = (st.logs && st.logs.length) ? st.logs.join('\n') : 'Chưa có nhật ký phiên.';
}
async function renamePeer(pub, cur){
  const name = prompt('Nhập tên mới cho thiết bị:', cur);
  if(!name || !name.trim()) return;
  await api('/api/peer-rename','POST',{signPub: pub, name: name.trim()});
  refresh();
}
function esc(s){return String(s).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));}
async function createPair(skipConfirm){
  if(!skipConfirm && !confirm('Tạo mã ghép nối mới cho phép một thiết bị khác điều khiển máy tính này? (Mã dùng 1 lần, hết hạn sau 10 phút)')) return;
  const r = await api('/api/pair','POST');
  document.getElementById('qrArea').style.display = 'flex';
  document.getElementById('qrSvg').innerHTML = r.qrSvg;
  document.getElementById('pairCode').value = r.code;
  if(expTimer) clearInterval(expTimer);
  const tick = () => {
    const left = Math.max(0, r.exp - Math.floor(Date.now()/1000));
    const m = Math.floor(left/60), s = left%60;
    document.getElementById('countdown').textContent = left > 0 ? ('Hết hạn sau: ' + m + ':' + String(s).padStart(2,'0')) : 'Mã đã hết hạn — bấm Tạo lại';
  };
  tick();
  expTimer = setInterval(tick, 1000);
}
function copyCode(){
  navigator.clipboard.writeText(document.getElementById('pairCode').value);
}
async function revokePeer(pub){
  if(!confirm('Thu hồi thiết bị này? Nếu đang kết nối sẽ bị ngắt ngay.')) return;
  await api('/api/revoke','POST',{signPub: pub});
  refresh();
}
async function disconnectNow(){
  await api('/api/disconnect','POST');
  refresh();
}
async function renameHost(){
  const name = document.getElementById('nameInput').value.trim();
  if(!name) return;
  await api('/api/rename','POST',{name});
  refresh();
}
async function checkUpdate(){
  const btn = document.getElementById('chkUpdBtn');
  const um = document.getElementById('updMsg');
  btn.disabled = true;
  um.textContent = 'Đang kiểm tra bản cập nhật mới...';
  try{
    const r = await api('/api/check-update','POST');
    if(!r.ok && r.error){ um.textContent = 'Lỗi kiểm tra cập nhật: ' + r.error; }
    else { await refresh(); }
  } catch(e){
    um.textContent = 'Lỗi: ' + e.message;
  } finally {
    btn.disabled = false;
  }
}
async function updateNow(){
  if(!confirm('Cài bản mới ngay bây giờ? Phiên điều khiển đang mở sẽ bị ngắt trong khoảng 1 phút.')) return;
  const um = document.getElementById('updMsg');
  try{
    const r = await api('/api/update-now','POST');
    um.textContent = r.ok ? 'Đang cài bản mới... MiniRemote sẽ tự khởi động lại.' : ('Lỗi: ' + (r.error||''));
  } catch(e){ um.textContent = 'Lỗi: ' + e.message; }
}
refresh();
if(new URLSearchParams(location.search).get('pair') === '1'){ createPair(true); }
setInterval(refresh, 4000);
</script>
</body>
</html>`
