# Generate the MiniRemote Ed25519 release signing keypair (ONE-TIME setup on release PC).
# Secret key is stored ONLY outside the repository at: %USERPROFILE%\.miniremote\release-key
# Public key is written to: host\internal\updater\release_pubkey.txt (safe to commit).

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$KeyDir = Join-Path $env:USERPROFILE ".miniremote"
$PrivPath = Join-Path $KeyDir "release-key"
$PubPath = Join-Path $Root "host\internal\updater\release_pubkey.txt"

if (Test-Path $PrivPath) {
    Write-Host "KHOÁ BÍ MẬT ĐÃ TỒN TẠI: $PrivPath" -ForegroundColor Yellow
    Write-Host "Từ chối ghi đè để tránh làm hỏng khả năng tự cập nhật của các máy đã cài." -ForegroundColor Yellow
    Write-Host "Nếu bạn thật sự muốn tạo khoá mới (các máy cũ sẽ phải cài lại Setup mới), hãy sao lưu rồi xoá thủ công tệp trên."
    exit 1
}

$mrhost = Join-Path $Root "bin\mrhost.exe"
if (-not (Test-Path $mrhost)) {
    Write-Host "==> Building mrhost.exe first..." -ForegroundColor Cyan
    & (Join-Path $Root "tools\build.ps1") -HostOnly
    if ($LASTEXITCODE -ne 0) { throw "build failed" }
}

New-Item -ItemType Directory -Force -Path $KeyDir | Out-Null
$sec1 = Read-Host "Đặt mật khẩu mã hoá khoá phát hành (tối thiểu 8 ký tự)" -AsSecureString
$sec2 = Read-Host "Nhập lại mật khẩu để xác nhận" -AsSecureString
$p1 = [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec1))
$p2 = [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec2))
if ($p1 -ne $p2 -or $p1.Length -lt 8) {
    Write-Host "Mật khẩu không khớp hoặc dưới 8 ký tự." -ForegroundColor Red
    exit 1
}
try {
    $env:MR_RELEASE_PASSPHRASE = $p1
    $pubKey = & $mrhost release-keygen --priv-out $PrivPath --pub-out $PubPath
    if ($LASTEXITCODE -ne 0) { throw "release-keygen failed" }
} finally {
    Remove-Item Env:\MR_RELEASE_PASSPHRASE -ErrorAction SilentlyContinue
    $p1 = $null; $p2 = $null
}

Write-Host ""
Write-Host "=== ĐÃ TẠO CẶP KHOÁ KÝ PHÁT HÀNH (Ed25519) ===" -ForegroundColor Green
Write-Host "  Khoá bí mật (GIỮ KÍN, NGOÀI REPO) : $PrivPath"
Write-Host "  Khoá công khai (nhúng vào binary) : $PubPath"
Write-Host "  Public Key (base64)               : $pubKey"
Write-Host ""
Write-Host "CẢNH BÁO SAO LƯU QUAN TRỌNG:" -ForegroundColor Yellow
Write-Host "  1. Sao lưu tệp '$PrivPath' vào nơi an toàn (USB / trình quản lý mật khẩu)."
Write-Host "  2. KHÔNG BAO GIỜ commit tệp khoá bí mật lên Git hoặc đưa vào GitHub Actions."
Write-Host "  3. Nếu mất khoá bí mật, các máy đã cài sẽ KHÔNG thể tự động cập nhật nữa"
Write-Host "     (phải cài đè bằng file MiniRemote-Setup mới có khoá công khai mới)."
Write-Host "  4. Hãy commit tệp 'host/internal/updater/release_pubkey.txt' trước khi chạy tools/release.ps1."
