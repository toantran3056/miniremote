# Encrypt an existing plaintext MiniRemote Ed25519 release key with a passphrase (scrypt + AES-256-GCM).
# Usage: .\tools\encrypt-release-key.ps1

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$KeyPath = Join-Path $env:USERPROFILE ".miniremote\release-key"

if (-not (Test-Path $KeyPath)) {
    Write-Host "Không tìm thấy khoá phát hành tại: $KeyPath" -ForegroundColor Red
    exit 1
}

$mrhost = Join-Path $Root "bin\mrhost.exe"
if (-not (Test-Path $mrhost)) {
    Write-Host "==> Building mrhost.exe first..." -ForegroundColor Cyan
    & (Join-Path $Root "tools\build.ps1") -HostOnly
    if ($LASTEXITCODE -ne 0) { throw "build failed" }
}

$sec1 = Read-Host "Nhập mật khẩu bảo vệ khoá phát hành (tối thiểu 8 ký tự)" -AsSecureString
$sec2 = Read-Host "Nhập lại mật khẩu để xác nhận" -AsSecureString
$p1 = [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec1))
$p2 = [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec2))

if ($p1 -ne $p2) {
    Write-Host "Mật khẩu nhập lại không khớp!" -ForegroundColor Red
    exit 1
}
if ($p1.Length -lt 8) {
    Write-Host "Mật khẩu phải dài ít nhất 8 ký tự." -ForegroundColor Red
    exit 1
}

try {
    $env:MR_RELEASE_PASSPHRASE = $p1
    & $mrhost release-key-encrypt --key $KeyPath
    if ($LASTEXITCODE -ne 0) { throw "release-key-encrypt failed" }
    Write-Host "Đã mã hoá khoá phát hành thành công! Hãy sao lưu tệp đã mã hoá '$KeyPath' sang 1 USB cất riêng." -ForegroundColor Green
} finally {
    Remove-Item Env:\MR_RELEASE_PASSPHRASE -ErrorAction SilentlyContinue
    $p1 = $null; $p2 = $null
}
