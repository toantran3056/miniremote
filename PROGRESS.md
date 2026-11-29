# PROGRESS.md — Tiến độ dự án MiniRemote

## Trạng thái hiện tại
- **Phase hiện tại:** **Phase 4.1 — Sửa P2P khác subnet (mDNS QueryOnly), DXGI hybrid 2 GPU & tóm tắt NAT trong `diag`** — **CHỜ NGƯỜI DÙNG TEST THỦ CÔNG & XÁC NHẬN**
- **Phase tiếp theo:** Phase 5 — Web app Controller hoàn chỉnh (PWA) (chưa bắt đầu)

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

## Kết quả Phase 3.1 (ĐÃ XÁC NHẬN)
- Cùng Wi-Fi, YouTube 1080p trên iPhone Safari: **23 fps**, bitrate **2830 kbps**, RTT **7 ms**, decode **6 ms**, dropped **0**, Host `cap 4.2 · conv 4.5 · enc 7.8 ms · OpenH264 (SW)`, độ trễ khứ hồi **TB 137 ms (min 100, max 178)**.

---

## Phần A: Chẩn đoán dứt điểm đường 5G & Sửa lỗi nhỏ (2026-11-29)
- **Kết luận A5 — Trường hợp (2) (Chiều vào bị chặn / 2 lớp NAT):**
  - `mrhost.exe diag --rtc` đã chạy kiểm thử RFC 5780 (`CHANGE-REQUEST`) qua `stun.freeswitch.org:3478` trên đúng cổng UDP `51250` đã mở UPnP:
    `Inbound: Chiều vào: BỊ CHẶN (Address-and-Port-Dependent Filtering; có thể có 2 lớp NAT)`.
  - Giữ nguyên cơ chế ưu tiên P2P + hộp thoại xin phép dùng Metered.ca sau 8 giây, không yêu cầu chỉnh modem/router.
- **Bổ sung & Sửa lỗi:**
  - `host/internal/netmap/udp_trace.go`: log mọi STUN Binding Request đến cổng ICE khi chạy `--verbose`.
  - `web/src/ui/relay-modal.tsx`: thêm nút **Copy log chẩn đoán** ngay trong hộp thoại trung gian.
  - `web/src/ui/viewer.tsx`: sửa overlay hiện `"Đang kết nối..."` khi `ctl` chưa mở.
  - `web/src/rtc/session.ts` & `host/internal/peer/streamer.go`: áp lại `receiver.jitterBufferTarget = 0` khi track `unmute`, sau 1s và sau mỗi lần ICE restart; kẹp `Duration` sample trong `[5ms, 100ms]` tránh jitter giả.

---

## Phần B: Phase 4 — Điều khiển chuột, bàn phím, cảm ứng (2026-11-29)
- **Host Input (`host/internal/input/`):**
  - `keymap.go`: bảng map đầy đủ `KeyboardEvent.code` → Windows Set-1 scancode + `KEYEVENTF_EXTENDEDKEY` + media VK.
  - `sendinput_windows.go`: chuột tuyệt đối `MOUSEEVENTF_ABSOLUTE|MOUSEEVENTF_VIRTUALDESK` quy đổi chính xác từ màn hình chính sang virtual desktop (đúng ở scale 125%/150% và khi stream hạ 900p/720p), 5 nút chuột, cuộn dọc/ngang mịn có tích luỹ phần dư, `KEYEVENTF_UNICODE` hỗ trợ tiếng Việt + cặp surrogate emoji, tổ hợp phím `combo`, tự `ReleaseAll()` khi ngắt kết nối/đóng DataChannel/mất focus, rate limiter chống flood.
  - Nút `Ctrl+Alt+Del` (`{t:"sas"}`) hiện thông báo `"Ctrl+Alt+Del cần chế độ Windows Service (Phase 8)."`.
