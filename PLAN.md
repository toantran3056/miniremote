# PLAN.md — MiniRemote: phần mềm điều khiển máy Windows từ xa qua Internet, không cần server riêng

> **Gửi Agent (Gemini trong Antigravity):** Đây là bản đặc tả và kế hoạch chính thức của dự án. Hãy đọc **toàn bộ** file trước khi viết dòng code đầu tiên. Làm **tuần tự từng Giai đoạn (Phase)**. Chỉ sang Phase tiếp theo khi mọi "Tiêu chí hoàn thành" của Phase hiện tại đã đạt. Mọi quyết định kiến trúc trong file này **đã chốt**: không tự ý đổi. Nếu thấy một quyết định không làm được, dừng lại, ghi lý do vào `DECISIONS.md` và hỏi người dùng.

---

## 0. Tóm tắt sản phẩm

| Mục | Nội dung |
|---|---|
| Tên | **MiniRemote** |
| Mục đích | Một người dùng cá nhân điều khiển vài máy Windows của mình từ xa qua Internet (khác mạng) |
| Máy bị điều khiển (Host) | Windows 10/11 x64. Cài một lần, chạy dạng **Windows Service**, tự khởi động cùng máy, điều khiển được cả **màn hình khoá/đăng nhập, UAC, Ctrl+Alt+Del** |
| Thiết bị điều khiển (Controller) | Android (điện thoại/tablet), iPhone/iPad, máy Windows. Dùng **một web app PWA duy nhất**, "cài" bằng "Thêm vào màn hình chính" / "Cài đặt ứng dụng" |
| Tính năng | Xem màn hình thời gian thực, chuột/bàn phím/cảm ứng, **truyền file 2 chiều**, **đồng bộ clipboard** |
| Ràng buộc mạng | **Không** mở port modem, **không** UPnP bắt buộc, **không** VPN (Tailscale/ZeroTier), **không** ngrok, **không** tự viết hay thuê backend server |
| Ưu tiên | Nhẹ, độ trễ thấp, kết nối "một phát ăn ngay", an toàn (chỉ thiết bị đã ghép nối mới vào được) |

---

## 1. Lời giải cho bài toán "kết nối qua Internet mà không có server"

**Đây là chỗ các lần thử trước bị bế tắc. Agent phải làm đúng theo mô hình dưới đây.**

Hai thiết bị đều nằm sau NAT (modem nhà, CGNAT của nhà mạng 4G), nên ban đầu không thấy nhau. Lời giải gồm ba lớp, đều miễn phí và không cần vận hành server:

### Lớp 1: Signaling (trao đổi lời mời kết nối) qua hạ tầng công cộng
- Dùng song song **2 loại kênh công cộng**, gửi đồng thời lên tất cả và lọc trùng theo `msgId`:
  1. **Nostr relays** (ephemeral events, kind `25050`, không lưu trữ): `wss://relay.damus.io`, `wss://nos.lol`, `wss://relay.primal.net`, `wss://relay.nostr.band`. Danh sách cấu hình được.
  2. **MQTT broker công cộng** qua WebSocket TLS: `wss://broker.emqx.io:8084/mqtt`, `wss://broker.hivemq.com:8884/mqtt`, `wss://test.mosquitto.org:8081`. Danh sách cấu hình được.
- Hạ tầng công cộng thì ai cũng đọc được, nên **mọi payload signaling phải được mã hoá đầu cuối và ký** (xem §6). Relay/broker chỉ thấy dữ liệu rác đã mã hoá.
- "Địa chỉ" của Host là một **topic** suy ra từ khoá công khai của Host: `topic = hex(SHA256("miniremote/v1/" + hostSignPubKey))[0:32]`.
- Chỉ cần **ít nhất một** relay/broker sống là kết nối được. Khả năng tất cả cùng chết gần như bằng 0.

### Lớp 2: Kết nối P2P trực tiếp bằng WebRTC + STUN công cộng
- WebRTC (ICE) tự đục NAT. STUN dùng: `stun:stun.l.google.com:19302`, `stun:stun.cloudflare.com:3478`.
- Bật cả **IPv6**: Viettel/VNPT/FPT cấp IPv6 khá phổ biến, nên IPv6 thường nối thẳng được kể cả khi IPv4 bị CGNAT.
- Video, input, file, clipboard đều đi qua kết nối WebRTC này (SRTP + DTLS, đã mã hoá sẵn).

### Lớp 3: TURN relay dự phòng (gói miễn phí, người dùng đăng ký một lần)
- Khoảng 10–20% trường hợp (hay gặp khi một đầu dùng 4G, NAT đối xứng) không nối thẳng được. Khi đó ICE tự chuyển sang TURN.
- Nhà cung cấp chính: **Cloudflare Realtime TURN** (gói miễn phí). Dự phòng: **Metered.ca TURN** (gói miễn phí). Agent phải **đọc tài liệu hiện hành** của nhà cung cấp để lấy đúng endpoint/hạn mức, không viết theo trí nhớ.
- **API key TURN chỉ nằm trên Host.** Khi Controller đã xác thực qua signaling, Host gọi API nhà cung cấp để sinh **credential TURN ngắn hạn** (TTL khoảng 1–24 giờ) rồi gửi cho Controller trong gói `welcome`. Web app không bao giờ chứa key.
- Có công tắc "Buộc dùng TURN" (`iceTransportPolicy: "relay"`) để kiểm thử.

