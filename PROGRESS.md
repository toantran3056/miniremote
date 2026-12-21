# PROGRESS.md — Tiến độ dự án MiniRemote

## Trạng thái hiện tại
- **Phase hiện tại:** **Việc 0 (Độ nhạy Trackpad đều 2 chiều) + Phase 7 — Clipboard & Truyền file** — **CHỜ NGƯỜI DÙNG TEST THỦ CÔNG & XÁC NHẬN**
- **Phase tiếp theo:** Phase 8 — Windows Service & Secure Desktop (chưa bắt đầu)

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

---

## Phase 5 — Ứng dụng Controller hoàn chỉnh (PWA) (2026-11-29)
- **Kết quả Phase 4.1 (ĐÃ XÁC NHẬN):** Mọi tổ hợp (Host Wi-Fi Deco/modem × iPhone Wi-Fi modem/Deco/5G) đều nối **Trực tiếp (P2P)**; YouTube 1080p đạt **25 fps**, 2285 kbps, RTT 9 ms, decode 5.7 ms, dropped 0, jitter buffer 24.4 ms, Host `cap 3.6 ms (dxgi) · enc 13.1 ms · Intel Quick Sync H.264 MFT (HW)`.
- **Ứng dụng Controller SPA (`web/index.html`, `web/src/app.tsx`):**
  - 4 màn hình: **Máy tính** (Online/Offline theo presence 90s, "lần cuối thấy", nút Kết nối luôn bấm được, menu `⋯` Đổi tên / Xoá), **Thêm máy** (quét QR camera lazy-load + dán mã `mr1:...`), **Màn điều khiển** (thêm nút **Chất lượng**: Tự động / Mượt 720p60 / Nét 1080p / Tiết kiệm gửi qua `ctl`), **Cài đặt** (chính sách TURN, chế độ chuột mặc định, ngôn ngữ Tiếng Việt/English, danh sách Nostr/MQTT, mục Chẩn đoán mở `debug-signal.html` & `debug-rtc.html`, phiên bản `v0.5.0`).
- **PWA (`vite-plugin-pwa`):**
  - Manifest đầy đủ (`start_url: ./`, `scope: ./`, `display: standalone`), bộ icon PNG (`192`, `512`, `maskable-512`, `apple-touch-icon-180`) + SVG, Service Worker precache 29 entries, thông báo `"Có bản mới – Tải lại"`, safe-area iOS (`env(safe-area-inset-*)`), hướng dẫn cài đặt theo nền tảng và thông báo riêng cho iOS standalone khi danh sách trống.
- **Ổn định phiên:** Screen Wake Lock API (tự xin lại khi quay lại foreground), tự kết nối lại signaling + WebRTC khi app ra nền rồi quay lại (`"Đang kết nối lại..."`), xoay ngang/dọc tự vừa khung.
- **Host:** Thêm preset chất lượng (`auto`/`smooth`/`sharp`/`saver`) trong `host/internal/peer/streamer.go`, lệnh `mrhost.exe pair` tạo mã QR 1 lần hết hạn 10 phút qua `pair_token.json` không cần khởi động lại `run-console`, và gửi presence ngay sau 2s khởi động.

**Kết quả kiểm tra tự động Phase 5:**
- `go test -v ./...`: **PASS** cả 8 package (thêm `TestPairTokenOneTimeAndExpiry`).
- `npm.cmd test` (Vitest): **PASS** (15/15 tests: `input`, `envelope`, `controller` — lưu/đọc/đổi tên/xoá máy, presence 90s + Ed25519, parse `mr1:...`, đổi chất lượng).
- `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist` kèm `manifest.webmanifest`, `sw.js`, 5 icon; `app.js` 16.34 KB gzip).

---

## Phần A (A1–A3) + Phần B (Phase 6 — Ghép nối & Bảo mật) (2026-11-29)
- **A1 (Sửa lỗi xoay màn hình iOS):** Thay `left:50%; transform:translateX(-50%)` + `backdropFilter` bằng wrapper flex `toolbarWrap` (`zIndex: 1000`, `pointerEvents: none`) bọc toolbar (`pointerEvents: auto`, chặn nổi bọt), lắng nghe `resize`, `orientationchange` (+ delay 150ms/350ms cho iOS WebKit) và `visualViewport.resize`, kẹp nút nổi `☰` theo safe-area (`web/src/features/layout.ts`).
- **A2 (Bỏ hoàn toàn TURN/Metered):** Xoá `host/internal/turn/`, `host/internal/config/usage.go`, `web/src/ui/relay-modal.tsx`, cờ `allowRelay`/`forceRelay`, mục TURN trong `config.example.json`, `diag --rtc` và Cài đặt; chuyển `ProbeSTUN`/`ProbeInboundFiltering` sang `host/internal/netmap/stun_diag.go`. `config.json` cũ có `turn` vẫn đọc bình thường.
- **A3 (Kết nối P2P bền hơn & phát hiện nguyên nhân thất bại ngẫu nhiên):**
  - *Phát hiện:* (1) Relay công cộng đôi khi chậm hoặc rớt gói `hello`/`offer` đầu tiên khi WebSocket vừa nối; (2) trước đây `HandleOffer` không khử trùng offer gửi lại và `hello` trùng `sessionId` lại tạo phiên mới đè phiên cũ; (3) timeout 8 giây quá ngắn khi 5G cần thêm thời gian trickle ICE.
  - *Khắc phục:* Timeout mỗi lần thử **20 giây**, tự gửi lại `hello`/`offer` sau mỗi **3 giây** nếu chưa có phản hồi (Host khử trùng `hello` gửi lại `welcome` và khử trùng `offer` gửi lại `answer` đã cache), tự thử lại tối đa **2 lần** (tổng 3 lần), hiển thị tiến trình `"Đang tìm máy..."` → `"Đang thiết lập kết nối trực tiếp..."` → `"Đã kết nối"`, lỗi cuối kèm nút **Thử lại** + **Copy log chẩn đoán**; UPnP tiếp tục gia hạn tự động trước khi hết hạn (`StartRenew`).
- **B1–B3 (Allowlist, Presence tối thiểu, DPAPI + ACL):**
  - Im lặng tuyệt đối với người lạ/thiết bị thu hồi/replay/sai chữ ký + giới hạn tốc độ xử lý message lỗi (`host/internal/signal/ratelimit.go`).
  - Bảo vệ khoá Host bằng Windows DPAPI (`CryptProtectData`, machine-scope) trong `identity.dpapi` + ACL chỉ cấp `SYSTEM`, `Administrators`, user hiện tại (`host/internal/config/dpapi_windows.go`); tự chuyển đổi `identity.json` cũ và xoá bản plaintext.
- **B4–B5 (Win32 Tray Icon & Local Management UI):**
  - `host/internal/tray/tray_windows.go`: biểu tượng khay hệ thống thuần Win32 (`Shell_NotifyIconW`), tooltip trạng thái, thông báo Windows khi kết nối/ngắt, menu (Hiện mã ghép nối, Thiết bị tin cậy, Ngắt kết nối ngay, Mở thư mục log, Thoát).
  - `host/internal/localui/server.go`: HTTP chỉ nghe `127.0.0.1:<random>`, bảo vệ bằng token ngẫu nhiên + kiểm tra `Host` header (chống DNS rebinding) + `Origin`, sinh QR SVG nội bộ (không gọi mạng ngoài), đổi tên máy, thu hồi thiết bị (ngắt ngay nếu đang kết nối), xem nhật ký phiên.
- **B6–B7 (Mời thiết bị mới & Nhật ký phiên):**
  - Controller trong Cài đặt hỗ trợ **Mời thiết bị mới** (`{t:"invite"}` qua `ctl`) và **Xem/Thu hồi thiết bị đã ghép nối** (`{t:"peers_list"}` / `{t:"peer_revoke"}`); Host ghi nhật ký thiết bị nào mời thiết bị nào và lịch sử phiên vào `%ProgramData%\MiniRemote\logs\sessions.log` (không ghi clipboard/file/phím).

**Kết quả kiểm tra tự động (Phần A + Phase 6):**
- `go test -v ./...`: **PASS** cả 8 package (`capture`, `config` gồm `TestDPAPIEncryptDecryptAndLegacyMigration` & `TestLegacyConfigIgnoresTurnField`, `encode`, `input`, `localui` gồm `TestLocalUISecurityAndEndpoints`, `netmap`, `peer`, `signal` gồm `TestStrangerRevokedReplayAndRateLimit`).
- `npm.cmd test` (Vitest): **PASS** (17/17 tests, gồm `Rotation & FAB clamping (A1)`).
- `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist` PWA).

