# Prints the test program's log as it grows and, as its last line, how the program ended,
# so that run.sh opens no other SSH connection while the tests run: Windows' SSH server
# has let a new connection wait until another session had ended.
param(
    [string]$Log = 'C:\e2e\results\test.log',
    [string]$Program = 'e2e.test',
    [int]$Patience = 120
)
$ErrorActionPreference = 'Stop'

function Get-ExitCode {
    if ([IO.File]::Exists("$Log.exit")) { Get-Content "$Log.exit" -ErrorAction Ignore }
}

$began = Get-Date
$seen = $false
$stream = $null
# A character whose bytes have not all been written yet waits in the decoder for the rest.
$decoder = [Text.Encoding]::UTF8.GetDecoder()
$bytes = New-Object byte[] 65536
$chars = New-Object char[] 65537
$rest = ''
$round = 0
while ($true) {
    $end = $null
    $code = Get-ExitCode
    if ($code) {
        $end = "@@e2e-exit $code"
    } elseif ($round % 5 -eq 0) {
        if ([Diagnostics.Process]::GetProcessesByName($Program).Length -gt 0) {
            $seen = $true
        } elseif ($seen -or [IO.File]::Exists($Log) -or ((Get-Date) - $began).TotalSeconds -gt $Patience) {
            # Between the looks above the program may have ended after writing its exit code, or have just started.
            Start-Sleep -Seconds 1
            $code = Get-ExitCode
            if ($code) {
                $end = "@@e2e-exit $code"
            } elseif ([Diagnostics.Process]::GetProcessesByName($Program).Length -gt 0) {
                $seen = $true
            } else {
                $end = '@@e2e-died'
            }
        }
    }
    $round++

    if (-not $stream -and [IO.File]::Exists($Log)) {
        $stream = New-Object IO.FileStream($Log, 'Open', 'Read', 'ReadWrite, Delete')
    }
    if ($stream) {
        $text = New-Object Text.StringBuilder($rest)
        while (($read = $stream.Read($bytes, 0, $bytes.Length)) -gt 0) {
            [void]$text.Append($chars, 0, $decoder.GetChars($bytes, 0, $read, $chars, 0, $false))
        }
        $lines = $text.ToString() -split "`r?`n"
        $rest = $lines[-1]
        if ($lines.Count -gt 1) {
            foreach ($line in $lines[0..($lines.Count - 2)]) { $line.TrimStart([char]22) }
        }
    }
    if ($end) {
        if ($rest) { $rest.TrimStart([char]22) }
        $end
        break
    }
    Start-Sleep -Seconds 1
}