```
 Controller (PWA)                 Nostr relays / MQTT brokers                 Host (Windows Service)
       |  --- hello (mã hoá) --------------->  [công cộng, chỉ thấy ciphertext]  ------> |
       |  <-- welcome + TURN creds ngắn hạn -----------------------------------------    |
       |  --- SDP offer + ICE candidates ------------------------------------------->    |
       |  <-- SDP answer + ICE candidates -------------------------------------------    |
       |                                                                                  |
       |=============== WebRTC P2P (hoặc qua TURN nếu bắt buộc) ===========================|
       |   video H.264  <------------------------------------------------------------    |
       |   input / clipboard / file  <-------------------------------------------->      |
```

### CẤM (không được dùng thay thế)
- Port forwarding, bắt buộc UPnP, DDNS, IP tĩnh.
- Tailscale, ZeroTier, ngrok, Cloudflare Tunnel, VPN dưới mọi hình thức.
- Tự viết server signaling rồi bắt người dùng thuê VPS.
- Electron/Tauri cho Host (không chạy được trên secure desktop/màn hình đăng nhập, lại nặng).
- Thư viện dịch vụ remote của bên thứ ba (TeamViewer SDK, AnyDesk, các dịch vụ trả phí khác).

---

## 2. Công nghệ (đã chốt)

### Host (Windows)
| Thành phần | Lựa chọn |
|---|---|
| Ngôn ngữ | **Go** (bản stable mới nhất), build ra **một file exe** `mrhost.exe` |
| WebRTC | **Pion WebRTC v4** (`github.com/pion/webrtc/v4`) + `pion/interceptor` (NACK, RTCP report, **TWCC/GCC** cho bitrate thích ứng) |
| Chụp màn hình | **DXGI Desktop Duplication** (D3D11). Dự phòng **GDI BitBlt** khi DXGI lỗi (secure desktop, máy ảo, RDP) |
| Encoder video | **OpenH264** (Cisco, file `openh264-*-win64.dll`) qua cgo. Constrained Baseline, `SCREEN_CONTENT_REAL_TIME`, không B-frame. Thiết kế interface `Encoder` để sau thêm encoder phần cứng (Media Foundation / NVENC / QSV / AMF) |
| Chuyển màu | BGRA → I420 (tự viết, tối ưu vòng lặp; có thể dùng libyuv qua cgo nếu cần) |
| Input | Win32 `SendInput` (chuột tuyệt đối `MOUSEEVENTF_ABSOLUTE|MOUSEEVENTF_VIRTUALDESK`, phím bằng **scancode**, văn bản bằng `KEYEVENTF_UNICODE`) |
| Service | `golang.org/x/sys/windows/svc` + `svc/mgr` |
| Signaling | `github.com/nbd-wtf/go-nostr`, `github.com/eclipse/paho.mqtt.golang` (hoặc `paho.golang`) |
| Mã hoá | `crypto/ed25519`, `golang.org/x/crypto/nacl/box`, `golang.org/x/crypto/argon2` |
| Bảo vệ khoá | Windows **DPAPI** (`CryptProtectData`, phạm vi máy) |
| Tray | `github.com/getlantern/systray` (hoặc `fyne.io/systray`) |
| Installer | **Inno Setup** |
| Toolchain C cho cgo | MinGW-w64 (ví dụ `winget install BrechtSanders.WinLibs.POSIX.UCRT`) |

### Controller (PWA, dùng chung cho Android / iOS / iPadOS / Windows)
| Thành phần | Lựa chọn |
|---|---|
| Ngôn ngữ / build | **TypeScript + Vite**, UI bằng **Preact** (nhẹ) hoặc TS thuần |
| PWA | `vite-plugin-pwa` (manifest, service worker, offline shell) |
| WebRTC | API WebRTC có sẵn của trình duyệt |
| Signaling | `nostr-tools`, `mqtt` (mqtt.js, bản browser qua wss) |
| Mã hoá | `tweetnacl` (box + sign, tương thích với Go nacl/ed25519), `hash-wasm` (Argon2id) |
| Lưu trữ | IndexedDB (khoá thiết bị, danh sách Host đã ghép nối) |
| QR | `qr-scanner` (quét bằng camera), `qrcode` (tạo mã) |
| Hosting | **GitHub Pages** (miễn phí; repo public, web app không chứa bí mật) hoặc **Cloudflare Pages** (miễn phí, hỗ trợ repo private). Chỉ là file tĩnh, không phải server |

---

## 3. Cấu trúc thư mục

