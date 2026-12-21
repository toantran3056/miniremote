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

---

## 2026-11-29 — Phase 3.1: Tối ưu độ trễ, tốc độ mã hoá & Sửa UPnP

1. **So sánh OpenH264 (trước vs sau tối ưu 1080p trên i7-11800H):**
   - Trước (single slice + `SCREEN_CONTENT_REAL_TIME` + `bEnableSceneChangeDetect=true`): **~15.10 ms/frame** (synthetic) và tụt xuống ~7 FPS trên video YouTube 1080p thực tế.
   - Sau (4 slices `SM_FIXEDSLCNUM_SLICE`, `iMultipleThreadIdc=4`, `LOW_COMPLEXITY`, tắt `bEnableSceneChangeDetect`/`bEnableBackgroundDetection`/`bEnableAdaptiveQuant`):
     - `CAMERA_VIDEO_REAL_TIME` + Motion 1080p: **0.88 ms/frame**
     - `SCREEN_CONTENT_REAL_TIME` + Motion 1080p: **1.23 ms/frame**
     - `CAMERA_VIDEO_REAL_TIME` + Office text 1080p: **4.25 ms/frame**
     - `SCREEN_CONTENT_REAL_TIME` + Office text 1080p: **9.31 ms/frame**
   - **Quyết định:** Dùng mặc định `CAMERA_VIDEO_REAL_TIME` + 4 slices (`SM_FIXEDSLCNUM_SLICE`) vì nhanh gấp 1.4×–2.2× trên cả hai loại nội dung mà vẫn giữ sắc nét ở Constrained Baseline.
2. **Media Foundation Hardware H.264 (`host/internal/encode/mf_h264*`):**
   - Đã triển khai đầy đủ interface `Encoder` với `CODECAPI_AVLowLatencyMode`, `CBR`, `BPictureCount=0`, Constrained Baseline CAVLC, tự kiểm thử lúc khởi động.
   - Đo thực tế trên máy này: `Intel® Quick Sync Video H.264 Encoder MFT (HW)` chạy qua CPU-memory NV12 copy mất **37.86 ms/frame** (do copy RAM→GPU + pacing của MFT), chậm hơn 4-slice OpenH264 (`0.88–4.25 ms/frame`). Do đó `NewBestEncoder` tự đo 3 frame lúc khởi động: chỉ chọn HW MFT khi `< 15 ms/frame`, ngược lại tự chuyển sang 4-slice OpenH264 (sau này nếu nâng cấp cấp phát D3D11 surface trực tiếp cho GPU encoder thì sẽ tự kích hoạt).
3. **Pipeline không hàng chờ (Latest-Frame-Wins) + Mốc thời gian thật:**
   - Tách Capture và Encode ra 2 goroutine qua 1 khe duy nhất (frame cũ chưa kịp mã hoá bị ghi đè, không xếp hàng); `Duration` của `media.Sample` = thời gian thật giữa 2 lần capture.
   - Tự hạ độ phân giải theo bậc `1080p → 900p → 720p` nếu `encMs + convMs > ngân sách frame` trong 2 giây liên tiếp, và tăng lại sau 5 giây dư tải.
4. **Sửa UPnP 3 nhánh + Kiểm chứng STUN từ đúng cổng map:**
   - Router Deco trả `GetExternalIPAddress = ""` nhưng `AddPortMapping` vẫn mở được cổng UDP 51250 thật ra Internet (`116.108.185.34:51250`, đã xác minh khớp bằng STUN từ chính socket đó). Nhờ đó Host công bố candidate `srflx 116.108.185.34:51250` giúp iPhone 5G nối thẳng P2P mà không cần cấu hình modem/router.
5. **Controller (`viewer.tsx`):**
   - Đọc mã khối đo độ trễ trong `requestVideoFrameCallback` (Safari ≥ 15.4 / Chrome / Edge) để chính xác theo khung hình hiển thị.
   - Overlay hiển thị thêm `jitterBufferDelay / jitterBufferEmittedCount`, trạng thái hỗ trợ `jitterBufferTarget` của trình duyệt, và dòng `Host:` chi tiết từng khâu (`cap`, `conv`, `enc`, `fps chụp/mã hoá`, `bỏ`, `encoder`).

---

## 2026-11-29 — Kết luận dứt điểm đường 5G (A5) & Quyết định Phase 4

1. **Kết luận chẩn đoán đường 5G — Trường hợp (2) (Double-NAT chặn chiều vào):**
   - Chạy kiểm thử RFC 5780 (`CHANGE-REQUEST`) từ chính cổng UDP `51250` đã mở UPnP trên Deco (`stun.freeswitch.org:3478`):
     - `Inbound : Chiều vào: BỊ CHẶN (Address-and-Port-Dependent Filtering; có thể có 2 lớp NAT)`
   - **Kết luận:** UPnP chỉ mở được trên router trong (TP-Link Deco `192.168.68.1`), còn modem/NAT lớp ngoài vẫn lọc chiều vào (`Address-and-Port-Dependent`). Kết hợp với CGNAT của mạng 5G, hai đầu không thể đục NAT trực tiếp nếu không can thiệp modem.
   - **Quyết định theo nguyên tắc "Bật là chạy" & A5(2):** Không cố thêm các mẹo phá NAT vô ích và không yêu cầu người dùng chỉnh modem/router; giữ nguyên hộp thoại xin phép dùng máy chủ trung gian Metered.ca sau 8 giây (đã bổ sung nút **Copy log chẩn đoán** ngay trong hộp thoại).
2. **Tách chế độ phóng to/kéo xem cục bộ (Zoom) khỏi cử chỉ chuột cảm ứng (Phase 4 B3):**
   - Trên màn hình cảm ứng, nút chuyển chế độ trên toolbar xoay vòng **Pad** (trackpad, mặc định điện thoại) → **Chạm** (chạm trực tiếp, mặc định tablet) → **Zoom** (pinch-zoom + kéo xem cục bộ + double-tap reset).
   - **Lý do:** Trong chế độ Trackpad, 2 ngón được dùng cho click phải và cuộn trang nên tách riêng chế độ `Zoom` giúp không bao giờ bị xung đột cử chỉ.
3. **Bàn phím ảo tiếng Việt (Telex/VNI) trên iOS/Android:**
   - Dùng `<textarea>` ẩn với 1 ký tự khoảng trắng sentinel (`' '`) để phím Backspace luôn phát sự kiện kể cả khi ô nhập đang rỗng, kết hợp `compositionstart`/`compositionend` + `beforeinput`/`input` gửi văn bản đã chốt qua `{t:"text"}` → `KEYEVENTF_UNICODE` (hỗ trợ cả surrogate pair emoji).

---

## 2026-11-29 — Kết quả thí nghiệm mạng thực tế & Quyết định Phase 4.1

1. **Kết quả thí nghiệm mạng thực tế (1 lớp NAT vs 2 lớp NAT):**
   - **Host nối Wi-Fi modem nhà mạng (1 lớp NAT + UPnP trên modem):**
     - iPhone Wi-Fi modem → kết nối trực tiếp OK.
     - iPhone 5G → kết nối trực tiếp OK (không cần TURN).
     - iPhone Wi-Fi router con TP-Link Deco (`192.168.68.x`, cắm sau modem) → ban đầu không kết nối được do Host quảng bá candidate `.local` (mDNS).
   - **Host nối Wi-Fi Deco (2 lớp NAT):** 5G không nối thẳng được do modem ngoài chặn chiều vào (đã xác minh ở A5). Chấp nhận và giữ hộp thoại trung gian Metered.ca.
   - **Khuyến nghị (không bắt buộc):** Nối Host vào modem nhà mạng (Wi-Fi modem hoặc dây LAN) — đã ghi 1 câu ngắn vào mục "Mẹo mạng" trong `README.md`.
2. **Đổi mDNS sang `MulticastDNSModeQueryOnly` trên Host (`host/internal/peer/session.go`):**
   - Chuyển Pion ICE từ `MulticastDNSModeQueryAndGather` sang `MulticastDNSModeQueryOnly`: Host vẫn phân giải được `.local` từ trình duyệt (cùng subnet), đồng thời gửi host candidate bằng IPv4 LAN thật (`192.168.1.x`) để Controller ở subnet con (như sau Deco `192.168.68.x`) có thể gửi STUN Binding Request tới trực tiếp (tạo cặp `host` ↔ `prflx` qua NAT của Deco mà không cần TURN).
