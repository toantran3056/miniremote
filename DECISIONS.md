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