```
miniremote/
├─ PLAN.md                 (file này)
├─ PROGRESS.md             (Agent cập nhật sau mỗi phiên làm việc)
├─ DECISIONS.md            (mọi quyết định/thay đổi kèm lý do)
├─ README.md               (hướng dẫn cài đặt cho người dùng cuối)
├─ host/                   (Go module)
│  ├─ cmd/mrhost/main.go   (subcommands: service | agent | tray | install | uninstall | pair | run-console | diag)
│  ├─ internal/config/     (config.json, DPAPI, đường dẫn %ProgramData%\MiniRemote)
│  ├─ internal/identity/   (khoá Ed25519/X25519, Host ID, topic)
│  ├─ internal/signal/     (transport Nostr, MQTT, multiplexer, crypto envelope, chống replay)
│  ├─ internal/peer/       (Pion PeerConnection, track, datachannel, ICE, TURN creds)
│  ├─ internal/turn/       (client Cloudflare / Metered sinh credential ngắn hạn)
│  ├─ internal/capture/    (DXGI, GDI fallback, theo dõi desktop switch)
│  ├─ internal/encode/     (interface Encoder, openh264, scaler/colorconv)
│  ├─ internal/input/      (SendInput, bảng map scancode, unicode, SAS)
│  ├─ internal/clipboard/
│  ├─ internal/filexfer/
│  ├─ internal/session/    (service ↔ agent: spawn agent vào session đang hoạt động, IPC named pipe)
│  ├─ internal/localui/    (trang quản lý 127.0.0.1: ID, QR ghép nối, thiết bị tin cậy, log)
│  └─ third_party/openh264/
├─ web/                    (Controller PWA)
│  ├─ src/signal/          (nostr.ts, mqtt.ts, mux.ts, envelope.ts)
│  ├─ src/crypto/
│  ├─ src/rtc/             (session.ts, stats.ts)
│  ├─ src/input/           (mouse.ts, keyboard.ts, touch.ts, ime.ts, keymap.ts)
│  ├─ src/features/        (clipboard.ts, filexfer.ts)
│  ├─ src/ui/              (màn danh sách máy, ghép nối, màn điều khiển, toolbar, cài đặt, debug)
│  └─ public/              (icon, manifest)
├─ protocol/
│  └─ PROTOCOL.md          (đặc tả message, phải khớp tuyệt đối giữa Go và TS)
├─ installer/mrhost.iss
└─ tools/                  (script build, test, đóng gói)
```

---

## 4. Kiến trúc Host (bắt buộc để điều khiển được màn hình khoá/UAC)

```
┌──────────────────────── Session 0 ────────────────────────┐
│ mrhost.exe service   (LocalSystem, Automatic start)       │
│  - signaling (Nostr + MQTT), xác thực, cấp TURN creds     │
│  - Pion PeerConnection: video track + datachannels        │
│  - theo dõi session (WTS_SESSION_* notifications)         │
│  - spawn/giám sát agent trong session console đang active │
│  - SendSAS() cho Ctrl+Alt+Del                             │
│  - localui HTTP chỉ nghe 127.0.0.1                         │
└──────────────┬──────────────────────────────────────────────┘
               │ Named pipe \\.\pipe\miniremote-agent (ACL: SYSTEM)
               │ (frame H.264 đã encode, lệnh input, clipboard, file I/O)
┌──────────────▼──────────── Session N (console) ─────────────┐
│ mrhost.exe agent  (chạy dưới token SYSTEM, gán SessionId=N) │
│  - capture DXGI/GDI, encode H.264                           │
│  - SendInput, clipboard                                     │
│  - bám theo input desktop: Default ↔ Winlogon (UAC/lock)    │
└─────────────────────────────────────────────────────────────┘
┌─────────────────────────────────────────────────────────────┐
│ mrhost.exe tray   (chạy dưới user đăng nhập, tự khởi động)  │
│  - icon khay, báo "Đang bị điều khiển", nút Ngắt kết nối    │
│  - mở trang localui (ID, QR ghép nối, thiết bị tin cậy)     │
└─────────────────────────────────────────────────────────────┘
```

**Kỹ thuật bắt buộc (Agent phải làm đúng):**
1. Spawn agent: `WTSGetActiveConsoleSessionId` → `OpenProcessToken(self)` → `DuplicateTokenEx` → `SetTokenInformation(TokenSessionId, N)` → `CreateProcessAsUserW` với `lpDesktop = "winsta0\\default"`. Khi đổi session (logon/logoff/switch user) thì kill agent cũ và spawn agent mới. Agent chết thì service tự spawn lại (backoff).
2. Trong agent, luồng capture và input phải gọi `runtime.LockOSThread()`. Trước mỗi chu kỳ (hoặc khi DXGI trả `DXGI_ERROR_ACCESS_LOST`): `OpenInputDesktop` → so tên desktop → `SetThreadDesktop` → tạo lại duplication. Đây là cách theo được UAC và màn hình khoá.
3. Gọi `SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2)` ở đầu agent, nếu không thì toạ độ chuột lệch khi scale khác 100%.
4. DXGI không chứa con trỏ chuột: dùng `GetCursorInfo` + `DrawIconEx` để vẽ con trỏ vào frame (Phase 3). Phase 9 có thể gửi riêng hình/vị trí con trỏ.
5. Ctrl+Alt+Del: service gọi `SendSAS(FALSE)` (sas.dll). Installer đặt `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System\SoftwareSASGeneration = 3` (DWORD).
6. Trong lúc có phiên điều khiển: `SetThreadExecutionState(ES_CONTINUOUS|ES_SYSTEM_REQUIRED|ES_DISPLAY_REQUIRED)` để máy không ngủ.
7. Có chế độ `mrhost.exe run-console`: chạy mọi thứ trong một process ở user hiện tại, không cần service. **Dùng để phát triển và debug ở Phase 1–7**. Phase 8 mới tách service/agent.

