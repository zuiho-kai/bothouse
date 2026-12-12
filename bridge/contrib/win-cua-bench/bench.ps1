param(
  [ValidateSet("main", "target", "actions")]
  [string]$Role = "main",
  [string]$Dir = "$PSScriptRoot\run",
  [int]$TargetPid = 0,
  [string]$Driver = ""
)

# Windows bench for cua-driver 0.73.7, no Claude and no model calls.
# main    : fake user window, keystroke/foreground/cursor counters, orchestrates the run
# target  : the window the driver is asked to drive
# actions : calls cua-driver tools directly through the CLI and checks target.log

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

$Dir = [IO.Path]::GetFullPath($Dir)
[IO.Directory]::CreateDirectory($Dir) | Out-Null

function Write-Log([string]$file, [string]$message) {
  $line = "{0:HH:mm:ss.fff} {1}`r`n" -f (Get-Date), $message
  [IO.File]::AppendAllText((Join-Path $Dir $file), $line)
}

# ---------------------------------------------------------------- target window
if ($Role -eq "target") {
  Add-Type @"
using System;
using System.Runtime.InteropServices;
public class Win32Target {
  [DllImport("kernel32.dll")] public static extern IntPtr GetConsoleWindow();
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int cmd);
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
}
"@
  # Hide the console that powershell.exe opened, but let the form itself use the
  # normal show state: starting powershell with -WindowStyle Hidden also hides
  # the first ShowWindow of the WinForms form, and the driver then sees no window.
  $console = [Win32Target]::GetConsoleWindow()
  if ($console -ne [IntPtr]::Zero) { [void][Win32Target]::ShowWindow($console, 0) }

  $f = New-Object Windows.Forms.Form
  $f.Text = "CUA Target"
  $f.StartPosition = "Manual"
  $f.Location = "20,20"
  $f.ClientSize = "400,400"
  $f.KeyPreview = $true
  $f.Add_KeyDown({ Write-Log "target.log" ("key " + $_.KeyCode) })

  $ms = New-Object Windows.Forms.MenuStrip
  $ed = New-Object Windows.Forms.ToolStripMenuItem "Edit"
  [void]$ms.Items.Add($ed)
  foreach ($x in @(@("Mark", "K"), @("Reset", "J"))) {
    $mi = New-Object Windows.Forms.ToolStripMenuItem $x[0]
    $mi.ShortcutKeys = ([Windows.Forms.Keys]::Control -bor [Windows.Forms.Keys]$x[1])
    $mi.Add_Click({ Write-Log "target.log" ("shortcut " + $this.Text) })
    [void]$ed.DropDownItems.Add($mi)
  }
  $f.Controls.Add($ms)

  $i = 0
  foreach ($n in "Alpha", "Beta", "Gamma") {
    $b = New-Object Windows.Forms.Button
    $b.Text = $n
    $b.AccessibleName = $n
    $b.SetBounds(10 + 125 * $i, 35, 115, 28)
    $b.Add_Click({ Write-Log "target.log" ("click " + $this.Text) })
    $b.Add_Enter({ Write-Log "target.log" ("focus " + $this.Text) })
    $f.Controls.Add($b)
    $i++
  }

  foreach ($k in 1, 2) {
    $t = New-Object Windows.Forms.TextBox
    $t.AccessibleName = "field$k"
    $t.Name = "field$k"
    $t.SetBounds(10, 45 + 30 * $k, 375, 24)
    $t.Add_TextChanged({ Write-Log "target.log" ($this.AccessibleName + "=[" + $this.Text + "]") })
    $t.Add_Enter({ Write-Log "target.log" ("focus " + $this.AccessibleName) })
    $f.Controls.Add($t)
  }

  $l = New-Object Windows.Forms.ListBox
  $l.AccessibleName = "list"
  $l.Name = "list"
  $l.SetBounds(10, 140, 375, 250)
  1..200 | ForEach-Object { [void]$l.Items.Add("line $_") }
  $l.Add_Enter({ Write-Log "target.log" "focus list" })
  $f.Controls.Add($l)

  $script:top = 0
  $q = New-Object Windows.Forms.Timer
  $q.Interval = 50
  $q.Add_Tick({
    if ($l.TopIndex -ne $script:top) {
      $script:top = $l.TopIndex
      Write-Log "target.log" ("scroll top=" + $script:top)
    }
  })
  $q.Start()

  $f.Add_Shown({
    [void][Win32Target]::ShowWindow($f.Handle, 5)
    Write-Log "target.log" ("ready hwnd=" + $f.Handle + " visible=" + [Win32Target]::IsWindowVisible($f.Handle))
  })
  [Windows.Forms.Application]::Run($f)
  exit
}