---

## Phase 6.1 — Sửa Jitter Buffer > 1s, Cache Encoder, Preset 60fps & Tinh gọn UI (2026-11-29)
- **Sửa Jitter Buffer > 1s:** Bỏ kẹp trên `100ms` ở `host/internal/peer/streamer.go` (`ComputeSampleDuration` dùng đúng wall-clock thực, thêm `TestSparseFrameRTPTimestampDuration` kiểm chứng 1 fps / 0.2 fps / 5s); thêm P-frame giữ nhịp mỗi 1 giây khi màn hình đứng yên; Controller tự hồi phục khi jitter buffer > 150 ms trong 2 giây liên tiếp (hiển thị số lần tự hồi phục trên overlay).
- **Nhất quán encoder:** Lưu kết quả benchmark (`preferred` + `reason`) vào `config.json` qua `NewBestEncoderWithCache` + `SaveEncoderChoice`; hiển thị lý do chọn encoder trên overlay.
- **Preset tốc độ cao:** `Siêu nhanh (540p60)`, `Nhanh (720p60)` (mặc định điện thoại), `Cân bằng (900p45)`, `Nét (1080p30)`, `Tự động` (chọn theo màn hình Controller), lưu riêng từng máy trong IndexedDB; giảm DXGI grab timeout xuống `8ms` cho 60 fps.
- **Chống lệch chạm khi xoay iPhone PWA:** `body.mr-viewing` (`position: fixed; inset: 0; height: 100dvh; overflow: hidden`) + `window.scrollTo(0, 0)` sau xoay + portal toolbar/`☰` trực tiếp ra `document.body`; thêm công tắc **"Hiện điểm chạm"** trong `Cài đặt › Nâng cao`.
- **Phím tắt & Mời thiết bị & Danh sách thiết bị tin cậy:** Thêm `Ctrl+Shift+Esc` (mở Task Manager) vào thanh phím đặc biệt; mã mời hiện **QR SVG + mã chữ + nút Chia sẻ (`navigator.share`) + Copy + giải thích**; sửa lỗi ngày `22/1/1970` (chuyển giây → ms bằng `formatUnixTimestamp` trên cả Controller & `localui`); tự gợi ý tên thiết bị rõ ràng (`iPhone – PWA`, `Windows – Edge`...) cho sửa khi ghép nối và đổi tên sau; hiển thị "Lần kết nối cuối".
- **Tinh gọn giao diện:** Tiêu đề `"MiniRemote"`, cột desktop tối đa `560px`, chuyển **Mời thiết bị mới** & **Thiết bị được phép** vào menu `⋯` của từng máy; Cài đặt chỉ còn Ngôn ngữ, Chế độ chuột, Chất lượng mặc định + mục **Nâng cao** thu gọn mặc định.

**Kết quả kiểm tra tự động Phase 6.1:**
- `go test -v ./...`: **PASS** cả 8 package (thêm `TestSparseFrameRTPTimestampDuration`).
- `npm.cmd test` (Vitest): **PASS** (19/19 tests, thêm test preset 60fps, `suggestDeviceName`, `formatUnixTimestamp`).
- `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist` PWA).

---

## Việc 0 & Phase 7 — Trackpad đều 2 chiều, Clipboard & Truyền file (2026-11-29)
- **Việc 0 (Độ nhạy Trackpad đồng đều 2 trục):** Dùng 1 hệ số chung theo pixel Host cho cả X và Y trong `web/src/input/touch.ts` (giống nhau cả ở dọc và ngang), thêm thanh **Độ nhạy chuột (`0.5×–3.0×`)** trong Cài đặt và menu nhanh trên màn điều khiển.
- **Clipboard 2 chiều (`host/internal/clipboard/`, `web/src/ui/clipboard-panel.tsx`):**
  - Host theo dõi `AddClipboardFormatListener` (`CF_UNICODETEXT`, tối đa 1 MB, chống vòng lặp 2.5s), gửi `{t:"clip", text}` qua `ctl` (không log nội dung).
  - Controller trên Windows Chromium tự ghi/đọc khi focus; trên iPhone/Android hiện thông báo 1 chạm **"Máy tính vừa copy văn bản" + "Sao chép"** và nút **📋** gửi clipboard (có ô dán thủ công dự phòng); lưu 5 mục gần nhất mỗi chiều chỉ trong RAM.