---

## 5. Giao thức (ghi chi tiết vào `protocol/PROTOCOL.md`)

### 5.1 Định danh
- Mỗi thiết bị (Host và Controller) có 2 cặp khoá: **Ed25519** (ký) và **X25519** (box). Nostr cần thêm một khoá secp256k1 riêng, chỉ dùng để ký event Nostr, không mang ý nghĩa bảo mật.
- **Host ID hiển thị** = 9 chữ số suy ra từ `SHA256(hostSignPub)`, dạng `123 456 789`. Chỉ để người đọc nhận diện; kết nối thật dùng khoá công khai đầy đủ.
- **Mã ghép nối (QR)** chứa JSON: `{v:1, name, hostSignPub, hostBoxPub, pairToken, exp}` (base64url). `pairToken` 128-bit, dùng một lần, hết hạn sau 10 phút.

### 5.2 Envelope signaling (dùng chung cho Nostr và MQTT)
```json
{
  "v": 1,
  "id": "<msgId 16 byte random, base64url>",
  "from": "<senderSignPub>",
  "to": "<recipientSignPub>",
  "ts": 1732860000,
  "nonce": "<24 byte>",
  "box": "<nacl.box(plaintextJSON, nonce, recipientBoxPub, senderBoxSecret)>",
  "sig": "<ed25519 sign over (v|id|from|to|ts|nonce|box)>"
}
```
- Bên nhận: kiểm tra chữ ký; `|now - ts| <= 120s`; `id` chưa thấy trong cache (chống replay, giữ 10 phút); với Host, `from` phải nằm trong danh sách tin cậy, trừ message `pair`/`pwauth`.
- Nostr: event kind `25050`, tag `["t", topic]`, `content` = envelope JSON. MQTT: topic `mr1/<topic>/in` (Host nhận) và `mr1/<topic>/<ctrlTopic>` (Controller nhận), QoS 1, không retain.
- Gửi trên tất cả transport đang kết nối, nhận từ tất cả, khử trùng theo `id`.

### 5.3 Các loại message signaling (plaintext bên trong `box`)
| type | chiều | nội dung |
|---|---|---|
| `pair` | C→H | `{pairToken, deviceName, ctrlBoxPub}` → Host thêm Controller vào danh sách tin cậy |
| `pwauth` | C→H | ghép nối từ xa bằng mật khẩu chủ (xem §6) |
| `paired` | H→C | `{ok, hostName}` |
| `hello` | C→H | `{sessionId, caps}` |
| `welcome` | H→C | `{sessionId, iceServers:[STUN..., TURN ngắn hạn...], screen:{w,h}}` |
| `offer` / `answer` | C↔H | SDP |
| `ice` | C↔H | candidate (trickle) |
| `bye` | C↔H | kết thúc |
| `presence` | H→(topic) | heartbeat mỗi 30 giây khi đang rảnh, để Controller hiện "online/offline" |

### 5.4 WebRTC
- **Controller là offerer**: `addTransceiver('video', {direction:'recvonly'})` + tạo các datachannel. Host là answerer, gửi một video track H.264.
- Đưa DTLS fingerprint vào SDP đã được ký và mã hoá trong envelope, nhờ đó kênh WebRTC được xác thực, chống MITM.
- Datachannel:
  - `ctl`: reliable, ordered, JSON (phím, click, clipboard, lệnh, thống kê, yêu cầu keyframe, đổi chất lượng)
  - `mouse`: `ordered:false, maxRetransmits:0`, binary (chỉ chuyển động chuột)
  - `file`: reliable, ordered, binary (truyền file)
- Bên Controller: `receiver.jitterBufferTarget = 0` (hoặc `playoutDelayHint = 0` nếu có) để giảm trễ.

### 5.5 Input (binary trên `mouse`, JSON hoặc binary trên `ctl`)
- Chuột tuyệt đối: `[u8 type=1][u16 x][u16 y]`, x/y chuẩn hoá về 0..65535 theo màn hình đang stream.
- Nút: `{t:"mb", b:0|1|2|3|4, d:true|false}`; cuộn: `{t:"wh", dx, dy}`.
- Phím: `{t:"key", code:"KeyA", d:true}` (theo `KeyboardEvent.code`; Host map sang scancode + cờ extended).
- Văn bản (gõ tiếng Việt trên điện thoại, IME): `{t:"text", s:"xin chào"}` → `KEYEVENTF_UNICODE`.
- Đặc biệt: `{t:"sas"}` (Ctrl+Alt+Del), `{t:"combo", keys:["MetaLeft","KeyR"]}`.
- Khi mất kết nối hoặc mất focus: Host **nhả mọi phím/nút đang giữ**, tránh kẹt phím.

