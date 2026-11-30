# MiniRemote

Phần mềm điều khiển máy Windows từ xa qua Internet (không cần server riêng, không mở port, không VPN).

> Dự án đang trong quá trình phát triển theo đặc tả trong [PLAN.md](PLAN.md). Tài liệu hướng dẫn cài đặt đầy đủ cho người dùng cuối sẽ được hoàn thiện ở Phase 10.

## Build nhanh (Dev)
```powershell
powershell -ExecutionPolicy Bypass -File tools\build.ps1
.\bin\mrhost.exe diag
```

## Mẹo mạng
Để ưu tiên kết nối trực tiếp khi điều khiển từ 4G/5G, nên nối máy Windows (Host) trực tiếp vào modem nhà mạng bằng Wi-Fi hoặc dây LAN (không bắt buộc).

## Quản lý Host (Khay hệ thống)
Khi MiniRemote đang chạy (chế độ Service hoặc `run-console`), biểu tượng **MiniRemote** xuất hiện ở khay hệ thống (System Tray) góc dưới phải Windows:
- Bấm chuột phải/trái để mở **Trang quản lý local** (`127.0.0.1`, bảo vệ bằng token): tạo mã QR ghép nối mới, đổi tên máy, xem/thu hồi thiết bị tin cậy (ngắt ngay nếu đang kết nối), mở thư mục tải về (`Downloads\MiniRemote\`) và xem nhật ký phiên.
- Ở chế độ Service, bấm **Thoát** trên khay hệ thống chỉ đóng biểu tượng khay, không tắt Windows Service đang chạy nền.

## Cài đặt & Quản lý Windows Service (Dev CLI)
Mở **PowerShell với quyền Administrator** (chuột phải PowerShell → *Run as Administrator*) tại thư mục dự án sau khi đã chạy `tools\build.ps1`:

```powershell
# Xem trước các bước (không cần Admin)
.\bin\mrhost.exe install --dry-run

# Cài đặt và khởi động Windows Service "MiniRemote" (cần Admin)
.\bin\mrhost.exe install

# Cập nhật bản build mới mà giữ nguyên cấu hình & thiết bị đã ghép nối (cần Admin)
.\bin\mrhost.exe update

# Gỡ cài đặt Service — giữ lại dữ liệu & thiết bị đã ghép nối (cần Admin)
.\bin\mrhost.exe uninstall

# Gỡ sạch cả dữ liệu & khoá tại %ProgramData%\MiniRemote (cần Admin)
.\bin\mrhost.exe uninstall --purge
```

Kiểm tra trạng thái & xem log (PowerShell thường hoặc Admin đều được):
```powershell
.\bin\mrhost.exe status
.\bin\mrhost.exe logs
```

**Quay về chế độ `run-console` dự phòng:** Service và `run-console` không chạy song song (bảo vệ bằng mutex `Global\MiniRemoteHost`). Nếu muốn chạy `run-console` tạm thời, mở PowerShell Admin chạy `Stop-Service MiniRemote` (hoặc `.\bin\mrhost.exe uninstall`), rồi chạy `.\bin\mrhost.exe run-console` như cũ.

## Gửi và nhận file
Có 3 cách truyền tệp trực tiếp P2P giữa máy Windows và điện thoại/máy tính điều khiển:
1. **Gửi lên máy:** bấm biểu tượng `📁` trên thanh lệnh → tab **Gửi lên máy** → chọn ảnh hoặc nhiều tệp (trên máy tính có thể kéo-thả thẳng vào màn hình). Tệp được lưu vào `Downloads\MiniRemote\` của tài khoản Windows đang đăng nhập.
2. **Lấy từ máy:** bấm `📁` → tab **Lấy từ máy** → chọn thư mục (**Màn hình nền**, **Tải về**, **Tài liệu**, **Ảnh**, **Video**, hoặc các ổ đĩa) → chọn 1 hoặc nhiều tệp → bấm **Tải về điện thoại** (trên iPhone tải xong bấm **💾 Lưu** để lưu vào Tệp hoặc Ảnh).
3. **Chuột phải trên Windows → Send to → MiniRemote:** khi đang điều khiển máy Windows, chuột phải 1 hoặc nhiều tệp trên máy tính → chọn **Send to** → **MiniRemote (gửi tới điện thoại)** → trên điện thoại hiện thẻ thông báo để bấm **Nhận** và **Lưu**.

## Bàn phím trên điện thoại
Nhấn biểu tượng `⌨` trên thanh lệnh để mở bàn phím (nhớ lựa chọn gần nhất; nhấn lại `⌨` để đổi chế độ hoặc ẩn):
- **Bàn phím máy tính:** bàn phím QWERTY US đầy đủ gửi phím vật lý (scancode), tự động bật khi máy Windows ở màn hình khoá/đăng nhập để gõ mật khẩu, phím tắt `Ctrl`/`Alt`/`Win`/`F1–F12`/`Ctrl+Alt+Del`.
- **Bàn phím điện thoại:** dùng bàn phím hệ thống iOS/Android để gõ tiếng Việt (Telex/VNI) kèm thanh phím `Ctrl/Alt/...` nằm ngay phía trên bàn phím.

## Cài app điều khiển (PWA)
Mở địa chỉ web MiniRemote (GitHub Pages) trên thiết bị điều khiển:
- **iPhone / iPad (Safari):** nhấn nút **Chia sẻ** (`↑`) ở thanh dưới → chọn **Thêm vào Màn hình chính** (*Add to Home Screen*) → nhấn **Thêm**. *(Lưu ý: iOS tách riêng dữ liệu của app ngoài Màn hình chính với Safari; lần đầu mở app hãy quét lại mã ghép nối 1 lần bằng `mrhost.exe pair`.)*
- **Android (Chrome / Edge):** nhấn nút **Cài ứng dụng** hiện trên màn hình (hoặc menu `⋮` → **Cài đặt ứng dụng**).
- **Windows / macOS (Edge / Chrome):** nhấn biểu tượng **Cài đặt ứng dụng** trên thanh địa chỉ hoặc nút **Cài ứng dụng** ngay trong trang web.
