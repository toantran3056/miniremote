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
