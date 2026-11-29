# MiniRemote

Phần mềm điều khiển máy Windows từ xa qua Internet (không cần server riêng, không mở port, không VPN).

> Dự án đang trong quá trình phát triển theo đặc tả trong [PLAN.md](PLAN.md). Tài liệu hướng dẫn cài đặt đầy đủ cho người dùng cuối sẽ được hoàn thiện ở Phase 10.

## Build nhanh (Dev)
```powershell
powershell -ExecutionPolicy Bypass -File tools\build.ps1
.\bin\mrhost.exe diag
```

## Mẹo mạng
Để ưu tiên kết nối trực tiếp (không cần máy chủ trung gian) khi điều khiển từ 4G/5G, nên nối máy Windows (Host) trực tiếp vào modem nhà mạng bằng Wi-Fi hoặc dây LAN (không bắt buộc).