3. **Sửa DXGI Desktop Duplication trên laptop hybrid 2 GPU (`host/internal/capture/`):**
   - Trên máy Intel UHD Graphics + NVIDIA RTX 3050 Ti, `D3D11CreateDevice` mặc định hoặc thiếu desktop handle gây lỗi `E_ACCESSDENIED (0x80070005)` khiến capture tụt về GDI.
   - Sửa bằng cách: (a) gắn luồng capture vào input desktop (`OpenInputDesktop` + `SetThreadDesktop`), (b) duyệt `IDXGIFactory1::EnumAdapters1` chọn đúng adapter đang lái màn hình chính (`AttachedToDesktop` chứa `(0,0)` — Intel UHD Graphics), (c) gọi `D3D11CreateDevice(adapter, D3D_DRIVER_TYPE_UNKNOWN, D3D11_CREATE_DEVICE_BGRA_SUPPORT)`, (d) thử `IDXGIOutput5::DuplicateOutput1` rồi fallback `IDXGIOutput1::DuplicateOutput`, log rõ mã `HRESULT` nếu lỗi và giữ fallback GDI.
   - Kiểm tra `LastPresentTime == 0 && AccumulatedFrames == 0` để màn hình tĩnh trả `NoChange` (bitrate ≈ 0). Hiển thị `backend` (`dxgi`/`gdi`) trên dòng `Host:` của overlay.

---

## 2026-11-29 — Quyết định Phase 5 (Controller PWA & `mrhost.exe pair`)

1. **Tổ chức app SPA (`index.html`) + giữ URL debug:**
   - `index.html` là ứng dụng Controller chính với 4 màn hình (**Máy tính**, **Thêm máy**, **Màn điều khiển**, **Cài đặt**). Các trang `debug-signal.html` và `debug-rtc.html` được liên kết trực tiếp trong mục **Chẩn đoán** của Cài đặt và vẫn giữ URL cũ; `viewer.html` render lại cùng app chính để tránh trùng lặp mã.
   - Lazy-load `qr-scanner` chỉ khi bấm **Quét mã QR bằng camera** để giữ phần UI chính nhỏ gọn (`app.js` 16.34 KB gzip, không thêm thư viện UI ngoài).
2. **Presence nhẹ, xác thực bằng chữ ký Ed25519:**
   - Host phát presence 1 lần sau 2 giây kể từ lúc khởi động, sau đó tối đa 1 lần/30 giây. Controller xác thực chữ ký Ed25519 của `env.from` (không cần giải mã `box`), coi máy là Offline sau **90 giây** không thấy tín hiệu, nhưng vẫn luôn cho phép bấm **Kết nối** thử.
3. **`mrhost.exe pair` không cần khởi động lại Host:**
   - Token ghép nối 1 lần (hết hạn 10 phút) được ghi nguyên tử vào `%ProgramData%\MiniRemote\pair_token.json`. Khi chạy `mrhost.exe pair` ở cửa sổ khác, tiến trình `run-console` đang chạy sẽ tự nhận và tiêu thụ token mới ngay lập tức (dùng 1 lần).
4. **PWA cho GitHub Pages subpath (`/miniremote/`):**
   - Dùng `vite-plugin-pwa` (`registerType: 'prompt'`) với `start_url: './'`, `scope: './'`, bộ icon PNG `192`, `512`, `maskable-512`, `apple-touch-icon-180` và xử lý `env(safe-area-inset-*)` cho tai thỏ / thanh home trên iOS.

---

## 2026-11-29 — Quyết định Phần A & Phase 6 (Bỏ TURN, Bỏ mật khẩu chủ, Bảo mật & Local UI)

1. **Bỏ hoàn toàn máy chủ trung gian (TURN / Metered.ca) — Quyết định người dùng (A2):**
   - P2P trực tiếp (STUN công cộng + UPnP/NAT-PMP + IPv6) đã hoạt động trên mọi tổ hợp mạng thực tế; không muốn lưu lượng đi qua bên thứ ba.
   - Đã xoá toàn bộ `host/internal/turn/`, `host/internal/config/usage.go`, `web/src/ui/relay-modal.tsx`, cờ `allowRelay`/`forceRelay`, mục TURN trong `config.example.json`, `diag --rtc` và Cài đặt. `config.json` cũ có mục `turn` được bỏ qua im lặng (không lỗi).
2. **Sửa lỗi xoay màn hình iOS không bấm được toolbar (A1):**
   - Nguyên nhân thật: trên iOS WebKit PWA, `position: fixed; left: 50%; transform: translateX(-50%)` + `backdrop-filter` trên toolbar kết hợp với lớp `<video>` có `transform` khiến vùng hit-test bị lệch/mất sau khi xoay ngang↔dọc, cộng với `visualViewport` & `env(safe-area-inset-*)` cập nhật trễ sau `orientationchange`.
   - Sửa bằng wrapper flex toàn chiều ngang (`toolbarWrap`, `zIndex: 1000`, `pointerEvents: none`) bọc pill toolbar (`pointerEvents: auto`, bỏ `transform: translateX(-50%)`, chặn nổi bọt `touchstart`/`pointerdown`), gán `zIndex: 1` cho stage, và lắng nghe `resize` + `orientationchange` (+ delay 150ms/350ms) + `visualViewport.resize` để kẹp vị trí nút nổi `☰` theo safe-area (`clampFabPosition`).
3. **Thay "Ghép nối từ xa bằng mật khẩu chủ" bằng "Mời thiết bị mới từ thiết bị đã ghép nối" (Phase 6):**
   - **Lý do:** Trao đổi challenge/response qua relay công cộng cho phép người ngoài thu thập và dò mật khẩu offline nếu không triển khai PAKE; quá phức tạp so với nhu cầu thực tế.
   - **Cơ chế mới:** Trong phiên WebRTC đã xác thực, Controller gửi `{t:"invite"}` qua `ctl` → Host sinh `pairToken` dùng 1 lần (10 phút), trả `{t:"invited", code, exp}` và ghi nhật ký thiết bị nào đã mời thiết bị nào. Đồng thời hỗ trợ xem/thu hồi thiết bị tin cậy qua `{t:"peers_list"}` / `{t:"peer_revoke"}` và trang quản lý local (`localui`).
4. **Bảo mật Host (DPAPI + ACL + Tray + LocalUI):**
   - Khoá Host lưu bằng Windows DPAPI (`CryptProtectData`, `CRYPTPROTECT_LOCAL_MACHINE`) trong `identity.dpapi` với ACL chỉ cấp cho `SYSTEM`, `Administrators` và user hiện tại; tự động chuyển đổi `identity.json` cũ sang `identity.dpapi` rồi xoá file plaintext cũ.
   - Tray icon viết bằng Win32 API thuần (`Shell_NotifyIconW`, không phụ thuộc thư viện ngoài), mở `localui` (`127.0.0.1:<random-port>/?token=<random>`) có kiểm tra `Host` header (chống DNS rebinding), `Origin` và token (403 nếu sai).

---

## 2026-11-29 — Quyết định Phase 6.1 (Sửa Jitter Buffer > 1s, Cache Encoder, Preset 60fps & Tinh gọn UI)

1. **Bỏ kẹp trên `Duration` RTP + giữ nhịp 1 giây khi màn hình tĩnh (`host/internal/peer/streamer.go`):**
   - Nguyên nhân jitter buffer vọt > 1300 ms ở Phase 6: kẹp trên `Duration <= 100ms` khiến khi màn hình tĩnh > 500ms, RTP timestamp chạy chậm hơn wall-clock → bộ thu ước lượng jitter tăng vọt và bộ giải mã "ngủ quên".
   - Khắc phục: bỏ hoàn toàn chặn trên (`ComputeSampleDuration` dùng đúng khoảng cách wall-clock thực, chỉ giữ sàn `1ms`), gửi 1 P-frame giữ nhịp rất nhỏ mỗi 1 giây khi màn hình đứng yên, và phía Controller tự hồi phục (`jitterBufferTarget = 0` + xin keyframe sau 2s > 150ms; ICE restart nếu kéo dài 6s).