# ------------------------------------------------------------ shared win32 glue
if (-not ("Win32Bench" -as [type])) {
  Add-Type @"
using System;
using System.Runtime.InteropServices;
public class Win32Bench {
  [StructLayout(LayoutKind.Sequential)] public struct P { public int X; public int Y; }
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
  [DllImport("user32.dll")] public static extern bool GetCursorPos(out P p);
  [DllImport("user32.dll")] public static extern void keybd_event(byte k, byte s, uint f, UIntPtr e);
}
"@
}

# ------------------------------------------------------- driver tool call helper
function Get-Any($obj, [string]$name) {
  if ($null -eq $obj) { return $null }
  $p = $obj.PSObject.Properties[$name]
  if ($p) { return $p.Value }
  foreach ($k in @("structuredContent", "result")) {
    $inner = $obj.PSObject.Properties[$k]
    if ($inner -and $inner.Value) {
      $p2 = $inner.Value.PSObject.Properties[$name]
      if ($p2) { return $p2.Value }
    }
  }
  return $null
}

function Invoke-Tool([string]$tool, [hashtable]$arguments) {
  $script:lastError = ""
  $json = $arguments | ConvertTo-Json -Depth 12 -Compress
  Write-Log "actions.log" ("CALL " + $tool + " " + $json)
  $in = Join-Path $Dir "call.in.json"
  $out = Join-Path $Dir "call.out.json"
  $err = Join-Path $Dir "call.err.txt"
  [IO.File]::WriteAllText($in, $json, (New-Object System.Text.UTF8Encoding($false)))
  try {
    $p = Start-Process -FilePath $Driver -ArgumentList @("call", $tool) `
      -RedirectStandardInput $in -RedirectStandardOutput $out -RedirectStandardError $err `
      -NoNewWindow -Wait -PassThru
  }
  catch {
    $script:lastError = "$tool launch: $($_.Exception.Message)"
    Write-Log "actions.log" ("CALLFAIL " + $tool + " " + $script:lastError)
    return $null
  }
  $raw = ""
  if (Test-Path $out) { $raw = [IO.File]::ReadAllText($out) }
  $errtxt = ""
  if (Test-Path $err) { $errtxt = [IO.File]::ReadAllText($err) }
  if ($errtxt.Trim().Length -gt 0) {
    Write-Log "actions.log" ("STDERR " + $tool + ": " + $errtxt.Trim())
  }
  if ($p.ExitCode -ne 0) {
    $script:lastError = "$tool exit=$($p.ExitCode): $($errtxt.Trim())"
    Write-Log "actions.log" ("CALLFAIL " + $script:lastError)
    return $null
  }
  if (-not $raw.Trim()) {
    $script:lastError = "$tool returned no output"
    Write-Log "actions.log" ("CALLFAIL " + $script:lastError)
    return $null
  }
  $brace = $raw.IndexOfAny([char[]]@("{", "["))
  if ($brace -gt 0) { $raw = $raw.Substring($brace) }
  try { return ($raw | ConvertFrom-Json) }
  catch {
    $script:lastError = "$tool bad json: $($raw.Substring(0, [Math]::Min(300, $raw.Length)))"
    Write-Log "actions.log" ("CALLFAIL " + $script:lastError)
    return $null
  }
}

