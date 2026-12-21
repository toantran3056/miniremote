# PROTOCOL.md — Đặc tả giao thức MiniRemote v1

> **Quy tắc bắt buộc:** Mọi cấu trúc dữ liệu, mã hoá, topic, và định dạng binary trong file này phải khớp **tuyệt đối** giữa `host/` (Go) và `web/` (TypeScript). Mọi thay đổi phải cập nhật file này và test vector trong `protocol/testvectors/`.

---

## 1. Quy ước mã hoá chuỗi (Encoding Conventions)

- **Base64URL (không padding)**: Dùng cho mọi khóa nhị phân, `id`, `nonce`, `box`, `sig`, `pairToken`, `challenge`, `hmac`.
  - Go: `base64.RawURLEncoding`
  - TS: Base64URL without `=` padding (RFC 4648 §5).
- **Hex chữ thường**: Dùng cho `topic` và `sha256`.
- **Byte order (Endianness)**: Tất cả trường nhị phân trên DataChannel (`mouse`, `file`) dùng **Big-Endian (network byte order)**.
- **Timestamp (`ts`)**: Unix timestamp tính bằng giây (UTC, `int64`).

---

## 2. Định danh và Khoá (Identity & Keys)

Mỗi thiết bị (Host và Controller) sinh một lần và lưu bền vững:

| Khoá | Thuật toán | Kích thước | Mục đích |
|---|---|---|---|
| `signPub` / `signSec` | Ed25519 | Pub 32B / Seed 32B (Go: 64B private) | Định danh thiết bị, ký envelope signaling |
| `boxPub` / `boxSec` | X25519 (NaCl box) | Pub 32B / Sec 32B | Mã hoá đầu cuối payload signaling |
| `nostrSec` / `nostrPub` | secp256k1 (BIP-340) | 32B | Chỉ dùng ký Nostr event theo chuẩn NIP-01, **không** mang ý nghĩa xác thực ứng dụng |

### 2.1 Host ID hiển thị
- Input: 32 byte raw của `hostSignPub`.
- `digest = SHA256(hostSignPub)` (32 bytes).
- Lấy 4 byte đầu làm `uint32` Big-Endian: `num = binary.BigEndian.Uint32(digest[0:4]) % 1_000_000_000`.
- Format 9 chữ số có zero-pad, nhóm 3 số: `fmt.Sprintf("%09d", num)` → hiển thị `123 456 789`.
- Host ID chỉ để người dùng nhận diện; kết nối thực luôn dùng `hostSignPub` + `hostBoxPub`.

### 2.2 Topic signaling
- Input: chuỗi UTF-8 `"miniremote/v1/"` nối với Base64URL của `signPub`.
- `topic = hex(SHA256("miniremote/v1/" + base64url(signPub)))[0:32]` (32 ký tự hex chữ thường = 16 byte đầu).
- Host lắng nghe `hostTopic` (từ `hostSignPub`).
- Controller lắng nghe `ctrlTopic` (từ `ctrlSignPub`).

### 2.3 Mã ghép nối (QR / Pairing Code)
JSON trước khi encode Base64URL (hoặc prefix `mr1:` + Base64URL(JSON)):
```json
{
  "v": 1,
  "name": "My-Desktop-PC",
  "hostSignPub": "<32B base64url>",
  "hostBoxPub": "<32B base64url>",
  "pairToken": "<16B random base64url>",
  "exp": 1732860600
}
```
- `pairToken`: 128-bit ngẫu nhiên, dùng một lần (one-time), hết hạn sau 10 phút (`exp = now + 600`).

---

## 3. Signaling Envelope (dùng chung cho Nostr & MQTT)

Mọi thông điệp signaling được bọc trong JSON envelope:

```json
{
  "v": 1,
  "id": "<16B random, base64url>",
  "from": "<senderSignPub, 32B base64url>",
  "to": "<recipientSignPub, 32B base64url>",
  "ts": 1732860000,
  "nonce": "<24B random, base64url>",
  "box": "<nacl.box(plaintextUTF8, nonce, recipientBoxPub, senderBoxSec), base64url>",
  "sig": "<ed25519.Sign(senderSignSec, canonicalInput), base64url>"
}
```

### 3.1 Chuỗi ký chuẩn hoá (`canonicalInput`)
Chuỗi UTF-8 ghép bằng ký tự `|` (ASCII `0x7C`), không có khoảng trắng:
```
<v>|<id>|<from>|<to>|<ts>|<nonce>|<box>
```
Ví dụ: `1|abc...|def...|ghi...|1732860000|jkl...|mno...`

