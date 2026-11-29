# PROGRESS.md — Tiến độ dự án MiniRemote

## Trạng thái hiện tại
- **Phase hiện tại:** Phase 3.1 — Tối ưu hiệu năng stream & Sửa UPnP (**CHỜ NGƯỜI DÙNG TEST THỦ CÔNG & XÁC NHẬN**)
- **Phase tiếp theo:** Phase 4 — Điều khiển chuột, bàn phím, cảm ứng (chưa bắt đầu)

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

## Bảng số liệu trước / sau tối ưu (Phase 3.1 — máy i7-11800H, 1080p)

| Hạng mục | Trước (Phase 3) | Sau (Phase 3.1) |
|---|---|---|
| Chuyển màu BGRA → I420 (1080p, C `-O2`) | `2.98 ms/frame` | `2.98 ms/frame` (< 8 ms mục tiêu) |
| OpenH264 1080p (Motion) | `15.10 ms` (1 slice, ScreenMode; YouTube thực tế ~7 fps) | **`0.88 ms/frame`** (4 slices `SM_FIXEDSLCNUM_SLICE`, `CAMERA_VIDEO_REAL_TIME`, `LOW_COMPLEXITY`) |
| OpenH264 1080p (Office text) | `9.31 ms/frame` (ScreenMode) | **`4.25 ms/frame`** (CameraMode, 4 slices) |
| Media Foundation HW H.264 (Intel QSV MFT, CPU NV12) | Chưa có | Đã triển khai & test pass (`37.86 ms/frame` do CPU→GPU copy; `NewBestEncoder` tự benchmark < 15 ms nên tự chọn 4-slice OpenH264 nhanh hơn) |
| Kiến trúc pipeline | 1 luồng capture+encode, dễ tích luỹ trễ | **2 luồng tách biệt + khe đơn latest-frame-wins** (0 hàng chờ), `Duration` theo timestamp capture thật, tự hạ bậc `1080p → 900p → 720p` |
| UPnP (`diag --rtc` trên mạng nhà) | Lỗi do router trả external IP `""` | **OK** (`UPnP-IGDv2`, mapped & kiểm chứng STUN khớp **`116.108.185.34:51250`**) |

---

## Chi tiết Phase 3.1 (2026-11-29)
- **Đo từng khâu & `diag` phần cứng:** `host/internal/encode/sysdiag*` liệt kê CPU, GPU, và encoder H.264 phần cứng Media Foundation (`NVIDIA H.264 Encoder MFT`, `Intel® Quick Sync Video H.264 Encoder MFT`); Host gửi `hstats` mỗi giây lên Controller.
- **Zero-queue + True timestamps + Auto-resolution:** `host/internal/peer/streamer.go` tách 2 goroutine capture/encode qua khe đơn latest-frame-wins, đếm số frame bỏ, dùng `capturedAt` thật cho `Duration`, tự hạ bậc `1080p → 900p → 720p` khi quá ngân sách 2 giây liên tiếp và tăng lại sau 5 giây dư tải.
- **OpenH264 đa luồng & MF HW H.264:** `host/internal/encode/openh264_c.c` bật 4 slices + `iMultipleThreadIdc=4`; thêm `host/internal/encode/mf_h264*` theo interface `Encoder` + `NewBestEncoder` tự chọn encoder nhanh nhất.
- **Controller (`web/src/ui/viewer.tsx`, `stats.ts`, `session.ts`):** Đọc marker độ trễ trong `requestVideoFrameCallback`, hiển thị `Jitter buffer`, trạng thái `jitterBufferTarget`, và dòng `Host: cap ... · conv ... · enc ... · fps chụp/mã hoá ... · bỏ ... · encoder ...`.
- **UPnP 3 nhánh + kiểm chứng STUN:** `host/internal/netmap/netmap.go` + unit test `TestUPnPThreeWayClassificationAndSTUNVerify` (phân biệt rỗng/lỗi, private/double-NAT, public).

**Kết quả kiểm tra tự động:**
- `go test -v ./...`: **PASS** toàn bộ 6 package (`config`, `encode`, `netmap`, `peer`, `signal`, `turn`).
- `npm.cmd test`: **PASS** (5/5 tests).
- `tools/build.ps1`: **PASS**.
- `.\bin\mrhost.exe diag --rtc`: **PASS** — UPnP `OK (116.108.185.34:51250)` + STUN + 4/4 TURN Allocate OK.
