# MiniRemote build script (Host + Web)
param(
    [switch]$HostOnly,
    [switch]$WebOnly,
    [switch]$Release
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot

# Ensure Go and MinGW-w64 are in PATH if installed in standard locations
$extraPaths = @(
    "C:\Program Files\Go\bin"
)
$winlibs = Get-ChildItem "$env:LOCALAPPDATA\Microsoft\WinGet\Packages\BrechtSanders.WinLibs.POSIX.UCRT*" -ErrorAction SilentlyContinue |
    ForEach-Object { Join-Path $_.FullName "mingw64\bin" } |
    Where-Object { Test-Path $_ }
$extraPaths += $winlibs

foreach ($p in $extraPaths) {
    if ((Test-Path $p) -and ($env:PATH -notlike "*$p*")) {
        $env:PATH = "$p;$env:PATH"
    }
}

if (-not $WebOnly) {
    # Ensure Cisco OpenH264 DLL is present & SHA-256 verified (downloaded directly from Cisco per license)
    $dllPath = Join-Path $Root "host\third_party\openh264\openh264-2.7.0-win64.dll"
    $expectedHash = "0ef5e7f3b38753b15c13afa0418d4d7805fa228e6adfd3e425bbf758cff1c288"
    $needFetch = $true
    if (Test-Path $dllPath) {
        $actualHash = (Get-FileHash $dllPath -Algorithm SHA256).Hash.ToLower()
        if ($actualHash -eq $expectedHash) {
            $needFetch = $false
        } else {
            Write-Host "OpenH264 DLL hash mismatch ($actualHash); re-downloading from Cisco..." -ForegroundColor Yellow
            Remove-Item $dllPath -Force
        }
    }
    if ($needFetch) {
        Write-Host "==> Fetching OpenH264 v2.7.0 DLL from Cisco..." -ForegroundColor Cyan
        go run (Join-Path $Root "tools\fetch-openh264.go") $dllPath
        if ($LASTEXITCODE -ne 0) { throw "Failed to fetch/verify OpenH264 DLL from Cisco" }
    }

    Write-Host "==> Building Host (mrhost.exe)..." -ForegroundColor Cyan
    Push-Location (Join-Path $Root "host")
    try {
        $env:CGO_ENABLED = "1"
        $outDir = Join-Path $Root "bin"
        New-Item -ItemType Directory -Force -Path $outDir | Out-Null

        if ($Release) {
            go build -buildvcs=false -trimpath -ldflags "-s -w -H windowsgui" -o (Join-Path $outDir "mrhost.exe") ./cmd/mrhost
        } else {
            go build -buildvcs=false -o (Join-Path $outDir "mrhost.exe") ./cmd/mrhost
        }
        if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }

        Copy-Item $dllPath -Destination (Join-Path $outDir "openh264-2.7.0-win64.dll") -Force
        Write-Host "Host built: $outDir\mrhost.exe" -ForegroundColor Green
    } finally {
        Pop-Location
    }
}

if (-not $HostOnly) {
    Write-Host "==> Building Web Controller (PWA)..." -ForegroundColor Cyan
    Push-Location (Join-Path $Root "web")
    try {
        npm.cmd run build
        if ($LASTEXITCODE -ne 0) { throw "npm run build failed with exit code $LASTEXITCODE" }
        Write-Host "Web built: $Root\web\dist" -ForegroundColor Green
    } finally {
        Pop-Location
    }
}

Write-Host "==> Build completed successfully." -ForegroundColor Green
