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
Khi `mrhost.exe run-console` đang chạy, biểu tượng **MiniRemote** xuất hiện ở khay hệ thống (System Tray) góc dưới phải Windows:
- Bấm chuột phải/trái để mở **Trang quản lý local** (`127.0.0.1`, bảo vệ bằng token): tạo mã QR ghép nối mới, đổi tên máy, xem/thu hồi thiết bị tin cậy (ngắt ngay nếu đang kết nối), mở thư mục tải về (`Downloads\MiniRemote\`) và xem nhật ký phiên.

## Cài app điều khiển (PWA)
Mở địa chỉ web MiniRemote (GitHub Pages) trên thiết bị điều khiển:
- **iPhone / iPad (Safari):** nhấn nút **Chia sẻ** (`↑`) ở thanh dưới → chọn **Thêm vào Màn hình chính** (*Add to Home Screen*) → nhấn **Thêm**. *(Lưu ý: iOS tách riêng dữ liệu của app ngoài Màn hình chính với Safari; lần đầu mở app hãy quét lại mã ghép nối 1 lần bằng `mrhost.exe pair`.)*
- **Android (Chrome / Edge):** nhấn nút **Cài ứng dụng** hiện trên màn hình (hoặc menu `⋮` → **Cài đặt ứng dụng**).
- **Windows / macOS (Edge / Chrome):** nhấn biểu tượng **Cài đặt ứng dụng** trên thanh địa chỉ hoặc nút **Cài ứng dụng** ngay trong trang web.
