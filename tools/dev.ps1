# MiniRemote dev helper script
param(
    [ValidateSet("host", "web", "test")]
    [string]$Target = "web"
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot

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

switch ($Target) {
    "host" {
        Push-Location (Join-Path $Root "host")
        try {
            $env:CGO_ENABLED = "1"
            go run ./cmd/mrhost run-console
        } finally {
            Pop-Location
        }
    }
    "web" {
        Push-Location (Join-Path $Root "web")
        try {
            npm.cmd run dev
        } finally {
            Pop-Location
        }
    }
    "test" {
        Push-Location (Join-Path $Root "host")
        try {
            $env:CGO_ENABLED = "1"
            go test ./...
        } finally {
            Pop-Location
        }
    }
}