2. **Lưu kết quả benchmark encoder vào `config.json`:**
   - Benchmark 1 lần đầu (4 frame sau 1 frame warmup) rồi lưu `encoder.preferred` + `encoder.reason` vào `config.json` để mọi phiên sau chọn nhất quán (không còn lúc QSV HW lúc OpenH264 SW) và hiện rõ lý do trên overlay.
3. **Bộ preset tốc độ cao & mặc định 720p60 trên điện thoại:**
   - Đổi thành 5 mức: `Siêu nhanh (540p60)`, `Nhanh (720p60)` (mặc định điện thoại), `Cân bằng (900p45)`, `Nét (1080p30)`, `Tự động` (chọn theo kích thước màn hình), lưu riêng cho từng máy trong IndexedDB. Giảm DXGI grab timeout xuống `8ms` khi target ≥ 45 fps.
4. **Chống lệch điểm chạm sau xoay trên iPhone PWA:**
   - Khoá `body.mr-viewing` (`position: fixed; inset: 0; height: 100dvh; overflow: hidden`), gọi `window.scrollTo(0, 0)` sau xoay, portal thanh lệnh & nút `☰` trực tiếp ra `document.body` (không nằm trong phần tử có `transform`/`filter`), và bổ sung chế độ debug **"Hiện điểm chạm"** trong `Cài đặt › Nâng cao`.

---

## 2026-11-29 — Quyết định Việc 0 & Phase 7 (Trackpad đồng đều, Clipboard & Truyền tệp)

1. **Độ nhạy Trackpad đồng đều 2 trục theo pixel Host (`web/src/input/touch.ts`):**
   - Trước đây chia `dx/stageRect.width` và `dy/stageRect.height` khiến khi cầm điện thoại dọc, rê dọc chậm gần 4× rê ngang.
   - Đã chuyển sang dùng 1 hệ số chung theo pixel màn hình Host (`hostPxPerTouchPx = 3.0 * sensitivity * accel`), quy đổi độc lập sang `0..65535` theo `videoW`/`videoH`. Kết quả giống hệt nhau trên cả trục X/Y và ở cả dọc lẫn ngang; thêm thanh độ nhạy `0.5×–3.0×` lưu theo thiết bị.
2. **Truyền tệp qua DataChannel riêng cho từng file (`file-<id>`, `fget-<id>`) + giới hạn iOS:**
   - Controller mở DataChannel ordered/reliable riêng cho mỗi lần truyền (không cần renegotiate SDP, không chặn `ctl`/`mouse`), tối đa 2 tệp đồng thời, phần còn lại xếp hàng.
   - **Giới hạn dung lượng trên iOS Safari / PWA:** OPFS (`navigator.storage.getDirectory()`) cho phép ghi stream từng chunk mà không giữ nguyên tệp trong RAM, nhưng khi kết thúc để mở Share Sheet (`navigator.share({ files: [File] })`) iOS vẫn phải truyền handle tệp cho extension chia sẻ và WebKit giới hạn quota/bộ nhớ thực tế khoảng ~200–300 MB. Do đó Controller cảnh báo người dùng trước khi tải tệp `> 200 MB` trên iOS/iPadOS; trên Windows Chromium dùng `showSaveFilePicker` ghi stream trực tiếp ra đĩa (hỗ trợ 2 GB+).
3. **Ưu tiên video khi truyền tệp:**
   - Khi FPS mã hoá video tụt > 30% so với FPS chụp, Host tự chèn pacing nhỏ (`8 ms`/chunk) cho luồng gửi tệp để hình ảnh vẫn mượt; người dùng có thể bật công tắc **"Ưu tiên truyền file"** (`{t:"fprio", enabled:true}`) để tắt giới hạn này.

---

## 2026-11-29 — Quyết định Phase 8 (Windows Service 3 tiến trình, ACL Named Pipe & Impersonation)

1. **ACL cho 2 Named Pipe nội bộ (`host/internal/ipc/pipe_windows.go`):**
   - **Agent pipe (`\\.\pipe\MiniRemote-agent-<sessionId>`):** SDDL `D:P(A;;GA;;;SY)` (chỉ `NT AUTHORITY\SYSTEM`, chặn remote client `PIPE_REJECT_REMOTE_CLIENTS`) + kiểm chứng đường dẫn tệp thực thi client (`GetNamedPipeClientProcessId` + `QueryFullProcessImageNameW` phải khớp đúng `mrhost.exe`). Mọi người dùng thường và tiến trình khác trên máy hoàn toàn không thể kết nối vào kênh video/input.
   - **Tray pipe (`\\.\pipe\MiniRemote-tray`):** SDDL `D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;IU)` (chỉ `SYSTEM`, `Administrators` và `Interactive Users` đang đăng nhập tại chỗ, chặn remote client) + kiểm chứng đường dẫn client phải là đúng `mrhost.exe`. Chỉ phục vụ 3 lệnh không leo thang đặc quyền (`get_status`, `get_localui_url`, `disconnect`) và nhận sự kiện hiển thị thông báo khay hệ thống.
2. **Bảo vệ thư mục dữ liệu & Mạo danh quyền người dùng khi đọc/ghi tệp:**
   - Khi chạy `mrhost.exe install`, `%ProgramData%\MiniRemote` được siết ACL còn `SYSTEM + Administrators` (`D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)`).
   - Khi Service (LocalSystem) xử lý `ls`, `fstart`, `fend`, `fget`, nó dùng `WTSQueryUserToken` + `ImpersonateLoggedOnUser` (trên thread đã `LockOSThread` và luôn `RevertToSelf`) + `GetUserProfileDirectoryW` để thao tác đúng quyền NTFS và đúng thư mục `Desktop/Documents/Downloads` của người dùng đang đăng nhập. Nếu đang ở màn hình đăng nhập (chưa có user), trả rõ `"Cần đăng nhập Windows để dùng tính năng này"`.
3. **Bật `SoftwareSASGeneration = 3` có hoàn tác sạch:**
   - `mrhost.exe install` lưu lại trạng thái trước đó vào `%ProgramData%\MiniRemote\.sas_by_miniremote` nếu MiniRemote là bên thay đổi giá trị Registry `SoftwareSASGeneration`, để `mrhost.exe uninstall` khôi phục lại y nguyên.
4. **Dùng chung `VideoStreamer` & `ComputeSampleDuration` qua `LatestVideoSlot`:**
   - `mrhost.exe agent` tái sử dụng trực tiếp `peer.VideoStreamer` (bật `FollowInputDesktop` và `SetFrameSink`), gửi frame kèm timestamp chụp thực qua pipe; `service` đẩy qua `LatestVideoSlot` (1 slot latest-frame-wins, ưu tiên giữ keyframe) rồi ghi vào `TrackLocalStaticSample` bằng `ComputeSampleDuration` theo wall-clock thực để giữ nguyên độ trễ thấp và jitter buffer `< 40 ms` của Phase 6.1.
5. **Thứ tự Impersonation & Clipboard gần như tự động (v0.8.1 – v0.8.3):**
   - `WithSessionUserImpersonation` phải gọi `WTSQueryUserToken` và `GetUserProfileDirectoryW` **trước** khi gọi `ImpersonateLoggedOnUser` (vì sau khi mạo danh user thường, luồng không còn đặc quyền `SE_TCB_NAME` để gọi `WTSQueryUserToken`), sau đó mới `LockOSThread` → `ImpersonateLoggedOnUser` → chạy callback với `profileDir` → `RevertToSelf` → `UnlockOSThread`.
   - **Giới hạn iOS đối với đọc clipboard:** iOS bắt buộc hiển thị bong bóng xác nhận **"Dán"** của hệ thống mỗi khi web app/PWA gọi `navigator.clipboard.readText()`; không thể tự động hoàn toàn không cần chạm. Controller gọi `readText()` đồng bộ ngay trong `pointerup`/`click` đầu tiên sau khi quay lại app (`visibilitychange`/`pageshow`/`focus`), ẩn nút Dán trên Windows (nơi đồng bộ tự động 2 chiều) và chuyển nút Dán + Lịch sử vào menu phụ `⋯` trên điện thoại.
