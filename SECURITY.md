# Bảo mật & Mô hình mối đe doạ — MiniRemote

Tài liệu này tóm tắt các mối đe doạ chính đối với MiniRemote và các biện pháp phòng thủ đang áp dụng (từ bản `v1.1.0`).

---

## 1. Mô hình mối đe doạ chính

1. **Tài khoản / repo GitHub bị chiếm → PWA trên GitHub Pages bị chèn mã độc:**
   - Kẻ tấn công cố gắng đọc khoá thiết bị Controller trong IndexedDB để trích xuất và điều khiển máy tính từ xa.
   - **Phòng thủ:**
     - **Khoá Controller không thể trích xuất (`extractable: false`):** tạo và lưu bằng WebCrypto `Ed25519` + `X25519` trực tiếp dưới dạng `CryptoKey` trong IndexedDB (hỗ trợ trên Chrome 113+ Windows/Android, Safari 17+ iOS/macOS, Firefox 130+). JS độc chạy sau này không thể đọc hay xuất byte khoá bí mật mang đi nơi khác.
     - *Ngoại lệ trình duyệt cũ:* nếu trình duyệt không hỗ trợ WebCrypto Ed25519/X25519, app tự rơi về khoá TweetNaCl truyền thống (có thể đọc từ IndexedDB).
     - **Di chuyển không cần ghép nối lại:** thiết bị cũ đã ghép nối tự sinh khoá non-extractable mới và đăng ký xoay khoá (`key_rotate` có chữ ký chứng minh sở hữu khoá mới) qua phiên WebRTC đã xác thực; Host thay khoá cũ bằng khoá mới và ghi nhật ký.
     - **Content-Security-Policy (CSP) chặt** trong `web/index.html`: `default-src 'self'; script-src 'self'` (chặn inline script & `eval`), `connect-src` chỉ cho phép `'self'` + đúng danh sách relay Nostr / broker MQTT mặc định (+ `ws://127.0.0.1:*` cho test cục bộ), `object-src 'none'`, `base-uri 'none'`. Không tải script/font/CSS bên thứ ba; không dùng `innerHTML`/`dangerouslySetInnerHTML` với dữ liệu từ mạng (mã QR SVG hiển thị qua `<img src="data:image/svg+xml,...">`).
     - **Cảnh báo bất thường từ Host:** mỗi khi có phiên mới kết nối, Host hiện thông báo tray trên máy tính **và** gửi thông báo mã hoá tới tất cả các thiết bị đã ghép nối khác đang online (`"<thiết bị X> vừa kết nối lúc HH:MM"`). `localui` và Controller hiển thị lần kết nối cuối + IP nguồn, đồng thời gắn nhãn **"Lâu không dùng (>90 ngày) — gợi ý thu hồi"**.

2. **Tấn công chuỗi cung ứng (npm / Go / GitHub Actions):**
   - **GitHub Actions:** toàn bộ action được ghim theo **full 40-char commit SHA** (không dùng tag `@v5`), quyền mặc định `contents: read` (chỉ job `deploy` có `pages: write` và `id-token: write`), không dùng secrets, không chạy trên `pull_request` từ fork, có `concurrency` chống ghi đè, bật Dependabot hằng tuần (gom nhóm).
   - **npm:** dùng `npm ci` + lockfile, `web/.npmrc` bật `ignore-scripts=true` và `save-exact=true` (toàn bộ 440 gói hiện tại cài và build Vite/Vitest/PWA sạch với `ignore-scripts=true`, không có ngoại lệ nào cần chạy postinstall script), ghim phiên bản chính xác trong `package.json` (không `^`/`~`), chạy `npm audit signatures` trong CI và `tools/check-ci.ps1`.
   - **Go:** `GOFLAGS=-mod=readonly`, `go.sum` đầy đủ, chạy `govulncheck ./...` trong `tools/check-ci.ps1`.
   - **Quy định nâng cấp thư viện:** chỉ nâng phiên bản dependency sau khi bản đó đã phát hành ít nhất **7 ngày** và đã đọc changelog (trừ bản vá lỗ hổng bảo mật khẩn cấp đã xác minh).

