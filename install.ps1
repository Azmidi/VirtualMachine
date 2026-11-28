# Mirror setup for Windows. Right-click > "Run with PowerShell", or run:
#   powershell -ExecutionPolicy Bypass -File install.ps1
$ErrorActionPreference = "Stop"
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$exe = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "mirror-agent-arm64.exe" } else { "mirror-agent.exe" }
$exePath = Join-Path $here $exe
if (-not (Test-Path $exePath)) { Write-Host "Cannot find $exe next to this script." -ForegroundColor Red; Read-Host "Press Enter"; exit 1 }
Unblock-File $exePath -ErrorAction SilentlyContinue

Write-Host "Mirror remote access setup`n" -ForegroundColor Cyan
$relay = Read-Host "Relay URL (e.g. https://mirror-relay.onrender.com)"
$sec = Read-Host "Relay token (RELAY_TOKEN from your relay)" -AsSecureString
$token = [Runtime.InteropServices.Marshal]::PtrToStringBSTR([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec))

Write-Host "`nInstalling... a window with your Laptop ID and password will appear." -ForegroundColor Cyan
$p = Start-Process -FilePath $exePath -ArgumentList @("setup", "-relay", $relay, "-token", $token) -Wait -PassThru
if ($p.ExitCode -eq 0) { Write-Host "Done. Mirror starts automatically when you log in." -ForegroundColor Green }
else { Write-Host "Setup failed (see the error window)." -ForegroundColor Red }
Read-Host "Press Enter to close"