6. **Đồng bộ `fend` giữa 2 DataChannel & E2E Playwright trên Windows (v0.8.3):**
   - Vì chunk truyền trên `file-<id>`/`fget-<id>` còn `fend` truyền trên `ctl` (2 luồng SCTP độc lập), `fend` có thể tới trước các chunk cuối gây `sha256 mismatch`. Đã sửa bằng cách xả `bufferedAmount === 0` ở bên gửi, gửi kèm `bytes` + `chunks` trong `fend`, và bên nhận chờ đủ byte/chunk trước khi băm & đổi tên.
   - **Playwright E2E trên Windows:** bản WebKit của Playwright trên Windows (WinCairo) không biên dịch `RTCPeerConnection`, nên E2E trên WebKit kiểm tra UI + IndexedDB + ghép nối signaling thật còn WebRTC full chạy trên Chromium (Safari WebRTC test thủ công trên iPhone). Khi Chromium chạy xong bước dọn thư mục tạm trên Windows thỉnh thoảng bị kẹt `EPERM`, nên `web/e2e/run-e2e.mjs` cho phép `taskkill /T /F` sau 5 giây kể từ khi mọi test đã báo kết quả (`workers: 1`, tệp lớn nhất `10 MB`, `globalTimeout` 5 phút).

---

## 2026-11-30 — Quyết định Phần A & Phase 9 (Bàn phím 2 chế độ, TWCC+GCC, Con trỏ riêng, Encoder)

1. **Bàn phím 2 chế độ cho di động (`web/src/input/virtual-keyboard.ts`, `web/src/ui/pc-keyboard.tsx`):**
   - Tách rõ **Bàn phím máy tính** (tự vẽ QWERTY US gửi scancode vật lý, tự động bật ở `Winlogon` để gõ mật khẩu/PIN) và **Bàn phím điện thoại** (dùng `<textarea>` luôn tồn tại trong viewport và gọi `focus()` đồng bộ ngay trong sự kiện chạm để iOS luôn hiện bàn phím hệ thống; chặn `blur` trên Android và định vị thanh phím đặc biệt bằng `visualViewport`).
2. **Con trỏ chuột riêng ở `Default`, giữ con trỏ trong frame ở `Winlogon`:**
   - Ở desktop `Default`, Host bỏ vẽ con trỏ vào video và truyền hình dạng PNG+hotspot (cached theo `HCURSOR`) + toạ độ qua kênh `mouse` unordered để giảm độ trễ cảm nhận ở chế độ Pad. Ở `Winlogon`/secure desktop, giữ vẽ con trỏ trong frame để đảm bảo không bao giờ mất con trỏ trên màn hình đăng nhập/UAC.
3. **Giữ OpenH264 (4-slice) làm lựa chọn mặc định khi thắng benchmark trước MF HW:**
   - Đo thực tế trên máy dev cho thấy OpenH264 (4-slice, QP `[20..40]`) mã hoá 720p60 chỉ mất `1.01–1.37 ms` (so với `13.89–14.16 ms` của Intel QSV MFT) và bitrate thấp hơn 2–10×, với heap chỉ `9.7–15.0 MB`. Tiếp tục dùng cơ chế benchmark-cache để chọn encoder nhanh nhất theo từng máy.

---

## 2026-11-30 — Quyết định Phase 10 (Đóng gói Inno Setup, Auto-Updater ký Ed25519 & Quét Defender)

1. **Inno Setup (`installer/mrhost.iss`) + tách biệt hoàn toàn logic cài đặt vào `mrhost.exe install --from-setup`:**
   - Không lặp lại logic Service/Firewall/ACL/SendTo/nguồn điện trong script Inno Setup; trình cài đặt chỉ chép `mrhost.exe`, gọi `mrhost.exe install --from-setup --name ... [--no-sleep-on-ac] [--autoupdate]` và mở `mrhost.exe open-ui` (tự hiển thị QR ghép nối) sau khi hoàn tất.
   - Bổ sung `installer/Vietnamese.isl` (UTF-8) để giao diện cài đặt tiếng Việt hoạt động sẵn trên mọi máy có Inno Setup 6 (kèm English).
   - **Tuân thủ giấy phép Cisco OpenH264:** tuyệt đối không đóng gói `openh264-*.dll` vào `MiniRemote-Setup-*.exe`. `mrhost.exe install` tải trực tiếp từ `https://ciscobinary.openh264.org/openh264-2.7.0-win64.dll.bz2` và kiểm tra đúng SHA-256 (`0ef5e7f3...`). Nếu cài khi offline, cài đặt vẫn hoàn tất bình thường và `service` tự thử tải lại mỗi 30 phút (trong lúc đó tự rơi về Media Foundation HW encoder).
2. **Tự động cập nhật an toàn có chữ ký Ed25519 (`host/internal/updater/`):**
   - Dùng cặp khoá Ed25519 phát hành riêng: khoá bí mật chỉ lưu ngoài repo tại `%USERPROFILE%\.miniremote\release-key` (tạo 1 lần bằng `tools/new-release-key.ps1`, không bao giờ commit hay đưa lên GitHub Actions); khoá công khai nhúng vào `mrhost.exe` qua `//go:embed release_pubkey.txt`.
   - Service kiểm tra mỗi 12 giờ (+ jitter 0–60 phút) từ GitHub Releases (`/releases/latest/download/manifest.json` + `manifest.sig`); từ chối mọi manifest sai chữ ký, phiên bản cũ hơn, dưới `minVersion`, hoặc sai SHA-256 của bộ cài. **Không bao giờ cài khi có phiên điều khiển đang hoạt động** — tải sẵn, xác minh rồi chờ phiên kết thúc mới chạy cài đè im lặng (`/VERYSILENT /UPGRADE`, có `.old` rollback).
3. **Kết quả quét Windows Defender (MpCmdRun) — KHÔNG sử dụng kỹ thuật né AV:**
   - Ngày 2026-11-30, quét trực tiếp bằng `C:\Program Files\Windows Defender\MpCmdRun.exe -Scan -ScanType 3 -File ...`:
     - `bin\mrhost.exe` (`19,849,728` bytes, v1.0.0, có icon & VersionInfo): **0 threats** (`ExitCode=0`).
     - `dist\MiniRemote-Setup-1.0.0.exe` (`7,989,153` bytes / ~7.6 MB): **0 threats** (`ExitCode=0`).
   - Do binary cá nhân chưa ký chứng chỉ thương mại (EV/OV code signing), Windows SmartScreen có thể hiện cảnh báo `"Windows protected your PC"` — đã hướng dẫn rõ từng bước `"More info → Run anyway"` trong `README.md`.

---

## 2026-11-30 — Quyết định Phase 10.1 (Sửa lỗi `MARKED_FOR_DELETE` / `DISABLED` khi cài đè, v1.0.1)

1. **Nguyên nhân gốc khiến Setup 1.0.0 không khởi động lại được service khi cài đè:**
   - `host/internal/service/installer_windows.go` gọi `existing.Delete()` rồi `m.CreateService()` khi service đã tồn tại. Khi có tiến trình giữ handle SCM (cụ thể trên máy dev có cửa sổ `mrhost.exe update` cũ PID 5600 còn mở), Windows SCM chuyển service sang trạng thái `ERROR_SERVICE_MARKED_FOR_DELETE (1072)` kèm `START_TYPE = 4 (DISABLED)`, khiến `CreateService` thất bại và `Start-Service` cũng không chạy được; trong khi Inno Setup `[Run]` cũ không kiểm tra mã thoát của `install --from-setup`.
   - **Cách sửa dứt điểm:** không bao giờ xoá-tạo-lại service khi cài đè! Nếu `m.OpenService(ServiceName)` thành công, dùng `existing.UpdateConfig(...)` tại chỗ (`StartType = mgr.StartAutomatic`, `ErrorControl = mgr.ErrorNormal`, `BinaryPathName`, `LocalSystem`). Trong `installer/mrhost.iss`, chạy `mrhost.exe install --from-setup` và `mrhost.exe wait-running --timeout 20` trong `CurStepChanged(ssPostInstall)`, kiểm tra mã thoát `0`, tự rollback `.old` và báo lỗi kèm đường dẫn `install.log`/`setup.log` nếu thất bại.
2. **Xác định user đăng nhập không cần quyền `SE_TCB_NAME` (`host/internal/winutil/winutil_windows.go`):**
   - Chuyển `HasLoggedInUser` sang `WTSQuerySessionInformationW(WTSUserName + WTSConnectState)` để `mrhost.exe status` từ PowerShell Admin/user thường báo đúng `đăng nhập: true` (thay vì `WTSQueryUserToken` chỉ gọi được từ `LocalSystem`).