3. **Khoá ký phát hành Host bị lộ hoặc bị mất:**
   - **Mã hoá tại chỗ:** khoá bí mật phát hành (`%USERPROFILE%\.miniremote\release-key`, luôn nằm ngoài repo, không bao giờ lên GitHub hay GitHub Actions) được mã hoá bằng mật khẩu mạnh (`scrypt N=32768,r=8,p=1` + `AES-256-GCM`). Chạy `.\tools\encrypt-release-key.ps1` để mã hoá khoá hiện có; `.\tools\release.ps1` hỏi mật khẩu mỗi lần ký.
   - **Sao lưu an toàn:** sao lưu 1 bản tệp `release-key` **đã mã hoá** lên 1 USB cất riêng; **không** lưu bản chưa mã hoá lên cloud và **không bao giờ** đẩy lên GitHub.
   - **Quy trình thay khoá khẩn cấp (Key Rotation / Handover):**
     - `mrhost.exe` hỗ trợ danh sách nhiều khoá công khai trong `host/internal/updater/release_pubkey.txt` và hỗ trợ trường `handover: { newPubKey, handoverSig }` trong `manifest.json` (trong đó `handoverSig` là chữ ký của khoá cũ lên chuỗi `"mr-key-handover:" + newPubKey`).
     - **Trường hợp 1 — Còn khoá cũ (nghi sắp lộ / thay định kỳ):**
       1. Tạo khoá mới đã mã hoá bằng mật khẩu mới; thêm khoá công khai mới vào `release_pubkey.txt`.
       2. Phát hành 1 bản chuyển tiếp (ký `manifest.json` bằng khoá mới kèm `handover` ký bằng khoá cũ). Các máy cũ xác thực chữ ký chuyển giao và tự nâng cấp lên bản mang khoá công khai mới.
       3. Sau khi các máy đã nâng cấp, bỏ khoá cũ khỏi `release_pubkey.txt` ở bản phát hành kế tiếp.
     - **Trường hợp 2 — Mất khoá cũ hoàn toàn hoặc khoá cũ đã bị chiếm:**
       1. Thay thế toàn bộ `release_pubkey.txt` bằng khoá công khai mới, phát hành `MiniRemote-Setup` mới.
       2. Cài đè thủ công bằng `MiniRemote-Setup` mới trên từng máy (dữ liệu ghép nối vẫn được giữ nguyên).

---

## 2. Bảo mật tại máy Host Windows

- **Khoá danh tính Host:** lưu bằng Windows DPAPI (`CRYPTPROTECT_LOCAL_MACHINE`) trong `%ProgramData%\MiniRemote\identity.dpapi` với ACL chỉ cho `SYSTEM` + `Administrators`.
- **Named Pipe nội bộ:**
  - `\\.\pipe\MiniRemote-agent-<sid>`: SDDL chỉ `NT AUTHORITY\SYSTEM` + kiểm chứng đường dẫn thực thi `mrhost.exe` + chặn kết nối từ xa.
  - `\\.\pipe\MiniRemote-tray`: SDDL chỉ `SYSTEM` + `Administrators` + `Interactive Users` + kiểm chứng `mrhost.exe` + chặn kết nối từ xa.
- **Trang quản lý local (`localui`):** chỉ lắng nghe `127.0.0.1:<random-port>`, yêu cầu bearer token ngẫu nhiên mỗi lần khởi động, kiểm tra chặt header `Host` (chống DNS rebinding) và `Origin`, yêu cầu xác nhận khi thu hồi thiết bị hoặc tạo mã ghép nối mới.
- **Kiểm tra nhanh trên máy Host:** chạy `& "C:\Program Files\MiniRemote\mrhost.exe" diag --security`.
