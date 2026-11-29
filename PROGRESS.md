# PROGRESS.md — Tiến độ dự án MiniRemote

## Trạng thái hiện tại
- **Phase hiện tại:** Phase 2 — Kết nối WebRTC P2P + TURN (**CHỜ NGƯỜI DÙNG TEST THỦ CÔNG & XÁC NHẬN**)
- **Phase tiếp theo:** Phase 3 — Stream màn hình (chưa bắt đầu)

---

## Phiên bản công cụ môi trường
| Công cụ | Phiên bản | Đường dẫn / Ghi chú |
|---|---|---|
| Git | `2.55.0.windows.5` | `C:\Program Files\Git\cmd\git.exe` |
| Go | `go1.27.4 windows/amd64` | `C:\Program Files\Go\bin\go.exe` |
| Node.js / npm | `v22.13.1` / `10.9.2` | Dùng `npm.cmd` trong script PowerShell |
| MinGW-w64 (GCC) | `16.2.0` (`x86_64-ucrt-posix-seh`, WinLibs r3) | Dùng cho cgo |
| Inno Setup | `6.7.3` | `ISCC.exe` |

## Thư viện chính
- **Cisco OpenH264 `v2.7.0`**: tải tự động từ Cisco bởi `tools/build.ps1` + xác minh SHA-256 (`0ef5e7f3b38753b15c13afa0418d4d7805fa228e6adfd3e425bbf758cff1c288`), không commit DLL vào Git.
- **Go**: `github.com/pion/webrtc/v4 v4.2.29`, `github.com/pion/ice/v4 v4.4.9`, `github.com/pion/stun/v3 v3.1.7`, `github.com/pion/turn/v4 v4.1.4`, `golang.org/x/crypto v0.59.0`, `github.com/nbd-wtf/go-nostr v0.52.3`, `github.com/eclipse/paho.mqtt.golang v1.5.2`.
- **Web**: `preact ^11.2.0`, `tweetnacl ^1.0.3`, `nostr-tools ^2.26.1`, `mqtt ^5.16.1`, `qr-scanner ^1.4.2`, `vitest ^5.1.2`.

---

## Chi tiết theo từng Phase

### Phase 0: Môi trường và khung dự án — [ĐÃ XÁC NHẬN] (2026-11-29)
- Cài toolchain, dựng khung dự án, test cgo OpenH264 v2.7.0, viết `PROTOCOL.md`, `tools/build.ps1`.

### Phase 1: Signaling không server — [ĐÃ XÁC NHẬN] (2026-11-29)
- Crypto & test vector chéo Go ↔ TS, transport Nostr + MQTT + Multiplexer, `mrhost.exe diag --signal` (7/7 endpoints), `debug-signal.html`, GitHub Pages CI. Người dùng đã test thủ công Wi-Fi ↔ 4G, chỉ-MQTT, chỉ-Nostr đều đạt.

