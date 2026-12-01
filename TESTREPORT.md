# MiniRemote — Phase 11 Final Test Report (Checklist)

> **Phiên bản test:** `v1.2.3` (Host `MiniRemote-Setup-1.2.3.exe` + PWA `https://toantran3056.github.io/miniremote/`)  
> **Ngày test:** ____ / ____ / 2026  
> **Người test:** ________________________

---

## 1. Cài đặt "một phát ăn ngay" trên máy Windows sạch

| # | Kịch bản | Kết quả | Ghi chú |
|---|----------|---------|---------|
| 1.1 | Chạy `MiniRemote-Setup-1.2.3.exe` trên Windows 10/11 x64 sạch (không có Go/Node/MinGW/repo) | [ ] ĐẠT / [ ] LỖI | SmartScreen "More info → Run anyway" hoạt động bình thường |
| 1.2 | Wizard hiện tiếng Việt, tên máy mặc định = tên Windows, 2 tuỳ chọn mặc định BẬT | [ ] ĐẠT / [ ] LỖI | |
| 1.3 | Tự tải & xác minh SHA-256 `openh264-2.7.0-win64.dll` từ Cisco (`mrhost.exe status` báo Sẵn sàng) | [ ] ĐẠT / [ ] LỖI | |
| 1.4 | Hoàn tất cài đặt → tự mở trang quản lý local hiển thị ngay mã QR ghép nối | [ ] ĐẠT / [ ] LỖI | |
| 1.5 | Quét QR bằng điện thoại → kết nối điều khiển được ngay | [ ] ĐẠT / [ ] LỖI | |
| 1.6 | Cài offline (tắt mạng lúc cài) → cài đặt vẫn hoàn tất; bật mạng lại → dịch vụ tự tải OpenH264 | [ ] ĐẠT / [ ] LỖI | |
| 1.7 | Gỡ cài đặt (Apps & Features): hỏi giữ dữ liệu ghép nối; khôi phục nguồn điện, tường lửa, SAS, SendTo | [ ] ĐẠT / [ ] LỖI | |
| 1.8 | Bảo mật `v1.1.0`: `mrhost.exe diag --security` sạch; thiết bị cũ tự xoay khoá WebCrypto non-extractable không cần ghép lại; thiết bị khác nhận cảnh báo `"<thiết bị X> vừa kết nối lúc HH:MM"`; `localui` hiện IP nguồn & xác nhận khi tạo QR/thu hồi | [ ] ĐẠT / [ ] LỖI | |

---

## 2. Ma trận Mạng × Thiết bị

Ghi rõ: **Kết nối được? (ĐẠT/LỖI)**, **Thời gian nối (s)**, **FPS**, **RTT (ms)**, **Jitter buffer (ms)**.

| Thiết bị Controller | Cùng Wi-Fi (LAN) | 4G/5G → Wi-Fi nhà (Internet) | Wi-Fi quán/cơ quan → Wi-Fi nhà |
|---------------------|------------------|------------------------------|--------------------------------|
| **iPhone (Safari PWA)** | | | |
| **Android (Chrome PWA)** | | | |
| **Laptop Windows/Mac (Chrome/Edge)** | | | |

---

## 3. Windows Service & Màn hình đặc biệt (Secure Desktop)

| # | Kịch bản | Kết quả | Ghi chú |
|---|----------|---------|---------|
| 3.1 | **Khởi động lại Windows (Reboot)** → máy chưa đăng nhập → điện thoại vẫn thấy Online → kết nối được tới màn hình đăng nhập | [ ] ĐẠT / [ ] LỖI | |
| 3.2 | Gõ mật khẩu đăng nhập Windows bằng **Bàn phím máy tính** (tự mở ở Winlogon) → đăng nhập thành công | [ ] ĐẠT / [ ] LỖI | |
| 3.3 | Khoá màn hình (`Win+L`) → màn hình chuyển sang Lock Screen không bị đứt phiên → mở khoá lại được | [ ] ĐẠT / [ ] LỖI | |
| 3.4 | Mở hộp thoại **UAC** (ví dụ Run as Administrator) → nhìn thấy hộp thoại và bấm **Yes** được từ điện thoại | [ ] ĐẠT / [ ] LỖI | |
| 3.5 | Bấm **Ctrl+Alt+Del** từ menu nhanh → màn hình bảo mật Windows hiện ra | [ ] ĐẠT / [ ] LỖI | |

---

## 4. Điều khiển, Bàn phím, Clipboard & Truyền tệp

