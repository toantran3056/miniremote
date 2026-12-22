# One-command MiniRemote release script:
#   .\tools\release.ps1 -Version 1.0.0 [-Notes "Bản phát hành đầu tiên"] [-SkipUpload] [-SkipCI]
#
# Steps:
#   1. Run tools/check-ci.ps1
#   2. Build mrhost.exe (Release, with version info + icon + embedded release public key)
#   3. Build dist\MiniRemote-Setup-<Version>.exe via Inno Setup (ISCC.exe)
#   4. Generate dist\manifest.json and sign dist\manifest.sig using %USERPROFILE%\.miniremote\release-key
#   5. Create git tag v<Version> and upload release assets via GitHub CLI (gh)

param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^\d+\.\d+\.\d+$')]
    [string]$Version,

    [string]$Notes = "",
    [string]$MinVersion = "",
    [string]$Repo = "toantran3056/miniremote",
    [switch]$SkipCI,
    [switch]$SkipUpload
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$DistDir = Join-Path $Root "dist"
$KeyPath = Join-Path $env:USERPROFILE ".miniremote\release-key"

# 1. Verify release signing key exists
if (-not (Test-Path $KeyPath)) {
    Write-Host "Chưa có khoá ký phát hành tại: $KeyPath" -ForegroundColor Red
    Write-Host "Hãy chạy một lần duy nhất: .\tools\new-release-key.ps1" -ForegroundColor Yellow
    exit 1
}

# 2. Locate Inno Setup Compiler (ISCC.exe)
$iscc = (Get-Command iscc -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Source -ErrorAction SilentlyContinue)
if (-not $iscc) {
    $candidates = @(
        "C:\Program Files (x86)\Inno Setup 6\ISCC.exe",
        "C:\Program Files\Inno Setup 6\ISCC.exe",
        "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe"
    )
    $iscc = $candidates | Where-Object { Test-Path $_ } | Select-Object -First 1
}
if (-not $iscc) {
    Write-Host "Không tìm thấy Inno Setup 6 (ISCC.exe)." -ForegroundColor Red
    Write-Host "Cài đặt bằng lệnh: winget install JRSoftware.InnoSetup" -ForegroundColor Yellow
    exit 1
}

# 3. Run CI checks (web tsc + vite build + unit tests + Go unit tests)
if (-not $SkipCI) {
    Write-Host "==> [1/5] Running tools/check-ci.ps1 ..." -ForegroundColor Cyan
    & (Join-Path $Root "tools\check-ci.ps1")
    if ($LASTEXITCODE -ne 0) { throw "check-ci.ps1 failed" }
} else {
    Write-Host "==> [1/5] Skipping check-ci.ps1 (-SkipCI)" -ForegroundColor Yellow
}

# 4. Build Web + Host (so mrhost.exe embeds the exact matching web/dist version)
Write-Host "==> [2/5] Building Web + mrhost.exe v$Version ..." -ForegroundColor Cyan
& (Join-Path $Root "tools\build.ps1") -Release -Version $Version
if ($LASTEXITCODE -ne 0) { throw "build.ps1 failed" }

# 5. Build MiniRemote-Setup-<Version>.exe via Inno Setup
Write-Host "==> [3/5] Building installer dist\MiniRemote-Setup-$Version.exe ..." -ForegroundColor Cyan
New-Item -ItemType Directory -Force -Path $DistDir | Out-Null
& $iscc "/DAppVersion=$Version" (Join-Path $Root "installer\mrhost.iss")
if ($LASTEXITCODE -ne 0) { throw "ISCC failed with exit code $LASTEXITCODE" }

$setupPath = Join-Path $DistDir "MiniRemote-Setup-$Version.exe"
if (-not (Test-Path $setupPath)) {
    throw "Expected installer not found at $setupPath"
}

# 6. Generate manifest.json + sign manifest.sig
Write-Host "==> [4/5] Generating manifest.json & signing manifest.sig ..." -ForegroundColor Cyan
$sha256 = (Get-FileHash $setupPath -Algorithm SHA256).Hash.ToLower()
$size = (Get-Item $setupPath).Length
$downloadUrl = "https://github.com/$Repo/releases/download/v$Version/MiniRemote-Setup-$Version.exe"

$manifestObj = [ordered]@{
    version    = $Version
    url        = $downloadUrl
    sha256     = $sha256
    size       = $size
}
if ($MinVersion) { $manifestObj["minVersion"] = $MinVersion }
if ($Notes) { $manifestObj["notes"] = $Notes }

$manifestPath = Join-Path $DistDir "manifest.json"
$sigPath = Join-Path $DistDir "manifest.sig"
$manifestJson = ($manifestObj | ConvertTo-Json -Depth 4) + "`n"
[System.IO.File]::WriteAllText($manifestPath, $manifestJson, (New-Object System.Text.UTF8Encoding $false))

