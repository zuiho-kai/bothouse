# bothouse uninstaller for Windows: removes what install.ps1, the downloaded exe and bothouse itself
# leave behind, so a reinstall starts as a new user. It lists everything first and asks once.
#
#   irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/uninstall.ps1 | iex
#   $env:BOTHOUSE_UNINSTALL_YES=1; irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/uninstall.ps1 | iex   # no question
#
# What goes (only what exists is listed):
#   - bothouse.exe, BothouseWindow.exe, their .old-* / .failed-* / .update-pending copies, old cc-connect.exe
#     (%USERPROFILE%\.local\bin, or INSTALL_DIR), and npm global packages bothouse / bothouse-dsh / cc-connect
#   - the scheduled task `bothouse` (bothouse daemon install) and the old `cc-connect` task
#   - running bothouse processes and what they started (app window, channel page, DSH web, desktop pet, gate)
#   - data and settings: %USERPROFILE%\.bothouse, .cc-connect (old name), .conest-collab (channel page),
#     %LOCALAPPDATA%\bothouse-window (app window storage), the desktop pet's data
#   - what bothouse wrote into other tools: its hooks in .claude, its skills in .agents/.claude/.gemini,
#     its channel plugins in DSH profiles
#   - the install folder in your user PATH (only when nothing else is left in that folder)
# Kept on purpose: ~\wiki (your notes), your AI CLIs, DSH itself, shared caches (npm, uv).
#
# Environment (same names as install.ps1): BOTHOUSE_DATA_DIR, INSTALL_DIR.
# On macOS / Linux use uninstall.sh.

