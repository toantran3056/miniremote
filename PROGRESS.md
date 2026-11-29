# PROGRESS.md — Tiến độ dự án MiniRemote

## Trạng thái hiện tại
- **Phase hiện tại:** Phase 2.1 (Ưu tiên P2P / UPnP / Hỏi trước khi dùng TURN) + Phase 3 (Stream màn hình) — **CHỜ NGƯỜI DÙNG TEST THỦ CÔNG & XÁC NHẬN**
- **Phase tiếp theo:** Phase 4 — Điều khiển chuột, bàn phím, cảm ứng (chưa bắt đầu)

---

## Phiên bản công cụ môi trường
| Công cụ | Phiên bản |
|---|---|
| Git | `2.55.0.windows.5` |
| Go | `go1.27.4 windows/amd64` |
| Node.js / npm | `v22.13.1` / `10.9.2` |
| MinGW-w64 (GCC) | `16.2.0` (`x86_64-ucrt-posix-seh`, WinLibs r3) |
| Inno Setup | `6.7.3` |

---

## Chi tiết theo từng Phase

### Phase 0, 1, 2 — [ĐÃ HOÀN THÀNH]
- Phase 0: Môi trường, khung dự án, OpenH264 v2.7.0 cgo.
- Phase 1: Signaling Nostr + MQTT không server, test vector chéo Go ↔ TS, `debug-signal.html`, GitHub Pages CI (đã test Wi-Fi ↔ 4G đạt).
- Phase 2: Identity bền vững (`%ProgramData%\MiniRemote` + IndexedDB), WebRTC Pion v4, TURN Metered.ca + bộ đếm hạn mức 500 MB/tháng, `debug-rtc.html`, `diag --rtc`, gỡ OpenH264 DLL khỏi Git.

### Phase 2.1 (Phần A): Ưu tiên kết nối trực tiếp — [HOÀN THÀNH CODE & TEST TỰ ĐỘNG] (2026-11-29)
- **A1 (Hỏi trước khi dùng trung gian):** Mặc định Host chỉ gửi STUN và không bật TURN trừ khi nhận `caps.allowRelay: true`. Controller đặt timeout 8 giây cho kết nối trực tiếp; nếu không nối thẳng được sẽ hiện hộp thoại xin phép dùng Metered.ca (kèm dung lượng đã dùng tháng này), hỗ trợ Cài đặt "Máy chủ trung gian" (`Hỏi mỗi lần` / `Luôn cho phép` / `Không bao giờ`) và nhãn cam **"Đang qua trung gian"**.
- **A2 (UPnP / NAT-PMP tự động):** `host/internal/netmap/` + cổng UDP cố định `40000..60000` (`config.json` → `network.icePort`) + Pion `ICEUDPMux` + `SetNAT1To1IPs(..., ICECandidateTypeSrflx)` khi IP ngoài là IPv4 public thật; tự gia hạn lease và gỡ mapping khi thoát; bổ sung mục UPnP vào `diag --rtc`.
- **A3 (IPv6):** Kiểm tra IPv6 global; nếu không có thì in `"Host không có IPv6 global, bỏ qua"`.
- **A4 (Chẩn đoán ICE):** `debug-rtc.html` hiển thị bảng đầy đủ tất cả local/remote candidates và candidate pairs (hiện `"ẩn bởi trình duyệt"` khi bị che IP), xuất toàn bộ vào **Copy log**; Host `--verbose` in candidate & kết quả cặp.
- **A5 (Sửa lỗi nhỏ):** Hàng đợi publish khi chưa có transport signaling kết nối (timeout 10s), sửa dính chữ dòng thời gian thiết lập, thêm ghi chú dữ liệu ghép nối lưu riêng từng trình duyệt.

### Phase 3 (Phần B): Stream màn hình — [HOÀN THÀNH CODE & TEST TỰ ĐỘNG] (2026-11-29)
- **B1 (`host/internal/capture/`):** Capture màn hình chính bằng C/cgo (DXGI Desktop Duplication copy staging texture đọc theo `RowPitch`, xử lý `DXGI_ERROR_ACCESS_LOST`, fallback GDI BitBlt), vẽ con trỏ chuột (`GetCursorInfo` + `DrawIconEx`), `PER_MONITOR_AWARE_V2`, `runtime.LockOSThread()`.
- **B2 (`host/internal/encode/colorconv*`):** BGRA → I420 + scale chẵn viết bằng C (`-O2`) kèm `I420Pool` (không cấp phát mỗi frame). **Benchmark 1080p: ~3.4 ms/frame** (< 8 ms mục tiêu).
- **B3 (`host/internal/encode/openh264*`):** `Encoder` interface + OpenH264 (`SCREEN_CONTENT_REAL_TIME`, `RC_BITRATE_MODE`, Constrained Baseline CAVLC, không B-frame, single slice, Annex-B kèm SPS/PPS mỗi IDR, giới hạn PLI/FIR tối đa 1 lần / 2 giây). P2P 1080p30 ~2.5 Mbps; tự chuyển preset "Tiết kiệm" 720p20 ~600 kbps khi qua trung gian; màn hình đứng yên không encode/gửi. **Benchmark convert+encode 1080p: ~17 ms/frame**.
- **B4 (`host/internal/peer/streamer.go`):** Đăng ký H.264 `level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f`, `TrackLocalStaticSample`, đọc RTCP PLI/FIR. Controller thêm transceiver `video recvonly`, `<video muted autoplay playsinline>`, đặt `jitterBufferTarget = 0`.
- **B5 & B6 (`web/viewer.html`, `web/src/ui/viewer.tsx`):** Trang xem toàn màn hình giữ tỉ lệ, pinch-zoom & pan cục bộ trên điện thoại, overlay chỉ số (FPS, bitrate, độ phân giải, RTT, dropped, decode time, Trực tiếp/Trung gian), nút **Đo độ trễ** bằng mã khối 40-bit đen/trắng (không cần đồng bộ đồng hồ).

**Kết quả kiểm tra tự động:**
- `go test -v ./...`: **PASS** toàn bộ 6 package (`config`, `encode`, `netmap`, `peer`, `signal`, `turn`).
- `BenchmarkColorConv1080p`: **~3.4 ms/frame** (< 8 ms).
- `BenchmarkConvertAndEncode1080p`: **~17 ms/frame**.
- `npm.cmd test` (Vitest): **PASS** (5/5 tests).
- `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist/{index,viewer,debug-rtc,debug-signal}.html`).
