# bothouse installer for Windows: downloads the prebuilt binary (with the setup wizard)
# from the GitHub Release, puts it in %USERPROFILE%\.local\bin and adds that to your user PATH.
# Next to it goes BothouseWindow.exe, the app window bothouse opens (channel, panel, pairing and
# settings in one window); if that download fails, bothouse falls back to the browser.
# No Go or Node needed. Windows PowerShell 5.1 or PowerShell 7, x64 or arm64.
#
#   irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.ps1 | iex      # public repo
#
# Environment:
#   BOTHOUSE_VERSION   tag to install (default: the newest release, pre-releases included)
#   INSTALL_DIR      where to put bothouse.exe (default: %USERPROFILE%\.local\bin)
#   BOTHOUSE_REPO      owner/name to install from (default: zuiho-kai/bothouse; CI uses it for a test copy)
# Same steps as install.sh (macOS / Linux).

# Everything runs from Install-Bothouse, called on the last line: if an `irm | iex` download is
# cut short, the function is never called and nothing runs. Errors throw instead of `exit`, so the
# window you pasted into stays open.
function Install-Bothouse {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue' # Windows PowerShell 5.1 downloads are very slow with the progress bar
  # Windows PowerShell 5.1 may still default to TLS 1.0, which GitHub refuses.
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

  $repo = if ($env:BOTHOUSE_REPO) { $env:BOTHOUSE_REPO } elseif ($env:CONEST_REPO) { $env:CONEST_REPO } else { 'zuiho-kai/bothouse' }  # CONEST_*: old names, still honored
  if ($repo -notmatch '^[\w.-]+/[\w.-]+$') { throw "install.ps1: BOTHOUSE_REPO must look like owner/name, got '$repo'" }
  $installDir = if ($env:INSTALL_DIR) { $env:INSTALL_DIR } else { Join-Path $HOME '.local\bin' }

  function Fail($msg) { throw "install.ps1: $msg" }
  function Test-Gh {
    if (-not (Get-Command gh -ErrorAction SilentlyContinue)) { return $false }
    & gh auth status *> $null
    return ($LASTEXITCODE -eq 0)
  }

  # OS architecture, not this PowerShell's (x64 PowerShell runs emulated on arm64 Windows).
  $archName = $null
  try { $archName = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString() } catch { }
  if (-not $archName) {
    $archName = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
  }
  switch -Regex ($archName) {
    '^(X64|AMD64|Arm64)$' { $arch = 'amd64' } # Windows on ARM runs the same x64 executable.
    default { Fail "unsupported CPU $($archName): arm64 and amd64 only" }
  }

  $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("bothouse-install-" + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    # 1. which release: public API first; if that is unavailable (a 404 or a proxy), fall back to the logged-in gh
    $tag = if ($env:BOTHOUSE_VERSION) { $env:BOTHOUSE_VERSION } else { $env:CONEST_VERSION }
    $via = 'web'
    if (-not $tag) {
      try {
        $rel = Invoke-RestMethod -UseBasicParsing -Uri "https://api.github.com/repos/$repo/releases?per_page=1"
        if ($rel) { $tag = @($rel)[0].tag_name }
      } catch { }
      if (-not $tag -and (Test-Gh)) {
        $tag = (& gh api "repos/$repo/releases?per_page=1" --jq '.[0].tag_name' 2>$null | Out-String).Trim()
        $via = 'gh'
      }
      if (-not $tag) {
        Fail "no release found for $repo. Check the network or proxy; if the GitHub API is blocked, install the GitHub CLI (winget install GitHub.cli) and run 'gh auth login', then run this again."
      }
    }

    $asset = 'bothouse-windows.exe'
    $from = if ($repo -ne 'zuiho-kai/bothouse') { " from $repo" } else { '' }
    Write-Host "Installing bothouse $tag (windows/$arch)$from into $installDir"
    Write-Host "Downloading $asset"

    # 2. download
    $download = Join-Path $tmp $asset
    $sums = Join-Path $tmp 'SHA256SUMS'
    $fetchWeb = {
      $base = "https://github.com/$repo/releases/download/$tag"
      try {
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $download
        Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums
        return $true
      } catch { return $false }
    }
    $fetchGh = {
      if (-not (Test-Gh)) { return $false }
      & gh release download $tag -R $repo -p $asset -p SHA256SUMS -D $tmp --clobber
      return ($LASTEXITCODE -eq 0)
    }
    if ($via -eq 'gh') {
      if (-not (& $fetchGh)) { Fail "download failed: gh release download $tag -R $repo -p $asset" }
    } elseif (-not (& $fetchWeb) -and -not (& $fetchGh)) {
      Fail "download failed: $asset of $tag. If GitHub is blocked, install gh (winget install GitHub.cli) and run 'gh auth login' first."
    }

    # 3. verify and install
    $expected = $null
    foreach ($line in Get-Content -LiteralPath $sums) {
      $parts = $line -split '\s+', 2
      if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $asset) { $expected = $parts[0].ToLower() }
    }
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $download).Hash.ToLower()
    if (-not $expected -or $expected -ne $actual) { Fail "checksum mismatch for $asset" }
    Write-Host "Checksum OK ($asset sha256 $actual)"

    $newExe = $download

    New-Item -ItemType Directory -Force -Path $installDir | Out-Null
    $target = Join-Path $installDir 'bothouse.exe'
    # Earlier backups first (best effort: one still running stays), then move the current exe
    # aside under a fresh name. A running bothouse.exe cannot be overwritten or deleted, but it
    # can be renamed; a fixed backup name would collide with a backup that is still running.
    Get-ChildItem -LiteralPath $installDir -File -ErrorAction SilentlyContinue |
      Where-Object { $_.Name -ieq 'bothouse.exe.old' -or $_.Name -like 'bothouse.exe.old-*' } |
      ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
    if (Test-Path -LiteralPath $target) {
      Move-Item -LiteralPath $target -Destination ("$target.old-" + [DateTime]::UtcNow.Ticks) -Force
    }
    Move-Item -LiteralPath $newExe -Destination $target -Force
    & $target --version | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail "installed, but $target does not run" }
    Write-Host "Installed: $target ($tag)"

    # 3b. the app window (#2453): bothouse.exe starts BothouseWindow.exe from its own folder and only
    # falls back to the browser when it is missing, so a failure here is a warning, not an error.
    $winAsset = 'bothouse-window-windows.exe'
    $winDownload = Join-Path $tmp $winAsset
    try {
      $got = $false
      if ($via -ne 'gh') {
        try {
          Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/$repo/releases/download/$tag/$winAsset" -OutFile $winDownload
          $got = $true
        } catch { }
      }
      if (-not $got -and (Test-Gh)) {
        & gh release download $tag -R $repo -p $winAsset -D $tmp --clobber 2>$null
        $got = ($LASTEXITCODE -eq 0) -and (Test-Path -LiteralPath $winDownload)
      }
      if (-not $got) { throw "$winAsset is not in release $tag" }
      $winExpected = $null
      foreach ($line in Get-Content -LiteralPath $sums) {
        $parts = $line -split '\s+', 2
        if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $winAsset) { $winExpected = $parts[0].ToLower() }
      }
      $winActual = (Get-FileHash -Algorithm SHA256 -LiteralPath $winDownload).Hash.ToLower()
      if (-not $winExpected -or $winExpected -ne $winActual) { throw "checksum mismatch for $winAsset" }
      $winTarget = Join-Path $installDir 'BothouseWindow.exe'
      # same as bothouse.exe: a running window cannot be overwritten, but it can be renamed
      Get-ChildItem -LiteralPath $installDir -File -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like 'BothouseWindow.exe.old-*' } |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
      if (Test-Path -LiteralPath $winTarget) {
        Move-Item -LiteralPath $winTarget -Destination ("$winTarget.old-" + [DateTime]::UtcNow.Ticks) -Force
      }
      Move-Item -LiteralPath $winDownload -Destination $winTarget -Force
      Write-Host "Installed: $winTarget (app window)"
    } catch {
      Write-Warning "app window not installed ($($_.Exception.Message)); bothouse opens its pages in the browser instead."
      # a failed `gh release download` above leaves a non-zero exit code; the install itself succeeded
      $global:LASTEXITCODE = 0
    }

    # 4. PATH: add the folder to the user PATH (new windows) and to this window's PATH.
    # Read and write the raw registry value: [Environment]::GetEnvironmentVariable expands
    # %VARS% and would write them back expanded (and as REG_SZ), breaking entries like %USERPROFILE%\bin.
    $envKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $userPathRaw = [string]$envKey.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $samePath = { param($a) $a -and ([Environment]::ExpandEnvironmentVariables($a).TrimEnd('\') -ieq $installDir.TrimEnd('\')) }
    if (-not @($userPathRaw -split ';' | Where-Object { & $samePath $_ }).Count) {
      $newPath = if ($userPathRaw) { "$installDir;$userPathRaw" } else { $installDir }
      $envKey.SetValue('Path', $newPath, [Microsoft.Win32.RegistryValueKind]::ExpandString)
      # tell Explorer (and so new windows) that the environment changed: setting any user
      # variable through .NET broadcasts WM_SETTINGCHANGE
      [Environment]::SetEnvironmentVariable('BOTHOUSE_INSTALL_PING', '1', 'User')
      [Environment]::SetEnvironmentVariable('BOTHOUSE_INSTALL_PING', $null, 'User')
      Write-Host "Added $installDir to your user PATH (new terminal windows pick it up)."
    }
    $envKey.Close()
    if (-not @($env:Path -split ';' | Where-Object { & $samePath $_ }).Count) { $env:Path = "$installDir;$env:Path" }

    # What a new window will run for `bothouse`: the system PATH comes before the user PATH.
    $machinePath = [string](Get-Item 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment').GetValue('Path', '')
    $userPathNow = [Environment]::GetEnvironmentVariable('Path', 'User')
    $first = $null
    foreach ($dir in (($machinePath + ';' + $userPathNow) -split ';')) {
      if (-not $dir) { continue }
      $dir = [Environment]::ExpandEnvironmentVariables($dir)
      foreach ($ext in @('.exe', '.cmd', '.bat', '.ps1', '.com')) {
        $candidate = Join-Path $dir ('bothouse' + $ext)
        if (Test-Path -LiteralPath $candidate -PathType Leaf -ErrorAction SilentlyContinue) { $first = $candidate; break }
      }
      if ($first) { break }
    }
    $run = 'bothouse'
    if ($first -and ($first -ine $target)) {
      Write-Host ""
      Write-Host "WARNING: in a new window, typing 'bothouse' runs another copy first: $first"
      Write-Host "  It is an older or upstream build without the setup wizard."
      Write-Host "  Remove it (npm uninstall -g bothouse if it came from npm); a copy on the system PATH wins over $installDir."
      Write-Host "Until then, use the full path: $target"
      $run = "& '$target'"
    }
    Write-Host ""
    # #2185: a fresh install starts bothouse at once, and it opens the channel page in the browser. Only for a
    # person at a console (the DSH plugin runs this script with its output redirected and starts bothouse itself).
    $data = if ($env:BOTHOUSE_DATA_DIR) { $env:BOTHOUSE_DATA_DIR } else { Join-Path $HOME '.bothouse' }
    if (-not [Console]::IsOutputRedirected -and -not (Test-Path -LiteralPath (Join-Path $data 'config.toml'))) {
      # Its output goes to files like install.sh's first-run.log: a hidden start that fails must leave a trace.
      # Start-Process cannot send both streams to one file, so stderr gets its own.
      New-Item -ItemType Directory -Force -Path $data | Out-Null
      $outLog = Join-Path $data 'first-run.log'
      $errLog = Join-Path $data 'first-run.err.log'
      Start-Process -FilePath $target -WindowStyle Hidden -RedirectStandardOutput $outLog -RedirectStandardError $errLog
      Write-Host "Started bothouse: the Bothouse window opens on the channel page, type a message there to chat."
      Write-Host "Its output: $outLog and $errLog"
      Write-Host "Discord, Feishu and the rest: the setup wizard (link in $data\setup-link.txt). Guide: https://github.com/$repo/blob/main/docs/GETTING_STARTED.md"
      return
    }
    Write-Host "Next: run   $run"
    Write-Host "It opens the Bothouse window on the channel page. Guide: https://github.com/$repo/blob/main/docs/GETTING_STARTED.md"
  } finally {
    # only the files this script made, one by one, then the (now empty) folders
    foreach ($f in @((Join-Path $tmp 'SHA256SUMS'), (Join-Path $tmp 'bothouse-windows.exe'), (Join-Path $tmp 'bothouse-window-windows.exe'))) {
      Remove-Item -LiteralPath $f -Force -ErrorAction SilentlyContinue
    }
    foreach ($d in @($tmp)) {
      Remove-Item -LiteralPath $d -Force -ErrorAction SilentlyContinue
    }
  }
}

Install-Bothouse
