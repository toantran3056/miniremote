# Simulates GitHub Actions CI (.github/workflows/pages.yml) + Host build/test locally.
$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot

Write-Host "==> [CI 1/4] Web: npm ci + npm test + npm run build (tsc -b && vite build)..." -ForegroundColor Cyan
Push-Location (Join-Path $Root "web")
try {
    npm.cmd ci
    if ($LASTEXITCODE -ne 0) { throw "npm ci failed" }

    npm.cmd test
    if ($LASTEXITCODE -ne 0) { throw "npm test failed" }

    npm.cmd run build
    if ($LASTEXITCODE -ne 0) { throw "npm run build (tsc -b && vite build) failed" }
} finally {
    Pop-Location
}

Write-Host "==> [CI 2/4] Host + Web build (tools/build.ps1)..." -ForegroundColor Cyan
& (Join-Path $Root "tools\build.ps1")
if ($LASTEXITCODE -ne 0) { throw "tools/build.ps1 failed" }

Write-Host "==> [CI 3/4] Host Go unit tests (go test -count=1 ./...)..." -ForegroundColor Cyan
$extraPaths = @("C:\Program Files\Go\bin")
$winlibs = Get-ChildItem "$env:LOCALAPPDATA\Microsoft\WinGet\Packages\BrechtSanders.WinLibs.POSIX.UCRT*" -ErrorAction SilentlyContinue |
    ForEach-Object { Join-Path $_.FullName "mingw64\bin" } |
    Where-Object { Test-Path $_ }
$extraPaths += $winlibs
foreach ($p in $extraPaths) {
    if ((Test-Path $p) -and ($env:PATH -notlike "*$p*")) {
        $env:PATH = "$p;$env:PATH"
    }
}
Push-Location (Join-Path $Root "host")
try {
    go test -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw "go test failed" }
} finally {
    Pop-Location
}

Write-Host "==> [CI 4/4] All CI checks PASSED!" -ForegroundColor Green