3. **Trải nghiệm mở trực tiếp & lối tắt:**
   - Chạy `mrhost.exe` không tham số (double-click hoặc từ Start Menu/Desktop) sẽ mở trang quản lý local nếu service đang chạy, hoặc hiện hộp thoại hỏi khởi động lại dịch vụ (tự nâng quyền UAC). Bấm đúp icon khay hệ thống mở ngay trang quản lý. `[Run]` sau Setup dùng `postinstall runasoriginaluser nowait` gọi `open-ui --pair --wait 15`.

---

## 2026-11-30 — Quyết định Phase 10.2 (Gia cố bảo mật chuỗi cung ứng & App, v1.1.0)

1. **Khoá Controller WebCrypto `extractable: false` tương thích ngược 100% giao thức NaCl (`web/src/crypto/webcrypto.ts`, `store.ts`):**
   - Dùng WebCrypto `Ed25519` (`sign`) + `X25519` (`deriveBits`) kết hợp `hsalsa20ZeroNonce` thuần TS rồi gọi `nacl.box.after` / `nacl.box.open.after`: giữ nguyên hoàn toàn định dạng gói tin với Go `nacl/box` (test vector chéo Go↔TS giữ nguyên 100% PASS) trong khi byte khoá bí mật không bao giờ có thể bị trích xuất từ IndexedDB.
   - Bọc lưu `CryptoKey` vào IndexedDB bằng `try/catch` để fallback sạch về legacy trên engine không hỗ trợ structured-clone `CryptoKey` (như WinCairo WebKit); thiết bị cũ đã ghép nối tự động xoay khoá (`key_rotate` có chữ ký chứng minh sở hữu khoá mới) qua phiên WebRTC đã xác thực mà không cần ghép nối lại.
2. **CSP chặt & loại bỏ hoàn toàn `dangerouslySetInnerHTML` (`web/index.html`, `host-manage-modal.tsx`):**
   - Áp dụng `<meta http-equiv="Content-Security-Policy">` với `script-src 'self'`, `connect-src` giới hạn đúng 7 relay/broker mặc định (+ `ws://127.0.0.1:*` cho E2E cục bộ), `object-src 'none'`, `base-uri 'none'`.
   - Thay `dangerouslySetInnerHTML` duy nhất còn lại (hiển thị mã QR SVG từ Host) bằng `<img src="data:image/svg+xml;charset=utf-8,...">` để trình duyệt không bao giờ thực thi script trong SVG.
3. **Chuỗi cung ứng npm / Go / GitHub Actions:**
   - Ghim toàn bộ 5 GitHub Actions trong `.github/workflows/pages.yml` theo full 40-char commit SHA, quyền mặc định `contents: read`, chỉ job `deploy` có `pages: write` + `id-token: write`, thêm `.github/dependabot.yml`.
   - `web/.npmrc` bật `ignore-scripts=true` & `save-exact=true` (kiểm chứng toàn bộ 440 gói cài/build Vite+Vitest+PWA sạch với `ignore-scripts=true`, 0 ngoại lệ), thêm `npm audit signatures` (440/440 verified) và `govulncheck ./...` (`GOFLAGS=-mod=readonly`).
   - Nâng `github.com/gorilla/websocket` từ `v1.5.3` lên `v1.5.4-0.20240701034025-d67f41855da4` để vá triệt để `GO-2026-6278` (`govulncheck` sạch 0 lỗ hổng).
4. **Khoá phát hành mã hoá mật khẩu & chuyển giao khẩn cấp (`host/internal/updater/keyenc.go`, `manifest.go`):**
   - Mã hoá `%USERPROFILE%\.miniremote\release-key` bằng `scrypt (N=32768,r=8,p=1)` + `AES-256-GCM`; hỗ trợ nhiều khoá công khai và trường `handover` ký bởi khoá cũ để xoay khoá khẩn cấp không làm đứt auto-update. Ghi đầy đủ mô hình mối đe doạ và quy trình trong `SECURITY.md`.

---

## 2026-11-30 — Quyết định Phase 11.1 (Sửa lỗi ICE khi UPnP bật + Dual-Stack IPv6, Chẩn đoán 3 lần thử & Presence ổn định, v1.1.1)

1. **Nguyên nhân thật gây lỗi ICE thất bại trên máy ở mạng có UPnP + IPv6 (`host/internal/peer/session.go`, `service_windows.go`):**
   - Trong Pion WebRTC v4, gọi `se.SetNAT1To1IPs(..., webrtc.ICECandidateTypeSrflx)` **đồng thời** với `ICEServers: STUNServers` vi phạm quy định của Pion (gây xung đột thu thập STUN `srflx` và bỏ qua hole-punching thực trên máy có UPnP thành công, trong khi máy không có UPnP vẫn kết nối bình thường). Đồng thời `ICEUDPMux` trước đây chỉ bind `udp4`, vô hiệu hoá hoàn toàn IPv6 công khai dù máy có dual-stack IPv6 (RTT ~22–25 ms).
   - **Cách sửa:** bỏ `SetNAT1To1IPs` (Pion tự thu thập STUN `srflx` ngay trên socket `ICEUDPMux` cố định nên vừa dùng đúng cổng UPnP vừa đục lỗ NAT chuẩn), và nâng `ICEUDPMux` lên **dual-stack IPv4 + IPv6** (`ice.NewMultiUDPMuxDefault(mux4, mux6)`).
2. **Chẩn đoán đầy đủ 2 phía & không mất candidate khi thất bại:**
   - Controller chụp `collectIceDiagnostics(pc)` vào `attemptSnapshots` **trước** khi đóng `PeerConnection` ở mỗi lần thử (1/2/3) để "Copy log chẩn đoán" luôn đầy đủ candidate/pair của cả 3 lần thử.
   - Khi ICE thất bại hoặc lỗi tạo phiên/answer, Host gửi `host_ice_diag` (candidate đã che một phần IP public, UPnP, STUN, `receivedStunBinding`, `udpBlocked`) hoặc `session_error` qua signaling đã mã hoá; `diag --rtc` báo rõ `"UDP ra Internet: BỊ CHẶN"` nếu 0 STUN phản hồi.
3. **Trạng thái Online ổn định, Presence Offline tức thì & Tray Tạm ngưng:**
   - Presence dùng trường `to` được ký Ed25519: `""` (`online`), `"presence:paused"` (`paused`), `"presence:offline"` (`offline`, gửi trước khi dừng service/tắt máy). Controller kiểm tra chữ ký, cửa sổ 2 phút, chống trùng `id` và đơn điệu tăng `ts`; hiển thị ổn định `"● Đang online"` (< 90s, không đếm giây) và `"○ Offline · lần cuối X phút/giờ trước"`.
   - Tray thêm mục `"Tạm ngưng nhận kết nối"` / `"Tiếp tục nhận kết nối"` và đổi tooltip thành `"MiniRemote chạy ngầm – tắt icon không tắt dịch vụ"`.

---

## 2026-11-30 — Quyết định Phase 11.2 (Nguyên tắc xác minh thực tế, `version.json`, Offline tức thì, Firewall IPv6 & App Controller nhúng trên Windows, v1.2.0)

1. **Nguyên tắc bắt buộc về xác minh trước khi báo xong:**
   - **Không bao giờ** báo một tính năng là "đã xong" nếu chưa kiểm tra trực tiếp trên bản build/deploy thật (qua E2E, `selftest`, kiểm tra HTTP thật hoặc thực thi binary thật). Mọi báo cáo hoàn thành đều phải ghi rõ đã xác minh từng mục bằng cách nào.
2. **Phiên bản PWA thật (`web/dist/version.json`) & hậu kiểm GitHub Pages (`.github/workflows/pages.yml`):**
   - `web/vite.config.ts` phát trực tiếp `web/dist/version.json` (`{version, buildTime, commit}`), Workbox cấu hình `NetworkOnly` cho `version.json` + `clientsClaim: true`, Controller hiển thị rõ `MiniRemote x.y.z` ở chân trang danh sách máy & Cài đặt, tự kiểm tra `version.json` với `cache: 'no-store'` khi mở/quay lại ứng dụng và hiện banner `"Có bản mới x.y.z – [Tải lại]"`.
   - Workflow `pages.yml` tự kiểm tra `https://<pages-url>/version.json` sau khi deploy và fail job nếu 404 hoặc sai phiên bản; `tools/release.ps1` tự đợi Pages deploy xong (`gh run watch`) và xác nhận `version.json` live khớp trước khi báo hoàn tất.