- **Truyền file streaming (`host/internal/files/`, `web/src/features/files.ts`, `web/src/features/transfer-controller.ts`, `web/src/ui/files-panel.tsx`):**
  - DataChannel riêng cho từng file (`file-<id>`, `fget-<id>`), tối đa 2 file song song, chunk 64 KB (hoặc 16 KB theo SCTP `maxMessageSize`), backpressure 4 MB / 1 MB, SHA-256 streaming (`Sha256Stream`) không nạp cả file vào RAM.
  - Upload lưu vào `%USERPROFILE%\Downloads\MiniRemote\` qua file `.part` → kiểm SHA-256 → đổi tên (chống trùng `" (1)"`, `" (2)"`) + thông báo tray + menu **Mở thư mục tải về**; sai hash / huỷ / mất mạng tự xoá `.part`.
  - Download: duyệt thư mục Host trong vùng gốc cho phép (Desktop, Documents, Downloads, Pictures, Videos + ổ đĩa cố định), chặn path traversal & symlink ra ngoài; Windows dùng `showSaveFilePicker`, iOS dùng OPFS + Share Sheet (cảnh báo > 200 MB), có pacing ưu tiên video + công tắc **Ưu tiên truyền file**.
- **Kiểm tra tự động:**
  - `go test -v ./...`: **PASS** cả 10 package (gồm `clipboard`, `files` với `TestTwoPeer200MBBidirectionalTransfer` truyền 200 MB hai chiều & xác minh SHA-256).
  - `npm.cmd test` (Vitest): **PASS** (24/24 tests: trackpad đồng đều 2 chiều, streaming SHA-256, chunking + backpressure, save strategy).
  - `tools/build.ps1`: **PASS** (`bin/mrhost.exe` + `web/dist` PWA).

## Phase 8 — Windows Service, 3 tiến trình, Màn hình đăng nhập / Khoá / UAC / Ctrl+Alt+Del (Hoàn thành code, chờ test thủ công gộp Phase 7 + Phase 8)
- **Kiến trúc 3 tiến trình (`host/internal/ipc/`, `host/internal/agent/`, `host/internal/tray/`, `host/internal/service/`, `host/internal/winutil/`, `host/internal/logrot/`):**
  - `mrhost.exe service` (LocalSystem, Session 0): chạy Signaling (Nostr+MQTT), Pion WebRTC, UPnP/NAT-PMP, Local Management UI, quản lý `AgentSupervisor` theo sự kiện WTS (`ConsoleConnect`/`Disconnect`, `Logon`/`Logoff`, `Lock`/`Unlock`) và `PowerResume`, giữ máy không ngủ khi đang có phiên (`SetThreadExecutionState`), và gửi `Ctrl+Alt+Del` thật qua `sas.dll` (`SendSAS(FALSE)`).
  - `mrhost.exe agent --session <id>` (SYSTEM trong active console session): bám desktop đang nhận nhập liệu (`OpenInputDesktop` + `SetThreadDesktop` cho `Default` / `Winlogon` / `Screen-saver`), tự mở lại DXGI/GDI capturer khi chuyển desktop, mã hoá H.264, bơm phím/chuột `SendInput`, và đồng bộ clipboard qua named pipe `\\.\pipe\MiniRemote-agent-<sessionId>`.
  - `mrhost.exe tray` (user đang đăng nhập): kết nối `\\.\pipe\MiniRemote-tray`, hiển thị biểu tượng khay hệ thống, thông báo kết nối / nhận tệp, mở Local UI; bấm **Thoát** chỉ tắt tray, không tắt Service.
- **Bảo mật & Cách ly quyền:**
  - Pipe agent dùng SDDL chỉ cho phép `NT AUTHORITY\SYSTEM` (`D:P(A;;GA;;;SY)`) + kiểm tra đường dẫn `mrhost.exe` của tiến trình client (`GetNamedPipeClientProcessId` + `QueryFullProcessImageNameW`).
  - Pipe tray dùng SDDL `SYSTEM + Administrators + Interactive Users` + kiểm tra đường dẫn `mrhost.exe`.
  - Mọi thao tác đọc/ghi tệp trong chế độ Service đều mạo danh token người dùng đang đăng nhập (`WTSQueryUserToken` + `ImpersonateLoggedOnUser` + `RevertToSelf`) và duyệt đúng `%USERPROFILE%` của họ; khi ở màn hình đăng nhập chưa có user thì trả rõ `"Cần đăng nhập Windows để dùng tính năng này"`.
  - Mutex `Global\MiniRemoteHost` ngăn `service` và `run-console` chạy song song.
- **Bộ lệnh CLI cài đặt dev & Log xoay vòng:**
  - `mrhost.exe install [--dry-run]`, `uninstall [--purge] [--dry-run]`, `update`, `status`, `logs [--lines N]`.
  - Log xoay vòng `5 tệp × 5 MB` tại `%ProgramData%\MiniRemote\logs\service.log` và `agent-<sid>.log`.
- **Controller UI (`web/src/rtc/session.ts`, `web/src/ui/viewer-screen.tsx`):**
  - Hiển thị tên desktop (`Default` / `Winlogon` / `Screen-saver`) trên dòng `Host:` của overlay, huy hiệu `"Bảo mật"` / `"Màn hình chờ"` trên thanh lệnh và banner `"Đang chuyển màn hình..."` khi chuyển desktop hoặc khởi động lại agent mà không ngắt WebRTC.
- **Kiểm chứng tự động:**
  - `go test -count=1 ./...`: **PASS** toàn bộ 12 package có test (gồm `ipc` framing/LatestVideoSlot/named-pipe/VerifyClientExecutable/mutex, `service` state machine/backoff/cap/dry-run, và `peer` `TestHostAlwaysRepliesToFstart`).
  - `npm.cmd test`: **PASS** 27/27 test (gồm `clipboard-sync.test.ts`); `npm.cmd run build`: **PASS**.
- **Sửa lỗi Phase 8.1 (Truyền tệp trong chế độ Service & Clipboard gần như tự động, v0.8.1):**
  - Sửa lỗi gọi `WTSQueryUserToken` bên trong đoạn đã `ImpersonateLoggedOnUser` (mất quyền `SE_TCB_NAME` → báo nhầm `"Cần đăng nhập Windows để dùng tính năng này"`): `WithSessionUserImpersonation` giờ lấy token và `profileDir` trước khi mạo danh rồi truyền `profileDir` vào callback; hỗ trợ fallback `WTSEnumerateSessionsW`.
  - Sửa `FileTransferController` từ chối ngay `uploadReadyResolvers` khi nhận `ferror` (không bị chờ timeout 15s báo `"Host không phản hồi fstart"`).
  - Thêm lệnh tự kiểm tra qua Service pipe: `mrhost.exe selftest files` và `mrhost.exe selftest clipboard`.
  - Nâng cấp clipboard 2 chiều gần như tự động ([clipboard-sync.ts](web/src/features/clipboard-sync.ts)): Máy tính → iPhone/Android ghi đồng bộ ngay ở lần chạm/click kế tiếp (`"Đã chép từ máy tính"` 1.5s); nút `📋 Dán` 1 chạm đọc clipboard điện thoại → Host đặt clipboard + gửi `Ctrl+V` (`clip_paste`); tuỳ chọn `"Tự lấy clipboard điện thoại khi quay lại app"` (mặc định Bật); Windows Chrome/Edge đồng bộ tự động hoàn toàn 2 chiều.
- **Phase 8.3 (Sửa SHA-256 race, làm lại UI "Lấy từ máy", SendTo chuột phải, Clipboard iOS & E2E Playwright, v0.8.3):**
  - **Tự kiểm tra trên Service thật:**
    - `.\bin\mrhost.exe selftest files`: **ĐẠT (PASS)** — Session 1, impersonate `C:\Users\toant`, ghi/đọc/SHA-256 khớp 100%, NTFS Owner `MSI\toant`, xoá sạch tệp thử.
    - `.\bin\mrhost.exe selftest clipboard`: **ĐẠT (PASS)** — Session 1, Agent kết nối pipe, đặt & đọc lại clipboard UTF-8 tiếng Việt khớp 100% và khôi phục clipboard cũ.
  - **Sửa lỗi SHA-256 mismatch khi upload & download:** khắc phục race giữa `fend` (gửi trên `ctl`) và các chunk cuối (trên `file-<id>` / `fget-<id>`): sender xả hết `bufferedAmount === 0` và gửi kèm `bytes` + `chunks` trong `fend`; Host chờ nhận đủ byte/chunk qua `Receiver.WaitUntilReceived` (và Controller chờ nhận đủ `dl.received >= dl.size`) trước khi băm và đổi tên; log chi tiết nếu lệch và báo lỗi thân thiện `"Tệp bị lỗi khi truyền, hãy thử lại"`. Bổ sung unit test NIST FIPS 180-4 + chia mảnh không thẳng hàng 64B (`web/src/crypto/sha256.test.ts`).
  - **Sửa "Lấy từ máy" treo & làm lại giao diện (`web/src/ui/files-panel.tsx`):** thêm timeout 5 giây + nút **Thử lại** cho mọi lệnh `ls`; màn đầu dạng lưới ô lớn tiếng Việt (**Màn hình nền**, **Tải về**, **Tài liệu**, **Ảnh**, **Video**, các ổ đĩa); breadcrumb bấm được, icon theo loại tệp, chọn nhiều tệp + thanh dưới `"Đã chọn N tệp (X MB)"` + nút **Tải về điện thoại** + nút **Lưu** mở Share Sheet trên iPhone.
  - **Gửi file từ Windows bằng chuột phải (`mrhost.exe sendto`):** `install` và `update` tự tạo lối tắt `"MiniRemote (gửi tới điện thoại).lnk"` trong `shell:sendto`; gửi qua tray pipe → Service đẩy `{t:"fpush"}` lên Controller → hiện thẻ `"Máy tính gửi <tên> (X MB)"` với nút **Nhận** / **Bỏ qua** (nếu chưa có thiết bị kết nối, hiện hộp thoại Windows `"Chưa có thiết bị nào đang kết nối"`).
  - **Clipboard iPhone → máy tính:** lắng nghe `visibilitychange` + `pageshow` + `focus`, chỉ gọi `readText()` đồng bộ trong `pointerup`/`click` (bỏ `touchend` để tránh mất cờ trước khi `click` chạy trên iOS), hiện toast `"Đã gửi clipboard sang máy tính"`; ẩn nút Dán trên Windows và đưa vào menu `⋯` trên điện thoại.
  - **Test E2E trình duyệt thật (`npm run e2e`):** **PASS** trên cả Chromium (ghép nối signaling thật, WebRTC P2P thật, `ls`, upload + download đủ 10 kích thước biên `0 B`..`10 MB` kiểm tra SHA-256 2 chiều, clipboard) và WebKit (UI + IndexedDB + ghép nối signaling thật). *Lưu ý:* bản Playwright WebKit trên Windows (WinCairo) không biên dịch `RTCPeerConnection`, nên luồng WebRTC/truyền tệp trên Safari cần kiểm tra thủ công trên iPhone thật.

## Phần A (Bàn phím 2 chế độ) & Phase 9 — Tối ưu hiệu năng, BWE, Con trỏ chuột riêng (v0.9.0, chờ test thủ công)
- **Phần A — Bàn phím 2 chế độ (`web/src/input/virtual-keyboard.ts`, `web/src/ui/pc-keyboard.tsx`, `web/src/ui/viewer-screen.tsx`):**
  - **Chế độ 1 — Bàn phím máy tính:** bàn phím ảo QWERTY US đầy đủ gửi scancode vật lý (`Key*`, `Digit*`, ký hiệu, `Esc`, `F1–F12`, `Ins/Del/Home/End/PgUp/PgDn/PrtSc`, `Ctrl+Alt+Del`, `Ctrl+Shift+Esc`), phím dính 3 trạng thái (`off → oneshot → locked → off`) cho `Shift`/`Ctrl`/`Alt`/`Win`, đồng bộ `CapsLock`, phản hồi rung `navigator.vibrate`, co vùng video phía trên; tự động bật khi Host ở `Winlogon` kèm gợi ý `"🔒 Dùng bàn phím này để gõ mật khẩu"`.
  - **Chế độ 2 — Bàn phím điện thoại:** sửa lỗi không hiện bàn phím iOS (đặt `<textarea>` luôn có sẵn trong DOM và nằm trong viewport, `opacity: 0.01`, `font-size: 16px`, gọi `focus()` đồng bộ ngay trong handler chạm nút `⌨` / chọn menu); chống tự ẩn bàn phím Android (`preventDefault` trên `pointerdown`/`mousedown` + tự `focus` lại khi `onBlur`); dùng `visualViewport` đặt thanh phím `Ctrl/Alt/...` ngay phía trên bàn phím hệ thống; tách ký tự ASCII gửi scancode (kèm Shift) và chỉ gửi `KEYEVENTF_UNICODE` cho tiếng Việt có dấu / emoji.
  - Unit test: `virtual-keyboard.test.ts` (4/4 PASS) + E2E Chromium mô phỏng Pixel (`412×915`) kiểm tra không mất focus khi chạm vùng video và chuyển sang Bàn phím máy tính.
- **Phase 9 — Đo đạc trước/sau & Tối ưu (v0.9.0):**
  - **Bảng đo benchmark pipeline Host (`TestPhase9PipelineBench` trên máy dev):**

| Tình huống | Encoder | `conv` (ms) | `enc` (ms) | Max FPS | Bitrate (kbps) | Allocs/frame | Heap (MB) |
|---|---|---:|---:|---:|---:|---:|---:|
| Văn phòng 720p60 | OpenH264 (SW, 4-slice, QP 20–40) | 1.91 | 1.01 | 342.8 | 1624 | 3 | 11.0 |
| Văn phòng 720p60 | Intel QSV MF (HW) | 1.91 | 13.89 | 63.3 | 3556 | — | — |
| Video 720p60 | OpenH264 (SW, 4-slice, QP 20–40) | 1.88 | 1.37 | 307.7 | 1861 | 3 | 9.7 |
| Video 720p60 | Intel QSV MF (HW) | 1.88 | 14.16 | 62.3 | 4067 | — | — |
| Nét 1080p30 | OpenH264 (SW, 4-slice, QP 20–40) | 2.60 | 0.79 | 294.8 | 687 | 3 | 15.0 |
| Nét 1080p30 | Intel QSV MF (HW) | 2.60 | 13.85 | 60.8 | 6881 | — | — |

  - **B2 — Bitrate thích ứng TWCC + GCC:** bật `pion/interceptor` (`cc` + `gcc` + `twcc`) trong `peer.NewAPIWithOptions`, nối ước lượng băng thông (`OnBitrateEstimate` / IPC `set_bwe`) vào `VideoStreamer.SetEstimatedBitrate` (preset là trần; khi mạng kém giảm bitrate trước → rồi FPS → rồi độ phân giải); hiển thị `BWE X kbps` trên overlay.
  - **B3 — Con trỏ chuột riêng (`host/internal/capture/cursor_windows.go`):** không vẽ con trỏ vào video ở desktop `Default` (vẫn giữ con trỏ vẽ trong frame ở `Winlogon` để màn hình khoá/đăng nhập luôn thấy con trỏ); gửi hình con trỏ PNG + hotspot cached theo ID qua `ctl` (`{t:"cur"}`) và toạ độ qua kênh `mouse` unordered (`[2][x][y]`); ở chế độ Pad vẽ con trỏ tức thì theo tay rồi khớp lại với vị trí từ Host.
  - **B4–B6 — Độ trễ & Tài nguyên:** giảm `grabTimeout` xuống `4 ms` ở ≥45fps để đạt 60fps thật; giới hạn QP `[20..40]` giữ IDR nhỏ; benchmark xác nhận OpenH264 vượt trội Intel QSV trên máy dev (1.0–1.4 ms vs ~14 ms) nên giữ mặc định qua benchmark cache; thêm [tools/soak-test.ps1](tools/soak-test.ps1) để chạy giám sát RAM/CPU 2 giờ (`working set < 150 MB`).

## Phase 10 — Đóng gói "một phát ăn ngay" (v1.0.0 — hoàn thành code & kiểm thử tự động, chờ test thủ công)
- **Trình cài đặt Inno Setup (`installer/mrhost.iss`, `installer/Vietnamese.isl`, `installer/miniremote.ico`):**
  - Biên dịch thành 1 tệp `dist\MiniRemote-Setup-1.0.0.exe` (`7.6 MB`, giao diện tiếng Việt + English, yêu cầu Admin, không đóng gói OpenH264 DLL).
  - Các trang wizard: Chào mừng → Tên máy (mặc định = tên máy Windows) → Tuỳ chọn (`[x] Không cho máy ngủ khi đang cắm sạc`, `[x] Tự động cập nhật`, đều mặc định BẬT) → Cài đặt → Hoàn tất tự mở trang quản lý local kèm mã QR ghép nối (`mrhost.exe open-ui`).
  - Hỗ trợ cài im lặng (`/VERYSILENT /NAME="..."`), nâng cấp đè (`/UPGRADE`, giữ nguyên identity/thiết bị tin cậy/config, sao lưu `.old` và rollback nếu lỗi), gỡ cài đặt từ Apps & Features (hỏi giữ dữ liệu ghép nối, mặc định Giữ, khôi phục nguồn điện/SAS/tường lửa/SendTo).
  - Nhúng icon MiniRemote và Windows VersionInfo (`FileVersion=1.0.0`, `ProductName=MiniRemote`, `CompanyName=MiniRemote (personal)`) vào `mrhost.exe` qua `windres` (`host/cmd/mrhost/versioninfo.rc`).
- **Tự tải Cisco OpenH264 & Quản lý nguồn (`host/internal/encode/fetch.go`, `host/internal/service/installer_windows.go`):**
  - `mrhost.exe install` tải `openh264-2.7.0-win64.dll.bz2` trực tiếp từ Cisco và kiểm tra SHA-256; nếu offline vẫn hoàn tất cài đặt và `service` tự thử lại mỗi 30 phút (hiển thị trạng thái rõ trong `status` và `localui`).
  - `--no-sleep-on-ac` lưu giá trị AC standby cũ vào `.power_by_miniremote` trước khi đặt `0` và khôi phục lại khi gỡ.
- **Tự động cập nhật có chữ ký Ed25519 (`host/internal/updater/`):**
  - Kiểm tra khi khởi động + mỗi 12h (+ jitter); xác thực chữ ký `manifest.sig`, phiên bản mới hơn, `minVersion`, SHA-256 của bộ cài; không bao giờ cài khi có phiên điều khiển đang mở (`pending_idle` → tự cài ngay khi phiên đóng).
  - Bổ sung nút **"Kiểm tra cập nhật"** trong `localui` và khay hệ thống (`tray`), và **"Cập nhật máy này ngay"** + hiển thị phiên bản Host trong menu `⋯` của Controller Web UI.
  - Script phát hành 1 lệnh: `tools/new-release-key.ps1` (tạo khoá bí mật tại `%USERPROFILE%\.miniremote\release-key`) và `tools/release.ps1 -Version x.y.z`.
- **Quét Windows Defender & Tài liệu:**
  - `MpCmdRun -Scan -ScanType 3` trên `bin\mrhost.exe` và `dist\MiniRemote-Setup-1.0.0.exe`: **0 threats** (cả hai đạt `ExitCode=0`).
  - Viết lại `README.md` tiếng Việt thân thiện cho người dùng phổ thông (kèm hướng dẫn SmartScreen và cảnh báo sao lưu khoá phát hành) và tạo `TESTREPORT.md` cho Phase 11.
- **Phase 10.1 — Sửa lỗi cài đè Service, ghi log đầy đủ & cải thiện UX (`v1.0.1`):**
  - **Sửa lỗi gốc:** bỏ `DeleteService` khi cài đè, chuyển sang `UpdateConfig` tại chỗ (`StartType = Automatic`, `ErrorControl = Normal`), thêm kiểm tra `mrhost.exe wait-running --timeout 20` trong `CurStepChanged(ssPostInstall)` của `installer/mrhost.iss` (kèm rollback `.old` & hộp thoại lỗi nếu không đạt `RUNNING`).
  - **Ghi log đầy đủ:** luôn lưu `C:\ProgramData\MiniRemote\logs\setup.log` (`SetupLogging=yes`) và `C:\ProgramData\MiniRemote\logs\install.log`.
  - **Sửa `status`:** dùng `WTSQuerySessionInformationW(WTSUserName + WTSConnectState)` → báo đúng `Console session : 1 (đăng nhập: true)` từ cả PowerShell Admin và user thường.
  - **Cải thiện UX:** double-click `mrhost.exe` mở trang quản lý hoặc hiện hộp thoại khởi động lại dịch vụ (tự UAC); thêm lối tắt Start Menu `"MiniRemote"` + tuỳ chọn Desktop; double-click tray icon mở trang quản lý; `open-ui --pair --wait 15` với `runasoriginaluser`.
  - **Kết quả kiểm thử trực tiếp trên máy dev (`MiniRemote-Setup-1.0.1.exe`, Defender 0 threats, CI PASS 100%):**
    - **(a) Bản cũ/lỗi → Setup 1.0.1:** phát hiện chính xác PID 5600 (`mrhost.exe update` cũ) giữ handle `MARKED_FOR_DELETE` nhờ `install.log`/`setup.log`; sau khi giải phóng handle, cài mới + cài đè chạy trơn tru.
    - **(b) Cài mới sạch `MiniRemote-Setup-1.0.1.exe /VERYSILENT`:** `ExitCode=0`, `START_TYPE=2 AUTO_START`, `ServiceStatus=Running`, đủ 3 tiến trình (`service` Session 0, `agent` Session 1, `tray` Session 1), `Host ID 306 627 466` & 7 thiết bị tin cậy giữ nguyên, `selftest files` PASS, `selftest clipboard` PASS, Start Menu shortcut tồn tại.
    - **(c) Cài đè `1.0.1` lên `1.0.1` đang chạy (cả cài lại thường và `/UPGRADE`):** cả hai `ExitCode=0`, `START_TYPE=2 AUTO_START`, `ServiceStatus=Running`, đủ 3 tiến trình mới (`service` + `agent` + `tray`) tự khởi động lại sạch.
    - **(d) Khởi động lại Windows:** cấu hình SCM đã xác nhận `START_TYPE = 2 AUTO_START` + recovery `5s/10s/30s`; chờ người dùng xác nhận sau lần reboot tiếp theo.
  - **Release artifacts `v1.0.1` đã ký sẵn bằng Ed25519 trong `dist\`:** `MiniRemote-Setup-1.0.1.exe` (`7,999,188` bytes, SHA-256 `5d58a902...`), `manifest.json`, `manifest.sig`.
- **Phase 10.2 — Gia cố bảo mật chuỗi cung ứng & App (`v1.1.0`):**
  - **Khoá Controller non-extractable (`web/src/crypto/webcrypto.ts`, `store.ts`):** WebCrypto `Ed25519` + `X25519` (`extractable: false`) lưu trực tiếp `CryptoKey` trong IndexedDB; tương thích ngược 100% giao thức NaCl qua `hsalsa20ZeroNonce` (`webcrypto.test.ts` + `envelope.test.ts` Go↔TS PASS); tự xoay khoá an toàn (`key_rotate`) cho thiết bị đã ghép nối qua phiên WebRTC đã xác thực mà không phải ghép lại.
  - **Cảnh báo bất thường & Quản lý thiết bị cũ:** Host gửi thông báo mã hoá `peer_alert` tới các thiết bị đã ghép nối khác đang online (`"<thiết bị X> vừa kết nối lúc HH:MM"`), lưu & hiển thị `lastIp` của từng thiết bị trong `localui` + Controller, gắn nhãn **"Lâu không dùng (>90 ngày) — gợi ý thu hồi"**, yêu cầu xác nhận trong `localui` khi thu hồi hoặc tạo mã ghép nối.
  - **CSP chặt & chống XSS:** `<meta http-equiv="Content-Security-Policy">` trong `web/index.html` (`script-src 'self'`, `connect-src` giới hạn đúng 7 relay/broker mặc định, `object-src 'none'`, `base-uri 'none'`); thay `dangerouslySetInnerHTML` duy nhất (QR SVG) sang `<img src="data:image/svg+xml,...">`.
  - **Chuỗi cung ứng & GitHub Actions:** pin full 40-char commit SHA trong `.github/workflows/pages.yml`, tối thiểu quyền, bật `.github/dependabot.yml`; `web/.npmrc` (`ignore-scripts=true`, `save-exact=true`, ghim phiên bản chính xác trong `package.json`), `npm audit signatures` (440/440 PASS); `GOFLAGS=-mod=readonly` + `govulncheck ./...` (vá `GO-2026-6278` trong `gorilla/websocket` → **0 vulnerabilities**).
  - **Khoá phát hành mã hoá & `diag --security`:** `scrypt + AES-256-GCM` (`tools/encrypt-release-key.ps1`, `tools/new-release-key.ps1`, `tools/release.ps1`), hỗ trợ danh sách nhiều khoá công khai + `handover` chuyển giao khẩn cấp; thêm `mrhost.exe diag --security`.
  - **Tài liệu & kiểm thử:** viết [SECURITY.md](SECURITY.md), cập nhật [README.md](README.md) và [TESTREPORT.md](TESTREPORT.md) (`v1.1.0`); `tools/check-ci.ps1` **PASS 100%**, Playwright `npm run e2e` **PASS 100%** (Chromium 13.4s + WebKit 7.3s), Windows Defender **0 threats**.
- **Phase 11.1 — Sửa lỗi ICE trên mạng có UPnP/IPv6, chẩn đoán đầy đủ 3 lần thử & trạng thái Online ổn định (`v1.1.1`):**
  - **Sửa lỗi ICE gốc:** bỏ `SetNAT1To1IPs(Srflx)` vốn xung đột với `STUNServers` trong Pion v4 trên máy bật UPnP, và nâng `ICEUDPMux` lên dual-stack IPv4 + IPv6 (`MultiUDPMux`) để tận dụng cả cổng UPnP IPv4 lẫn IPv6 trực tiếp.
  - **Chẩn đoán kết nối thất bại:** Controller lưu snapshot candidate/pair/state trước khi huỷ ở cả 3 lần thử; Host gửi `host_ice_diag` (đã che IP public một phần, STUN/UPnP/`receivedStunBinding`/`udpBlocked`) và `session_error` rõ ràng; `diag --rtc` báo rõ `"UDP ra Internet: BỊ CHẶN"` nếu không có STUN phản hồi.
  - **Trạng thái Online & Tray:** hiển thị ổn định `"● Đang online"` (< 90s, không đếm giây), `"○ Offline · lần cuối X phút/giờ trước"`, dedupe `id` + kiểm tra `ts` đơn điệu tăng + cửa sổ 2 phút; gửi presence `"offline"` trước khi dừng service; thêm nút tray `"Tạm ngưng nhận kết nối"` / `"Tiếp tục nhận kết nối"` và tooltip `"MiniRemote chạy ngầm – tắt icon không tắt dịch vụ"`.
  - **Kiểm thử:** `tools/check-ci.ps1` **PASS 100%** (35/35 Web tests, 12/12 Go packages, `npm audit signatures` 440/440, `govulncheck` 0 lỗ hổng), Playwright `npm run e2e` **PASS 100%** (Chromium 18.8s + WebKit 8.9s với Host cài mới + Controller ghép nối mới), Windows Defender **0 threats**.
- **Phase 11.2 — Đồng bộ phiên bản `version.json`, sửa `Offline` tức thì, Firewall IPv6, Log chẩn đoán đầy đủ & App Controller nhúng Windows (`v1.2.0`):**
  - **Mục 0 (`version.json` & cập nhật PWA):** `web/vite.config.ts` sinh `web/dist/version.json`; hiển thị rõ `MiniRemote 1.2.0` ở chân trang Danh sách máy và Cài đặt; tự kiểm tra `no-store` khi mở/quay lại app + banner `"Có bản mới x.y.z – [Tải lại]"` + nút kiểm tra thủ công; hậu kiểm `version.json` live trong `.github/workflows/pages.yml`. *Xác minh:* kiểm tra trực tiếp tệp `web/dist/version.json` + Playwright E2E Test 2 PASS trên cả Chromium (6.5s) và WebKit (6.6s).
  - **Mục 1 (IPv6 trực tiếp & Windows Firewall):** dual-stack `MultiUDPMux` + log candidate mức `INFO` (đã che IP); `addFirewallRule` dùng `profile=any` (Domain/Private/Public, IPv4+IPv6) chạy trong cả `install` & `update`; `diag --rtc` sửa kết luận không còn mâu thuẫn khi IPv4 bị chặn + kiểm tra tường lửa & GPO. *Xác minh:* `go test ./...` PASS 12/12 gói + chạy thực tế `.\bin\mrhost.exe diag --rtc` kiểm tra đúng mục `=== Windows Firewall (IPv4 & IPv6 UDP) ===` và `Kết luận`.
  - **Mục 2 (Log chẩn đoán không bao giờ rỗng & nút Xem log):** `formatDiagLog` luôn gồm phiên bản Controller/Host, dòng tiến trình nội bộ, snapshot cả 3 lần thử trước khi đóng `pc` và `host_ice_diag`; thêm nút & modal `"Xem log"` (cả lúc đang kết nối lẫn khi thất bại) và fallback hộp `<textarea>` chọn-all khi clipboard iOS bị chặn. *Xác minh:* `vitest` 35/35 PASS + `tsc -b && vite build` PASS.
  - **Mục 3 (Online/Offline đáng tin cậy):** tách `muxCtx` riêng trong `service_windows.go` và `main.go` để `presence:offline` gửi xong trước khi đóng `mux`; Controller khởi đầu `"Đang kiểm tra..."`, tick 5s hết hạn 90s, thêm chú thích `"Online = MiniRemote đang chạy ngầm trên máy đó"`. *Xác minh:* Playwright E2E Test 3 dừng Host B sạch và xác nhận Controller chuyển `● Đang online` → `○ Offline` trong ≤ 10 giây (Chromium PASS).
  - **Mục 4 & 5 (Cập nhật Host nổi bật & phát hành đồng bộ):** `localui` + `tray` hiện `"Phiên bản: 1.2.0"` + `"Kiểm tra cập nhật ngay"`; thẻ máy Controller hiện phiên bản Host + `"Có bản cập nhật"` / `"Cập nhật máy này"` + cảnh báo khi PWA cũ hơn Host; `tools/release.ps1` build Web+Host, đợi Pages deploy xong (`gh run watch`) và kiểm tra `version.json` live. *Xác minh:* `tools/check-ci.ps1` PASS 100%.
  - **Mục 6 (App Controller nhúng sẵn trên Windows):** `host/internal/webui/embed.go` nhúng `web/dist` vào `mrhost.exe`, phục vụ duy nhất trên `http://127.0.0.1:48765/app/` (kiểm tra `Host`/`Origin`, CSP chặt, tắt SW mạng, ẩn máy hiện tại qua `/app/api/self-host`); thêm `mrhost.exe open-controller`, lối tắt Start Menu/Desktop `"MiniRemote – Điều khiển máy khác"` trong `installer/mrhost.iss`, hướng dẫn trong `README.md`. *Xác minh:* Playwright E2E Test 3 chạy 2 Host (Host A mở `127.0.0.1:48769/app/`, ghép nối và điều khiển P2P Host B) PASS 19.3s trên Chromium.
  - **Đóng gói & Quét AV:** `dist\MiniRemote-Setup-1.2.0.exe` (`8,289,682` bytes), `MpCmdRun -Scan -ScanType 3`: **0 threats** (`ExitCode=0`).