| # | Kịch bản | Kết quả | Ghi chú |
|---|----------|---------|---------|
| 4.1 | **Chuột Pad** (cầm dọc & ngang): độ nhạy X/Y đều nhau, kéo thả, cuộn 2 ngón, chỉnh độ nhạy 0.5×–3× | [ ] ĐẠT / [ ] LỖI | |
| 4.2 | **Con trỏ chuột riêng**: không bị 2 con trỏ, phản hồi tức thì khi rê Pad | [ ] ĐẠT / [ ] LỖI | |
| 4.3 | **Bàn phím máy tính**: gõ chữ, số, `Ctrl+C`/`Ctrl+V`, `Alt+Tab`, `Win`, `Esc`, `Backspace` trên cả iOS & Android | [ ] ĐẠT / [ ] LỖI | |
| 4.4 | **Bàn phím điện thoại**: gõ tiếng Việt Telex có dấu trên iPhone & Android, không che thanh phím phụ | [ ] ĐẠT / [ ] LỖI | |
| 4.5 | **Clipboard 2 chiều**: Copy PC → dán điện thoại; Copy điện thoại → dán PC (có dấu tiếng Việt) | [ ] ĐẠT / [ ] LỖI | |
| 4.5b | **Clipboard nội bộ không bị ảnh hưởng (AutoCAD, Blender, Office)**: (1) khi KHÔNG kết nối và (2) khi ĐANG có phiên từ iPhone — `Ctrl+C`/`Ctrl+Shift+C` → `Ctrl+V` trong AutoCAD, copy từ trình duyệt dán vào Blender scripting, copy/dán định dạng trong Word/Excel hoạt động bình thường, không mất định dạng | [ ] ĐẠT / [ ] LỖI | Đã có test tự động bảo toàn đa định dạng + 1000/1000 `OpenClipboard` trong `check-ci` |
| 4.6 | **Gửi tệp điện thoại → PC**: ảnh PNG/JPG + tệp > 20 MB, khớp SHA-256 trong `Downloads\MiniRemote` | [ ] ĐẠT / [ ] LỖI | |
| 4.7 | **Lấy tệp PC → điện thoại**: duyệt thư mục Desktop/Documents/Downloads và tải về | [ ] ĐẠT / [ ] LỖI | |
| 4.8 | **Send to → MiniRemote**: chuột phải tệp trên PC → Send to → điện thoại nhận thông báo tải ngay | [ ] ĐẠT / [ ] LỖI | |

---

## 5. Cập nhật tự động & Quản lý thiết bị

| # | Kịch bản | Kết quả | Ghi chú |
|---|----------|---------|---------|
| 5.1 | Cài đè bản mới (`MiniRemote-Setup-<mới>.exe`) → giữ nguyên Host ID, thiết bị tin cậy, không phải ghép lại | [ ] ĐẠT / [ ] LỖI | |
| 5.2 | **Auto-update có ký Ed25519**: phát hành bản mới trên GitHub Releases → Host tự phát hiện, tải, kiểm tra chữ ký + SHA-256 và tự nâng cấp khi không có phiên | [ ] ĐẠT / [ ] LỖI | |
| 5.3 | **Không ngắt phiên đang điều khiển**: bấm `⋯ → Cập nhật máy này ngay` khi đang kết nối → báo chờ kết thúc phiên, tự cài ngay sau khi đóng phiên | [ ] ĐẠT / [ ] LỖI | |
| 5.4 | Mời thiết bị thứ 2 bằng QR (`⋯ → Mời thiết bị mới`) → thiết bị thứ 2 kết nối được | [ ] ĐẠT / [ ] LỖI | |
| 5.5 | Thu hồi thiết bị (`⋯ → Thiết bị được phép → Thu hồi`) → thiết bị bị thu hồi ngắt kết nối ngay và không vào lại được | [ ] ĐẠT / [ ] LỖI | |

---

## 6. Kiểm tra độ bền 8 giờ liên tục (Soak Test)

| Chỉ số | Đầu phiên (0h) | Giữa phiên (4h) | Cuối phiên (8h) | Đạt chuẩn? |
|--------|----------------|-----------------|-----------------|------------|
| RAM `mrhost.exe` (service + agent) | ___ MB | ___ MB | ___ MB | [ ] < 150 MB, không tăng liên tục |
| CPU trung bình khi rảnh / khi thao tác | ___% / ___% | ___% / ___% | ___% / ___% | [ ] Ổn định |
| FPS & Jitter buffer | ___ fps / ___ ms | ___ fps / ___ ms | ___ fps / ___ ms | [ ] Mượt, không "ngủ quên" |
| Tự khôi phục khi mất Wi-Fi 10 giây | — | — | — | [ ] ĐẠT / [ ] LỖI |

---

## 7. Kết luận tổng thể

- **Tổng số mục ĐẠT:** ____ / ____
- **Vấn đề tồn đọng (nếu có):**
  1. ...
- **Trạng thái phát hành v1.0.0:** [ ] Sẵn sàng dùng hằng ngày / [ ] Cần sửa lỗi trước
