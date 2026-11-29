# PROGRESS.md — Tiến độ dự án MiniRemote

## Trạng thái hiện tại
- **Phase hiện tại:** Phase 1 — Signaling không server (**CHỜ NGƯỜI DÙNG TEST THỦ CÔNG & XÁC NHẬN**)
- **Phase tiếp theo:** Phase 2 — Kết nối WebRTC P2P + TURN (chưa bắt đầu)

---

## Phiên bản công cụ môi trường
| Công cụ | Phiên bản | Đường dẫn / Ghi chú |
|---|---|---|
| Git | `2.55.0.windows.5` | `C:\Program Files\Git\cmd\git.exe` |
| Go | `go1.27.4 windows/amd64` | `C:\Program Files\Go\bin\go.exe` |
| Node.js / npm | `v22.13.1` / `10.9.2` | Dùng `npm.cmd` trong script PowerShell |
| MinGW-w64 (GCC) | `16.2.0` (`x86_64-ucrt-posix-seh`, WinLibs r3) | Dùng cho cgo |
| Inno Setup | `6.7.3` | `ISCC.exe` |

## Thư viện bên thứ ba
- **Cisco OpenH264 `v2.7.0`**: `openh264-2.7.0-win64.dll` (SHA-256: `0ef5e7f3b38753b15c13afa0418d4d7805fa228e6adfd3e425bbf758cff1c288`)
- **Go**: `golang.org/x/crypto v0.59.0`, `github.com/nbd-wtf/go-nostr v0.52.3`, `github.com/eclipse/paho.mqtt.golang v1.5.2`, `github.com/mdp/qrterminal/v3 v3.2.1`
- **Web**: `tweetnacl ^1.0.3`, `nostr-tools ^2.26.1`, `mqtt ^5.16.1`, `qr-scanner ^1.4.2`, `vitest ^5.1.2`

---

## Chi tiết theo từng Phase

### Phase 0: Môi trường và khung dự án — [ĐÃ XÁC NHẬN] (2026-11-29)
- Cài toolchain, dựng khung thư mục, tải và xác minh OpenH264 v2.7.0 + test cgo, tạo `protocol/PROTOCOL.md`, `tools/build.ps1`, `tools/dev.ps1`.

### Phase 1: Signaling không server — [HOÀN THÀNH CODE & TEST TỰ ĐỘNG, CHỜ TEST THỦ CÔNG] (2026-11-29)
**Đã hoàn thành:**
1. **Crypto, Identity & Test Vector chéo Go ↔ TS:**
   - Go: `host/internal/identity/identity.go`, `host/internal/signal/envelope.go`, `host/internal/signal/envelope_test.go`.
   - TS: `web/src/crypto/{encoding,sha256,identity}.ts`, `web/src/signal/envelope.ts`, `web/src/signal/envelope.test.ts`.
   - Test vector cố định: `protocol/testvectors/envelope_v1.json`.
   - Cả Go (`go test ./...`) và TS (`npm test` / Vitest) đều pass khớp từng byte cho public key, Host ID, topic, ciphertext, chữ ký Ed25519; từ chối đúng các trường hợp sai chữ ký, quá hạn (`±120s`), replay, và thiết bị chưa ghép nối.
2. **Transport Nostr + MQTT + Multiplexer (Go & TS):**
   - Go: `host/internal/signal/{defaults,nostr,mqtt,mux,diag}.go`.
   - TS: `web/src/signal/{defaults,nostr,mqtt,mux}.ts`.
   - Kết nối song song nhiều relay/broker, tự reconnect backoff 1s → 30s, fan-out publish, dedupe theo `envelope.id`, không gửi lại liên tục khi lỗi, `presence` tối đa 1 lần / 30 giây.
3. **Kiểm relay thực tế (`mrhost.exe diag --signal`):**
   - Đã chạy đo publish + echo trực tiếp. Loại `wss://relay.damus.io` (HTTP 503) và `wss://relay.nostr.band` (timeout), thay bằng `wss://nostr.mom` và `wss://relay.snort.social` (ghi đầy đủ trong `DECISIONS.md`).
   - Kết quả mới nhất với danh sách mặc định: **7/7 endpoints PASS** (4 Nostr: `nos.lol` 193ms, `nostr.mom` 193ms, `relay.snort.social` 193ms, `relay.primal.net` 314ms; 3 MQTT: `broker.emqx.io` 222ms, `broker.hivemq.com` 216ms, `test.mosquitto.org` 188ms).
4. **CLI hai chiều & Trang web debug:**
   - `mrhost.exe run-console --signal-only`: sinh phiên tạm, in mã kết nối `mr1:...` kèm QR ngay trong terminal, nhận `pair` (allowlist) và trả lời `pong` kèm thông tin transport nhận; hỗ trợ `--disable-relay`, `--no-nostr`, `--no-mqtt`, `--verbose`.
   - `web/debug-signal.html` (`web/src/ui/debug-signal.tsx`): dán mã hoặc quét QR bằng camera, ghép nối tự động, gửi Ping / Auto Ping, hiển thị RTT chi tiết theo từng transport, bảng trạng thái từng relay/broker kèm nút bật/tắt để test lỗi.
5. **Deploy sớm lên GitHub Pages:**
   - Cấu hình Vite multi-page (`base: './'`), xuất cả `index.html` và `debug-signal.html` vào `web/dist/`.
   - Thêm workflow `.github/workflows/pages.yml` tự động test + build + deploy lên GitHub Pages.

**Kết quả kiểm tra tự động:**
- `go test -v ./...`: **PASS** (`TestOpenH264Version`, `TestEnvelopeCrossVectors`).
- `npm.cmd test` (Vitest): **PASS** (5/5 tests).
- `tools/build.ps1`: **PASS** không warning (`bin/mrhost.exe` + `web/dist/debug-signal.html`).
- `.\bin\mrhost.exe diag --signal`: **PASS** (7/7 endpoints).

**Bước test thủ công cần người dùng làm trước khi sang Phase 2:**
1. Tạo repo GitHub public, đẩy code lên và bật GitHub Pages (Actions) để có URL `https://<user>.github.io/<repo>/debug-signal.html`.
2. Trên máy Windows (wifi nhà), chạy `.\bin\mrhost.exe run-console --signal-only`.
3. Trên điện thoại **tắt Wi-Fi, bật 4G**, mở trang `debug-signal.html`, bấm **Quét QR** (hoặc dán mã `mr1:...`) → xác nhận ghép nối thành công, bấm **Gửi Ping** và xác nhận RTT < 2 giây.
4. Test chịu lỗi:
   - Tắt toàn bộ Nostr (`.\bin\mrhost.exe run-console --signal-only --no-nostr`) → Ping-pong vẫn chạy qua MQTT.
   - Tắt toàn bộ MQTT (`.\bin\mrhost.exe run-console --signal-only --no-mqtt`) → Ping-pong vẫn chạy qua Nostr.
   - Hoặc bỏ tích từng relay/broker trên `debug-signal.html` rồi kết nối lại → vẫn chạy bình thường.