- **Phase 11.3 — Ghi nhận IPv6 hoạt động, sửa `MultiUDPMux` IPv4/IPv6 trên Windows, `vnet` NAT tests, `debug-ice` & đồng bộ phiên bản Host (`v1.2.1`):**
  - **Xác nhận thực tế từ người dùng:** đường **IPv6 end-to-end hoạt động** (iPhone 5G có IPv6 → máy công ty kết nối & điều khiển bình thường).
  - **Sửa lỗi ICE IPv4 & `debug-ice` (`host/internal/peer/ice_mux.go`, `session.go`, `service_windows.go`, `main.go`):**
    - Thay `MultiUDPMuxDefault(udp4 0.0.0.0, udp6 ::)` (nơi `mux6` ghi đè địa chỉ IPv4 trên Windows `IPV6_V6ONLY`) bằng `peer.NewDualStackUDPMux` bind tường minh từng IP giao diện cụ thể (IPv4 LAN + IPv6 global) trên cùng cổng cố định `icePort`; khi có UPnP, gắn `<mappedPublicIP>:<icePort>` bằng `ICEAddressRewriteAppend` trực tiếp trên socket `UDPMux` cố định.
    - Thêm `mrhost.exe debug-ice on|off|status` (bật/tắt nóng trong ≤ 2s không cần khởi động lại service) log chi tiết candidate local/remote và mọi STUN check/binding ở mức `INFO` (che IP).
    - Giảm ICE timeout Host xuống `5s + 12s` + watchdog 15s để luôn gửi `host_ice_diag` (kèm `checksSent`, `bindingsRecv`, `responsesRecv`) trước ngưỡng 20s của Controller; Controller hiện rõ `"Host không gửi chẩn đoán"` nếu không nhận được.
  - **Test mạng ảo `pion/transport/v5/vnet` (`host/internal/peer/ice_vnet_test.go`):** chạy trong `go test`, dùng đúng `NewDualStackUDPMux` + `NewAPIWithConfig` của Host thật — **4/4 PASS (3.05s)**:
    - (a) EIM + APDF cả 2 phía (nhà ↔ công ty): PASS (0.80s), xác nhận đủ `host` cổng cố định `46651` + `srflx`.
    - (b) Double NAT phía Host (EIM): PASS (0.75s).
    - (c) Symmetric Controller + Full-Cone Host: PASS (0.75s, ghi rõ kỳ vọng không có TURN khi Host APDF không mở cổng).
    - (d) Định tuyến trực tiếp có tường lửa stateful 2 phía + UPnP mapped port: PASS (0.75s), xác nhận candidate public gắn đúng cổng cố định `46654`.
  - **Đồng bộ phiên bản Host tức thì (Mục A):** Host ký phiên bản vào trường `to` của presence (`presence:online:v1.2.1`) và mọi `welcome`; Controller cập nhật ngay UI + IndexedDB + `formatDiagLog`. *Xác minh:* Playwright E2E Test 3 đổi phiên bản Host sang `9.8.7` → thẻ máy cập nhật `v9.8.7` trong ≤ 10s (PASS).
  - **CI, E2E & Defender:** `tools/check-ci.ps1` **PASS 100%** (35/35 Web tests, 12/12 Go packages gồm 4 kịch bản `vnet`, `npm audit signatures` 440/440, `govulncheck` 0 lỗ hổng), Playwright `npm run e2e` **3/3 PASS** cả Chromium và WebKit (28.3s), `dist\MiniRemote-Setup-1.2.1.exe` (`8,293,947` bytes) quét `MpCmdRun`: **0 threats**.
