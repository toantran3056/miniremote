# PROGRESS.md — Tiến độ dự án MiniRemote

## Trạng thái hiện tại
- **Phase hiện tại:** Phase 0 — Môi trường và khung dự án (**HOÀN THÀNH**)
- **Phase tiếp theo:** Phase 1 — Signaling không server (chờ người dùng xác nhận)

---

## Phiên bản công cụ môi trường (đã kiểm tra / cài đặt)
| Công cụ | Phiên bản | Đường dẫn / Ghi chú |
|---|---|---|
| Git | `2.55.0.windows.5` | `C:\Program Files\Git\cmd\git.exe` |
| Go | `go1.27.4 windows/amd64` | `C:\Program Files\Go\bin\go.exe` (cài qua winget `GoLang.Go`) |
| Node.js | `v22.13.1` (LTS) | `C:\Program Files\nodejs\node.exe` |
| npm | `10.9.2` | Dùng `npm.cmd` trên PowerShell nếu ExecutionPolicy chặn `npm.ps1` |
| MinGW-w64 (GCC) | `16.2.0` (`x86_64-ucrt-posix-seh`, WinLibs r3) | Cài qua winget `BrechtSanders.WinLibs.POSIX.UCRT` |
| Inno Setup | `6.7.3` | `C:\Users\toant\AppData\Local\Programs\Inno Setup 6\ISCC.exe` (cài qua winget `JRSoftware.InnoSetup`) |

## Thư viện bên thứ ba
- **Cisco OpenH264 `v2.7.0`** (`host/third_party/openh264/`):
  - Binary: `openh264-2.7.0-win64.dll` (975,352 bytes) từ `https://ciscobinary.openh264.org/openh264-2.7.0-win64.dll.bz2`
  - SHA-256 đã xác minh khớp với chữ ký chính thức của Cisco: `0ef5e7f3b38753b15c13afa0418d4d7805fa228e6adfd3e425bbf758cff1c288`
  - Headers chính thức cùng tag `v2.7.0`: `codec_api.h`, `codec_app_def.h`, `codec_def.h`, `codec_ver.h` trong `host/third_party/openh264/include/`.

---

## Chi tiết theo từng Phase

### Phase 0: Môi trường và khung dự án — [HOÀN THÀNH] (2026-11-29)
**Đã hoàn thành:**
- Kiểm tra và cài đặt đầy đủ toolchain: Git, Go 1.27.4, Node.js 22.13.1, MinGW-w64 GCC 16.2.0 (UCRT), Inno Setup 6.7.3.
- Khởi tạo Git repository (`git init`) và `.gitignore`.
- Tạo đầy đủ cấu trúc thư mục theo §3 `PLAN.md` (`host/`, `web/`, `protocol/`, `installer/`, `tools/`).
- Khởi tạo Go module `miniremote/host` (`host/go.mod`) và CLI skeleton `host/cmd/mrhost/main.go`.
- Khởi tạo web app Controller với Vite + TypeScript + Preact (`web/`).
- Tải và xác minh SHA-256 cho OpenH264 `v2.7.0` Win64 DLL + bộ C headers chính thức.
- Viết wrapper cgo `host/internal/encode/openh264_version.go` và unit test `openh264_version_test.go` gọi `WelsGetCodecVersionEx`.
- Viết script `tools/build.ps1` (build Host + copy DLL + build Web) và `tools/dev.ps1`.
- Tạo `DECISIONS.md`, `protocol/PROTOCOL.md` (chi tiết hoá từ §5), `README.md`, `installer/mrhost.iss` (stub).

**Kết quả kiểm tra tự động:**
- `go test -v ./...` (với `CGO_ENABLED=1`): **PASS** — `TestOpenH264Version` tải và đọc được phiên bản `2.7.0`.
- `npm.cmd run build` trong `web/`: **PASS** (`tsc -b && vite build`, bundle JS gzip 7.44 kB).
- `powershell -ExecutionPolicy Bypass -File tools/build.ps1`: **PASS** — xuất ra `bin\mrhost.exe` + `bin\openh264-2.7.0-win64.dll` và `web\dist`.
- `.\bin\mrhost.exe diag`: **PASS** — in `openh264: OK (version 2.7.0, ...)`.

**Còn dở dang / Lỗi đã biết:**
- Không có lỗi chặn.
- Ghi chú môi trường: `npm.ps1` bị PowerShell ExecutionPolicy trên máy chặn, nên các script dùng `npm.cmd` để chạy ổn định.

**Bước test thủ công cho người dùng (tuỳ chọn cho Phase 0):**
1. Mở terminal mới (để nhận `PATH` mới của Go và MinGW-w64) tại `c:\Toan\Antigravity\miniremote`.
2. Chạy `powershell -ExecutionPolicy Bypass -File tools\build.ps1` rồi `.\bin\mrhost.exe diag` để xác nhận hoạt động trên máy ngoài sandbox.
3. Xác nhận các điểm làm rõ kiến trúc (nếu có) trước khi cho phép chuyển sang **Phase 1**.
