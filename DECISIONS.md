# DECISIONS.md — Nhật ký quyết định kiến trúc MiniRemote

Mọi quyết định kỹ thuật quan trọng, lựa chọn thư viện chi tiết, hoặc thay đổi so với `PLAN.md` (nếu có, sau khi hỏi người dùng) được ghi lại tại đây kèm lý do.

---

## 2026-11-29 — Phase 0: Khởi tạo môi trường và khung dự án

1. **Module path Go (`host/go.mod`)**: Chọn `miniremote/host` (local module path) vì repo chưa gắn remote GitHub cố định; dễ chuyển đổi sau này nếu cần.
2. **Framework UI cho `web/`**: Chọn **TypeScript + Vite + Preact** (theo §2 `PLAN.md`: "TypeScript + Vite, UI bằng Preact (nhẹ) hoặc TS thuần"). Preact rất nhẹ (~3 KB gzip), phù hợp mục tiêu PWA < 1 MB gzip và giúp quản lý nhiều màn hình (Danh sách máy, Thêm máy, Điều khiển, Cài đặt, Debug) sạch hơn TS thuần.
3. **Liên kết OpenH264 qua cgo trên Windows**:
   - Dùng `openh264-*-win64.dll` chính thức từ Cisco GitHub Releases đặt tại `host/third_party/openh264/`.
   - Thay vì phụ thuộc vào `.lib` của MSVC (khó link trực tiếp với MinGW GCC nếu khác ABI), dùng tải động `LoadLibraryW` / `GetProcAddress` (hoặc wrapper C trong cgo kèm header chính thức `codec_api.h` / `codec_def.h` / `codec_app_def.h` từ cùng tag Cisco OpenH264). Cách gọi qua cgo + `LoadLibraryA`/`GetProcAddress` vừa dùng đúng struct/enum C của OpenH264 qua cgo, vừa không kẹt vấn đề import library giữa MSVC và MinGW-w64.
4. **Quy ước encoding trong giao thức (`protocol/PROTOCOL.md`)**:
   - Toàn bộ dữ liệu nhị phân dạng chuỗi trong JSON (`id`, `from`, `to`, `nonce`, `box`, `sig`, `pairToken`, public keys) dùng **Base64URL không padding** (RFC 4648 §5, tương ứng `base64.RawURLEncoding` trong Go).
   - `topic` dùng **hex chữ thường** 32 ký tự (16 byte đầu của SHA-256).
   - Chữ ký `sig` của envelope ký lên chuỗi UTF-8 nối bằng ký tự `|`: `v|id|from|to|ts|nonce|box` (trong đó `v` và `ts` là số thập phân không có khoảng trắng).

---

## 2026-11-29 — Phase 1: Kiểm thử relay/broker thực tế (`mrhost.exe diag --signal`)

Kết quả đo trực tiếp publish + echo (ephemeral event kind `25050` cho Nostr, QoS 1 cho MQTT-WSS):

| Loại | URL | Ghi | Nhận echo | RTT (ms) | Trạng thái & Lý do |
|---|---|---|---|---|---|
| Nostr | `wss://relay.damus.io` | NO | NO | - | **Loại bỏ**: HTTP 503 khi WebSocket handshake |
| Nostr | `wss://relay.nostr.band` | NO | NO | - | **Loại bỏ**: Timeout kết nối (12s) |
| Nostr | `wss://nos.lol` | OK | OK | 167 | **Giữ mặc định** |
| Nostr | `wss://relay.primal.net` | OK | OK | 341 | **Giữ mặc định** |
| Nostr | `wss://nostr.mom` | OK | OK | 165 | **Thêm thay thế** (nhanh, hỗ trợ kind 25050) |
| Nostr | `wss://relay.snort.social` | OK | OK | 185 | **Thêm thay thế** (nhanh, hỗ trợ kind 25050) |
| MQTT | `wss://broker.emqx.io:8084/mqtt` | OK | OK | 210 | **Giữ mặc định** |
| MQTT | `wss://broker.hivemq.com:8884/mqtt` | OK | OK | 203 | **Giữ mặc định** |
| MQTT | `wss://test.mosquitto.org:8081` | OK | OK | 189 | **Giữ mặc định** |

**Quyết định:** Danh sách mặc định ở cả Go (`host/internal/signal/defaults.go`) và TS (`web/src/signal/defaults.ts`) cập nhật còn 4 Nostr relays đạt (`nos.lol`, `nostr.mom`, `relay.snort.social`, `relay.primal.net`) + 3 MQTT brokers đạt (`broker.emqx.io`, `broker.hivemq.com`, `test.mosquitto.org`).

---

## 2026-11-29 — Phase 2: Gỡ OpenH264 DLL khỏi Git & Cấu hình TURN đa nhà cung cấp

1. **Gỡ `openh264-2.7.0-win64.dll` khỏi Git (`git rm --cached`)**:
   - **Lý do bản quyền:** Giấy phép bằng sáng chế H.264 miễn phí của Cisco (`http://www.openh264.org/BINARY_LICENSE.txt`) **chỉ áp dụng khi binary được tải trực tiếp từ máy chủ của Cisco** (`ciscobinary.openh264.org`), không áp dụng nếu phân phối lại trong repo Git.
   - Đã thêm `host/third_party/openh264/*.dll` vào `.gitignore`, giữ lại file `.signed.sha256.txt` và `VERSION.txt`.
   - `tools/build.ps1` (qua `tools/fetch-openh264.go`) tự động tải từ Cisco, giải nén bzip2 bằng Go stdlib và kiểm tra khớp SHA-256 `0ef5e7f3b38753b15c13afa0418d4d7805fa228e6adfd3e425bbf758cff1c288` trước khi build; sai hash sẽ dừng build ngay lập tức.
