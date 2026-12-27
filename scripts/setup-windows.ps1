# Jalankan sebagai Administrator di PC Windows target
param(
    [string]$ExePath = "$PSScriptRoot\pc-billing.exe",
    [int]$Port = 8765
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path $ExePath)) {
    Write-Error "File tidak ditemukan: $ExePath"
}

$ruleName = "PC Billing Local Control ($Port)"
Remove-NetFirewallRule -DisplayName $ruleName -ErrorAction SilentlyContinue | Out-Null
New-NetFirewallRule `
    -DisplayName $ruleName `
    -Direction Inbound `
    -Action Allow `
    -Protocol TCP `
    -LocalPort $Port `
    -RemoteAddress LocalSubnet `
    -Profile Private,Public | Out-Null

Write-Host "Firewall rule '$ruleName' ditambahkan (Private & Public, LocalSubnet)."

$taskName = "PCBillingAgent"
$action = New-ScheduledTaskAction -Execute $ExePath
$trigger = New-ScheduledTaskTrigger -AtLogOn
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)

Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
Write-Host "Auto-start Task Scheduler '$taskName' berhasil didaftarkan."

Start-Process -FilePath $ExePath
Write-Host "PC Billing dijalankan. Klik kanan ikon di System Tray untuk Pasangkan HP (QR Code)."