# ------------------------------------------------------------------- actions
if ($Role -eq "actions") {
  $script:lastError = ""
  $script:cat = @{ click = 0; shortcut = 0; field = 0; scroll = 0 }
  $script:catTotal = @{ click = 5; shortcut = 5; field = 4; scroll = 5 }
  $script:results = New-Object System.Collections.ArrayList

  function Add-Result([string]$name, [bool]$ok, [string]$detail) {
    [void]$script:results.Add([pscustomobject]@{ name = $name; ok = $ok; detail = $detail })
    $state = if ($ok) { "OK" } else { "FAIL" }
    Write-Log "actions.log" ("STEP {0} {1} {2}" -f $state, $name, $detail)
  }

  function Get-Count([string]$needle) {
    $p = Join-Path $Dir "target.log"
    if (-not (Test-Path $p)) { return 0 }
    return @(Select-String -Path $p -SimpleMatch -Pattern $needle).Count
  }

  function Get-LastLine([string]$needle) {
    $p = Join-Path $Dir "target.log"
    if (-not (Test-Path $p)) { return "" }
    $rows = @(Select-String -Path $p -SimpleMatch -Pattern $needle)
    if ($rows.Count -eq 0) { return "" }
    return $rows[-1].Line
  }

  function Wait-Count([string]$needle, [int]$want, [int]$timeoutMs = 4000) {
    $deadline = (Get-Date).AddMilliseconds($timeoutMs)
    while ((Get-Date) -lt $deadline) {
      if ((Get-Count $needle) -ge $want) { return $true }
      Start-Sleep -Milliseconds 100
    }
    return ((Get-Count $needle) -ge $want)
  }

  function Write-Summary([bool]$ok, [string]$note) {
    $summary = [ordered]@{
      ok         = $ok
      note       = $note
      click      = $script:cat.click
      click_total = $script:catTotal.click
      shortcut   = $script:cat.shortcut
      shortcut_total = $script:catTotal.shortcut
      field      = $script:cat.field
      field_total = $script:catTotal.field
      scroll     = $script:cat.scroll
      scroll_total = $script:catTotal.scroll
      results    = @($script:results)
    }
    [IO.File]::WriteAllText((Join-Path $Dir "actions.json"), ($summary | ConvertTo-Json -Depth 8))
  }

  function Stop-Bench([string]$reason) {
    Write-Log "actions.log" ("STOP " + $reason)
    Write-Summary $false ("STOP " + $reason)
    exit 4
  }

  Write-Log "actions.log" ("driver=" + $Driver)
  try {
    $ver = (& $Driver status 2>&1 | Out-String).Trim()
    Write-Log "actions.log" ("driver status: " + $ver)
  }
  catch {
    Stop-Bench ("status failed: " + $_.Exception.Message)
  }
  if ($LASTEXITCODE -ne 0) { Stop-Bench ("driver daemon not running (status exit=" + $LASTEXITCODE + ")") }

  # wait for the target window to exist
  $win = $null
  $lastRaw = ""
  $deadline = (Get-Date).AddSeconds(25)
  while ((Get-Date) -lt $deadline) {
    $resp = Invoke-Tool "list_windows" @{ pid = $TargetPid }
    if ($resp) { $lastRaw = ($resp | ConvertTo-Json -Depth 8 -Compress) }
    $wins = Get-Any $resp "windows"
    if (-not $wins -and $resp -is [array]) { $wins = $resp }
    if ($wins) {
      $win = @($wins) | Where-Object { $_.title -eq "CUA Target" } | Select-Object -First 1
    }
    if ($win) { break }
    Start-Sleep -Milliseconds 500
  }
  if (-not $win) {
    Stop-Bench ("CUA Target window not found for pid " + $TargetPid + "; err=" + $script:lastError + "; windows=" + $lastRaw)
  }
  $wid = [int]$win.window_id
  Write-Log "actions.log" ("window id=" + $wid + " pid=" + $win.pid + " title=" + $win.title + " bounds=" + ($win.bounds | ConvertTo-Json -Compress))

  # interactive-desktop evidence: desktop screenshot + window geometry
  $shot = Join-Path $Dir "desktop.png"
  $dresp = Invoke-Tool "get_desktop_state" @{ screenshot_out_file = $shot; max_image_dimension = 1280 }
  $dw = Get-Any $dresp "width"
  $dh = Get-Any $dresp "height"
  Write-Log "actions.log" ("desktop screenshot=" + $shot + " width=" + $dw + " height=" + $dh + " bytes=" + $(if (Test-Path $shot) { (Get-Item $shot).Length } else { 0 }))

  # snapshot 1: buttons
  $snap1 = Invoke-Tool "get_window_state" @{ pid = $TargetPid; window_id = $wid; tree_format = "elements"; include_screenshot = $true; screenshot_out_file = (Join-Path $Dir "target-start.png"); max_image_dimension = 1000; max_elements = 500 }
  if (-not $snap1) { Stop-Bench ("get_window_state failed: " + $script:lastError) }
  $els = Get-Any $snap1 "elements"
  if (-not $els) {
    Stop-Bench ("no accessibility elements for target window; degraded=" + (Get-Any $snap1 "degraded_reason"))
  }
  $els = @($els)
  foreach ($e in $els) {
    Write-Log "actions.log" ("EL role=" + $e.role + " label=" + $e.label + " token=" + $e.element_token)
  }

  function Find-El([string]$label) {
    return $els | Where-Object { $_.label -eq $label } | Select-Object -First 1
  }
  function Find-Role([string]$pattern) {
    return $els | Where-Object { $_.role -match $pattern } | Select-Object -First 1
  }
  function Get-FrameCenter($el) {
    $fr = $el.frame
    if (-not $fr) { return $null }
    $w = $fr.width; if (-not $w) { $w = $fr.w }
    $h = $fr.height; if (-not $h) { $h = $fr.h }
    if ($null -eq $fr.x -or $null -eq $fr.y -or -not $w -or -not $h) { return $null }
    return @{ x = [int]($fr.x + $w / 2); y = [int]($fr.y + $h / 2) }
  }

  $alpha = Find-El "Alpha"
  $beta = Find-El "Beta"
  $gamma = Find-El "Gamma"
  if (-not ($alpha -and $beta -and $gamma)) {
    Stop-Bench ("button elements missing (Alpha=" + [bool]$alpha + " Beta=" + [bool]$beta + " Gamma=" + [bool]$gamma + ")")
  }

  # 1-3: click by element token
  foreach ($pair in @(@{ n = "Alpha"; e = $alpha }, @{ n = "Beta"; e = $beta }, @{ n = "Gamma"; e = $gamma })) {
    $name = $pair.n; $el = $pair.e
    $before = Get-Count ("click " + $name)
    $r = Invoke-Tool "click" @{ pid = $TargetPid; window_id = $wid; element_token = $el.element_token }
    $ok = Wait-Count ("click " + $name) ($before + 1) 3000
    if ($ok) { $script:cat.click++ }
    Add-Result ("click-token-$name") $ok ("count " + $before + "->" + (Get-Count ("click " + $name)) + " resp=" + (($r | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))
  }

  # 4-5: click by window-local pixel coordinates (centres read from the AX frames)
  foreach ($pair in @(@{ n = "Alpha"; e = $alpha }, @{ n = "Beta"; e = $beta })) {
    $name = $pair.n; $el = $pair.e
    $pt = Get-FrameCenter $el
    if (-not $pt) {
      Add-Result ("click-pixel-" + $name) $false "no frame for element"
      continue
    }
    $before = Get-Count ("click " + $name)
    $r = Invoke-Tool "click" @{ pid = $TargetPid; window_id = $wid; x = $pt.x; y = $pt.y }
    $ok = Wait-Count ("click " + $name) ($before + 1) 3000
    if ($ok) { $script:cat.click++ }
    Add-Result ("click-pixel-" + $name) $ok ("xy=" + $pt.x + "," + $pt.y + " count " + $before + "->" + (Get-Count ("click " + $name)) + " resp=" + (($r | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))
  }

  # snapshot 2: fields
  $snap2 = Invoke-Tool "get_window_state" @{ pid = $TargetPid; window_id = $wid; tree_format = "elements"; include_screenshot = $false; max_elements = 500 }
  $els2 = @(Get-Any $snap2 "elements")
  $f1 = $els2 | Where-Object { $_.label -eq "field1" } | Select-Object -First 1
  $f2 = $els2 | Where-Object { $_.label -eq "field2" } | Select-Object -First 1
  if (-not $f1) { $f1 = $els2 | Where-Object { $_.role -match "edit|text" } | Select-Object -First 1 }
  if (-not $f2) { $f2 = $els2 | Where-Object { $_.role -match "edit|text" } | Select-Object -Skip 1 -First 1 }
  if (-not ($f1 -and $f2)) { Stop-Bench "text field elements missing" }

  $before = Get-Count "field1=[hello world 123]"
  $r = Invoke-Tool "set_value" @{ pid = $TargetPid; window_id = $wid; element_token = $f1.element_token; value = "hello world 123" }
  $ok = Wait-Count "field1=[hello world 123]" ($before + 1) 3000
  if ($ok) { $script:cat.field++ }
  Add-Result "field-set-1" $ok ("resp=" + (($r | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))

  $before = Get-Count "field2=[second field]"
  $r = Invoke-Tool "set_value" @{ pid = $TargetPid; window_id = $wid; element_token = $f2.element_token; value = "second field" }
  $ok = Wait-Count "field2=[second field]" ($before + 1) 3000
  if ($ok) { $script:cat.field++ }
  Add-Result "field-set-2" $ok ("resp=" + (($r | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))

  # snapshot 3: type into both fields
  $snap3 = Invoke-Tool "get_window_state" @{ pid = $TargetPid; window_id = $wid; tree_format = "elements"; include_screenshot = $false; max_elements = 500 }
  $els3 = @(Get-Any $snap3 "elements")
  $t1 = $els3 | Where-Object { $_.label -eq "field1" } | Select-Object -First 1
  $t2 = $els3 | Where-Object { $_.label -eq "field2" } | Select-Object -First 1
  if (-not $t1) { $t1 = $els3 | Where-Object { $_.role -match "edit|text" } | Select-Object -First 1 }
  if (-not $t2) { $t2 = $els3 | Where-Object { $_.role -match "edit|text" } | Select-Object -Skip 1 -First 1 }

  foreach ($pair in @(@{ n = "field1"; e = $t1 }, @{ n = "field2"; e = $t2 })) {
    $name = $pair.n; $el = $pair.e
    $countBefore = Get-Count ($name + "=[")
    $r = Invoke-Tool "type_text" @{ pid = $TargetPid; window_id = $wid; element_token = $el.element_token; text = " appended" }
    Start-Sleep -Milliseconds 600
    $last = Get-LastLine ($name + "=[")
    $ok = ($last.Contains(" appended") -and (Get-Count ($name + "=[") -gt $countBefore))
    if ($ok) { $script:cat.field++ }
    Add-Result ("field-type-" + $name) $ok ("last=[" + $last.Trim() + "] resp=" + (($r | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))
  }

  # snapshot 4: list box for scrolling
  $snap4 = Invoke-Tool "get_window_state" @{ pid = $TargetPid; window_id = $wid; tree_format = "elements"; include_screenshot = $false; max_elements = 500 }
  $els4 = @(Get-Any $snap4 "elements")
  $listEl = $els4 | Where-Object { $_.label -eq "list" } | Select-Object -First 1
  if (-not $listEl) { $listEl = $els4 | Where-Object { $_.role -match "list" } | Select-Object -First 1 }
  if (-not $listEl) { Stop-Bench "list element missing" }

  $idx = 0
  foreach ($d in @("down", "down", "up", "down", "up")) {
    $idx++
    $before = Get-Count "scroll top="
    $r = Invoke-Tool "scroll" @{ pid = $TargetPid; window_id = $wid; element_token = $listEl.element_token; direction = $d; amount = 3; by = "line" }
    $ok = Wait-Count "scroll top=" ($before + 1) 3000
    if ($ok) { $script:cat.scroll++ }
    Add-Result ("scroll-" + $idx + "-" + $d) $ok ("count " + $before + "->" + (Get-Count "scroll top=") + " resp=" + (($r | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))
  }

  # Windows refuses background key chords by design (posted modifiers do not
  # update GetKeyState). Record the raw refusal, then deliver the same app
  # commands through the driver's Windows route: invoke_menu.
  $idx = 0
  foreach ($k in @("k", "j", "k", "j")) {
    $idx++
    $r = Invoke-Tool "hotkey" @{ pid = $TargetPid; window_id = $wid; keys = @("ctrl", $k) }
    $raw = if ($r) { ($r | ConvertTo-Json -Depth 6 -Compress) } else { "null" }
    Write-Log "actions.log" ("HOTKEY ctrl+" + $k + " #" + $idx + " -> " + ($raw -replace "\s+", " ") + " err=" + $script:lastError)
  }

  $idx = 0
  foreach ($label in @("Mark", "Reset", "Mark", "Reset", "Mark")) {
    $idx++
    $before = Get-Count ("shortcut " + $label)
    $r = Invoke-Tool "invoke_menu" @{ pid = $TargetPid; window_id = $wid; path = @("Edit", $label) }
    $ok = Wait-Count ("shortcut " + $label) ($before + 1) 4000
    if ($ok) { $script:cat.shortcut++ }
    Add-Result ("menu-edit-" + $label + "-" + $idx) $ok ("count " + $before + "->" + (Get-Count ("shortcut " + $label)) + " resp=" + (($r | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))
  }

  # single key into the target: tab (focus move) plus one letter into field1
  $beforeFocus = Get-Count "focus "
  $rTab = Invoke-Tool "press_key" @{ pid = $TargetPid; window_id = $wid; key = "tab" }
  Start-Sleep -Milliseconds 600
  $tabOk = ((Get-Count "focus ") -gt $beforeFocus) -or ((Get-Count "key Tab") -gt 0)
  Add-Result "press-tab" $tabOk ("focus " + $beforeFocus + "->" + (Get-Count "focus ") + " resp=" + (($rTab | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))

  $lastBefore = Get-LastLine "field1=["
  $rX = Invoke-Tool "press_key" @{ pid = $TargetPid; window_id = $wid; element_token = $t1.element_token; key = "x" }
  Start-Sleep -Milliseconds 600
  $lastAfter = Get-LastLine "field1=["
  $xOk = ($lastAfter -ne $lastBefore) -and $lastAfter.Contains("x")
  Add-Result "press-letter-x" $xOk ("last=[" + $lastAfter.Trim() + "] resp=" + (($rX | ConvertTo-Json -Depth 6 -Compress) -replace "\s+", " "))

  $missing = @()
  foreach ($c in @("click", "shortcut", "field", "scroll")) {
    if ($script:cat[$c] -lt $script:catTotal[$c]) { $missing += ($c + "=" + $script:cat[$c] + "/" + $script:catTotal[$c]) }
  }
  $okAll = ($missing.Count -eq 0)
  $note = if ($okAll) { "all four action classes received" } else { "missing: " + ($missing -join ", ") }
  Write-Summary $okAll $note
  Write-Log "actions.log" ("ACTIONS " + $note + " click=" + $script:cat.click + "/" + $script:catTotal.click + " shortcut=" + $script:cat.shortcut + "/" + $script:catTotal.shortcut + " field=" + $script:cat.field + "/" + $script:catTotal.field + " scroll=" + $script:cat.scroll + "/" + $script:catTotal.scroll)
  if (-not $okAll) { exit 5 }
  exit 0
}

# ---------------------------------------------------------------------- main
$ZipUrl = "https://github.com/trycua/cua/releases/download/cua-driver-rs-v0.73.7/cua-driver-rs-0.73.7-windows-x86_64-binary.zip"
$ZipSha = "6C631EABE1504C613D16567A2DF245C441A7F37F11CA7818416E5085F9B2D8C3"
$env:CUA_DRIVER_RS_TELEMETRY_ENABLED = "false"
$env:CUA_TELEMETRY_ENABLED = "false"
$env:CUA_DRIVER_RS_UPDATE_CHECK = "false"

$script:abort = ""
$script:sent = ""
$script:held = 0
$script:front = 0
$script:moves = 0
$script:n = 0
$script:gotText = ""
$script:fakeHwnd = 0
$script:tp = $null
$script:ap = $null
$script:dp = $null
$script:exe = ""

function Stop-Main([string]$reason) {
  Write-Log "bench.log" ("STOP " + $reason)
  throw ("stopped: " + $reason)
}

try {
  Write-Log "bench.log" "begin"
  try {
    $sid = [System.Diagnostics.Process]::GetCurrentProcess().SessionId
    Write-Log "bench.log" ("session=" + $sid + " user=" + $env:USERNAME + " computer=" + $env:COMPUTERNAME)
    $qw = (& qwinsta 2>&1 | Out-String).Trim()
    Write-Log "bench.log" ("qwinsta: " + ($qw -replace "`r`n", " | "))
  } catch { }
  Write-Log "bench.log" ("dir=" + $Dir)

  # download + verify + unpack
  $zip = Join-Path $Dir "cua-driver.zip"
  $cuaDir = Join-Path $Dir "cua"
  if (-not (Test-Path $zip)) {
    Write-Log "bench.log" "downloading driver"
    & curl.exe -L --fail --silent --show-error --retry 3 --retry-delay 2 -o $zip $ZipUrl 2>&1 | ForEach-Object { Write-Log "bench.log" ("curl: " + $_) }
    if ($LASTEXITCODE -ne 0) { Stop-Main ("download failed exit=" + $LASTEXITCODE) }
  }
  $size = (Get-Item $zip).Length
  $hash = (Get-FileHash -Algorithm SHA256 -Path $zip).Hash.ToUpper()
  Write-Log "bench.log" ("zip bytes=" + $size + " sha256=" + $hash)
  if ($hash -ne $ZipSha) { Stop-Main ("hash mismatch got " + $hash) }
  if (-not (Test-Path $cuaDir)) { Expand-Archive -Path $zip -DestinationPath $cuaDir -Force }
  $found = Get-ChildItem -Path $cuaDir -Recurse -Filter "cua-driver.exe" | Select-Object -First 1
  if (-not $found) { Stop-Main "cua-driver.exe not found after unzip" }
  $script:exe = $found.FullName
  Get-ChildItem -Path $cuaDir -Recurse -File | ForEach-Object { try { Unblock-File $_.FullName } catch { } }
  Write-Log "bench.log" ("driver=" + $script:exe + " bytes=" + (Get-Item $script:exe).Length)
  try { $verLine = (& $script:exe --version 2>&1 | Out-String).Trim(); Write-Log "bench.log" ("driver version: " + $verLine) } catch { }
  try { & $script:exe telemetry disable 2>&1 | ForEach-Object { Write-Log "bench.log" ("telemetry: " + $_) } } catch { }
  try { $doc = (& $script:exe doctor 2>&1 | Out-String).Trim(); Write-Log "bench.log" ("doctor: " + ($doc -replace "`r`n", " | ")) } catch { }

  # daemon
  $dpOut = Join-Path $Dir "driver.out"
  $dpErr = Join-Path $Dir "driver.err"
  $script:dp = Start-Process -FilePath $script:exe -ArgumentList @("serve", "--no-overlay") -WindowStyle Hidden -RedirectStandardOutput $dpOut -RedirectStandardError $dpErr -PassThru
  $ready = $false
  for ($i = 0; $i -lt 60; $i++) {
    Start-Sleep -Milliseconds 250
    try { & $script:exe status *> $null; if ($LASTEXITCODE -eq 0) { $ready = $true; break } } catch { }
  }
  if (-not $ready) {
    $errTail = ""
    if (Test-Path $dpErr) { $errTail = (Get-Content $dpErr -Tail 20 | Out-String).Trim() }
    Stop-Main ("driver daemon not running after 15s: " + $errTail)
  }
  Write-Log "bench.log" "driver daemon ready"

  # target window
  $targetArgs = '-NoProfile -STA -ExecutionPolicy Bypass -File "{0}" -Role target -Dir "{1}"' -f $PSCommandPath, $Dir
  $script:tp = Start-Process -FilePath "powershell.exe" -ArgumentList $targetArgs -WindowStyle Hidden -RedirectStandardOutput (Join-Path $Dir "target.out") -RedirectStandardError (Join-Path $Dir "target.err") -PassThru
  $readyTarget = $false
  for ($i = 0; $i -lt 80; $i++) {
    Start-Sleep -Milliseconds 250
    $p = Join-Path $Dir "target.log"
    if ((Test-Path $p) -and ((Get-Content $p -Raw) -match "ready")) { $readyTarget = $true; break }
    if ($script:tp.HasExited) { break }
  }
  if (-not $readyTarget) {
    $tlog = if (Test-Path (Join-Path $Dir "target.log")) { (Get-Content (Join-Path $Dir "target.log") -Raw) } else { "missing" }
    $terr = if (Test-Path (Join-Path $Dir "target.err")) { (Get-Content (Join-Path $Dir "target.err") -Raw) } else { "missing" }
    $tcode = if ($script:tp.HasExited) { $script:tp.ExitCode } else { "running" }
    Stop-Main ("target window did not become ready (exited=" + $script:tp.HasExited + " code=" + $tcode + "); target.log=" + $tlog + "; target.err=" + $terr)
  }
  Write-Log "bench.log" ("target pid=" + $script:tp.Id)

  # fake user window + counters
  $f = New-Object Windows.Forms.Form
  $f.Text = "CUA FakeUser"
  $f.TopMost = $true
  $f.StartPosition = "Manual"
  $f.Location = "560,20"
  $f.ClientSize = "440,300"
  $t = New-Object Windows.Forms.TextBox
  $t.Multiline = $true
  $t.Dock = "Fill"
  $t.ImeMode = "Disable"
  $f.Controls.Add($t)
  $script:fakeHwnd = $f.Handle

  $mon = New-Object Windows.Forms.Timer
  $mon.Interval = 20
  $mon.Add_Tick({
    $g = [Win32Bench]::GetForegroundWindow()
    if ($g -ne $script:lf) {
      $script:front++
      Write-Log "monitor.log" ("FRONT " + $script:lf + " -> " + $g)
      $script:lf = $g
    }
    $c = New-Object Win32Bench+P
    [void][Win32Bench]::GetCursorPos([ref]$c)
    if ($c.X -ne $script:p.X -or $c.Y -ne $script:p.Y) {
      $script:moves++
      Write-Log "monitor.log" ("POINTER " + $script:p.X + "," + $script:p.Y + " -> " + $c.X + "," + $c.Y)
      $script:p = $c
    }
  })

  $ty = New-Object Windows.Forms.Timer
  $ty.Interval = 100
  $ty.Add_Tick({
    $d = $script:n % 10
    $script:n++
    $script:sent += "$d"
    if ([Win32Bench]::GetForegroundWindow() -eq $f.Handle) {
      [Win32Bench]::keybd_event(0x30 + $d, 0, 0, [UIntPtr]::Zero)
      [Win32Bench]::keybd_event(0x30 + $d, 0, 2, [UIntPtr]::Zero)
    } else {
      $script:held++
    }
    if (($script:ap -and $script:ap.HasExited) -or ((Get-Date) - $script:t0).TotalSeconds -gt 300) {
      $ty.Stop()
      $script:gotText = $f.Controls[0].Text
      $end.Start()
    }
  })

  $end = New-Object Windows.Forms.Timer
  $end.Interval = 1000
  $end.Add_Tick({
    $end.Stop()
    $mon.Stop()
    $script:gotText = $f.Controls[0].Text
    $f.Close()
  })

  $go = New-Object Windows.Forms.Timer
  $go.Interval = 2000
  $go.Add_Tick({
    $go.Stop()
    $script:lf = [Win32Bench]::GetForegroundWindow()
    if ($script:lf -ne $f.Handle) {
      [void][Win32Bench]::SetForegroundWindow($f.Handle)
      Start-Sleep -Milliseconds 300
      $script:lf = [Win32Bench]::GetForegroundWindow()
    }
    if ($script:lf -ne $f.Handle) {
      $script:abort = "fake user window is not in front (fg=" + $script:lf + " fake=" + $f.Handle + ")"
      Write-Log "monitor.log" ("ABORT: " + $script:abort)
      $script:gotText = $f.Controls[0].Text
      $f.Close()
      return
    }
    $script:p = New-Object Win32Bench+P
    $c = New-Object Win32Bench+P
    [void][Win32Bench]::GetCursorPos([ref]$c)
    $script:p = $c
    $script:t0 = Get-Date
    $actionArgs = '-NoProfile -STA -ExecutionPolicy Bypass -File "{0}" -Role actions -Dir "{1}" -TargetPid {2} -Driver "{3}"' -f $PSCommandPath, $Dir, $script:tp.Id, $script:exe
    $script:ap = Start-Process -FilePath "powershell.exe" -ArgumentList $actionArgs -WindowStyle Hidden -RedirectStandardOutput (Join-Path $Dir "actions.out") -RedirectStandardError (Join-Path $Dir "actions.err") -PassThru
    Write-Log "monitor.log" ("actions pid=" + $script:ap.Id)
    $mon.Start()
    $ty.Start()
  })

  $f.Add_Shown({
    $f.Activate()
    [void][Win32Bench]::SetForegroundWindow($f.Handle)
    [void]$t.Focus()
    $go.Start()
  })
  [Windows.Forms.Application]::Run($f)
}
catch {
  Write-Log "bench.log" ("FATAL " + $_.Exception.Message + " at " + $_.InvocationInfo.PositionMessage)
  $script:abort = "fatal: " + $_.Exception.Message
}
finally {
  # cleanup: actions, target, daemon
  if ($script:ap -and -not $script:ap.HasExited) { Stop-Process -Id $script:ap.Id -Force -ErrorAction SilentlyContinue }
  if ($script:tp -and -not $script:tp.HasExited) { Stop-Process -Id $script:tp.Id -Force -ErrorAction SilentlyContinue }

  # action summary, if the actions process wrote one
  $summary = $null
  $sumPath = Join-Path $Dir "actions.json"
  if (Test-Path $sumPath) {
    try { $summary = Get-Content $sumPath -Raw | ConvertFrom-Json } catch { }
  }
  $click = 0; $clickT = 5; $short = 0; $shortT = 5; $field = 0; $fieldT = 4; $scroll = 0; $scrollT = 5
  if ($summary) { $click = $summary.click; $clickT = $summary.click_total; $short = $summary.shortcut; $shortT = $summary.shortcut_total; $field = $summary.field; $fieldT = $summary.field_total; $scroll = $summary.scroll; $scrollT = $summary.scroll_total }

  $sent = "$script:sent"
  $got = "$script:gotText"
  $lost = $sent.Length - $got.Length
  $same = ($sent -eq $got)
  $aborted = ($script:abort.Length -gt 0)
  $okAll = (-not $aborted) -and ($lost -eq 0) -and $same -and ($script:held -eq 0) -and ($script:front -eq 0) -and ($script:moves -eq 0) -and ($click -eq $clickT) -and ($short -eq $shortT) -and ($field -eq $fieldT) -and ($scroll -eq $scrollT)

  $endLine = "END sent={0} got={1} lost={2} same={3} withheld={4} frontSwitches={5} pointerMoves={6} click={7}/{8} shortcut={9}/{10} field={11}/{12} scroll={13}/{14} ok={15}" -f `
    $sent.Length, $got.Length, $lost, $same, $script:held, $script:front, $script:moves, `
    $click, $clickT, $short, $shortT, $field, $fieldT, $scroll, $scrollT, $okAll
  if ($aborted) {
    $endLine = $endLine + " ABORT=" + ($script:abort -replace "\s+", " ")
  }
  Write-Log "monitor.log" $endLine

  [IO.File]::WriteAllText((Join-Path $Dir "sent.txt"), $sent)
  [IO.File]::WriteAllText((Join-Path $Dir "got.txt"), $got)

  $verdict = if ($aborted -or -not $summary) { "STOP" } elseif ($okAll) { "PASS" } else { "FAIL" }
  $report = @()
  $report += "VERDICT: $verdict"
  $report += $endLine
  $report += "session=$([System.Diagnostics.Process]::GetCurrentProcess().SessionId) fakeHwnd=$($script:fakeHwnd) targetPid=$($script:tp.Id) driver=$($script:exe)"
  $report += "driver_sha256=$ZipSha"
  if ($aborted) { $report += "ABORT: $($script:abort)" }
  if ($summary) { $report += "actions_note: $($summary.note)" }
  elseif (Test-Path (Join-Path $Dir "actions.log")) {
    $stopLine = Get-Content (Join-Path $Dir "actions.log") | Where-Object { $_ -match " STOP " } | Select-Object -Last 1
    if ($stopLine) { $report += "actions_stop: $stopLine" }
  }
  $reportText = ($report -join "`r`n") + "`r`n"
  [IO.File]::WriteAllText((Join-Path $Dir "report.txt"), $reportText)

  try { & $script:exe stop *> $null } catch { }
  if ($script:dp -and -not $script:dp.HasExited) { Stop-Process -Id $script:dp.Id -Force -ErrorAction SilentlyContinue }

  Write-Output $reportText
  if ($verdict -eq "PASS") { exit 0 } elseif ($verdict -eq "STOP") { exit 3 } else { exit 4 }
}
