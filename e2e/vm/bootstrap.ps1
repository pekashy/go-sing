# Runs once, at the first logon of the freshly installed test VM (see autounattend.xml).
# It does only what cannot be done from outside the machine: after it, Windows logs
# on by itself at every boot and answers on SSH. provision.ps1 does the rest over SSH,
# so that a change to the test machine's settings does not need a new installation.

$ErrorActionPreference = 'Stop'
$media = Split-Path -Parent $PSScriptRoot
New-Item -ItemType Directory -Force -Path 'C:\provision' | Out-Null
Start-Transcript -Path 'C:\provision\bootstrap.log' -Append | Out-Null

function Set-Reg([string]$key, [string]$name, $value, [string]$type = 'DWord') {
    if (-not (Test-Path $key)) { New-Item -Path $key -Force | Out-Null }
    New-ItemProperty -Path $key -Name $name -Value $value -PropertyType $type -Force | Out-Null
}

try {
    Write-Host '== drivers'
    $drivers = Join-Path $media '$WinPEDriver$'
    if (Test-Path $drivers) {
        pnputil.exe /add-driver "$drivers\*.inf" /subdirs /install
    }

    Write-Host '== permanent autologon'
    $winlogon = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
    Set-Reg $winlogon 'AutoAdminLogon' '1' 'String'
    Set-Reg $winlogon 'DefaultUserName' 'gosing' 'String'
    Set-Reg $winlogon 'DefaultPassword' 'gosing' 'String'
    Set-Reg $winlogon 'DefaultDomainName' $env:COMPUTERNAME 'String'
    Remove-ItemProperty -Path $winlogon -Name 'AutoLogonCount' -ErrorAction SilentlyContinue
    Set-Reg 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\PasswordLess\Device' 'DevicePasswordLessBuildVersion' 0

    Write-Host '== openssh server'
    $unpacked = 'C:\provision\openssh'
    Expand-Archive -Path (Join-Path $PSScriptRoot 'OpenSSH.zip') -DestinationPath $unpacked -Force
    if (Test-Path 'C:\Program Files\OpenSSH') { Remove-Item 'C:\Program Files\OpenSSH' -Recurse -Force }
    Move-Item (Get-ChildItem $unpacked -Directory | Select-Object -First 1).FullName 'C:\Program Files\OpenSSH'
    & 'C:\Program Files\OpenSSH\install-sshd.ps1'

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
    New-NetFirewallRule -Name 'gosing-sshd' -DisplayName 'OpenSSH Server (go-sing e2e)' -Enabled True `
        -Direction Inbound -Protocol TCP -Action Allow -LocalPort 22 -Profile Any | Out-Null

    Write-Host '== smaller image'
    # Neither file is of use to a test machine, and neither compresses, so both would
    # only make every stored copy of the image larger.
    powercfg.exe /hibernate off
    reagentc.exe /disable | Out-Null
    Remove-Item 'C:\Windows\System32\Recovery\Winre.wim' -Force -ErrorAction SilentlyContinue

    # The marker comes before the service: the host takes an answer on SSH plus the marker as "done".
    Set-Content -Path 'C:\provision\bootstrap.txt' -Value 'ok'
    Start-Service sshd
} catch {
    Write-Host "!! bootstrap failed: $_"
    Set-Content -Path 'C:\provision\bootstrap.txt' -Value "failed: $_"
}
Stop-Transcript | Out-Null
