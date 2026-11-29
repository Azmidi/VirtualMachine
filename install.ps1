# Mirage setup for Windows.
# Easiest: double-click "Install Mirage.bat" (it handles the execution policy).
# Or run:  powershell -NoProfile -ExecutionPolicy Bypass -File install.ps1
$ErrorActionPreference = "Stop"

try {
    $here = Split-Path -Parent $MyInvocation.MyCommand.Path
    if (-not $here) { $here = (Get-Location).Path }
    $exe = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "mirage-agent-arm64.exe" } else { "mirage-agent.exe" }
    $exePath = Join-Path $here $exe
    if (-not (Test-Path $exePath)) {
        throw "Can't find $exe next to this script. Make sure you EXTRACTED the zip first (right-click the zip > Extract All), then run this from the extracted folder, not from inside the zip."
    }
    Unblock-File $exePath -ErrorAction SilentlyContinue

    Write-Host "Mirage remote access setup`n" -ForegroundColor Cyan
    $relay = (Read-Host "Relay URL (e.g. https://mirage-relay.onrender.com)").Trim()
    if (-not $relay) { throw "No relay URL entered." }
    $sec = Read-Host "Relay token" -AsSecureString
    $token = [Runtime.InteropServices.Marshal]::PtrToStringBSTR([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec))
    if (-not $token) { throw "No relay token entered." }

    Write-Host "`nInstalling... a window with your Laptop ID and password will appear." -ForegroundColor Cyan
    $p = Start-Process -FilePath $exePath -ArgumentList @("setup", "-relay", $relay, "-token", $token) -Wait -PassThru
    if ($p.ExitCode -eq 0) {
        Write-Host "`nDone. Mirage starts automatically every time you log in." -ForegroundColor Green
    } else {
        Write-Host "`nSetup didn't finish (an error window should have appeared)." -ForegroundColor Red
    }
}
catch {
    Write-Host "`nSetup error: $($_.Exception.Message)" -ForegroundColor Red
}
finally {
    Write-Host ""
    Read-Host "Press Enter to close this window"
}