3. **Sửa lỗi gốc `Stop-Service` không chuyển Controller sang `Offline` (`host/internal/service/service_windows.go`):**
   - Trước đây `mux.Start(ctx)` dùng chung `ctx` với vòng chạy chính nên khi `Stop`/`Shutdown`/`PreShutdown` gọi `cancel()`, kết nối Nostr/MQTT của `mux` bị đóng **trước** khi `publishPresenceState("offline")` kịp gửi. Đã tách `muxCtx` riêng để gửi xong `presence:offline` (tối đa 2s) rồi mới dừng `mux`. Phía Controller khởi tạo trạng thái `"Đang kiểm tra..."` (không tin cache cũ) và chạy tick 5s áp dụng hết hạn 90s.
4. **Windows Firewall `profile=any` (IPv4 + IPv6) & sửa kết luận mâu thuẫn của `diag --rtc`:**
   - `addFirewallRule` dùng `profile=any` (bao phủ cả Domain/Private/Public cho IPv4 và IPv6 UDP), tự sửa lại trong cả `install` lẫn `update`; `diag --rtc` kiểm tra quy tắc tường lửa, profile đang hoạt động và GPO `AllowLocalFirewallRules`, đồng thời tách bạch kết luận khi IPv4 chiều vào bị chặn nhưng IPv6 toàn cục hoạt động. Giữ nguyên nguyên tắc không tự thêm TURN.
5. **Ứng dụng Controller nhúng sẵn trong `mrhost.exe` (`host/internal/webui/embed.go`, `http://127.0.0.1:48765/app/`):**
   - `tools/build.ps1` build Web Controller trước rồi sao chép `web/dist/*` vào `host/internal/webui/dist/` để `go:embed` đóng gói thẳng vào `mrhost.exe`.
   - Service phục vụ giao diện Controller **chỉ trên** `127.0.0.1:48765/app/` (cổng cố định trên loopback, kiểm tra chặt `Host`/`Origin`, CSP nghiêm ngặt, tắt Service Worker cập nhật mạng vì đi cùng bản Host đã ký Ed25519), tự ẩn chính máy hiện tại qua `/app/api/self-host`. Lối tắt Start Menu/Desktop `"MiniRemote – Điều khiển máy khác"` chạy `mrhost.exe open-controller` mở cửa sổ độc lập bằng `msedge --app=http://127.0.0.1:48765/app/` (fallback trình duyệt mặc định).

---

## 2026-11-30 — Quyết định Phase 11.3 (Sửa `MultiUDPMux` IPv6 đè IPv4 trên Windows, `host_ice_diag` watchdog, `vnet` NAT tests & đồng bộ phiên bản Host qua presence, v1.2.1)

1. **Nguyên nhân gốc khiến IPv4 P2P (nhà ↔ công ty) thất bại trong khi IPv6 (iPhone 5G ↔ công ty) thành công:**
   - **Lỗi `MultiUDPMuxDefault(mux4, mux6)` trên Windows (`pion/ice/v4@v4.4.9/udp_mux.go:168`):** khi truyền socket unspecified `udp4` (`0.0.0.0:port`) và `udp6` (`[::]:port`) vào `ice.NewMultiUDPMuxDefault(mux4, mux6)`, `mux6.GetListenAddresses()` trả về cả địa chỉ IPv4 lẫn IPv6 và **ghi đè** `mux4` trong `localAddrToMux`. Trên Windows, socket `udp6` mặc định bật `IPV6_V6ONLY=1` nên mọi `host` candidate IPv4 gắn vào `mux6` đều không gửi/nhận được gói IPv4; còn `srflx` do Pion `webrtc/v4` không truyền `WithUDPMuxSrflx` nên mở cổng ephemeral ngẫu nhiên mỗi lần thử (không tận dụng cổng UPnP cố định).
   - **Cách sửa (`host/internal/peer/ice_mux.go`, `session.go`):** thay bằng `peer.NewDualStackUDPMux(port, cfg, net, logger)` bind tường minh từng địa chỉ giao diện cụ thể (IPv4 LAN qua `udp4`, IPv6 global qua `udp6`) trên cùng cổng cố định `icePort`, bọc mỗi socket bằng `stunObservingPacketConn` để đếm & log STUN check/binding ở tầng gói tin (`mrhost.exe debug-ice on|off` không cần khởi động lại dịch vụ). Khi UPnP map thành công `mappedPublicIP`, dùng `SetICEAddressRewriteRules(AsCandidateType: Host, Mode: Append, Networks: [UDP4])` để gắn `<mappedPublicIP>:<icePort>` trực tiếp vào đúng socket `UDPMux` cố định mà không thay thế LAN IPv4, IPv6 global hay STUN `srflx`.
2. **Sửa nguyên nhân `host_ice_diag` không xuất hiện khi ICE thất bại:**
   - Pion mặc định cần ~30s (`5s disconnected + 25s failed`) mới chuyển `ICEConnectionStateFailed`, trong khi Controller timeout sau 20s và bỏ phiên trước khi Host kịp gửi chẩn đoán. Đã giảm ICE timeout Host xuống `5s + 12s` (~17s) kèm watchdog 15s (và gửi khi `Close()` nếu chưa từng kết nối), đồng thời Controller in rõ `"Host không gửi chẩn đoán"` nếu không nhận được.
3. **Đồng bộ phiên bản Host tức thì qua presence đã ký (`web/src/features/presence.ts`, `app.tsx`, `session.ts`):**
   - Host gắn phiên bản trực tiếp vào trường `to` được ký Ed25519 (`presence:online:v1.2.1`, `presence:paused:v1.2.1`, `presence:offline:v1.2.1`, tương thích ngược với bản cũ) và trong mọi bản tin `welcome`. Controller cập nhật ngay UI + IndexedDB khi nhận presence hoặc `welcome`, và `formatDiagLog` ưu tiên phiên bản live từ `welcome` thay vì cache cũ.

---

## 2026-11-30 — Quyết định Phase 11.4 (Nhúng `host` candidate vào SDP Answer, `UniversalUDPMuxDefault` 1 cổng cố định không còn `srflx` ephemeral, lọc IPv6 privacy & timeout Host 40s / Controller 30s, v1.2.2)

1. **Nguyên nhân Controller mất toàn bộ `host` candidate của Host (`session.go`, `web/src/rtc/session.ts`):**
   - `SetLocalDescription(answer)` phát toàn bộ `host` candidate ngay lập tức **trước** khi `SendAnswer` gửi đi; phía Controller, các candidate đến trước `answer` nằm trong `pendingRemoteCandidates`, nơi vòng `for` trong `handleAnswer` gọi `addIceCandidate` **không bọc `try/catch` từng phần tử** (một lỗi làm huỷ cả hàng đợi) hoặc bị mất burst trên relay công cộng.
   - **Cách sửa:** Host đợi ngắn tối đa 90ms sau `SetLocalDescription` để nhúng toàn bộ `host` candidate cổng cố định trực tiếp vào `LocalDescription().SDP` gửi nguyên khối cùng `answer` (và chỉ trickle các candidate còn lại sau khi `answerSent = true`); Controller bọc `try/catch` riêng từng candidate khi xả hàng đợi.
2. **Loại bỏ hoàn toàn socket `srflx` cổng ngẫu nhiên trong `pion/webrtc/v4@v4.2.29` (`host/internal/peer/ice_mux.go`, `service_windows.go`):**
   - Mã nguồn `pion/webrtc/v4@v4.2.29/icegatherer.go:270` chỉ hỗ trợ `ice.WithUDPMux`, **không** hỗ trợ `ice.WithUDPMuxSrflx`, nên truyền `STUNServers` vào `PeerConnection` luôn khiến Pion mở thêm các socket `:0` ngẫu nhiên.
   - **Cách sửa:** bọc socket IPv4 cố định của `DualStackUDPMux` bằng `ice.NewUniversalUDPMuxDefault`, dùng `GetXORMappedAddr` dò trực tiếp `(pubIP, extPort)` **từ đúng socket cổng cố định `icePort`** (cache 25s, giữ NAT mapping nóng qua các lần thử lại), gắn `(pubIP, extPort)` vào `UDPMux` qua `SetICEAddressRewriteRules(Host, Append, UDP4, OriginalPort, NewPort)` và bỏ `STUNServers` khỏi `PeerConnection` khi đã dò thành công — 100% lưu lượng & candidate đi chung đúng 1 socket cổng cố định, 0 socket ephemeral ngẫu nhiên.