### 5.6 Clipboard
- Text Unicode (Phase 7). Ảnh để tuỳ chọn sau.
- Host → Controller: agent theo dõi `AddClipboardFormatListener`, thay đổi thì gửi `{t:"clip", text}`. Controller ghi bằng `navigator.clipboard.writeText` nếu được phép; nếu không (iOS), hiện nút "Sao chép".
- Controller → Host: nút "Gửi clipboard" (vì đọc clipboard trên iOS/Android cần thao tác người dùng). Windows Chromium có thể tự đồng bộ khi cửa sổ được focus.
- Giới hạn 1 MB, chống vòng lặp phản hồi (bỏ qua nội dung vừa ghi).

### 5.7 Truyền file
- Mở đầu `{t:"fstart", id, name, size, sha256?}`, sau đó là các khung binary `[16 byte id][u32 seq][data]` (chunk 64 KB), cuối cùng `{t:"fend", id, sha256}`.
- Có backpressure: dừng gửi khi `bufferedAmount > 4 MB`, tiếp tục khi `bufferedamountlow` (ngưỡng 1 MB).
- Host lưu vào `%USERPROFILE%\Downloads\MiniRemote\` của user đang đăng nhập. Agent ghi file dưới token user, không ghi dưới SYSTEM, để đúng quyền sở hữu.
- Controller nhận file bằng File System Access API (Chromium desktop) hoặc Blob + `<a download>` (Android/iOS). Có trình duyệt file phía Host: `{t:"ls", path}`, giới hạn trong thư mục user.
- Hiện tiến độ, tốc độ, cho phép huỷ, kiểm tra SHA-256.

---

## 6. Bảo mật (bắt buộc)
1. **Allowlist**: Host chỉ chấp nhận Controller có `ctrlSignPub` trong danh sách tin cậy. Mọi thứ khác bị bỏ qua không phản hồi, để không lộ là Host đang online cho người lạ.
2. **Ghép nối lần đầu** (khi đang ngồi cạnh Host): trang localui hoặc `mrhost.exe pair` hiện QR. Controller quét hoặc dán mã, gửi `pair`.
3. **Ghép nối từ xa** (khi không ở gần máy): mật khẩu chủ đặt lúc cài. Controller nhập *Host ID đầy đủ (chuỗi khoá trong mã chia sẻ)* + mật khẩu. Host gửi challenge, Controller trả `HMAC(Argon2id(password, salt=hostSignPub), challenge)`. Sai 5 lần thì khoá 15 phút, tăng dần.
4. Khoá bí mật của Host lưu trong `%ProgramData%\MiniRemote\` bằng DPAPI, ACL chỉ SYSTEM và Administrators. Khoá của Controller lưu trong IndexedDB (non-extractable nếu dùng WebCrypto được).
5. Khi đang bị điều khiển: tray hiện thông báo, có nút "Ngắt ngay". Ghi nhật ký phiên (thiết bị, thời gian, IP candidate).
6. Thu hồi thiết bị: localui có danh sách thiết bị tin cậy, có nút xoá.
7. Không log nội dung clipboard, nội dung file hay phím gõ.

---

## 7. Mục tiêu hiệu năng (KPI)
| Chỉ số | Mục tiêu |
|---|---|
| Thời gian từ bấm Kết nối đến thấy hình | < 3 giây (P2P), < 5 giây (TURN) |
| Độ trễ glass-to-glass (trong VN) | < 120 ms P2P, < 200 ms qua TURN |
| FPS | 30 (mặc định), 60 khi mạng tốt; 0 khi màn hình đứng yên (chỉ gửi lại khi có thay đổi, keyframe mỗi 1–2 giây khi idle tuỳ chọn) |
| CPU Host | < 15% trên CPU 4 nhân phổ thông ở 1080p30 làm việc văn phòng |
| RAM Host | < 150 MB tổng service + agent |
| Kích thước | `mrhost.exe` + dll < 25 MB; PWA < 1 MB (gzip) |
| Thích ứng | Tự hạ bitrate/độ phân giải khi mạng kém (GCC), tự scale theo kích thước màn hình Controller |

---

## 8. Kế hoạch từng giai đoạn

> **Quy tắc chung mỗi Phase:** (1) viết code; (2) viết test tự động nếu có thể; (3) build sạch, không warning nghiêm trọng; (4) tự chạy kiểm tra; (5) cập nhật `PROGRESS.md` (đã làm gì, còn gì, cách test); (6) liệt kê **bước test thủ công cần người dùng làm** (ví dụ test qua 4G, test trên iPhone) và **chờ người dùng xác nhận** trước khi sang Phase sau; (7) `git commit` với message rõ ràng.

### Phase 0: Môi trường và khung dự án
**Việc làm**
- Kiểm tra hoặc cài bằng winget: Git, Go (stable), Node.js LTS, MinGW-w64 (cho cgo), Inno Setup. Ghi phiên bản vào `PROGRESS.md`.
- `git init`; tạo cấu trúc thư mục §3; `go mod init`; `npm create vite` (TS) trong `web/`.
- Tải OpenH264 bản Win64 chính thức từ trang/GitHub release của Cisco vào `host/third_party/openh264/` (ghi version và hash).
- Viết `tools/build.ps1` (build host + web), `tools/dev.ps1`.
- Tạo `PROGRESS.md`, `DECISIONS.md`, `protocol/PROTOCOL.md` (chép §5 và chi tiết hoá).

**Hoàn thành khi:** `go build ./...` và `npm run build` chạy được; một chương trình cgo nhỏ gọi được hàm phiên bản của openh264.

### Phase 1: Signaling không server (phần quan trọng nhất)
**Việc làm**
- `internal/identity` + `web/src/crypto`: sinh khoá, Host ID, topic, envelope (sign/box/verify/open). **Test tương thích chéo**: Go tạo envelope thì TS mở được và ngược lại (test vector JSON cố định trong `protocol/testvectors/`).
- Transport Nostr và MQTT ở cả Go và TS: kết nối nhiều relay/broker song song, tự reconnect (backoff 1s→30s), publish lên tất cả, dedupe theo `id`, bỏ qua relay chết.
- CLI `mrhost.exe run-console --signal-only` và trang web debug `web/debug-signal.html`: gửi `ping`/`pong` qua lại, hiện relay nào đang sống, thời gian khứ hồi.

**Hoàn thành khi:**
- Test chéo crypto pass.
- Ping-pong hai chiều < 2 giây giữa máy Windows (wifi nhà) và **điện thoại dùng 4G**. Người dùng test thủ công.
- Tắt bất kỳ một relay hoặc broker nào (chặn bằng cấu hình) vẫn chạy.
- Message sai chữ ký, quá hạn hoặc phát lại đều bị loại (có unit test).

### Phase 2: Kết nối WebRTC P2P + TURN, chưa có video
**Việc làm**
- `internal/peer` (Pion) + `web/src/rtc`: luồng hello → welcome → offer/answer → trickle ICE; datachannel `ctl` gửi ping mỗi giây.
- `internal/turn`: client Cloudflare TURN (đọc docs hiện hành để lấy endpoint sinh credential), dự phòng Metered. Config `turn.provider`, `turn.keyId`, `turn.apiToken`. Thiếu config thì chỉ dùng STUN.
- Trang debug: loại candidate pair đang dùng (`host` / `srflx` / `prflx` / `relay`), IPv4/IPv6, RTT, trạng thái ICE. Có công tắc "Buộc TURN".
- ICE restart khi `disconnected` quá 3 giây; tạo lại phiên khi `failed`.

**Hoàn thành khi:**
- Kết nối được trong cùng LAN, wifi nhà ↔ 4G, và với "Buộc TURN".
- Rút mạng 10 giây rồi cắm lại thì tự nối lại.
- Thời gian thiết lập < 3 giây (P2P).

### Phase 3: Stream màn hình
**Việc làm**
- `internal/capture`: DXGI Desktop Duplication màn hình chính; xử lý `ACCESS_LOST`, đổi độ phân giải; fallback GDI. Vẽ con trỏ chuột vào frame.
- `internal/encode`: interface `Encoder{Encode(frame) ([]byte, isKey bool); ForceKeyframe(); SetBitrate(); Close()}`; triển khai OpenH264 (screen content, Constrained Baseline, slice đơn, không B-frame, `iMultipleThreadIdc` theo số nhân CPU).
- Colorconv BGRA → I420 + scale (box filter) về độ phân giải mục tiêu. Có benchmark.
- Đẩy vào `TrackLocalStaticSample` (H.264). Nhận RTCP PLI/FIR thì force keyframe.
- Chỉ encode khi DXGI báo có thay đổi (`AccumulatedFrames > 0`), giới hạn FPS tối đa.
- Controller: `<video>` muted, autoplay, playsinline (bắt buộc cho iOS), `jitterBufferTarget=0`. Overlay thống kê: fps, bitrate, độ phân giải, RTT, decode time.
- Công cụ đo trễ: chế độ `--latency-test` vẽ đồng hồ ms lên frame; trang Controller hiện đồng hồ của mình cạnh video để so sánh.

**Hoàn thành khi:** thấy màn hình mượt trên Chrome Windows, Android Chrome và iPhone Safari; đạt KPI trễ và CPU ở §7 trong LAN; màn hình đứng yên thì bitrate gần 0.

### Phase 4: Điều khiển chuột, bàn phím, cảm ứng
**Việc làm (Host)**
- `internal/input`: SendInput chuột tuyệt đối theo virtual desktop; nút, cuộn (cả ngang); bảng map đầy đủ `KeyboardEvent.code` → scancode + cờ extended (mũi tên, Insert/Delete/Home/End/PgUp/PgDn, phím phải Ctrl/Alt, NumPad, Win, phím media); `KEYEVENTF_UNICODE` cho `text`; nhả hết phím khi ngắt kết nối.

**Việc làm (Controller)**
- Desktop (Windows): pointer events; khoá con trỏ tuỳ chọn; `navigator.keyboard.lock()` ở fullscreen để bắt Alt+Tab, Win (Chromium); `preventDefault` các tổ hợp.
- Cảm ứng (Android/iOS) có **2 chế độ**:
  - **Trackpad** (mặc định trên điện thoại): kéo một ngón để di chuột tương đối (có gia tốc); chạm = click trái; chạm hai ngón = click phải; kéo hai ngón = cuộn; nhấn giữ rồi kéo = kéo-thả.
  - **Chạm trực tiếp** (tablet): chạm đâu click đó.
  - Pinch để phóng to, kéo để di chuyển vùng xem cục bộ (không gửi lên Host); double-tap về vừa khung.
- Bàn phím ảo: `<textarea>` ẩn để gọi bàn phím; xử lý `beforeinput`/`input`/`compositionend` để gửi `text` (**gõ Telex tiếng Việt phải đúng**), Backspace/Enter gửi dạng `key`.
- Thanh phím đặc biệt: Esc, Tab, Ctrl, Alt, Shift, Win (dạng phím "dính"), F1–F12, mũi tên, Ctrl+Alt+Del, Win+R, Alt+F4, Ctrl+C/V/Z.

**Hoàn thành khi:** làm việc bình thường được với Explorer, Notepad (gõ tiếng Việt từ điện thoại), trình duyệt, kéo thả cửa sổ; không kẹt phím sau khi ngắt kết nối đột ngột; toạ độ đúng ở scale 125% và 150%.

### Phase 5: Web app Controller hoàn chỉnh (PWA)
**Việc làm**
- Các màn hình: **Danh sách máy** (tên, Host ID, online/offline theo presence, nút Kết nối) → **Thêm máy** (quét QR / dán mã / mật khẩu) → **Màn điều khiển** (video toàn màn hình, toolbar nổi thu gọn được: chế độ chuột, bàn phím, phím đặc biệt, clipboard, file, chất lượng, toàn màn hình, ngắt) → **Cài đặt** (relay/broker, TURN, chất lượng mặc định, ngôn ngữ VI/EN) → **Debug**.
- PWA: manifest, icon đủ kích cỡ (kể cả `apple-touch-icon`), service worker cache shell, `display: standalone`, khoá xoay tuỳ chọn, xử lý safe-area (tai thỏ iPhone).
- Tự nối lại khi app quay lại foreground (iOS hay cắt kết nối khi chuyển nền).
- Deploy GitHub Pages bằng GitHub Actions (`.github/workflows/pages.yml`). Hướng dẫn người dùng bật Pages.

**Hoàn thành khi:** cài được PWA trên Android, iPhone/iPad (Safari → Chia sẻ → Thêm vào MH chính) và Windows (Edge/Chrome → Cài đặt); toàn bộ luồng thêm máy → kết nối → điều khiển → ngắt chạy trên cả 3 nền tảng.

### Phase 6: Ghép nối và bảo mật
**Việc làm:** triển khai đầy đủ §6: allowlist, QR một lần, mật khẩu chủ + Argon2id + chống dò, DPAPI, trang localui (127.0.0.1, token ngẫu nhiên trong URL do tray mở, kiểm tra `Host` header chống DNS rebinding), danh sách và thu hồi thiết bị, nhật ký phiên, thông báo tray.
**Hoàn thành khi:** thiết bị lạ hoặc bị thu hồi không nhận được phản hồi nào; replay một offer cũ bị loại; dò mật khẩu bị khoá; unit test cho từng trường hợp.

### Phase 7: Clipboard và truyền file
**Việc làm:** theo §5.6 và §5.7; UI kéo-thả file (desktop), chọn file (mobile), danh sách transfer có tiến độ, huỷ; trình duyệt thư mục Host đơn giản để tải file về.
**Hoàn thành khi:** copy text tiếng Việt hai chiều đúng; file 2 GB qua lại không lỗi, không tràn RAM (stream, không load cả file), SHA-256 khớp; tốc độ gần băng thông upload thực tế.

### Phase 8: Windows Service + truy cập không giám sát đầy đủ
**Việc làm:** tách kiến trúc theo §4: `service` / `agent` / `tray`, IPC named pipe (protocol nhị phân có framing, ACL chỉ SYSTEM), spawn agent theo session, theo input desktop, SendSAS, policy SoftwareSASGeneration, recovery options của service (tự restart khi crash), log xoay vòng tại `%ProgramData%\MiniRemote\logs`.
**Hoàn thành khi (test thủ công, bắt buộc):**
- Khởi động lại máy, **chưa đăng nhập**: kết nối được, thấy màn hình đăng nhập, gõ mật khẩu Windows từ xa, đăng nhập thành công, hình chuyển liền mạch sang desktop.
- Win+L khoá máy: vẫn điều khiển được, mở khoá được.
- Hộp thoại UAC hiện ra: thấy và bấm "Yes" được.
- Ctrl+Alt+Del từ toolbar hoạt động.
- Chuyển user (Fast User Switching): agent theo sang session mới.
- Sleep/hibernate rồi thức dậy: service kết nối lại signaling trong < 30 giây.
- Kill agent bằng Task Manager: service spawn lại < 3 giây.

### Phase 9: Tối ưu chất lượng và độ trễ
**Việc làm**
- Bật interceptor **TWCC + GCC** của Pion; nối ước lượng băng thông vào `Encoder.SetBitrate` và bộ chọn độ phân giải/FPS.
- Preset chất lượng trên Controller: Tự động / Mượt (720p60) / Nét (1080p30, bitrate cao) / Tiết kiệm (data 4G).
- Scale theo kích thước viewport Controller (gửi `{t:"viewport", w, h, dpr}`).
- Gửi con trỏ riêng (hình + vị trí qua datachannel, Controller tự vẽ), giảm cảm giác trễ.
- (Tuỳ chọn) Encoder phần cứng Media Foundation H.264 với fallback về OpenH264; chỉ bật mặc định khi đo được tốt hơn.
- Profiling (pprof): loại bỏ cấp phát mỗi frame (dùng buffer pool).
**Hoàn thành khi:** đạt toàn bộ KPI §7; qua 4G vẫn dùng được ổn định (720p, ≥ 20 fps).

### Phase 10: Đóng gói và cài đặt "một phát ăn ngay"
**Việc làm**
- Build: `go build -trimpath -ldflags "-s -w -H windowsgui"` (cgo bật), nhúng version, icon, manifest (requireAdministrator cho lệnh install).
- Inno Setup `MiniRemote-Setup.exe`: copy vào `C:\Program Files\MiniRemote`; đặt tên máy, mật khẩu chủ, (tuỳ chọn) dán key TURN; đăng ký và khởi động service; tray tự chạy (HKLM Run); firewall rule cho `mrhost.exe`; registry SoftwareSASGeneration; xong thì mở trang localui hiện QR ghép nối.
- Uninstaller dọn sạch: service, firewall rule, registry, tuỳ chọn xoá dữ liệu.
- `README.md` tiếng Việt: cài Host, đăng ký TURN Cloudflare/Metered (từng bước có ảnh chụp nếu được), mở PWA trên từng loại thiết bị, xử lý sự cố.
- Ghi chú Windows Defender/SmartScreen: exe không ký số có thể bị cảnh báo hoặc gắn nhãn "RemoteAdmin". Hướng dẫn "More info → Run anyway" và cách thêm exclusion nếu cần.
**Hoàn thành khi:** trên một máy Windows sạch (VM hoặc máy thật), chạy Setup, quét QR bằng điện thoại, điều khiển được ngay, không cần bước nào khác.

### Phase 11: Kiểm thử tổng thể và bàn giao
Chạy và điền kết quả ma trận sau vào `TESTREPORT.md`:

| Mạng ↓ / Controller → | Windows Edge | Android Chrome | iPhone Safari PWA | iPad |
|---|---|---|---|---|
| Cùng LAN | | | | |
| Wifi nhà ↔ 4G Viettel | | | | |
| Wifi nhà ↔ 4G Vinaphone/Mobifone | | | | |
| Cả hai sau CGNAT / mạng công ty | | | | |
| Buộc TURN | | | | |

Kèm theo: đăng nhập sau reboot, lock, UAC, Ctrl+Alt+Del, clipboard, file 2 GB, mất mạng rồi tự nối lại, Host đổi IP, chạy 8 tiếng liên tục (không rò rỉ bộ nhớ).

---

## 9. Quy tắc làm việc cho Agent
1. **Không đoán API.** Với Pion, go-nostr, paho, nostr-tools, mqtt.js, openh264 và API Win32: đọc mã nguồn trong module cache / `node_modules`, `go doc`, hoặc tài liệu chính thức trước khi dùng. Ghi version cụ thể trong `go.mod` / `package-lock.json`.
2. **Từng bước nhỏ, chạy được ngay.** Mỗi Phase có bản demo chạy được. Không viết hàng nghìn dòng rồi mới build.
3. **Bị kẹt quá 2 lần cùng một lỗi:** dừng lại, ghi giả thuyết vào `PROGRESS.md`, thêm log chi tiết, viết bản tái hiện tối giản, rồi mới sửa tiếp. Không âm thầm đổi kiến trúc.
4. **Không làm những gì trong danh sách CẤM ở §1.** Nếu nghĩ cần, hỏi người dùng trước.
5. **Log có cấp độ** (debug/info/warn/error), có `--verbose`. Signaling và ICE log đủ để chẩn đoán từ xa. Lệnh `mrhost.exe diag` in: trạng thái relay/broker, kết quả STUN (IP public v4/v6, loại NAT ước lượng), kiểm tra TURN, encoder, capture.
6. **Đồng bộ giao thức:** mọi thay đổi message phải cập nhật `protocol/PROTOCOL.md` và test vector, cả Go lẫn TS.
7. **Bảo mật mặc định bật**, không có "chế độ dev bỏ xác thực" trong bản release.
8. **Cập nhật `PROGRESS.md` cuối mỗi phiên**: Phase hiện tại, việc đã xong, việc dở dang, lỗi đã biết, bước test người dùng cần làm.
9. Comment code bằng tiếng Anh; UI và README bằng tiếng Việt (có tuỳ chọn tiếng Anh).

## 10. Những việc người dùng phải tự làm (Agent sẽ nhắc đúng lúc)
- Phase 2: đăng ký **Cloudflare** (hoặc Metered), tạo TURN key, đưa `keyId` + `apiToken` cho Agent cấu hình (chỉ lưu trong config Host, không commit lên git).
- Phase 1, 2, 11: test bằng điện thoại 4G (tắt wifi).
- Phase 5: tạo repo GitHub, bật GitHub Pages.
- Phase 8: test reboot, lock, UAC trên máy thật.
- Phase 10: chạy Setup trên máy Windows sạch.