### 3.2 Quy tắc xác thực bên nhận (bắt buộc theo thứ tự)
1. Kiểm tra `v == 1` và `to == mySignPub` (trừ gói `presence` broadcast).
2. Kiểm tra thời gian: `|now - ts| <= 120` giây.
3. Kiểm tra chống replay: `id` chưa xuất hiện trong cache (TTL tối thiểu 10 phút).
4. Kiểm tra chữ ký Ed25519 `sig` bằng public key `from`.
5. Kiểm tra allowlist (phía Host): `from` phải nằm trong danh sách tin cậy, **ngoại trừ** message ghép nối (`pair`). Nếu không hợp lệ: **bỏ qua im lặng**, không phản hồi (kèm giới hạn tốc độ xử lý message lỗi).
6. Giải mã `box` bằng `nacl.box.open(box, nonce, senderBoxPub, myBoxSec)`.
   - Lưu ý cho `pair`: vì Host chưa biết `ctrlBoxPub`, envelope của `pair` đính kèm `senderBoxPub` ở trường tuỳ chọn `"fromBox": "<32B base64url>"` trong envelope. Host dùng `envelope.fromBox` để thử `nacl.box.open`, chỉ chấp nhận nếu `plaintext.type == "pair"` và `plaintext.ctrlBoxPub == envelope.fromBox`.

### 3.3 Gói `presence` (Heartbeat)
Host gửi 1 lần sau 2 giây kể từ lúc khởi động, sau đó tối đa 1 lần/30 giây để Controller biết trạng thái online/offline.
- Payload tối thiểu `{"type":"presence"}`, `to: ""`, ký bằng `hostSignSec` — **không** chứa tên máy, IP hay thông tin định danh dạng rõ. Controller xác thực chữ ký Ed25519 của `env.from` thuộc danh sách Host đã ghép nối.

### 3.4 Vận chuyển (Transport Mapping)
- **Nostr**:
  - Event kind: `25050` (ephemeral, relay không lưu trữ).
  - Tags: `[["t", "<recipientTopic>"]]`.
  - `content`: JSON string của envelope.
  - Relays mặc định: `wss://relay.damus.io`, `wss://nos.lol`, `wss://relay.primal.net`, `wss://relay.nostr.band`.
- **MQTT over WebSocket TLS**:
  - Host subscribe: `mr1/<hostTopic>/in`
  - Controller subscribe: `mr1/<hostTopic>/<ctrlTopic>`
  - QoS: `1`, `retain: false`.
  - Brokers mặc định: `wss://broker.emqx.io:8084/mqtt`, `wss://broker.hivemq.com:8084/mqtt`, `wss://test.mosquitto.org:8081`.
- **Multiplexer**: Gửi đồng thời trên mọi transport đang kết nối; nhận từ mọi transport; khử trùng theo `envelope.id`.

---

## 4. Các loại Message Signaling (Plaintext bên trong `box`)

Mọi plaintext là JSON object có trường `"type"`.

| `type` | Chiều | Payload JSON |
|---|---|---|
| `ping` | C↔H | `{"type":"ping","sentAt":1732860000123}` (Phase 1 debug) |
| `pong` | C↔H | `{"type":"pong","sentAt":1732860000123,"hostTs":1732860000150}` (Phase 1 debug) |
| `pair` | C→H | `{"type":"pair","pairToken":"...","deviceName":"Pixel 8","ctrlBoxPub":"..."}` |
| `pwauth` | C→H | `{"type":"pwauth","deviceName":"Pixel 8","ctrlBoxPub":"..."}` (bước 1: xin challenge) |
| `pwchallenge` | H→C | `{"type":"pwchallenge","challenge":"<32B base64url>","argon2":{"t":3,"m":65536,"p":1}}` |
| `pwproof` | C→H | `{"type":"pwproof","challenge":"...","hmac":"<HMAC-SHA256 base64url>","deviceName":"...","ctrlBoxPub":"..."}` |
| `paired` | H→C | `{"type":"paired","ok":true,"hostName":"My-Desktop-PC","error":""}` |
| `hello` | C→H | `{"type":"hello","sessionId":"<16B base64url>","caps":{"video":["h264"],"allowRelay":false,"forceRelay":false}}` |
| `welcome` | H→C | `{"type":"welcome","sessionId":"...","iceServers":[...],"hostVersion":"1.3.2","lnaProbeUrls":["http://192.168.1.20:48766/lna-probe"],"screen":{"w":1920,"h":1080}}` |
| `offer` | C→H | `{"type":"offer","sessionId":"...","sdp":"v=0\r\n..."}` |
| `answer` | H→C | `{"type":"answer","sessionId":"...","sdp":"v=0\r\n..."}` |
| `ice` | C↔H | `{"type":"ice","sessionId":"...","candidate":{"candidate":"...","sdpMid":"0","sdpMLineIndex":0}}` |
| `bye` | C↔H | `{"type":"bye","sessionId":"...","reason":"user_disconnect"}` |