- **Phase 11.4 — Nhúng `host` candidate vào SDP Answer, `UniversalUDPMuxDefault` 1 cổng cố định (0 socket ephemeral), lọc 1 IPv6 global ổn định, timeout 30s/40s & test Double-NAT 2 phía (`v1.2.2`):**
  - **Xác nhận thực tế từ người dùng (v1.2.1):** iPhone 5G → máy công ty **OK**; nhà (Wi-Fi modem 1 lớp NAT) → máy công ty **OK**.
  - **Sửa mất `host` candidate & loại bỏ cổng `srflx` ngẫu nhiên:**
    - Host đợi ≤ 90ms sau `SetLocalDescription` để nhúng toàn bộ `host` candidate cổng cố định thẳng vào SDP Answer; Controller bọc `try/catch` từng candidate khi xả hàng đợi.
    - Bọc socket IPv4 của `DualStackUDPMux` bằng `ice.NewUniversalUDPMuxDefault` để dò `(pubIP, extPort)` bằng STUN trực tiếp từ đúng cổng cố định `icePort` và gắn bằng `SetICEAddressRewriteRules(Host, Append, UDP4)` → không còn socket ephemeral ngẫu nhiên.
    - Lọc bỏ IPv6 temporary/privacy (`GetAdaptersAddresses` `SuffixOrigin == 5`), giữ tối đa 1 IPv6 global ổn định + IPv4.
    - Host giữ ICE ~40s (`15s + 25s`, watchdog 32s, xử lý `bye` trả `host_ice_diag` ngay); Controller chờ lần thử 1 là 30s, lần sau 25s, gửi `bye` khi thất bại; Host không tạo lại socket/port giữa các lần thử.
  - **Kiểm chứng thực tế:**
    - `go test -v ./internal/peer -run TestVNet`: **6/6 PASS** — gồm 4 kịch bản cũ (A–D) + **(E1)** 2 lớp NAT cả 2 phía (Deco+Modem ↔ Công ty, 0.85s, xác nhận 0 socket ephemeral) + **(E2)** như E1 có trễ signaling 3 giây (0.85s).
    - Playwright E2E Chromium Test 3 xác nhận tự động `remote host candidates=2 (ports: 44615)` xuất hiện thực tế trong `RTCPeerConnection.getStats()` phía Controller + đồng bộ `v9.8.7` ≤ 10s + `Offline` ≤ 10s (**PASS**).
    - `tools/check-ci.ps1` **PASS 100%** (35/35 Web tests, 12/12 Go packages, `npm audit signatures` 440/440, `govulncheck` 0 lỗ hổng), `dist\MiniRemote-Setup-1.2.2.exe` quét Windows Defender **0 threats**.
