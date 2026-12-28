//go:build windows

package daemon

import (
	"fmt"
	"strings"
)

// installerAutostartTask is the scheduled task registered by the Windows one-click installer
// (install-bothouse.ps1 -AutoStart), which runs start-bothouse.ps1 instead of bothouse-daemon.ps1.
const installerTaskName = "bothouse-autostart"

func installerAutostartTask() string { return installerTaskName }

func (m *schtasksManager) installerTaskAutostart(taskName string) (bool, bool, error) {
	out, err := runPowerShell(fmt.Sprintf(`
$task = Get-ScheduledTask -TaskName %[1]s -ErrorAction SilentlyContinue
if ($null -eq $task) { Write-Output 'MISSING'; exit 0 }
$isInstaller = $false
foreach ($a in @($task.Actions)) {
  if ($a.Arguments -and $a.Arguments.ToLower().Contains('start-bothouse.ps1')) { $isInstaller = $true }
}
if (-not $isInstaller) { Write-Output 'OTHER'; exit 0 }
$on = $false
foreach ($t in @($task.Triggers)) { if ($t.Enabled) { $on = $true } }
Write-Output $(if ($on) { 'TRUE' } else { 'FALSE' })
`, powerShellLiteral(taskName)))
	if err != nil {
		return false, false, fmt.Errorf("query task %s: %s (%w)", taskName, out, err)
	}
	switch strings.ToUpper(strings.TrimSpace(out)) {
	case "TRUE":
		return true, true, nil
	case "FALSE":
		return false, true, nil
	default:
		return false, false, nil
	}
}

// setInstallerTaskAutostart only toggles logon triggers of the given installer task: it never
// deletes the task, stops processes, or registers a second service.
func (m *schtasksManager) setInstallerTaskAutostart(taskName string, enabled bool) error {
	out, err := runPowerShell(fmt.Sprintf(`
$task = Get-ScheduledTask -TaskName %[1]s -ErrorAction SilentlyContinue
if ($null -eq $task) { throw 'scheduled task not found' }
$triggers = @($task.Triggers)
if ($triggers.Count -eq 0) { $triggers = @(New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME) }
foreach ($t in $triggers) { $t.Enabled = %[2]s }
Set-ScheduledTask -TaskName %[1]s -Trigger $triggers | Out-Null
`, powerShellLiteral(taskName), powerShellBool(enabled)))
	if err != nil {
		return fmt.Errorf("set task %s autostart: %s (%w)", taskName, out, err)
	}
	return nil
}
