# Runs once, at the first logon of the freshly installed test VM (see autounattend.xml).
# It turns the machine into an unattended test target: SSH access, a permanent
# interactive session, silent elevation, and no background noise from Windows.

$ErrorActionPreference = 'Continue'
$media = Split-Path -Parent $PSScriptRoot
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

Step 'report elevation' {
    whoami /groups | Select-String 'Mandatory Label'
}

Step 'drivers' {
    $drivers = Join-Path $media '$WinPEDriver$'
    if (Test-Path $drivers) {
        pnputil.exe /add-driver "$drivers\*.inf" /subdirs /install
    }
}

Step 'openssh server' {
    if (-not (Get-Service sshd -ErrorAction SilentlyContinue)) {
        $unpacked = 'C:\provision\openssh'
        Expand-Archive -Path (Join-Path $PSScriptRoot 'OpenSSH.zip') -DestinationPath $unpacked -Force
        if (Test-Path 'C:\Program Files\OpenSSH') { Remove-Item 'C:\Program Files\OpenSSH' -Recurse -Force }
        Move-Item (Get-ChildItem $unpacked -Directory | Select-Object -First 1).FullName 'C:\Program Files\OpenSSH'
        & 'C:\Program Files\OpenSSH\install-sshd.ps1'
    }

    # The first start writes the host keys and the default sshd_config.
    Start-Service sshd
    Stop-Service sshd

    $keys = 'C:\ProgramData\ssh\administrators_authorized_keys'
    Copy-Item (Join-Path $PSScriptRoot 'authorized_keys') $keys -Force
    icacls.exe $keys /inheritance:r /grant 'Administrators:F' /grant 'SYSTEM:F' | Out-Null

    $config = 'C:\ProgramData\ssh\sshd_config'
    $text = Get-Content $config -Raw
    $text = $text -replace '(?m)^#?\s*PasswordAuthentication\s+.*$', 'PasswordAuthentication no'
    $text = $text -replace '(?m)^#?\s*PubkeyAuthentication\s+.*$', 'PubkeyAuthentication yes'
    Set-Content -Path $config -Value $text -Encoding ascii

    Set-Reg 'HKLM:\SOFTWARE\OpenSSH' 'DefaultShell' 'C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe' 'String'
    Set-Service sshd -StartupType Automatic
    if (-not (Get-NetFirewallRule -Name 'gosing-sshd' -ErrorAction SilentlyContinue)) {
        New-NetFirewallRule -Name 'gosing-sshd' -DisplayName 'OpenSSH Server (go-sing e2e)' -Enabled True `
            -Direction Inbound -Protocol TCP -Action Allow -LocalPort 22 -Profile Any | Out-Null
    }
    Start-Service sshd
}

Step 'permanent autologon' {
    $winlogon = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
    Set-Reg $winlogon 'AutoAdminLogon' '1' 'String'
    Set-Reg $winlogon 'DefaultUserName' 'gosing' 'String'
    Set-Reg $winlogon 'DefaultPassword' 'gosing' 'String'
    Set-Reg $winlogon 'DefaultDomainName' $env:COMPUTERNAME 'String'
    Remove-ItemProperty -Path $winlogon -Name 'AutoLogonCount' -ErrorAction SilentlyContinue
    Set-Reg 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\PasswordLess\Device' 'DevicePasswordLessBuildVersion' 0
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
    Copy-Item (Join-Path $PSScriptRoot 'set-display.ps1') 'C:\provision\set-display.ps1' -Force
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

if ($failed.Count -eq 0) {
    Set-Content -Path 'C:\provision\done.txt' -Value 'ok'
} else {
    Set-Content -Path 'C:\provision\done.txt' -Value ("failed: " + ($failed -join ', '))
}
Stop-Transcript | Out-Null
