# Starts the test program on the VM's desktop. A program started over SSH runs in a
# session with no desktop, where go-sing's window cannot exist; a scheduled task of
# the logged-on user runs on the desktop, and "Limited" gives it a user's rights.
$ErrorActionPreference = 'Stop'

while (-not (Get-Process explorer -ErrorAction SilentlyContinue)) { Start-Sleep -Seconds 1 }

$arguments = (Get-Content 'C:\e2e\bin\arguments.txt' -Raw).Trim()
$action = New-ScheduledTaskAction -Execute 'C:\e2e\bin\e2e.test.exe' -Argument $arguments -WorkingDirectory 'C:\e2e\bin'
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited
# Task Scheduler's default priority is below normal, which would slow everything the tests start.
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -Priority 4
Register-ScheduledTask -TaskName 'gosing-e2e' -Action $action -Principal $principal -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskName 'gosing-e2e'