3. **Lọc IPv6 privacy (`host/internal/peer/ice_ipv6_windows.go`) & thứ tự timeout Host > Controller:**
   - Dùng `windows.GetAdaptersAddresses` lọc bỏ địa chỉ RFC 4941 temporary/privacy (`SuffixOrigin == IpSuffixOriginRandom = 5`), giữ tối đa **1 địa chỉ IPv6 global ổn định** + IPv4 (và gắn `se.SetIPFilter`).
   - Đặt Host ICE timeout `15s + 25s` (~40s) + watchdog `32s` + gửi ngay `host_ice_diag` khi nhận `bye`; Controller chờ lần thử 1 là `30s`, các lần sau `25s`, và gửi `bye` khi kết thúc lần thử thất bại. Không tạo lại socket/port trên Host giữa các lần thử.

---

## 2026-12-01 — Quyết định sửa lỗi nghiêm trọng Clipboard Windows & Rà soát bàn giao (v1.2.3)

1. **Nguyên tắc tuyệt đối cho phần mềm chạy ngầm với Clipboard Windows:**
   - **Phần mềm chạy ngầm không bao giờ được thay đổi, ghi đè, chuẩn hoá hay chiếm giữ clipboard khi người dùng không yêu cầu.** Hành động ghi clipboard duy nhất được phép trên Host là khi nhận nội dung MỚI từ Controller trong một phiên đang kết nối.
2. **Nguyên nhân gốc làm hỏng clipboard nội bộ (AutoCAD / Blender) trên v1.2.2:**
   - `clipboard.ReadText()` và `WriteText()` gọi `OpenClipboard` / `CloseClipboard` **không có `runtime.LockOSThread()`**: trên Windows, `OpenClipboard` gắn khoá clipboard vào OS thread hiện tại; khi Go runtime chuyển goroutine sang OS thread khác trước `defer CloseClipboard`, `CloseClipboard` thất bại âm thầm khiến OS thread cũ giữ khoá clipboard vĩnh viễn cho tới khi kill `mrhost.exe`.
   - `mrhost.exe agent` bật `clipboard.StartWatcher` ngay khi khởi động (24/7 kể cả khi không có phiên điều khiển) và mở clipboard ngay cả khi clipboard không có `CF_UNICODETEXT` (định dạng nhị phân của AutoCAD/Blender).
   - Phía Controller Windows (`web/src/ui/viewer-screen.tsx`) chạy `setInterval(..., 1000)` đọc clipboard mỗi giây.
3. **Kiến trúc clipboard an toàn (v1.2.3):**
   - **Chỉ MỘT tiến trình xử lý clipboard — `mrhost.exe agent`:** vì `agent` chạy trực tiếp trong session desktop của người dùng đang đăng nhập (có quyền truy cập đúng Window Station/Desktop), còn `service` (Session 0) và `tray` tuyệt đối không đụng tới clipboard.
   - **Chỉ hoạt động khi có phiên kết nối:** `agent` (và `run-console`) chỉ gọi `clipboard.StartWatcher` khi `set_active = true` và gọi `Close()` (gỡ `AddClipboardFormatListener`, huỷ cửa sổ ẩn) ngay khi `set_active = false`. Khi không có phiên, 0 hoạt động clipboard.
   - **Đọc an toàn & không bao giờ rò khoá:** mọi lệnh `OpenClipboard`/`CloseClipboard` đều bọc `runtime.LockOSThread()` + `defer runtime.UnlockOSThread()` + `defer CloseClipboard()`; kiểm tra `IsClipboardFormatAvailable(CF_UNICODETEXT)` **trước** khi mở (nếu không có văn bản thì bỏ qua hoàn toàn); đợi settle 25ms sau `WM_CLIPBOARDUPDATE` để ứng dụng đa định dạng ghi xong; giữ khoá < 1ms.
   - **Controller Windows không polling:** bỏ hẳn `setInterval` 1 giây; chỉ đọc clipboard 1 lần khi cửa sổ nhận lại `focus`/`visibilitychange` trong lúc `ctlState === 'open'` hoặc khi người dùng nhấn `Ctrl+V` trong màn điều khiển.
   - **`selftest clipboard`:** chỉ chạy khi người dùng tự gọi, in cảnh báo trước, sao lưu & khôi phục toàn bộ định dạng (`SnapshotAllFormats` / `RestoreAllFormats`).
   - **Khoá hồi quy tự động (`host/internal/clipboard/clipboard_windows_test.go`):** chạy bắt buộc trong `tools/check-ci.ps1` (kiểm tra bảo toàn 3 định dạng + `GetClipboardOwner` trong 5s, stress 1000/1000 `OpenClipboard`, và ghi tiếng Việt từ remote không vọng lại).

---

## 2026-12-21 — Điều tra Chromium Local Network Access (LNA) cho WebRTC & IPv6 `srflx` trên LAN (v1.3.2)

### 1. Nghiên cứu tài liệu & hành vi Chromium LNA cho WebRTC
- **Cờ tính năng & nguồn tham khảo:**
  - Cờ tổng: `LocalNetworkAccessChecks` (`chrome://flags/#local-network-access-check`, thay thế cơ chế PNA cũ bằng permission prompt cho kết nối từ trang công khai tới mạng nội bộ / loopback).
  - Cờ WebRTC: `LocalNetworkAccessChecksWebRTC` — Chrome Platform Status feature `5152728072060928` (*"Local Network Access Restrictions for WebRTC"*, `https://chromestatus.com/feature/5152728072060928`), tài liệu tổng quan Chrome LNA (`developer.chrome.com`).
  - Tách quyền (`LocalNetworkAccessChecksSplitPermissions`): tách tên quyền cũ `local-network-access` thành `local-network` và `loopback-network`.
  - Chromium không có `navigator.permissions.request()`. Việc hỏi quyền chỉ được kích hoạt khi có kết nối thật tới địa chỉ cục bộ/loopback (ví dụ WebRTC hoặc `fetch(..., { targetAddressSpace: 'local' })`).
- **Kiểm chứng trực tiếp trên Playwright Chromium `159.0.8154.6` (HTTPS origin giả lập `public.example.test`, `--ip-address-space-overrides=127.0.0.1:<port>=public`):**
  - Với cờ mặc định Desktop: LNA WebRTC **chưa** bật (tất cả candidate được giữ lại).
  - Với `--enable-features=LocalNetworkAccessChecks,LocalNetworkAccessChecksWebRTC` và **chưa cấp quyền**:
    - Trình duyệt **không** bắn lỗi JS hay console warning, mà **âm thầm bỏ khỏi `pc.getStats()`**: `127.0.0.1`, `::1`, RFC 1918 (`10/8`, `172.16/12`, `192.168/16`), CGNAT (`100.64/10`), link-local (`169.254/16`, `fe80::/10`), IPv6 ULA (`fd00::/8`), và IPv4-mapped private (`::ffff:192.168.1.20`).
    - **Vẫn giữ lại** (không cần quyền): IPv4 public (kể cả trùng `srflx` STUN nội bộ và trùng `foundation`) và IPv6 global unicast (kể cả cùng `/64` với máy chạy test).
    - `navigator.permissions.query()` nhận cả 3 tên (`local-network`, `loopback-network`, `local-network-access`) và trả `'prompt'`.
  - Khi cấp quyền `local-network-access` (qua `context.grantPermissions`): toàn bộ candidate private/loopback/ULA/`::ffff:192.168.1.20` xuất hiện lại đầy đủ trong `pc.getStats()` (ngoại trừ `fe80::` và `.local` không phân giải được).