function Uninstall-Bothouse {
  param([switch]$Yes)
  $ErrorActionPreference = 'Continue'
  if ($env:BOTHOUSE_UNINSTALL_YES -eq '1') { $Yes = $true }

  $data = if ($env:BOTHOUSE_DATA_DIR) { $env:BOTHOUSE_DATA_DIR } else { Join-Path $HOME '.bothouse' }
  $installDir = if ($env:INSTALL_DIR) { $env:INSTALL_DIR } else { Join-Path $HOME '.local\bin' }
  $dshHome = if ($env:DSH_HOME) { $env:DSH_HOME } else { Join-Path $HOME '.dsh' }
  $claudeDir = if ($env:CLAUDE_CONFIG_DIR) { $env:CLAUDE_CONFIG_DIR } else { Join-Path $HOME '.claude' }
  $local = if ($env:LOCALAPPDATA) { $env:LOCALAPPDATA } else { Join-Path $HOME 'AppData\Local' }
  $roaming = if ($env:APPDATA) { $env:APPDATA } else { Join-Path $HOME 'AppData\Roaming' }
  $temp = [System.IO.Path]::GetTempPath()

  $rm = New-Object System.Collections.Generic.List[string]
  function Add-Path([string]$p) {
    if ($p -and (Test-Path -LiteralPath $p) -and -not $rm.Contains($p)) { $rm.Add($p) }
  }
  $match = New-Object System.Collections.Generic.List[string]

  # 1. the program
  foreach ($n in @('bothouse.exe', 'BothouseWindow.exe', 'cc-connect.exe')) {
    Add-Path (Join-Path $installDir $n)
    $match.Add((Join-Path $installDir $n))
  }
  if (Test-Path -LiteralPath $installDir) {
    Get-ChildItem -LiteralPath $installDir -File -ErrorAction SilentlyContinue |
      Where-Object { $_.Name -match '^(bothouse|BothouseWindow|cc-connect)\.exe\.(old.*|failed-.*|update-pending)$' } |
      ForEach-Object { Add-Path $_.FullName; $match.Add($_.FullName) }
  }
  # the python*.exe launchers uv drops into ~\.local\bin when bothouse installs its Python: they carry
  # the path of the Python they start, which is under our data folder
  foreach ($d in @($installDir, (Join-Path $HOME '.local\bin')) | Select-Object -Unique) {
    foreach ($f in @(Get-ChildItem -LiteralPath $d -Filter 'python*.exe' -File -ErrorAction SilentlyContinue)) {
      try {
        $txt = [System.Text.Encoding]::UTF8.GetString([System.IO.File]::ReadAllBytes($f.FullName))
        if ($txt.IndexOf($data, [StringComparison]::OrdinalIgnoreCase) -ge 0) { Add-Path $f.FullName }
      } catch { }
    }
  }
  # a copy elsewhere on PATH (not npm's: npm removes its own below)
  foreach ($n in @('bothouse', 'cc-connect')) {
    foreach ($c in @(Get-Command $n -CommandType Application -ErrorAction SilentlyContinue)) {
      $p = $c.Source
      if ($p -and $p -notmatch 'node_modules' -and $p -notmatch '\\npm\\') { Add-Path $p; $match.Add($p) }
    }
  }
  $npmPkgs = @()
  if (Get-Command npm -ErrorAction SilentlyContinue) {
    foreach ($pkg in @('bothouse', 'bothouse-dsh', 'cc-connect')) {
      & npm ls -g --depth=0 $pkg *> $null
      if ($LASTEXITCODE -eq 0) { $npmPkgs += $pkg }
    }
  }

  # 2. the scheduled task (bridge/daemon/windows.go)
  $tasks = @()
  if (Get-Command Get-ScheduledTask -ErrorAction SilentlyContinue) {
    foreach ($t in @('bothouse', 'cc-connect')) {
      if (Get-ScheduledTask -TaskName $t -ErrorAction SilentlyContinue) { $tasks += $t }
    }
  }

  # 3. data and settings
  foreach ($p in @($data, (Join-Path $HOME '.bothouse'), (Join-Path $HOME '.cc-connect'), (Join-Path $HOME '.conest-collab'),
      $env:CONEST_COLLAB_DATA, (Join-Path $local 'bothouse-window'), (Join-Path $temp 'bothouse-window'),
      (Join-Path $installDir 'webview2-data'), (Join-Path $roaming 'dsh-pet-electron-helper'), (Join-Path $roaming 'dsh-pet'),
      (Join-Path $dshHome 'dsh-pet'))) { Add-Path $p }
  foreach ($p in @($data, (Join-Path $HOME '.bothouse'), (Join-Path $HOME '.cc-connect'), (Join-Path $HOME '.conest-collab'), (Join-Path $local 'bothouse-window'))) {
    $match.Add($p)
  }

  # 4. what bothouse wrote into other tools
  foreach ($s in @('bothouse-peek', 'bothouse-watchvid', 'bothouse-websearch')) {
    Add-Path (Join-Path $HOME ".agents\skills\$s")
    foreach ($r in @((Join-Path $claudeDir 'skills'), (Join-Path $HOME '.gemini\skills'))) {
      $l = Join-Path $r $s
      $it = Get-Item -LiteralPath $l -Force -ErrorAction SilentlyContinue
      if ($it -and $it.LinkType) { Add-Path $l }
    }
  }
  $settingsJson = Join-Path $claudeDir 'settings.json'
  $claudeMd = Join-Path $claudeDir 'CLAUDE.md'
  $longTask = Join-Path $claudeDir 'agents\long-task.md'
  $hooks = ((Test-Path -LiteralPath $settingsJson) -and (Select-String -LiteralPath $settingsJson -SimpleMatch '--cc-global' -Quiet)) -or
    ((Test-Path -LiteralPath $claudeMd) -and (Select-String -LiteralPath $claudeMd -SimpleMatch 'conest:hooks' -Quiet)) -or
    ((Test-Path -LiteralPath $longTask) -and (Select-String -LiteralPath $longTask -SimpleMatch 'conest:agent long-task' -Quiet)) -or
    (Test-Path -LiteralPath (Join-Path $claudeDir '.bothouse')) -or
    [bool]@(Get-ChildItem -LiteralPath $claudeDir -Filter 'settings.json.bothouse-*.bak' -File -ErrorAction SilentlyContinue).Count
  $pluginNames = @('conest-collab', 'bothouse-dsh', '@deepseek-ai/dsh-experimental-client-ui-discord')
  $dshProfiles = @()
  foreach ($pj in @(Get-ChildItem -Path (Join-Path $dshHome 'profiles\*\package.json') -ErrorAction SilentlyContinue)) {
    $txt = Get-Content -LiteralPath $pj.FullName -Raw
    if ($pluginNames | Where-Object { $txt -match ('"' + [regex]::Escape($_) + '"') }) { $dshProfiles += $pj.FullName }
  }

  # 5. the user PATH entry from install.ps1
  $envKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  $userPathRaw = [string]$envKey.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
  $samePath = { param($a) $a -and ([Environment]::ExpandEnvironmentVariables($a).TrimEnd('\') -ieq $installDir.TrimEnd('\')) }
  $onPath = [bool]@($userPathRaw -split ';' | Where-Object { & $samePath $_ }).Count

  # 6. running processes: the program files above, or a command line naming our folders
  $procs = @()
  foreach ($pr in @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue)) {
    if ($pr.ProcessId -eq $PID) { continue }
    $exe = [string]$pr.ExecutablePath; $cmd = [string]$pr.CommandLine
    foreach ($pat in $match) {
      if (-not $pat) { continue }
      if (($exe -and $exe.StartsWith($pat, [StringComparison]::OrdinalIgnoreCase)) -or ($cmd -and $cmd.IndexOf($pat, [StringComparison]::OrdinalIgnoreCase) -ge 0)) {
        $procs += $pr; break
      }
    }
  }

  if (-not $rm.Count -and -not $npmPkgs.Count -and -not $tasks.Count -and -not $hooks -and -not $dshProfiles.Count -and -not $onPath -and -not $procs.Count) {
    Write-Host 'Nothing of bothouse found on this computer. Nothing to remove.'
    $envKey.Close(); return
  }
  Write-Host 'bothouse uninstall will remove:'
  if ($procs.Count) { Write-Host '  Stop these running processes:'; $procs | ForEach-Object { Write-Host ("    {0}  {1}" -f $_.ProcessId, $(if ($_.ExecutablePath) { $_.ExecutablePath } else { $_.Name })) } }
  if ($tasks.Count) { Write-Host '  Remove the scheduled task (background service):'; $tasks | ForEach-Object { Write-Host "    $_" } }
  if ($npmPkgs.Count) { Write-Host '  npm global packages:'; $npmPkgs | ForEach-Object { Write-Host "    npm uninstall -g $_" } }
  if ($rm.Count) { Write-Host '  Delete files and folders:'; $rm | ForEach-Object { Write-Host "    $_" } }
  if ($hooks) { Write-Host "  Take bothouse's hooks out of $claudeDir (settings.json, CLAUDE.md, agents\long-task.md, settings.json.bothouse-*.bak)" }
  if ($dshProfiles.Count) { Write-Host '  Take the bothouse channel plugins out of these DSH profiles:'; $dshProfiles | ForEach-Object { Write-Host "    $_" } }
  if ($onPath) { Write-Host "  Remove $installDir from your user PATH (only if the folder is empty afterwards)" }
  Write-Host '  Kept: ~\wiki (your notes), your AI CLIs, DSH itself, npm/uv caches.'
  Write-Host '  Your chats, roles, memory and settings in these folders are gone for good.'
  Write-Host ''
  if (-not $Yes) {
    $ans = Read-Host 'Remove all of the above? [y/N]'
    if ($ans -notmatch '^(y|yes)$') { Write-Host 'Cancelled. Nothing was changed.'; $envKey.Close(); return }
  }

  # service first: the task's script restarts bothouse when it exits
  foreach ($t in $tasks) {
    Stop-ScheduledTask -TaskName $t -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $t -Confirm:$false -ErrorAction SilentlyContinue
    if (-not (Get-ScheduledTask -TaskName $t -ErrorAction SilentlyContinue)) { Write-Host "removed scheduled task $t" }
  }

  if ($hooks) {
    $bin = Join-Path $installDir 'bothouse.exe'
    if (Test-Path -LiteralPath $bin) {
      & $bin setup hooks off --global memory *> $null
      & $bin setup hooks off --global guards *> $null
    }
    if ((Test-Path -LiteralPath $settingsJson) -and (Select-String -LiteralPath $settingsJson -SimpleMatch '--cc-global' -Quiet)) {
      try {
        $s = Get-Content -LiteralPath $settingsJson -Raw | ConvertFrom-Json
        if ($s.hooks) {
          foreach ($ev in @($s.hooks.PSObject.Properties.Name)) {
            $groups = @()
            foreach ($g in @($s.hooks.$ev)) {
              $hs = @($g.hooks | Where-Object { ([string]$_.command) -notmatch '--cc-global' })
              if ($hs.Count) { $g.hooks = $hs; $groups += $g }
            }
            if ($groups.Count) { $s.hooks.$ev = $groups } else { $s.hooks.PSObject.Properties.Remove($ev) }
          }
          if (-not @($s.hooks.PSObject.Properties).Count) { $s.PSObject.Properties.Remove('hooks') }
        }
        [System.IO.File]::WriteAllText($settingsJson, ($s | ConvertTo-Json -Depth 32), (New-Object System.Text.UTF8Encoding $false))
      } catch { Write-Warning "could not edit $settingsJson; remove the hooks with --cc-global in their command by hand" }
    }
    if ((Test-Path -LiteralPath $claudeMd) -and (Select-String -LiteralPath $claudeMd -SimpleMatch 'conest:hooks' -Quiet)) {
      $md = Get-Content -LiteralPath $claudeMd -Raw
      $md = [regex]::Replace($md, '(?s)<!-- conest:hooks -->.*?<!-- /conest:hooks -->\r?\n?', '')
      [System.IO.File]::WriteAllText($claudeMd, $md, (New-Object System.Text.UTF8Encoding $false))
    }
    if ((Test-Path -LiteralPath $longTask) -and (Select-String -LiteralPath $longTask -SimpleMatch 'conest:agent long-task' -Quiet)) { Remove-Item -LiteralPath $longTask -Force }
    Remove-Item -LiteralPath (Join-Path $claudeDir '.bothouse') -Recurse -Force -ErrorAction SilentlyContinue
    Get-ChildItem -LiteralPath $claudeDir -Filter 'settings.json.bothouse-*.bak' -File -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
    Write-Host "removed bothouse hooks from $claudeDir"
  }

  foreach ($pj in $dshProfiles) {
    try {
      $j = Get-Content -LiteralPath $pj -Raw | ConvertFrom-Json
      foreach ($k in @('dependencies', 'devDependencies')) {
        if ($j.$k) { foreach ($n in $pluginNames) { $j.$k.PSObject.Properties.Remove($n) } }
      }
      if ($j.dsh -and $j.dsh.profile -and $j.dsh.profile.bundles) {
        $j.dsh.profile.bundles = @($j.dsh.profile.bundles | Where-Object { $pluginNames -notcontains $_ })
      }
      [System.IO.File]::WriteAllText($pj, ($j | ConvertTo-Json -Depth 32), (New-Object System.Text.UTF8Encoding $false))
      foreach ($n in $pluginNames) { Remove-Item -LiteralPath (Join-Path (Split-Path $pj) "node_modules\$n") -Recurse -Force -ErrorAction SilentlyContinue }
      Write-Host "removed the channel plugins from $pj"
    } catch { Write-Warning "could not edit $pj; remove conest-collab from it by hand" }
  }

  if ($procs.Count) {
    # the whole tree: role CLIs and the app window's msedgewebview2 children go with their parent
    foreach ($pr in $procs) { & taskkill.exe /PID $pr.ProcessId /T /F *> $null }
    Start-Sleep -Seconds 2
    Write-Host 'stopped bothouse processes'
  }

  foreach ($pkg in $npmPkgs) {
    & npm uninstall -g $pkg *> $null
    if ($LASTEXITCODE -eq 0) { Write-Host "npm uninstall -g $pkg" } else { Write-Warning "could not run npm uninstall -g $pkg" }
  }

  $fail = $false
  foreach ($p in $rm) {
    Remove-Item -LiteralPath $p -Recurse -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $p) {
      # a file still in use: try once more after a moment
      Start-Sleep -Seconds 2
      Remove-Item -LiteralPath $p -Recurse -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path -LiteralPath $p) { Write-Warning "could not delete $p (close bothouse windows and run this again)"; $fail = $true }
  }

  if ($onPath) {
    $left = @(Get-ChildItem -LiteralPath $installDir -Force -ErrorAction SilentlyContinue)
    if (-not $left.Count) {
      $newPath = (@($userPathRaw -split ';' | Where-Object { $_ -and -not (& $samePath $_) }) -join ';')
      $envKey.SetValue('Path', $newPath, [Microsoft.Win32.RegistryValueKind]::ExpandString)
      # broadcast WM_SETTINGCHANGE so new windows see it (same trick as install.ps1)
      [Environment]::SetEnvironmentVariable('BOTHOUSE_INSTALL_PING', '1', 'User')
      [Environment]::SetEnvironmentVariable('BOTHOUSE_INSTALL_PING', $null, 'User')
      $env:Path = (@($env:Path -split ';' | Where-Object { $_ -and -not (& $samePath $_) }) -join ';')
      Write-Host "removed $installDir from your user PATH"
    } else {
      Write-Host "kept $installDir in your user PATH: it still holds other programs"
    }
  }
  $envKey.Close()

  Write-Host ''
  if ($fail) { throw 'uninstall.ps1: some items could not be deleted (see above)' }
  Write-Host 'bothouse is uninstalled. A new install starts as a new user:'
  Write-Host '  irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.ps1 | iex'
}

Uninstall-Bothouse @args
