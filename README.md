# MiniRemote — Điều khiển máy tính Windows từ xa bằng điện thoại

Điều khiển máy tính Windows 10/11 từ điện thoại (iPhone / Android) hoặc máy tính khác qua Internet — **không cần máy chủ trung gian, không cần mở cổng router, không cần tài khoản**.

- **Kết nối trực tiếp (P2P)** mã hoá đầu-cuối (Ed25519 + DTLS/WebRTC).
- **Chạy dạng dịch vụ nền Windows**: điều khiển được ngay cả ở **màn hình đăng nhập sau khi khởi động lại**, **màn hình khoá (Win+L)**, **hộp thoại UAC** và gửi **Ctrl+Alt+Del**.
- **Web App (PWA)** mở trên trình duyệt điện thoại, không cần cài từ App Store / CH Play.

---

## 1. Cài đặt trên máy tính Windows (chỉ 1 phút)

1. Tải tệp **`MiniRemote-Setup-<phiên-bản>.exe`** mới nhất tại trang [Releases](https://github.com/toantran3056/miniremote/releases/latest).
2. Nhấp đúp để chạy trình cài đặt.
   - **Nếu Windows hiện cảnh báo SmartScreen ("Windows protected your PC")**: vì đây là phần mềm cá nhân chưa mua chứng chỉ ký số thương mại, hãy bấm **More info** (Thông tin thêm) → bấm **Run anyway** (Vẫn chạy).
   - Khi Windows hỏi quyền Administrator (UAC), chọn **Yes**.
3. Trong trình cài đặt:
   - Đặt **Tên máy tính** (mặc định là tên máy Windows, hiển thị trên điện thoại).
   - Giữ nguyên 2 tuỳ chọn khuyến nghị:
     - `[x]` **Không cho máy ngủ khi đang cắm sạc** (để luôn kết nối được từ xa).
     - `[x]` **Tự động cập nhật** (chỉ cài bản cập nhật có chữ ký hợp lệ, không bao giờ ngắt phiên đang điều khiển).
4. Nhấn **Cài đặt** → **Hoàn tất**. Trình duyệt trên máy tính sẽ tự mở trang quản lý MiniRemote kèm **mã QR ghép nối**.

> **Lưu ý về codec video (OpenH264):** Trình cài đặt tự tải bộ mã hoá OpenH264 trực tiếp từ máy chủ Cisco và kiểm tra SHA-256. Nếu cài lúc mất mạng, cài đặt vẫn hoàn tất bình thường — dịch vụ sẽ tạm dùng bộ mã hoá phần cứng của Windows và tự tải lại khi có mạng.

---

## 2. Ghép nối điện thoại (quét QR)

1. Mở trang Web Controller trên điện thoại: **https://toantran3056.github.io/miniremote/**
2. Chọn tab **➕ Thêm máy** → bấm **Quét mã QR** (hoặc dán mã `mr1:...`).
3. Hướng camera vào mã QR đang hiện trên màn hình máy tính.
4. Xong! Máy tính xuất hiện trong danh sách **🖥 Máy tính** với chấm xanh **Trực tuyến**. Nhấn **Kết nối** để bắt đầu điều khiển.

---

## 3. Cài đặt ứng dụng lên màn hình chính (PWA)

Cài PWA giúp màn hình điều khiển toàn màn hình, không bị thanh địa chỉ trình duyệt che khuất:

- **iPhone / iPad (Safari):** Mở link Controller bằng Safari → bấm nút **Chia sẻ (↑)** ở cạnh dưới → chọn **Thêm vào Màn hình chính (Add to Home Screen)** → **Thêm**.
- **Android (Chrome):** Mở link Controller bằng Chrome → bấm **Cài đặt ứng dụng** (hoặc menu `⋮` → **Thêm vào màn hình chính**).
- **Windows / macOS (Chrome / Edge):** Bấm biểu tượng **Cài đặt (⊕)** ở cuối thanh địa chỉ.

### App MiniRemote trên Windows (một biểu tượng duy nhất, từ v1.3.0)

Trên máy Windows đã cài MiniRemote, mở biểu tượng **MiniRemote** (Desktop / Start Menu / bấm đúp icon khay hệ thống). Cửa sổ có 2 phần chính ở thanh dưới:
- **💻 Máy tính này** — *cho phép máy khác truy cập máy này*: công tắc **Cho phép truy cập máy này** (Bật/Tắt), mã máy, trạng thái (ai đang điều khiển, nút Ngắt kết nối), **Tạo mã ghép nối** (QR + mã chữ, dùng 1 lần, hết hạn 10 phút), danh sách **Thiết bị được phép điều khiển** (đổi tên / thu hồi), phiên bản và **Cập nhật ngay**.
- **🖥 Truy cập máy khác** — *điều khiển máy khác từ máy này*: danh sách máy đã thêm, nút **＋ Thêm máy** để quét QR hoặc dán mã `mr1:...`.
- App chạy hoàn toàn trên máy (`http://127.0.0.1:48765/app/`), không phụ thuộc GitHub Pages, và tự cập nhật cùng dịch vụ MiniRemote.
- Đóng icon khay **không** tắt MiniRemote; muốn chặn truy cập hãy tắt công tắc **Cho phép truy cập máy này**.

---

## 4. Sử dụng hằng ngày

### Chế độ chuột (nút `Pad` / `Chạm`)
- **Pad (Bàn di chuột — khuyên dùng trên điện thoại):** Vuốt để rê chuột mượt theo tốc độ tay (đều nhau cả chiều ngang và dọc), chạm 1 ngón = click trái, chạm 2 ngón = click phải, vuốt 2 ngón = cuộn trang, chạm đúp và giữ = kéo thả. Có thể chỉnh **Độ nhạy chuột (0.5×–3×)** trong Cài đặt hoặc menu nhanh.
- **Chạm (Trực tiếp):** Chạm đâu click đó, phù hợp cho máy tính bảng hoặc màn hình lớn.

### Bàn phím 2 chế độ (nút `⌨`)
- **Bàn phím máy tính:** Bàn phím ảo đầy đủ (gồm `Esc`, `Tab`, `Ctrl`, `Alt`, `Win`, `F1–F12`, phím mũi tên) gửi mã phím vật lý — dùng tốt cho **gõ mật khẩu ở màn hình đăng nhập/khoá Windows**, phím tắt (`Ctrl+C`, `Alt+Tab`...) và ứng dụng đồ hoạ. Tự động mở khi máy đang ở màn hình khoá/đăng nhập.
- **Bàn phím điện thoại:** Dùng bàn phím gốc của iOS/Android để gõ tiếng Việt có dấu nhanh (Telex/VNI).

### Clipboard 2 chiều (an toàn cho AutoCAD, Blender, Office)
- **Chỉ hoạt động khi đang có phiên kết nối:** khi không có phiên điều khiển nào, MiniRemote hoàn toàn không mở hay theo dõi clipboard của Windows; khi có phiên, Host chỉ đọc văn bản (`CF_UNICODETEXT`) mà tuyệt đối không ghi đè hay làm mất định dạng gốc của AutoCAD/Blender/Office/HTML.
- **Máy tính → Điện thoại:** Copy trên máy tính, chạm nhẹ vào màn hình điện thoại là nội dung đã tự vào clipboard điện thoại.
- **Điện thoại → Máy tính:** Chạm nút **Dán** trong menu `⋯` (trên iPhone, iOS bắt buộc hiện bong bóng xác nhận **"Dán"** của hệ thống khi đọc clipboard), hoặc bật tự đồng bộ khi quay lại ứng dụng trong Cài đặt.
- **Máy Windows → Máy Windows:** Tự đồng bộ một lần khi chuyển cửa sổ lại màn hình điều khiển hoặc khi nhấn `Ctrl+V` (không polling nền).

### Tạm ngưng nhận kết nối
- Nhấp chuột phải vào biểu tượng **MiniRemote ở khay hệ thống** → chọn **Tạm ngưng nhận kết nối** để tạm chặn mọi kết nối mới (trên điện thoại máy sẽ hiện trạng thái `⏸ Tạm ngưng`), bấm **Tiếp tục nhận kết nối** khi muốn mở lại. Lưu ý: đóng icon khay hệ thống không tắt dịch vụ nền.

### Truyền tệp 2 chiều (3 cách)
1. **Gửi từ điện thoại lên máy tính:** Bấm **📁 Tệp** → tab **Gửi lên máy** → chọn ảnh/tệp. Tệp được lưu tự động vào thư mục **`Downloads\MiniRemote`** trên máy tính.
2. **Lấy tệp từ máy tính về điện thoại:** Bấm **📁 Tệp** → tab **Lấy từ máy** → duyệt thư mục (Desktop, Documents, Downloads...) → bấm tải.
3. **Gửi nhanh từ Windows sang điện thoại:** Trên máy tính đang kết nối, nhấp chuột phải vào bất kỳ tệp nào → **Send to** → **MiniRemote (gửi tới điện thoại)** → điện thoại sẽ hiện hộp thoại tải ngay.

### Ctrl+Alt+Del & Chất lượng hình ảnh
- Trong menu nhanh (`⋯`) của màn hình điều khiển: có nút **Ctrl+Alt+Del** (mở khoá/đăng nhập Windows), chọn **Chất lượng** (`Tự động`, `Mượt`, `Rõ nét`, `Siêu nét`) và xem thống kê mạng.

---

## 5. Thêm thiết bị khác & Thu hồi quyền truy cập

- **Mời thêm thiết bị (điện thoại thứ 2, iPad, laptop):** Trong danh sách máy tính, bấm `⋯` → **Mời thiết bị mới** → quét QR trên thiết bị mới (mã dùng 1 lần, hết hạn sau 10 phút). Hoặc nhấp chuột phải vào biểu tượng **MiniRemote ở khay hệ thống (góc dưới phải Windows)** → **Hiện mã ghép nối**.
- **Thu hồi thiết bị cũ / mất máy:** Bấm `⋯` → **Thiết bị được phép** → **Thu hồi** (hoặc mở trang quản lý local từ khay hệ thống trên máy tính). Thiết bị bị thu hồi sẽ mất quyền kết nối ngay lập tức.
- **Cập nhật máy tính từ xa:** Bấm `⋯` → **Cập nhật máy này ngay** (hoặc từ khay hệ thống / trang quản lý local → **Kiểm tra cập nhật**).

---

## 6. Mẹo mạng để kết nối nhanh nhất (bao gồm mạng Deco / 2 lớp NAT)

- MiniRemote kết nối trực tiếp P2P (không dùng máy chủ trung gian TURN), tận dụng **IPv6 trực tiếp**, **UPnP/NAT-PMP** và **STUN hole-punching** trên 1 cổng UDP cố định.
- **Nếu nhà dùng bộ phát Mesh/Deco cắm sau modem nhà mạng (2 lớp NAT):**
  - **Cách tốt nhất:** chuyển Deco sang chế độ **Access Point (AP Mode)** trong ứng dụng Deco, hoặc đặt modem nhà mạng sang **Bridge Mode** (còn 1 lớp NAT) và bật **IPv6** trên router/modem.
  - Nếu giữ 2 lớp NAT, MiniRemote vẫn đục lỗ trực tiếp khi cả hai lớp NAT là Endpoint-Independent (giữ nguyên cổng).
- **Mạng công ty / tường lửa chặt:** nếu cả hai đầu đều sau Symmetric NAT và không có IPv6 (hoặc tường lửa chặn toàn bộ UDP ra ngoài), kết nối P2P trực tiếp sẽ không thông vì MiniRemote không sử dụng máy chủ trung gian.
- **Gỡ lỗi kết nối nâng cao (chỉ bật khi cần chẩn đoán):**
  ```powershell
  & "C:\Program Files\MiniRemote\mrhost.exe" debug-ice on
  # ... thử kết nối rồi xem log bằng mrhost.exe logs ...
  & "C:\Program Files\MiniRemote\mrhost.exe" debug-ice off
  ```

---

## 7. Xử lý sự cố nhanh

Mở PowerShell trên máy tính và chạy các lệnh sau (tại `C:\Program Files\MiniRemote\`):

```powershell
# Xem trạng thái dịch vụ, phiên bản, OpenH264 và số thiết bị tin cậy
& "C:\Program Files\MiniRemote\mrhost.exe" status

# Xem 100 dòng nhật ký mới nhất
& "C:\Program Files\MiniRemote\mrhost.exe" logs

# Kiểm tra bảo mật (thiết bị tin cậy, lâu không dùng, chữ ký, OpenH264)
& "C:\Program Files\MiniRemote\mrhost.exe" diag --security

# Kiểm tra kết nối mạng (STUN, UPnP, Signaling Nostr/MQTT)
& "C:\Program Files\MiniRemote\mrhost.exe" diag --rtc
```

---

## 8. Gỡ cài đặt

Mở **Settings → Apps → Installed apps** (hoặc **Control Panel → Uninstall a program**) → chọn **MiniRemote Host** → **Uninstall**.

- Trình gỡ cài đặt sẽ hỏi **"Bạn có muốn giữ lại dữ liệu ghép nối không?"** (mặc định: **Có**, để nếu cài lại sau này không cần ghép nối lại điện thoại; chọn **Không** để xoá sạch `%ProgramData%\MiniRemote`).
- Dịch vụ Windows, luật tường lửa, Registry `SoftwareSASGeneration`, thiết lập nguồn điện (nếu đã thay đổi) và lối tắt SendTo đều được dọn dẹp / khôi phục tự động.

---

## Dành cho người phát triển / phát hành bản mới

- Tạo cặp khoá ký phát hành (chỉ chạy 1 lần trên máy phát hành):
  ```powershell
  .\tools\new-release-key.ps1
  ```
  > **Cảnh báo bảo mật:** Khoá bí mật được mã hoá bằng mật khẩu (`scrypt` + `AES-256-GCM`) tại `%USERPROFILE%\.miniremote\release-key` (ngoài thư mục repo, không bao giờ commit hay đưa lên GitHub Actions). **Hãy sao lưu bản đã mã hoá sang 1 USB cất riêng** — xem thêm [SECURITY.md](SECURITY.md) về quy trình thay khoá khẩn cấp. Nếu đã tạo khoá ở bản trước, chạy `.\tools\encrypt-release-key.ps1` để mã hoá khoá hiện tại.
- Đóng gói và phát hành bằng 1 lệnh:
  ```powershell
  .\tools\release.ps1 -Version 1.0.0 -Notes "Phát hành chính thức v1.0.0"
  ```
- Kiểm tra toàn bộ CI cục bộ trước khi push:
  ```powershell
  .\tools\check-ci.ps1
  ```
