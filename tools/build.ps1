# MiniRemote build script (Host + Web)
param(
    [switch]$HostOnly,
    [switch]$WebOnly,
    [switch]$Release,
    [string]$Version = "1.2.3"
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

# Keep web/package.json in sync: GitHub Pages CI derives version.json from it.
Push-Location (Join-Path $Root "web")
try {
    $pkgVer = (Get-Content -Raw "package.json" | ConvertFrom-Json).version
    if ($pkgVer -ne $Version) {
        npm.cmd version $Version --no-git-tag-version --allow-same-version | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "npm version $Version failed" }
        Write-Host "web/package.json version: $pkgVer -> $Version" -ForegroundColor Yellow
    }
} finally {
    Pop-Location
}

if (-not $HostOnly) {
    Write-Host "==> Building Web Controller (PWA v$Version)..." -ForegroundColor Cyan
    Push-Location (Join-Path $Root "web")
    try {
        $env:MR_VERSION = $Version
        npm.cmd run build
        if ($LASTEXITCODE -ne 0) { throw "npm run build failed with exit code $LASTEXITCODE" }
        Write-Host "Web built: $Root\web\dist" -ForegroundColor Green
    } finally {
        Remove-Item Env:\MR_VERSION -ErrorAction SilentlyContinue
        Pop-Location
    }
}

if (-not $WebOnly) {
    # Sync web/dist into host/internal/webui/dist for go:embed inside mrhost.exe
    $webDist = Join-Path $Root "web\dist"
    $embedDist = Join-Path $Root "host\internal\webui\dist"
    if (-not (Test-Path (Join-Path $webDist "index.html"))) {
        Write-Host "==> web/dist missing; building Web Controller first for go:embed..." -ForegroundColor Cyan
        Push-Location (Join-Path $Root "web")
        try {
            $env:MR_VERSION = $Version
            npm.cmd run build
            if ($LASTEXITCODE -ne 0) { throw "npm run build failed" }
        } finally {
            Remove-Item Env:\MR_VERSION -ErrorAction SilentlyContinue
            Pop-Location
        }
    }
    New-Item -ItemType Directory -Force -Path $embedDist | Out-Null
    Get-ChildItem $embedDist -Force | Where-Object { $_.Name -ne ".gitkeep" } | Remove-Item -Recurse -Force
    Copy-Item (Join-Path $webDist "*") -Destination $embedDist -Recurse -Force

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

    Write-Host "==> Building Host (mrhost.exe v$Version)..." -ForegroundColor Cyan
    Push-Location (Join-Path $Root "host")
    try {
        $env:CGO_ENABLED = "1"
        $env:GOFLAGS = "-mod=readonly"
        $outDir = Join-Path $Root "bin"
        New-Item -ItemType Directory -Force -Path $outDir | Out-Null

        # Compile Windows icon + version info resource (.syso) via windres
        $vParts = ($Version -replace '[^0-9.]', '').Split('.')
        $vMaj = if ($vParts.Count -ge 1 -and $vParts[0]) { $vParts[0] } else { "1" }
        $vMin = if ($vParts.Count -ge 2 -and $vParts[1]) { $vParts[1] } else { "0" }
        $vPat = if ($vParts.Count -ge 3 -and $vParts[2]) { $vParts[2] } else { "0" }
        $rcFile = Join-Path $Root "host\cmd\mrhost\versioninfo.rc"
        $sysoFile = Join-Path $Root "host\cmd\mrhost\rsrc_windows_amd64.syso"
        if ((Get-Command windres -ErrorAction SilentlyContinue) -and (Test-Path $rcFile)) {
            & windres -O coff -F pe-x86-64 `
                "-DVER_MAJOR=$vMaj" "-DVER_MINOR=$vMin" "-DVER_PATCH=$vPat" `
                -i $rcFile -o $sysoFile
            if ($LASTEXITCODE -ne 0) { throw "windres failed with exit code $LASTEXITCODE" }
        }

        $ldFlags = "-X main.appVersion=$Version"
        if ($Release) {
            $ldFlags = "-s -w $ldFlags"
            go build -buildvcs=false -trimpath -ldflags $ldFlags -o (Join-Path $outDir "mrhost.exe") ./cmd/mrhost
        } else {
            go build -buildvcs=false -ldflags $ldFlags -o (Join-Path $outDir "mrhost.exe") ./cmd/mrhost
        }
        if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }

        # GUI-subsystem launcher for shortcuts (no console window flash)
        $env:CGO_ENABLED = "0"
        go build -buildvcs=false -trimpath -ldflags "-s -w -H windowsgui" -o (Join-Path $outDir "MiniRemote.exe") ./cmd/launcher
        if ($LASTEXITCODE -ne 0) { throw "go build (launcher) failed with exit code $LASTEXITCODE" }
        $env:CGO_ENABLED = "1"

        Copy-Item $dllPath -Destination (Join-Path $outDir "openh264-2.7.0-win64.dll") -Force
        Write-Host "Host built: $outDir\mrhost.exe (v$Version)" -ForegroundColor Green
    } finally {
        Pop-Location
    }
}

Write-Host "==> Build completed successfully." -ForegroundColor Green