2. **TURN đa nhà cung cấp (chính: Metered.ca)**:
   - Xác minh tài liệu chính thức `metered.ca/docs` (TURN Server REST API): `GET https://<appName>.metered.live/api/v1/turn/credentials?apiKey=<apiKey>` (tuỳ chọn `&region=<region>`), trả về mảng JSON `iceServers` (hỗ trợ cả `urls` dạng string lẫn `[]string`).
   - Thiết kế interface `turn.Provider` gồm `metered` (cache theo 80% TTL), `static` (dự phòng), và `cloudflare` (khung sẵn, chưa bật).
   - Bảo vệ hạn mức 500 MB/tháng: ghi đếm byte qua relay vào `%ProgramData%\MiniRemote\usage.json`, cảnh báo ở 80% (`warnAtPercent`), tuỳ chọn chặn khi vượt (`blockWhenExceeded`), và chuẩn bị cờ/hook `Session.IsRelay()` cho Phase 3/9 áp preset "Tiết kiệm".
3. **Lưu Identity lâu dài (Phase 2)**:
   - Host lưu tại `%ProgramData%\MiniRemote\` (`identity.json`, `trusted.json`, `config.json`, `usage.json`) dưới dạng JSON thường (Phase 6 sẽ bọc DPAPI).
   - Controller lưu trong IndexedDB (`miniremote-v1`, object stores `identity` và `hosts`).

---

## 2026-11-29 — Định hướng dự án & Phase 2.1 + Phase 3

### Nguyên tắc cốt lõi (áp dụng cho toàn bộ dự án)
1. **"Bật là chạy"**: Người dùng không phải cấu hình gì trên máy tính, modem hay router (không yêu cầu bật IPv6, mở port, đổi DNS hay chỉnh modem). Mọi tối ưu mạng đều tự động; nếu không khả dụng thì bỏ qua im lặng. `diag` chỉ dùng để chẩn đoán.
2. **Không dùng máy chủ trung gian (TURN) nếu chưa được phép**: Mặc định chỉ kết nối trực tiếp (P2P). Host không cấp TURN credential và không bật TURN trong Pion trừ khi Controller gửi `caps.allowRelay: true` sau khi người dùng đồng ý (hoặc chọn "Luôn cho phép" trong Cài đặt).

### Quyết định kỹ thuật Phase 2.1 & Phase 3
1. **UPnP / NAT-PMP tự động (`host/internal/netmap/`)**: Tối ưu tự động tuỳ chọn, hoàn toàn đúng `PLAN.md §1` (chỉ cấm *bắt buộc* UPnP). Host dùng 1 cổng UDP cố định (chọn ngẫu nhiên một lần trong `40000..60000` qua Pion `ICEUDPMux`), thử map qua UPnP-IGDv2 → UPnP-IGDv1 → NAT-PMP, gia hạn mỗi 20 phút, gỡ khi thoát; chỉ công bố candidate `srflx` (`SetNAT1To1IPs`) nếu IP ngoài là IPv4 public thật (loại RFC1918 và CGNAT `100.64/10`).
2. **Capture màn hình bằng C/cgo (`host/internal/capture/`)**: Dùng DXGI Desktop Duplication (MinGW `d3d11.h` / `dxgi1_2.h`) copy sang staging texture đọc theo `RowPitch`, xử lý `DXGI_ERROR_ACCESS_LOST`, tự fallback sang GDI BitBlt khi DXGI không dùng được, vẽ con trỏ chuột bằng `GetCursorInfo` + `DrawIconEx`, bật `PER_MONITOR_AWARE_V2`.
3. **Chuyển màu BGRA → I420 + Scale bằng C (`-O2`) & Buffer Pool**: Benchmark 1080p đạt **~3.4 ms/frame** (mục tiêu < 8 ms/frame).
4. **OpenH264 Encoder (`host/internal/encode/`)**: `SCREEN_CONTENT_REAL_TIME`, `RC_BITRATE_MODE`, 1 spatial/temporal layer, Constrained Baseline (`PRO_BASELINE`, CAVLC), không B-frame, single slice, `bEnableFrameSkip=true`, Annex-B kèm SPS/PPS ở mọi IDR. P2P mặc định 1080p30 ~2.5 Mbps; khi qua trung gian tự áp preset "Tiết kiệm" 720p20 ~600 kbps. Màn hình đứng yên không encode/gửi (bitrate gần 0).
5. **Đo độ trễ thật không cần đồng bộ đồng hồ**: Controller gửi `{"t":"lmark","ts":uint32}` mỗi 500ms; Host vẽ mã khối đen/trắng 40-bit (ô 8×8 px, sync `1010` + 32-bit `ts` + 4-bit checksum) trực tiếp lên mặt phẳng Y của I420 tại góc `(8, 8)` (đảm bảo toạ độ cố định kể cả khi scale xuống 720p); Controller đọc bằng canvas và tính `now - ts`.