- **Phase 11.5 (v1.2.3) — Sửa triệt để lỗi Clipboard Windows (AutoCAD/Blender) & Rà soát bàn giao:**
  - **Sửa lỗi gốc (`host/internal/clipboard/clipboard_windows.go`, `agent_windows.go`, `main.go`, `viewer-screen.tsx`):**
    - Bọc `runtime.LockOSThread()` + `defer UnlockOSThread()` quanh mọi `OpenClipboard`/`CloseClipboard` (chống rò khoá clipboard khi Go scheduler đổi OS thread).
    - Kiểm tra `IsClipboardFormatAvailable(CF_UNICODETEXT)` trước khi mở clipboard (định dạng nhị phân của AutoCAD/Blender không bao giờ bị đụng tới); giữ khoá < 1ms, settle 25ms sau `WM_CLIPBOARDUPDATE`.
    - Chỉ duy nhất `agent` xử lý clipboard (`tray`/`service` không đụng); chỉ bật `Watcher` khi có phiên kết nối (`set_active=true`) và gỡ `AddClipboardFormatListener` ngay khi ngắt phiên cuối (`set_active=false`).
    - Xoá hoàn toàn polling clipboard 1 giây trên Controller Windows (`viewer-screen.tsx`); chỉ đọc 1 lần khi nhận lại focus trong phiên đang mở hoặc khi nhấn `Ctrl+V`.
    - `selftest clipboard` cảnh báo trước và sao lưu/khôi phục nguyên vẹn mọi định dạng (`SnapshotAllFormats` / `RestoreAllFormats`).
  - **Test tự động Windows Clipboard (`host/internal/clipboard/clipboard_windows_test.go`, chạy trong `check-ci`):**
    - `TestClipboardPreservesMultiFormatsAndOwner` (Idle 2.5s + ActiveWatcher 5s): `CF_UNICODETEXT` + `"HTML Format"` + `"AutoCAD.r24.CustomTest"` còn nguyên 100% byte, `GetClipboardOwner` không đổi — **PASS**.
    - `TestClipboardOpen1000TimesNoContention` (Idle + ActiveWatcher): **1000/1000** `OpenClipboard` thành công — **PASS (0.02s)**.
    - `TestClipboardWriteFromRemoteVietnamese`: ghi tiếng Việt khớp 100%, `LoopGuard` chặn echo — **PASS**.
  - **Rà soát trước bàn giao:** mặc định `debug-ice` TẮT, log không ghi nội dung clipboard/phím/file, log xoay vòng `5 MB × 5`, cập nhật [README.md](README.md), [TESTREPORT.md](TESTREPORT.md) và [DECISIONS.md](DECISIONS.md).
  - **Các giới hạn đã biết (ghi nhận bàn giao):**
    - **Không có máy chủ trung gian (TURN):** nếu cả 2 đầu đều sau Symmetric NAT khó hoặc tường lửa chặn toàn bộ UDP ra Internet và không có IPv6, kết nối P2P trực tiếp sẽ không thông được.
    - **iOS Safari / PWA clipboard:** iOS bắt buộc hiện bong bóng xác nhận **"Dán"** của hệ thống khi web app đọc clipboard từ iPhone; không thể tự động hoàn toàn không cần chạm.
    - **iOS tải tệp lớn:** do giới hạn bộ nhớ Share Sheet trên iOS WebKit, tệp > 200 MB trên iPhone được cảnh báo trước (Windows Chromium hỗ trợ stream trực tiếp 2 GB+).
    - **Windows SmartScreen:** bộ cài cá nhân chưa ký chứng chỉ thương mại EV/OV nên lần đầu tải có thể hiện cảnh báo SmartScreen (đã hướng dẫn "More info → Run anyway" trong `README.md`).
  - **Hướng nâng cấp có thể làm sau này:** truyền âm thanh (audio streaming), chọn nhiều màn hình (multi-monitor switcher), Wake-on-LAN từ máy cùng LAN, chứng chỉ ký số code-signing cho `MiniRemote-Setup.exe`.