### Phase 2: Kết nối WebRTC P2P + TURN — [HOÀN THÀNH CODE & TEST TỰ ĐỘNG, CHỜ TEST THỦ CÔNG] (2026-11-29)
**Đã hoàn thành:**
1. **Lưu Identity lâu dài:**
   - Host (`host/internal/config/`): lưu `identity.json`, `trusted.json`, `config.json`, `usage.json` tại `%ProgramData%\MiniRemote\` (chạy lại `mrhost.exe run-console` không cần ghép nối lại).
   - Controller (`web/src/crypto/store.ts`): lưu khoá thiết bị và danh sách Host đã ghép nối trong IndexedDB (`miniremote-v1`).
2. **WebRTC (Pion v4 + Browser WebRTC):**
   - Luồng `hello → welcome (iceServers + turnUsage) → offer → answer → trickle ice` hoàn toàn qua envelope mã hoá Phase 1.
   - Controller tạo DataChannel `ctl` (reliable, ordered) và `mouse` (`ordered:false, maxRetransmits:0`).
   - Xác thực DTLS fingerprint của chứng chỉ thực tế khớp với `a=fingerprint:sha-256` trong SDP đã ký.
   - Pion `SettingEngine`: bật `MulticastDNSModeQueryAndGather`, `UDP4 + UDP6`, lọc card mạng ảo cấu hình được (`vEthernet`, `Hyper-V`, `WSL`, `VirtualBox`, `VMware`, `TAP`, `WireGuard`, `ZeroTier`, `Tailscale`, `VPN`, `Loopback`).
3. **TURN đa nhà cung cấp & Tiết kiệm dữ liệu TURN:**
   - `host/internal/turn/provider.go`: `metered` (đọc đúng docs Metered REST API `/api/v1/turn/credentials?apiKey=...`, cache 80% TTL), `static` (dự phòng), `cloudflare` (khung sẵn). Gộp nhiều provider theo thứ tự ưu tiên, lỗi bỏ qua không làm gãy kết nối, không log key.
   - `config.example.json` tại thư mục gốc làm mẫu để người dùng tự điền vào `%ProgramData%\MiniRemote\config.json`.
   - `host/internal/config/usage.go`: đếm tổng byte gửi/nhận qua relay theo tháng vào `usage.json`, cảnh báo theo `monthlyBudgetMB` (500 MB) và `warnAtPercent` (80%), tuỳ chọn `blockWhenExceeded`, hook `Session.IsRelay()` sẵn sàng cho Phase 3/9.
4. **Trang `web/debug-rtc.html` (`web/src/ui/debug-rtc.tsx`) & Tự phục hồi:**
   - Hiển thị trạng thái signaling / ICE / DTLS / DataChannel, Candidate Pair đang dùng (loại, IPv4/IPv6, UDP/TCP/TLS, IP:port 2 đầu), RTT, thời gian thiết lập từng giai đoạn (ms), dung lượng TURN tháng này.
   - Công tắc **Buộc TURN**, nút **Đo tốc độ datachannel** (20 MB mỗi chiều dùng backpressure, hỏi xác nhận nếu đang qua relay), nút **Copy toàn bộ log**.
   - Tự ICE restart sau 3 giây `disconnected`, tạo lại phiên mới khi `failed`, tự kiểm tra & nối lại khi quay lại foreground (`visibilitychange`).
5. **Lệnh `mrhost.exe diag --rtc`:**
   - Đo STUN IPv4/IPv6 từ 2 STUN server và ước lượng loại NAT (Endpoint-Independent vs Symmetric).
   - Thực hiện TURN Allocate thật trên UDP / TCP / TLS cho từng provider đã bật, in RTT và relay addr (không in key).
   - In dung lượng TURN đã dùng trong tháng.
6. **Gỡ OpenH264 DLL khỏi Git:**
   - `git rm --cached host/third_party/openh264/openh264-2.7.0-win64.dll`, thêm vào `.gitignore`, cập nhật `tools/build.ps1` + `tools/fetch-openh264.go` tự tải từ Cisco và kiểm tra SHA-256.

**Kết quả kiểm tra tự động:**
- `go test -v ./...`: **PASS** toàn bộ 5 package (`config`, `encode`, `peer` gồm tích hợp 2 Pion peer + ping + DTLS verify + ICE restart, `signal`, `turn`).
- `npm.cmd test` (Vitest): **PASS** (5/5 tests).
- `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist/debug-rtc.html`, `debug-signal.html`, `index.html`).
- `.\bin\mrhost.exe diag --rtc`: **PASS** (STUN IPv4 Google 33ms / Cloudflare 28ms, Endpoint-Independent Cone NAT, usage 0.00/500 MB).

**Bước test thủ công cần người dùng làm:**
- Copy `config.example.json` → `C:\ProgramData\MiniRemote\config.json`, điền thông tin Metered.ca, chạy `.\bin\mrhost.exe diag --rtc`.
- Push code để GitHub Actions deploy `debug-rtc.html`, chạy `.\bin\mrhost.exe run-console`, và điền ma trận test 5 kịch bản (LAN, Wi-Fi ↔ 4G, Buộc TURN, rút mạng 15s, tắt màn hình điện thoại 1 phút).
