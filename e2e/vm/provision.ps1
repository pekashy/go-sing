# Turns a freshly installed Windows (see bootstrap.ps1) into the test machine:
# silent elevation, no background noise from Windows, a screen large enough for
# go-sing's window. build-image.sh runs it over SSH; it can be run again at any time.

$ErrorActionPreference = 'Continue'
New-Item -ItemType Directory -Force -Path 'C:\provision' | Out-Null
Start-Transcript -Path 'C:\provision\provision.log' -Append | Out-Null

$failed = @()
function Step([string]$name, [scriptblock]$body) {
    Write-Host "== $name"
    try {
        & $body
    } catch {
        Write-Host "!! $name failed: $_"
        $script:failed += $name
    }
}

function Set-Reg([string]$key, [string]$name, $value, [string]$type = 'DWord') {
    if (-not (Test-Path $key)) { New-Item -Path $key -Force | Out-Null }
    New-ItemProperty -Path $key -Name $name -Value $value -PropertyType $type -Force | Out-Null
}

Step 'uac: split token, silent elevation' {
    # UAC stays on, so a normal launch of go-sing is not elevated, exactly as on a user's PC.
    # Only the consent prompt is switched off; tests that need the prompt switch it back on.
    $policies = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System'
    Set-Reg $policies 'EnableLUA' 1
    Set-Reg $policies 'ConsentPromptBehaviorAdmin' 0
    Set-Reg $policies 'PromptOnSecureDesktop' 1
    Set-Reg $policies 'EnableFirstLogonAnimation' 0
}

Step 'windows update off' {
    Set-Reg 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' 'NoAutoUpdate' 1
    Set-Reg 'HKLM:\SOFTWARE\Policies\Microsoft\WindowsStore' 'AutoDownload' 2
    Stop-Service wuauserv -Force -ErrorAction SilentlyContinue
    Set-Service wuauserv -StartupType Disabled -ErrorAction SilentlyContinue
}

Step 'defender and smartscreen' {
    New-Item -ItemType Directory -Force -Path 'C:\e2e' | Out-Null
    Add-MpPreference -ExclusionPath 'C:\e2e' -ErrorAction SilentlyContinue
    Add-MpPreference -ExclusionPath 'R:\' -ErrorAction SilentlyContinue
    Set-MpPreference -DisableRealtimeMonitoring $true -ErrorAction SilentlyContinue
    Set-Reg 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\System' 'EnableSmartScreen' 0
}

Step 'power and lock screen' {
    powercfg.exe /change standby-timeout-ac 0
    powercfg.exe /change monitor-timeout-ac 0
    powercfg.exe /change hibernate-timeout-ac 0
    powercfg.exe /hibernate off
    Set-Reg 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\Personalization' 'NoLockScreen' 1
    Set-Reg 'HKCU:\Control Panel\Desktop' 'ScreenSaveActive' '0' 'String'
}

Step 'display' {
    # The boot manager sets the firmware's video mode, and the basic display driver cannot go above it.
    bcdedit.exe /set '{globalsettings}' graphicsresolution 1024x768 | Out-Null
    # set-display.ps1 lies next to this script and runs at every logon, as the user.
    icacls.exe 'C:\provision' /grant 'Users:(OI)(CI)M' | Out-Null
    Set-Reg 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run' 'gosing-display' `
        'conhost.exe --headless powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\provision\set-display.ps1' 'String'
    # Without a real monitor Windows guesses the scaling; go-sing's window must be laid out at 100%.
    Set-Reg 'HKCU:\Control Panel\Desktop' 'LogPixels' 96
    Set-Reg 'HKCU:\Control Panel\Desktop' 'Win8DpiScaling' 1
}

Step 'quiet desktop' {
    New-Item -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Network\NewNetworkWindowOff' -Force | Out-Null
    Set-NetFirewallProfile -All -NotifyOnListen False
    Set-Reg 'HKLM:\SOFTWARE\Microsoft\Windows\Windows Error Reporting' 'DontShowUI' 1
    Set-Reg 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\OOBE' 'DisablePrivacyExperience' 1
    Set-Reg 'HKCU:\Software\Microsoft\Windows\CurrentVersion\UserProfileEngagement' 'ScoobeSystemSettingEnabled' 0
    # Console programs open in the classic console host, so a stray console window is one known window class.
    $conhost = '{B23D10C0-E52E-411E-9D5B-C09FDF709C7D}'
    Set-Reg 'HKCU:\Console\%%Startup' 'DelegationConsole' $conhost 'String'
    Set-Reg 'HKCU:\Console\%%Startup' 'DelegationTerminal' $conhost 'String'
}

Step 'background work off' {
    # Indexing, prefetching and scheduled maintenance wake up at random and slow a test down.
    foreach ($service in 'WSearch', 'SysMain', 'DiagTrack') {
        Stop-Service $service -Force -ErrorAction SilentlyContinue
        Set-Service $service -StartupType Disabled -ErrorAction SilentlyContinue
    }
    Set-Reg 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Schedule\Maintenance' 'MaintenanceDisabled' 1
    Disable-ScheduledTask -TaskPath '\Microsoft\Windows\Defrag\' -TaskName 'ScheduledDefrag' -ErrorAction SilentlyContinue | Out-Null
    Set-MpPreference -ScanScheduleDay 8 -ErrorAction SilentlyContinue
}

Step 'crash dumps' {
    New-Item -ItemType Directory -Force -Path 'C:\e2e\dumps' | Out-Null
    $dumps = 'HKLM:\SOFTWARE\Microsoft\Windows\Windows Error Reporting\LocalDumps'
    Set-Reg $dumps 'DumpFolder' 'C:\e2e\dumps' 'ExpandString'
    Set-Reg $dumps 'DumpType' 1
    Set-Reg $dumps 'DumpCount' 20
}

Step 'drive R:' {
    $volume = Get-Volume -FileSystemLabel 'ROOT' -ErrorAction Stop
    if ($volume.DriveLetter -ne 'R') {
        $volume | Get-Partition | Set-Partition -NewDriveLetter R
    }
}

Step 'test directory' {
    icacls.exe 'C:\e2e' /grant 'Users:(OI)(CI)M' | Out-Null
    icacls.exe 'R:\' /grant 'Users:(OI)(CI)M' | Out-Null
}

Stop-Transcript | Out-Null
if ($failed.Count -gt 0) {
    Write-Host ("provisioning failed in: " + ($failed -join ', '))
    exit 1
}