## v1.3.0 — App Windows thống nhất, sửa lỗi mở app, Cập nhật ngay, chẩn đoán kết nối 2 lớp NAT (2026-12-02)
- **Lỗi "Dịch vụ MiniRemote chưa được cài đặt" dù service đang chạy:** `IsServiceRunning` dùng `mgr.Connect()` (xin SC_MANAGER_ALL_ACCESS) nên thất bại khi chạy quyền thường. Đổi sang `OpenSCManager(SC_MANAGER_CONNECT)` + `SERVICE_QUERY_STATUS`. *Kiểm chứng:* chạy ở Medium integrity (không Admin) → installed=true running=true.
- **Cửa sổ đen khi mở lối tắt:** thêm launcher GUI `MiniRemote.exe` (`-H windowsgui`) gọi ẩn `mrhost.exe open-app`; `mrhost.exe` không tham số tự ẩn console riêng.
- **Gộp 2 biểu tượng thành 1 app:** tab **Máy tính này** (cho phép truy cập, mã máy, tạo mã ghép nối QR, thiết bị được phép, phiên bản/cập nhật) + **Truy cập máy khác**. API quản lý local được gắn vào server nhúng tại `/app/host/api/*`, bảo vệ bằng token mỗi lần khởi động (truyền qua `#mrhost=` khi mở từ launcher/tray). Tray: "Mở MiniRemote", "Thêm thiết bị điều khiển (mã QR)", "Truy cập máy khác". Setup chỉ còn 1 lối tắt và xoá lối tắt cũ.
- **Cập nhật ngay:** `Updater.ApplyPendingNow`; API `/api/update-now`; ctl `update_now {force:true}`; nút "Cập nhật ngay" ở cuối dòng "Đã tải bản mới vX, sẽ cập nhật sau khi phiên này kết thúc." (trang quản lý, app Windows, hộp cập nhật từ xa).
- **Nút "Xem log"/"Huỷ" không bấm được khi đang kết nối:** khung tiến trình có `pointer-events: none` → đổi thành `auto`.
- **Deco (2 lớp NAT) → máy công ty:** Host nay trickle lại TOÀN BỘ candidate (kể cả đã nằm trong SDP answer) và gửi lại sau 3 s, 8 s; giữ STUN cho từng phiên để có srflx thật bên cạnh candidate cổng cố định (có thể cũ). Controller ghi log từng candidate nhận được + lỗi addIceCandidate để chẩn đoán chính xác lần sau. Chưa kiểm chứng trên mạng thật.
- *Kiểm chứng tự động:* `tsc -b`, vitest 35/35, `go test` localui/updater/peer (gồm 6 kịch bản vnet)/service PASS; build Release + Inno Setup `MiniRemote-Setup-1.3.0.exe` OK.

## v1.3.1 — Sửa gốc BWE kẹt 300 kbps trên LAN, tách chế độ Thủ công/Tự động & giới hạn tự hồi phục Jitter (2026-12-21)
- **Điều tra nguyên nhân thật BWE sụt về 300 kbps và không hồi trên LAN (`pion/interceptor@v0.1.51/pkg/gcc`, `session.go`, `streamer.go`):**
  - **Kiểm tra SDP & TWCC (`TestBWEDiag_SDPTWCCAndFeedbackArrival`):** `NewAPIWithConfig` + `RegisterDefaultInterceptors` đã gắn đầy đủ `a=rtcp-fb:106 transport-cc` và `a=extmap:4 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01` vào SDP Answer của Host; mỗi gói RTP đều mang `extIDs=[4]`; trong 2s nhận được **19–20 gói RTCP `*rtcp.TransportLayerCC`** (~10 feedback/giây) và 7–8 lần gọi `OnTargetBitrateChange` (tăng từ 2.0 Mbps lên ~2.48 Mbps). Như vậy browser/controller **có gửi TWCC feedback bình thường**.
  - **Kiểm tra `Dropped` phía decoder:** `lossBasedBandwidthEstimator.updateLossEstimate` chỉ tính mất gói từ trường `Arrival.IsZero()` trong RTCP TWCC feedback (mất > 10% mới giảm), **không** nhận `framesDropped` của decoder trình duyệt. `Dropped: 22` là hậu quả do jitter buffer dâng cao (347 ms) và vòng lặp reset/xin keyframe liên tục.
  - **Nguyên nhân gốc của cú sụt & kẹt 300 kbps (`TestBWEDiag_GCCLockInSimulation` + đọc mã nguồn `pion/interceptor/pkg/gcc`):**
    1. *Trigger:* Khi có burst keyframe màn hình hoặc nhiễu Wi-Fi ngắn (> 10 ms trong `overuseDetector` với ngưỡng khởi đầu `12.5 ms`), `delayController` báo `usageOver` → `rateController.decrease()` đặt `target = 0.85 * latestReceivedRate`, sụt về sàn `300 kbps`.
    2. *Deadlock không hồi phục:* Trong `gcc/rate_controller.go`, `rateController.increase()` giới hạn trần tăng ở **`1.5 * latestReceivedRate`** (và khi `latestDecreaseRate.average > 0` chỉ tăng rất chậm theo RTT rồi vẫn `min(..., 1.5 * latestReceivedRate)`). Trong khi đó `VideoStreamer` lại ép `enc.SetBitrate(0.85 * estBps)` xuống `300 kbps` và giảm FPS/độ phân giải (cộng thêm màn hình ít đổi gửi < 200 kbps), khiến `latestReceivedRate` bị kìm ≤ 200–215 kbps → `1.5 * latestReceivedRate ≤ 322 kbps`. Thực nghiệm trong `TestBWEDiag_GCCLockInSimulation` chứng minh: sau 1s nhiễu ngắn, dù mạng LAN sạch hoàn toàn (`averageLoss=0`, `delayMeasurement ≈ 0 ms`, `state=increase`, `usage=normal`), BWE của Pion GCC vẫn bị **khoá cứng ở 316–323 kbps** suốt 12 giây liên tiếp!
    3. *Vòng lặp khuếch đại (`tự hồi phục: 69`):* `rtc/session.ts` xin keyframe mỗi 2s và ICE restart mỗi 6s không có cooldown khi `jitterBufferMs > 150 ms`; ở 300 kbps, `LeakyBucketPacer` kéo dài mỗi IDR keyframe thành burst hàng trăm ms → `jitterBufferMs` vọt 347 ms → xin keyframe tiếp.
    4. *Lỗi preset:* `web/src/features/quality.ts` (`resolveEffectiveQuality('auto')`) tự quy đổi `'auto'` thành `'fast'`/`'balanced'`/`'sharp'` trước khi gửi sang Host, còn `streamer.go` luôn chạy thang hạ độ phân giải/FPS/bitrate cho **mọi** preset kể cả thủ công.