- **Controller Input (`web/src/input/` & `web/src/ui/viewer.tsx`):**
  - `coords.ts`: quy đổi toạ độ chuột/chạm sang `0..65535` tính đúng letterbox và zoom/pan cục bộ.
  - Desktop: pointer events gộp theo `requestAnimationFrame` qua kênh binary `mouse`; bắt phím + `preventDefault` + `navigator.keyboard.lock()` khi toàn màn hình (Chromium); gửi `release` khi mất focus.
  - Cảm ứng (`touch.ts`): 2 chế độ **Pad** (trackpad mặc định điện thoại: di tương đối có gia tốc + con trỏ ảo tức thì, chạm=click trái, double-tap=double-click, 2 ngón chạm=click phải, 2 ngón kéo=cuộn, giữ rồi kéo=kéo-thả) và **Chạm** (mặc định tablet: chạm đâu click đó, giữ=click phải), cộng chế độ **Zoom** riêng để tránh xung đột cử chỉ.
  - Bàn phím ảo (`ime.ts`): `<textarea>` ẩn có ký tự sentinel hỗ trợ gõ tiếng Việt Telex/VNI trên iOS & Android, kèm thanh phím đặc biệt cuộn ngang (phím dính `Ctrl`/`Alt`/`Shift`/`Win`, `Esc`, `Tab`, `Del`, `Home`, `End`, mũi tên, `F1–F12`, `Ctrl+C/V/Z`, `Alt+F4`, `Win+R/D`, `Ctrl+Alt+Del`).
  - Toolbar gọn 1 hàng không rớt dòng trên điện thoại, thu gọn thành 1 nút nổi (`☰`) kéo di chuyển được.

**Kết quả kiểm tra tự động:**
- `go test -v ./...`: **PASS** cả 7 package (`config`, `encode`, `input`, `netmap`, `peer`, `signal`, `turn`).
- `npm.cmd test` (Vitest): **PASS** (11/11 tests: `input.test.ts` + `envelope.test.ts`).
- `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist/{index,viewer,debug-rtc,debug-signal}.html`).

---

## Phase 4.1 — P2P khác subnet (mDNS QueryOnly), DXGI Hybrid 2 GPU & `diag` tóm tắt NAT (2026-11-29)
- **P2P giữa mạng con (Deco `192.168.68.x`) ↔ mạng mẹ (Modem `192.168.1.x`):**
  - Chuyển Pion ICE sang `ice.MulticastDNSModeQueryOnly` trong `host/internal/peer/session.go`: Host vẫn phân giải `.local` của trình duyệt nhưng quảng bá host candidate bằng IPv4 LAN thật (`192.168.1.x`), cho phép Controller sau router con nối thẳng qua `prflx` mà không cần TURN. Log đầy đủ candidate gửi đi khi chạy `--verbose`.
- **Sửa DXGI Desktop Duplication trên laptop hybrid 2 GPU (`host/internal/capture/`):**
  - Gắn input desktop (`OpenInputDesktop` + `SetThreadDesktop`), duyệt `IDXGIFactory1::EnumAdapters1` chọn đúng adapter lái màn hình chính (`Intel(R) UHD Graphics`), tạo D3D11 device với `D3D_DRIVER_TYPE_UNKNOWN` + `D3D11_CREATE_DEVICE_BGRA_SUPPORT`, thử `IDXGIOutput5::DuplicateOutput1` rồi fallback `IDXGIOutput1::DuplicateOutput`, log mã `HRESULT` chi tiết nếu lỗi và giữ fallback GDI.
  - Kiểm tra `LastPresentTime == 0 && AccumulatedFrames == 0` để màn hình tĩnh trả `NoChange` (bitrate ≈ 0).
  - Hiển thị backend capture (`dxgi`/`gdi`) ngay trên dòng `Host:` của overlay (`web/src/ui/viewer.tsx`).
- **Tóm tắt NAT trong `mrhost.exe diag --rtc`:**
  - In thêm `Host LAN IPv4`, `Default Gateway` và dòng `Kết luận:` 1 dòng ngắn gọn phân biệt 1 lớp NAT (4G/5G nối thẳng) vs 2 lớp NAT (4G/5G cần trung gian + mẹo nối Host vào modem nhà mạng).
- **Tài liệu:** Ghi kết quả thí nghiệm mạng vào `DECISIONS.md` và thêm mục 1 câu **Mẹo mạng** vào `README.md`.

**Kết quả kiểm tra tự động Phase 4.1:**
- `go test -v ./...`: **PASS** cả 8 package (`capture`, `config`, `encode`, `input`, `netmap`, `peer`, `signal`, `turn`), xác nhận live `Capture backend=dxgi adapter="Intel(R) UHD Graphics" size=1920x1080`.
- `npm.cmd test` (Vitest): **PASS** (11/11 tests).
- `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist`).
