# Open the Bothouse window on a URL (dev helper; bothouse.exe starts the window itself).
#
# Examples:
#   .\run.ps1                                            # http://127.0.0.1:9820/desktop
#   .\run.ps1 -Url "http://127.0.0.1:9821/desktop"
#
# bothouse.exe passes its URL (with the panel login token) through BOTHOUSE_WINDOW_URL, which other
# processes cannot read. -Url here goes on the command line, so do not put a token in it on a shared machine.

param(
    [string]$Url,
    [string]$Exe = "$PSScriptRoot\bin\BothouseWindow.exe"
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path $Exe)) {
    throw "$Exe not found; run .\build.ps1 (or .\build.ps1 -SingleFile) first"
}

# Win32_Process.Create starts the GUI outside the current PowerShell job and returns a real result, so a
# failure cannot be reported as a success. It also avoids Start-Process failing when both NO_PROXY and
# no_proxy are set.
$commandLine = '"' + $Exe + '"'
if ($Url) { $commandLine += ' --url "' + $Url.Replace('"', '%22') + '"' }
try {
    $created = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{
        CommandLine = $commandLine
        CurrentDirectory = (Split-Path $Exe)
    }
} catch {
    throw "start failed (Win32_Process.Create): $($_.Exception.Message)"
}
if ($null -eq $created -or $created.ReturnValue -ne 0) {
    throw "start failed: Win32_Process.Create ReturnValue=$($created.ReturnValue)"
}
Write-Host "[run] started $Exe (pid $([int]$created.ProcessId)); a window already open takes the URL and comes to the front"