- **Cách sửa:**
  - **Tách rạch ròi Thủ công vs Tự động (`quality.ts`, `viewer-screen.tsx`, `session.go`, `streamer.go`):** Controller gửi thẳng `preset: 'auto'` (kèm `ceiling`) khi ở Tự động; ở các preset thủ công (`ultra`/`fast`/`balanced`/`sharp`), `VideoStreamer` giữ cố định 100% độ phân giải, FPS và bitrate theo preset (chỉ drop frame theo `latest-frame-wins` nếu encoder không kịp, tuyệt đối không đổi độ phân giải). Overlay hiển thị rõ `"Thủ công: 1080p30 · 4 Mbps"` hoặc `"Tự động: đang ở 720p"`.
  - **Chống kẹt BWE & sàn LAN 1.5 Mbps (`session.go`, `streamer.go`):** Thêm `adaptivePacer` (thay thế `LeakyBucketPacer` không giới hạn hàng chờ; giới hạn hàng đợi tối đa 512 gói và bỏ gói cũ > 200 ms để không tích trễ) + bộ giám sát BWE theo từng `PeerConnection`: ở preset thủ công giữ sàn pacer = `preset.BitrateBPS × 1.25` (vd 4 Mbps → ≥ 5 Mbps), ở Tự động giữ sàn pacer ≥ `max(linkFloor, appliedBitrate × 1.25)` để pacer không bao giờ thấp hơn bitrate encoder; khi LAN (`RTT < 30 ms`, `loss < 1%`) giữ sàn BWE ≥ `1.5 Mbps`; khi mạng sạch trở lại (`usage != "overuse"`, `loss < 1%`, có TWCC feedback), tăng dần ngưỡng BWE để thoát khoá `1.5 * latestReceivedRate` và đồng bộ `VideoStreamer` tăng lại về trần preset trong ≤ 10 nhịp thống kê (4 nhịp trong test).
  - **Chống vòng lặp tự hồi phục Jitter (`web/src/rtc/jitter-recovery.ts`, `session.ts`, `stats.ts`):** Tách `JitterRecoveryTracker` giới hạn tối đa 1 lần hồi phục/5 giây, tối đa 1 lần xin keyframe/15 giây, bỏ qua khi không có frame mới (`hasNewFrames=false`), và giữ ICE restart khi jitter > 150 ms kéo dài > 6 giây.
  - **Log chẩn đoán mỗi 5 giây (`streamer.go`, `session.go`, `ipc`, `service`, `agent`, `main`):** Đếm số RTCP TWCC feedback nhận được và log `INFO` mỗi 5s gồm `estBps`, `appliedBitrate`, `preset`, `ladderIdx`, `capTargetFPS`, `twccFeedbacks`.

### Task 02 — Chuột/bàn phím Bluetooth trên tablet, gộp nút, rà clipboard (v1.3.1)
- **Con lăn chuột & cuộn 2 ngón (`web/src/input/wheel.ts`, `touch.ts`, `viewer-screen.tsx`):**
  - Xác định nguyên nhân ngược chiều: `viewer-screen.tsx` (`onWheel`) gửi thẳng `e.deltaY` (DOM dương = cuộn xuống) sang Host `MouseWheel`, trong khi Windows `SendInput(MOUSEEVENTF_WHEEL)` quy ước dương = cuộn lên (`WHEEL_DELTA > 0`).
  - Tạo hàm dùng chung `domScrollToHostWheel` và `wheelEventToHostDelta` trong `web/src/input/wheel.ts` (chuẩn hoá `deltaMode` pixel/line/page và quy đổi dấu sang `WHEEL_DELTA` Windows); cả `onWheel` (áp dụng cho mọi chế độ Pad/Chạm/Zoom và Windows Chrome) lẫn cuộn 2 ngón trong `touch.ts` đều đi qua `domScrollToHostWheel`.
- **Phím số từ bàn phím Bluetooth trên Android (`web/src/input/virtual-keyboard.ts`, `ime.ts`, `viewer-screen.tsx`):**
  - Bổ sung `resolvePhysicalKey` dùng `asciiCharToKeySpec` + bảng tên phím + fallback `keyCode` khi `e.code` rỗng hoặc `"Unidentified"` (vd `code=""`, `key="1"`, `keyCode=49` → `Digit1`); bỏ qua khi `isComposing=true`, `keyCode=229`, `key="Process"` hoặc ký tự ngoài ASCII trong ô IME.
  - Bàn phím vật lý luôn gửi scancode ngay cả khi ô `<textarea>` IME ẩn đang focus (capture listener ở `window` + kiểm tra `e.defaultPrevented` trong `ime.ts` tránh gửi trùng `Backspace`/`Enter`/`Tab`; chỉ chừa các `<input>`/`<textarea>` khác của modal).
- **Gộp nút (`viewer-screen.tsx`):** Gộp hai nút `ⓘ` (thông số) và `⏱` (đo độ trễ) trên thanh lệnh thành một nút duy nhất **`Thông số`**; bật lên là hiện overlay kèm đo độ trễ, tắt là tắt cả hai.
- **Rà clipboard nội bộ — Kết luận: KHÔNG CÓ LỖI:**
  - Chỉ duy nhất `host/internal/clipboard/clipboard_windows.go` gọi Win32 clipboard API (`OpenClipboard`/`CloseClipboard`/`AddClipboardFormatListener`). Tiến trình `service`, `tray`, `localui`/`webui` (app nhúng `127.0.0.1`) không mở clipboard Windows.
  - `agent` (`host/internal/agent/agent_windows.go`) khởi tạo `active=false`, `clipWatcher=nil`; chỉ gọi `StartWatcher` khi `service` gửi `set_active=true` lúc có phiên WebRTC hoạt động và gọi `Stop()` (`RemoveClipboardFormatListener`) ngay khi đóng phiên cuối (`set_active=false`). Tương tự trong `run-console` (`main.go`) và `ViewerScreen` (`ctlState === 'open'`).
  - `Watcher` (`clipWndProc` + `ReadText`) kiểm tra `IsClipboardFormatAvailable(CF_UNICODETEXT)` (`HasUnicodeText()`) trước khi mở clipboard nên bỏ qua hoàn toàn các định dạng nhị phân (AutoCAD/Blender); mọi `OpenClipboard`/`CloseClipboard` trong `readUnicodeUnits`/`WriteText`/`SnapshotAllFormats`/`RestoreAllFormats` đều khoá `runtime.LockOSThread()` + `defer runtime.UnlockOSThread()` + `defer CloseClipboard` và cấp phát bộ nhớ ngoài vùng khoá (< vài ms).
  - Xác minh bằng `go test -count=1 ./internal/clipboard/...` (thêm `TestClipboardBinaryOnlyFormatSkipped`): **PASS 100%**.