$mrhost = Join-Path $Root "bin\mrhost.exe"
$keyText = Get-Content -Raw $KeyPath
$isEncrypted = ($keyText.TrimStart().StartsWith("{") -and $keyText.Contains('"kdf"'))
if ($isEncrypted -and -not $env:MR_RELEASE_PASSPHRASE) {
    $sec = Read-Host "Nhập mật khẩu giải mã khoá phát hành ($KeyPath)" -AsSecureString
    $env:MR_RELEASE_PASSPHRASE = [Runtime.InteropServices.Marshal]::PtrToStringAuto(
        [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
    )
}
try {
    & $mrhost sign-manifest --manifest $manifestPath --key $KeyPath --out $sigPath
    if ($LASTEXITCODE -ne 0) { throw "sign-manifest failed" }
} finally {
    if ($isEncrypted) {
        Remove-Item Env:\MR_RELEASE_PASSPHRASE -ErrorAction SilentlyContinue
    }
}

Write-Host ""
Write-Host "Release artifacts ready in ${DistDir}:" -ForegroundColor Green
Write-Host "  - MiniRemote-Setup-$Version.exe ($size bytes, SHA-256: $sha256)"
Write-Host "  - manifest.json"
Write-Host "  - manifest.sig"

if ($SkipUpload) {
    Write-Host "==> [5/5] Skipped GitHub Release upload (-SkipUpload)." -ForegroundColor Yellow
    exit 0
}

# 7. Create git tag and upload GitHub Release via gh
$gh = Get-Command gh -ErrorAction SilentlyContinue
if (-not $gh) {
    Write-Host ""
    Write-Host "Chưa cài GitHub CLI (gh). Các tệp phát hành đã sẵn sàng trong thư mục dist\." -ForegroundColor Yellow
    Write-Host "Để tự động tạo GitHub Release lần sau, chạy 1 lần duy nhất:" -ForegroundColor Cyan
    Write-Host "  winget install GitHub.cli"
    Write-Host "  gh auth login"
    Write-Host "Sau đó chạy lại: .\tools\release.ps1 -Version $Version"
    exit 0
}

Write-Host "==> [5/5] Pushing main + tag v$Version, publishing GitHub Release & verifying Pages..." -ForegroundColor Cyan
Push-Location $Root
try {
    git push origin main
    if ($LASTEXITCODE -ne 0) { throw "git push origin main failed" }

    $tag = "v$Version"
    $existingTag = git tag -l $tag
    if (-not $existingTag) {
        git tag -a $tag -m "MiniRemote $tag"
        if ($LASTEXITCODE -ne 0) { throw "git tag $tag failed" }
    }
    git push origin $tag
    if ($LASTEXITCODE -ne 0) { throw "git push $tag failed" }

    $releaseNotes = if ($Notes) { $Notes } else { "MiniRemote Host $tag" }
    & gh release create $tag $setupPath $manifestPath $sigPath `
        --repo $Repo `
        --title "MiniRemote $tag" `
        --notes $releaseNotes
    if ($LASTEXITCODE -ne 0) { throw "gh release create failed" }

    # Wait for GitHub Actions Pages deploy workflow to finish
    Write-Host "==> Waiting for GitHub Pages deploy workflow..." -ForegroundColor Cyan
    Start-Sleep -Seconds 5
    $runId = & gh run list --repo $Repo --workflow "pages.yml" --branch main --limit 1 --json databaseId --jq ".[0].databaseId"
    if ($runId) {
        & gh run watch $runId --repo $Repo --exit-status
        if ($LASTEXITCODE -ne 0) { throw "GitHub Pages workflow failed (run $runId)" }
    }

    # Verify live Pages version.json matches $Version
    $owner = $Repo.Split('/')[0]
    $repoName = $Repo.Split('/')[1]
    $pagesVerUrl = "https://$owner.github.io/$repoName/version.json"
    Write-Host "==> Verifying $pagesVerUrl ..." -ForegroundColor Cyan
    $verified = $false
    for ($i = 0; $i -lt 12; $i++) {
        try {
            $resp = Invoke-RestMethod -Uri "${pagesVerUrl}?t=$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds())" -Headers @{ "Cache-Control" = "no-cache" } -TimeoutSec 10
            if ($resp.version -eq $Version) {
                $verified = $true
                break
            }
            Write-Host "  Pages version.json currently '$($resp.version)', waiting for '$Version'..."
        } catch {
            Write-Host "  Waiting for $pagesVerUrl..."
        }
        Start-Sleep -Seconds 5
    }
    if (-not $verified) {
        throw "Pages $pagesVerUrl did not report version $Version after 60s"
    }
    Write-Host ""
    Write-Host "Host $Version đã phát hành – PWA đã cập nhật lên $Version" -ForegroundColor Green
} finally {
    Pop-Location
}