> **Xác thực `pwauth`**: `key = Argon2id(passwordUTF8, salt=hostSignPubRaw32B, time=3, memory=65536 KiB, threads=1, keyLen=32)`. `hmac = HMAC-SHA256(key, challengeRaw32B)`. Sai 5 lần liên tiếp: khoá 15 phút (tăng cấp số nhân).

---

## 5. WebRTC & DataChannels

- **Vai trò**: Controller là **Offerer** (`addTransceiver('video', {direction: 'recvonly'})` + tạo các DataChannel). Host là **Answerer** (thêm 1 video track H.264 Constrained Baseline).
- **Bảo mật kênh media**: DTLS fingerprint nằm trong SDP được ký + mã hoá bởi envelope → chống MITM.
- **DataChannels**:

| Nhãn | Cấu hình | Định dạng | Mục đích |
|---|---|---|---|
| `ctl` | `ordered: true` (reliable) | JSON UTF-8 | Phím, click chuột, cuộn, clipboard, lệnh điều khiển, stats, yêu cầu keyframe, viewport/quality |
| `mouse` | `ordered: false, maxRetransmits: 0` | Binary | Chỉ chuyển động chuột tuyệt đối (giảm trễ head-of-line) |
| `file` | `ordered: true` (reliable) | Binary + JSON (trên `ctl` hoặc `file`) | Truyền file 2 chiều theo chunk 64 KB |

---

## 6. Giao thức Input

### 6.1 Di chuyển chuột (Binary trên kênh `mouse`)
Tổng 5 bytes, Big-Endian:
```
[0]     u8   type = 1 (Absolute mouse move)
[1..2]  u16  x (chuẩn hoá 0..65535 theo màn hình đang stream)
[3..4]  u16  y (chuẩn hoá 0..65535 theo màn hình đang stream)
```

### 6.2 Các lệnh điều khiển (JSON trên kênh `ctl`)
| `t` | Chiều | Cấu trúc | Ý nghĩa |
|---|---|---|---|
| `mb` | C→H | `{"t":"mb","b":0,"d":true}` | Nút chuột: `0`=Left, `1`=Middle, `2`=Right, `3`=X1, `4`=X2; `d`=down/up |
| `wh` | C→H | `{"t":"wh","dx":0,"dy":-120}` | Cuộn chuột (đơn vị wheel delta chuẩn Windows, 120 = 1 notch) |
| `key` | C→H | `{"t":"key","code":"KeyA","d":true}` | Phím theo `KeyboardEvent.code`; Host map sang scancode + extended flag |
| `text` | C→H | `{"t":"text","s":"xin chào"}` | Chuỗi Unicode (IME/gõ tiếng Việt) → `KEYEVENTF_UNICODE` |
| `sas` | C→H | `{"t":"sas"}` | Gửi Ctrl+Alt+Del (`SendSAS`) |
| `combo` | C→H | `{"t":"combo","keys":["MetaLeft","KeyR"]}` | Tổ hợp phím nhấn tuần tự rồi nhả ngược |
| `release` | C→H | `{"t":"release"}` | Nhả toàn bộ phím/nút đang giữ (cũng tự gọi khi disconnect/blur) |
| `kf` | C→H | `{"t":"kf"}` | Yêu cầu encoder xuất keyframe ngay |
| `viewport` | C→H | `{"t":"viewport","w":1280,"h":720,"dpr":2}` | Kích thước vùng hiển thị phía Controller |
| `quality` | C→H | `{"t":"quality","preset":"auto"}` | `"auto" \| "smooth" \| "sharp" \| "saver"` |
| `ping` | C↔H | `{"t":"ping","id":1,"ts":1732860000123}` | Đo RTT DataChannel |
| `pong` | C↔H | `{"t":"pong","id":1,"ts":1732860000123}` | Phản hồi RTT |
| `net` | H→C | `{"t":"net","isRelay":false,"localType":"host","remoteType":"srflx","usage":{...}}` | Báo trạng thái relay và dung lượng TURN tháng |
| `bw_up_start` / `bw_up_ready` / `bw_up_done` | C↔H | `{"t":"bw_up_start","id":"...","bytes":20971520}` | Đo tốc độ Upload (binary chunks trên `ctl`) |
| `bw_down_start` / `bw_down_done` | C↔H | `{"t":"bw_down_start","id":"...","bytes":20971520}` | Đo tốc độ Download (binary chunks trên `ctl`) |
| `lmark` | C→H | `{"t":"lmark","ts":123456}` | Gửi timestamp 32-bit để Host vẽ mã khối đo độ trễ thật (`ts=0` để tắt) |
| `hstats` | H→C | `{"t":"hstats","capMs":1.2,"convMs":3.0,"encMs":4.1,"writeMs":0.2,"capFps":30,"encFps":30,"dropped":0,"encoder":"OpenH264 (SW)"}` | Thống kê pipeline phía Host mỗi giây |
| `notice` | H→C | `{"t":"notice","msg":"Ctrl+Alt+Del cần chế độ Windows Service (Phase 8)."}` | Thông báo ngắn hiển thị dạng toast trên Controller |

