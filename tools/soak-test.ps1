# MiniRemote Phase 9 Soak Test (default 120 minutes, samples RAM/CPU/Handles of mrhost processes)
param(
    [int]$Minutes = 120,
    [int]$IntervalSeconds = 300
)

$ErrorActionPreference = "Stop"
$logDir = "C:\ProgramData\MiniRemote\logs"
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
$logPath = Join-Path $logDir "soak.log"

$endTime = (Get-Date).AddMinutes($Minutes)
Write-Host "Starting MiniRemote soak monitor for $Minutes min (interval ${IntervalSeconds}s) -> $logPath" -ForegroundColor Cyan

$samples = @()
while ((Get-Date) -lt $endTime) {
    $procs = Get-Process -Name "mrhost" -ErrorAction SilentlyContinue
    $totalMB = [math]::Round((($procs | Measure-Object -Property WorkingSet64 -Sum).Sum / 1MB), 1)
    $totalHandles = ($procs | Measure-Object -Property HandleCount -Sum).Sum
    $totalCPU = [math]::Round((($procs | Measure-Object -Property CPU -Sum).Sum), 2)
    $line = "[{0}] procs={1} ram={2}MB handles={3} cpu_s={4}" -f (Get-Date -Format "o"), ($procs.Count), $totalMB, $totalHandles, $totalCPU
    Write-Host $line
    Add-Content -Path $logPath -Value $line
    $samples += $totalMB
    if ((Get-Date).AddSeconds($IntervalSeconds) -gt $endTime) { break }
    Start-Sleep -Seconds $IntervalSeconds
}

if ($samples.Count -gt 0) {
    $maxMB = ($samples | Measure-Object -Maximum).Maximum
    Write-Host "Soak test complete. Max RAM (service+agent+tray) = ${maxMB} MB (KPI target < 150 MB)" -ForegroundColor Green
}
