# Simulates GitHub Actions CI (.github/workflows/pages.yml) + Host build/test locally.
$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot

Write-Host "==> [CI 1/5] Web: npm ci + npm audit signatures + npm test + npm run build..." -ForegroundColor Cyan
Push-Location (Join-Path $Root "web")
try {
    npm.cmd ci
    if ($LASTEXITCODE -ne 0) { throw "npm ci failed" }

    npm.cmd audit signatures
    if ($LASTEXITCODE -ne 0) { throw "npm audit signatures failed" }

    npm.cmd test
    if ($LASTEXITCODE -ne 0) { throw "npm test failed" }

    npm.cmd run build
    if ($LASTEXITCODE -ne 0) { throw "npm run build (tsc -b && vite build) failed" }
} finally {
    Pop-Location
}

Write-Host "==> [CI 2/5] Host + Web build (tools/build.ps1)..." -ForegroundColor Cyan
# Pass the current version: the build.ps1 default would overwrite web/package.json.
$ver = (Get-Content -Raw (Join-Path $Root "web\package.json") | ConvertFrom-Json).version
& (Join-Path $Root "tools\build.ps1") -Version $ver
if ($LASTEXITCODE -ne 0) { throw "tools/build.ps1 failed" }

Write-Host "==> [CI 3/5] Host Go unit tests (GOFLAGS=-mod=readonly go test -count=1 ./...)..." -ForegroundColor Cyan
$extraPaths = @("C:\Program Files\Go\bin", (Join-Path $env:USERPROFILE "go\bin"))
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
    $env:GOFLAGS = "-mod=readonly"
    go test -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw "go test failed" }

    Write-Host "==> [CI 4/5] Go vulnerability scan (govulncheck ./...)..." -ForegroundColor Cyan
    if (-not (Get-Command govulncheck -ErrorAction SilentlyContinue)) {
        throw "govulncheck not found. Install once with: go install golang.org/x/vuln/cmd/govulncheck@latest"
    }
    govulncheck ./...
    if ($LASTEXITCODE -ne 0) { throw "govulncheck found vulnerabilities" }
} finally {
    Pop-Location
}

Write-Host "==> [CI 5/5] All CI checks PASSED!" -ForegroundColor Green
