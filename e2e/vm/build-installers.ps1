# Builds go-sing's installers in the VM, where Inno Setup runs: the one that a release ships, with the sing-box
# that it brings, one whose sing-box.exe is the tests' stand-in, and one that passes for an earlier version.
# A machine without Inno Setup gets it first.
param([Parameter(Mandatory = $true)][string]$Version)
$ErrorActionPreference = 'Stop'

$bin = 'C:\e2e\bin'
# Not in C:\e2e\bin, which every part of a run empties.
$inno = 'C:\e2e\inno'
$compiler = "$inno\ISCC.exe"

if (-not (Test-Path $compiler)) {
    $run = Start-Process "$bin\innosetup.exe" -Wait -PassThru `
        -ArgumentList '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/ALLUSERS', "/DIR=$inno"
    if ($run.ExitCode -ne 0 -or -not (Test-Path $compiler)) {
        throw "the installer of Inno Setup ended with $($run.ExitCode), and $compiler is not there"
    }
}

function Build([string]$Stage, [string]$Output, [string[]]$More, [string]$As = $Version) {
    & $compiler /Q "/DAppVersion=$As" "/DStage=$Stage" "/DOutput=$Output" @More "$bin\installer\go-sing.iss"
    if ($LASTEXITCODE -ne 0) { throw "ISCC ended with $LASTEXITCODE for $Output" }
}

Copy-Item "$bin\go-sing.exe" "$bin\pack\go-sing.exe"
Build "$bin\pack" "$bin\setup-real" @()

# The same but for sing-box.exe, and not compressed: most tests run this one, and none of them is about its size.
Copy-Item "$bin\pack" "$bin\pack-fake" -Recurse
Copy-Item "$bin\fakebox.exe" "$bin\pack-fake\sing-box.exe" -Force
Build "$bin\pack-fake" "$bin\setup" @('/DFast')

# What an earlier release would have installed, for the tests of an upgrade: a lower version, and a sing-box.exe of
# other bytes, which are those of fakeVariant("older") in the tests. Its go-sing.exe is the one under test.
Copy-Item "$bin\pack-fake" "$bin\pack-older" -Recurse
[IO.File]::AppendAllText("$bin\pack-older\sing-box.exe", "`nvariant:older`n", [Text.Encoding]::ASCII)
Build "$bin\pack-older" "$bin\setup-older" @('/DFast') '0.9.0'