- **Khoảng trống chưa tái hiện được trên Desktop headless (cần kiểm chứng trên Android thật):**
  - Trong log thực tế trên Android Chrome 159 / Samsung Internet 31, **cả 3** `host` candidate cổng `51250` (gồm IPv4 private, IPv4 public rewrite và IPv6 global cùng `/64`) đều biến mất khỏi `getStats()`, chỉ còn `srflx`. Trên Desktop Chromium `159.0.8154.6` có cờ LNA, IPv4 public và IPv6 global **vẫn được giữ**. Nguyên nhân bổ sung có thể nằm ở phân loại LNA riêng trên Android, quyền hệ điều hành Android 16+ (*Thiết bị ở gần / Nearby devices*), hoặc cách WebRTC trên Android xử lý candidate `typ host`.

### 2. Lý do KHÔNG dùng `fetch(..., { targetAddressSpace: 'local' })`, KHÔNG mở cổng HTTP LAN và KHÔNG bật lại mDNS gather trên Host
- Thực nghiệm `fetch(..., { mode: 'no-cors', targetAddressSpace: 'local' })` trên Chromium `159.0.8154.6`: chỉ kích hoạt kiểm tra LNA khi cổng TCP đang mở; khi trỏ vào cổng đóng trả `net::ERR_CONNECTION_REFUSED` mà **không** hỏi quyền LNA. Hiện Host **không** chạy máy chủ HTTP LAN, và `web/index.html` có CSP chặt `connect-src` (gia cố bảo mật từ v1.1.0). Không nới CSP hay mở cổng HTTP LAN âm thầm khi chưa được duyệt.
- Không đổi Host từ `MulticastDNSModeQueryOnly` về `QueryAndGather` vì sẽ làm hỏng đường xuyên subnet (router con Deco ↔ modem đã ghi nhận ở Phase 4.1), Android 16+ còn giới hạn mDNS qua quyền *Nearby devices*, và candidate `.local` không phân giải được vẫn bị bỏ ngay cả khi đã cấp quyền LNA.

### 3. Giải pháp triển khai ở v1.3.2 (`web/src/rtc/lna.ts`, `session.ts`, `viewer-screen.tsx`)
- Bổ sung chẩn đoán LNA tự động (không thay đổi đường kết nối P2P đang chạy: iPhone LAN, Android ↔ máy công ty, Edge ↔ máy công ty, iPhone 5G IPv6):
  - Ghi nhận mọi remote candidate `component=1` từ SDP answer và trickle ICE, đối chiếu với `pc.getStats()` và trạng thái `queryLnaPermissions()` (`local-network` fallback `local-network-access`, `loopback-network`).
  - Phát hiện hai trường hợp: (a) `lna_dropped_local` (bỏ candidate `local`/`loopback` khi chưa có quyền `granted` và chưa có cặp `host`), và (b) `dropped_host_same_network` (phát hiện cùng mạng qua IP `srflx` public trùng hoặc cùng prefix IPv6 `/64`, mất `host` public/IPv6 và không có phản hồi `srflx`). Chỉ bật cảnh báo khi `connectPhase !== 'connected'` và đã qua thời gian chờ ổn định sau answer để tránh báo giả.
  - Ghi chi tiết `LNA Permissions`, `Received Remote Candidates`, `Dropped Remote Candidates`, `Same Network`, `Has Host Pair`, `Likely LNA Block` vào `formatDiagLog()`.
  - Hiển thị gợi ý sớm không chặn luồng trong banner đang kết nối và hướng dẫn khắc phục tiếng Việt rõ ràng trong hộp lỗi cuối (quyền trình duyệt / *Thiết bị ở gần* trên Android 16+, chuyển 4G/5G hoặc Firefox, bản nhúng Windows, `chrome://flags/#local-network-access-check`).

### 4. Kiểm tra IPv6 `srflx` cổng ngẫu nhiên & `bindingsRecv=0` trên Host
- Rà soát mã nguồn `pion/ice/v4` và `stunObservingUDPConn`: `candidateBase.recvLoop` đọc trực tiếp qua `stunObservingUDPConn.ReadFrom` nên gói STUN Binding Request tới socket `srflx` ephemeral vẫn được đếm bình thường; goroutine huỷ gather không đóng socket.
- Đã thêm test hồi quy `host/internal/peer/srflx_ipv6_test.go` (`TestSrflxIPv6SocketRemainsOpenAndCountsBindings`, PASS): socket IPv6 global `srflx` cổng ngẫu nhiên khác cổng `UDPMux` cố định vẫn mở sau `HandleOffer`, nhận gói STUN Binding Request và tăng `bindingsRecv=1`.
- Quy tắc Windows Firewall trong `host/internal/service/installer_windows.go` (`addFirewallRule`) dùng `dir=in action=allow protocol=UDP profile=any program=<mrhost.exe> enable=yes` (không giới hạn `localport`, bao phủ cả cổng ephemeral IPv4/IPv6). Trong sandbox không đọc được rule Firewall thật của Windows (`Get-NetFirewallRule` trả rỗng), nên nếu `bindingsRecv=0` còn xảy ra trên laptop thì cần kiểm tra rule Firewall thực tế, AV/firewall bên thứ ba, GPO `AllowLocalFirewallRules`, hoặc bộ lọc IPv6/AP isolation trên router/Wi-Fi.

### 5. Triển khai endpoint LAN `lna-probe` & hộp xin quyền LNA (Task 05, v1.3.2)
- **Endpoint LAN `lna-probe` (`host/internal/lnaprobe/server.go`):** mở HTTP chỉ trên các IPv4 LAN private (RFC 1918: `10/8`, `172.16/12`, `192.168/16`) và tối đa 1 IPv6 global ổn định của Host trên cổng cố định cấu hình được (`network.lnaProbePort`, mặc định `48766`). Tuyệt đối không bind `0.0.0.0`/`[::]`/loopback/public IPv4 và không map UPnP. Chỉ phục vụ `GET/OPTIONS /lna-probe` → `204` (body rỗng, không tên máy/ID, giới hạn tốc độ theo IP và toàn cục, CORS chỉ cho `https://toantran3056.github.io` và `http://127.0.0.1:48765`, kèm `Access-Control-Allow-Private-Network: true`); mọi đường dẫn khác trả `404`.
- **Firewall rule riêng cho LNA probe:** `MiniRemote Host (LNA Probe TCP)` chỉ cho TCP cổng `lnaProbePort` (mặc định `48766`), `profile=private,domain`, `remoteip=localsubnet` (tự thêm/sửa trong `install`/`update`, gỡ trong `uninstall`).
- **Tín hiệu `welcome` mã hoá:** Host gửi `lnaProbeUrls` (`http://<ipLAN>:<port>/lna-probe`, ưu tiên IPv4 LAN trước) trong bản tin `welcome` đã mã hoá đầu cuối.
- **Controller (`web/src/rtc/lna.ts`, `session.ts`, `viewer-screen.tsx`):** bỏ qua trên bản nhúng Windows (`127.0.0.1:48765/app/`), trình duyệt không phải Chromium (kể cả Safari/Chrome iOS dùng WebKit), hoặc trình duyệt không hỗ trợ `permissions.query`. Khi quyền `local-network-access` (fallback `local-network`) là `prompt` và `welcome` có URL probe LAN hợp lệ → tạm dừng chờ người dùng với hộp giải thích tiếng Việt; nút **Tiếp tục** gọi đồng bộ `fetch(probeUrl, { mode: 'no-cors', targetAddressSpace: 'local' })` trong đúng cử chỉ chạm/bấm → tự động kết nối lại ngay khi chuyển sang `granted`. Nếu `denied` chỉ hiện gợi ý bật lại trong cài đặt trang và dùng 4G/5G (không hỏi lặp lại).
- **Lý do nới tối thiểu CSP (`connect-src` thêm `http://*:48766` ở `web/index.html` và `host/internal/webui/embed.go`):** trình duyệt không cho phép wildcard CIDR private (`http://192.168.*.*`) trong CSP Level 3, nên `http://*:48766` là phạm vi hẹp nhất cho phép `fetch` tới đúng cổng cố định `48766` trên IP LAN bất kỳ của Host (không mở `http://*:*` hay cổng khác, không nới `script-src`/`default-src`/`img-src`). Lưu ý: nếu đổi `network.lnaProbePort` sang cổng khác `48766`, bản GitHub Pages sẽ bị CSP chặn cho tới khi CSP được cập nhật tương ứng.
