# Windows: install -> leave the usual footprints -> uninstall.ps1 -> check nothing is left -> reinstall as a new user.
# Runs on a throwaway windows-latest runner (ci.yml windows-uninstall). Exit code 0 = clean.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$installDir = Join-Path $HOME '.local\bin'
$exe = Join-Path $installDir 'bothouse.exe'
$data = Join-Path $HOME '.bothouse'
$bad = New-Object System.Collections.Generic.List[string]
function Step($t) { Write-Host "`n=== $t" }

Step 'install (install.ps1, latest release)'
& ./install.ps1
& $exe --version

Step 'leave footprints: run once, scheduled task, global hooks, DSH profile, pet data, skills'
$env:CC_LOG_FILE = Join-Path $env:RUNNER_TEMP 'first.log'   # no browser
$p = Start-Process -FilePath $exe -ArgumentList '--headless' -PassThru -WindowStyle Hidden
for ($i = 0; $i -lt 60 -and -not (Test-Path (Join-Path $data 'config.toml')); $i++) { Start-Sleep 1 }
Remove-Item Env:CC_LOG_FILE
Write-Host "config.toml after first run: $(Test-Path (Join-Path $data 'config.toml'))"
& $exe daemon install 2>&1 | Out-Host
Write-Host "scheduled task: $([bool](Get-ScheduledTask -TaskName bothouse -ErrorAction SilentlyContinue))"
& $exe setup hooks on --global memory 2>&1 | Out-Host
New-Item -ItemType Directory -Force (Join-Path $HOME '.dsh\profiles\web') | Out-Null
Set-Content -LiteralPath (Join-Path $HOME '.dsh\profiles\web\package.json') -Value ('{"name":"dsh-profile-web","dependencies":{"conest-collab":"link:' + ($data -replace '\\', '/') + '/dsh/collab","other":"1.0.0"},"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","conest-collab"]}}}')
New-Item -ItemType Directory -Force (Join-Path $env:APPDATA 'dsh-pet-electron-helper'), (Join-Path $env:LOCALAPPDATA 'bothouse-window\webview2-data'), (Join-Path $HOME '.conest-collab'), (Join-Path $HOME '.agents\skills\bothouse-peek') | Out-Null
Set-Content (Join-Path $HOME '.conest-collab\wizard-members.json') '[]'
Set-Content (Join-Path $HOME '.agents\skills\bothouse-peek\SKILL.md') 'x'
# the launcher uv drops into ~\.local\bin when bothouse installs its Python carries the path under our data folder
[System.IO.File]::WriteAllText((Join-Path $installDir 'python3.12.exe'), "MZ fake uv launcher -> $data\tools\python\cpython-3.12\python.exe")
Get-ChildItem $installDir | Format-Table Name, Length | Out-Host

Step 'uninstall (uninstall.ps1, no question)'
$env:BOTHOUSE_UNINSTALL_YES = '1'
& ./uninstall.ps1
Remove-Item Env:BOTHOUSE_UNINSTALL_YES

Step 'check what is left'
foreach ($x in @($exe, (Join-Path $installDir 'BothouseWindow.exe'), (Join-Path $installDir 'python3.12.exe'), $data, (Join-Path $HOME '.conest-collab'), (Join-Path $HOME '.cc-connect'),
    (Join-Path $env:APPDATA 'dsh-pet-electron-helper'), (Join-Path $env:LOCALAPPDATA 'bothouse-window'), (Join-Path $HOME '.agents\skills\bothouse-peek'), (Join-Path $HOME '.claude\.bothouse'))) {
  if (Test-Path -LiteralPath $x) { $bad.Add("still there: $x") } else { Write-Host "gone: $x" }
}
$old = @(Get-ChildItem -LiteralPath $installDir -Filter 'bothouse*' -ErrorAction SilentlyContinue)
if ($old.Count) { $bad.Add("still in ${installDir}: $($old.Name -join ', ')") }
if (Get-ScheduledTask -TaskName bothouse -ErrorAction SilentlyContinue) { $bad.Add('scheduled task bothouse still there') } else { Write-Host 'gone: scheduled task bothouse' }
$left = @(Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith($installDir, [StringComparison]::OrdinalIgnoreCase) })
if ($left.Count) { $bad.Add("processes still running: $($left.ProcessId -join ', ')") } else { Write-Host 'gone: bothouse processes' }
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (@($userPath -split ';' | Where-Object { $_ -and ([Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -ieq $installDir) }).Count) { $bad.Add("user PATH still has $installDir") } else { Write-Host "gone: $installDir from user PATH" }
$sj = Join-Path $HOME '.claude\settings.json'
if ((Test-Path $sj) -and (Select-String -LiteralPath $sj -SimpleMatch '--cc-global' -Quiet)) { $bad.Add('Claude settings.json still has bothouse hooks') } else { Write-Host 'gone: bothouse hooks in .claude\settings.json' }
$baks = @(Get-ChildItem (Join-Path $HOME '.claude') -Filter 'settings.json.bothouse-*.bak' -ErrorAction SilentlyContinue)
if ($baks.Count) { $bad.Add("bothouse backups left in .claude: $($baks.Name -join ', ')") } else { Write-Host 'gone: settings.json.bothouse-*.bak' }
$pj = Get-Content (Join-Path $HOME '.dsh\profiles\web\package.json') -Raw
if ($pj -match 'conest-collab') { $bad.Add('DSH profile still loads conest-collab') } elseif ($pj -notmatch '"other"') { $bad.Add('DSH profile lost an unrelated dependency') } else { Write-Host 'gone: conest-collab from DSH profile web (other dependency kept)' }

Step 'reinstall: a new user'
& ./install.ps1
& $exe --version
if (Test-Path (Join-Path $data 'config.toml')) { $bad.Add('reinstall found an old config.toml') } else { Write-Host 'no config.toml: the wizard starts as for a new user' }
if (Test-Path (Join-Path $HOME '.conest-collab')) { $bad.Add('reinstall found old channel page data') }

Write-Host ''
if ($bad.Count) { $bad | ForEach-Object { Write-Host "::error::$_" }; exit 1 }
Write-Host 'windows uninstall: clean'