---

## 7. Clipboard (JSON trên kênh `ctl`)

- `{"t":"clip","text":"..."}` (cả 2 chiều).
- Giới hạn tối đa: **1 MB** (UTF-8).
- Chống vòng lặp: mỗi bên lưu hash của nội dung vừa ghi từ remote và bỏ qua sự kiện thay đổi clipboard trùng hash đó.

---

## 8. Truyền File (Kênh riêng `file-<id>` / `fget-<id>` + điều khiển trên `ctl`)

### 8.1 Khung điều khiển (JSON trên kênh `ctl`)
- Upload (Controller → Host):
  - Bắt đầu: `{"t":"fstart","id":"<32 hex chars = 16B>","name":"report.pdf","size":1048576}` → Host trả `{"t":"fready","id":"...","ok":true}`
  - Dữ liệu: Controller mở DataChannel riêng `file-<id>` (ordered, reliable) và gửi các khung binary.
  - Kết thúc: `{"t":"fend","id":"...","sha256":"<64 hex chars>"}` → Host kiểm SHA-256, đổi tên `.part` sang tên cuối và trả `{"t":"fack","id":"...","ok":true,"savedName":"..."}` (hoặc `{"t":"ferror","id":"...","msg":"..."}` và xoá `.part`).
- Download (Host → Controller):
  - Controller mở DataChannel riêng `fget-<id>` và gửi `{"t":"fget","id":"...","path":"..."}` → Host trả `{"t":"fstart","id":"...","name":"...","size":...,"dir":"down"}`, stream khung binary qua `fget-<id>`, xong gửi `{"t":"fend","id":"...","sha256":"..."}`.
- Huỷ truyền: `{"t":"fcancel","id":"..."}` (xoá file `.part` dở dang).
- Ưu tiên truyền file: `{"t":"fprio","enabled":true|false}` (mặc định `false`: tự giảm tốc file nếu FPS video tụt > 30%).
- Duyệt thư mục Host:
  - Yêu cầu: `{"t":"ls","reqId":"...","path":""}` (rỗng = danh sách thư mục gốc cho phép: Desktop, Documents, Downloads, Pictures, Videos + ổ đĩa cố định).
  - Phản hồi: `{"t":"ls_res","reqId":"...","path":"...","entries":[{"name":"...","path":"...","isDir":false,"size":123,"modTime":1732860000}]}`

### 8.2 Khung dữ liệu (Binary trên `file-<id>` / `fget-<id>`)
Mỗi chunk 64 KB nếu SCTP `maxMessageSize` cho phép (ngược lại 16 KB), Big-Endian:
```
[0..15]  16 bytes  transfer id (raw 16 bytes)
[16..19] u32       seq (0, 1, 2, ...)
[20..]   bytes     chunk data (<= 65536 bytes)
```
- **Backpressure**: dừng gửi khi `bufferedAmount > 4 MB`, tiếp tục khi `bufferedamountlow` (ngưỡng `1 MB`).
- **Bảo mật đường dẫn**: Host chuẩn hoá đường dẫn, chặn `..` và chặn symlink/junction trỏ ra ngoài vùng gốc cho phép, không bao giờ thực thi tệp. File nhận lưu vào `%USERPROFILE%\Downloads\MiniRemote\`.
