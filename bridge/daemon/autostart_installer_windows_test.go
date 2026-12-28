//go:build windows

package daemon

import (
	"strings"
	"testing"
)

func TestInstallerAutostartSwitchReadsAndTogglesTaskTriggers(t *testing.T) {
	origRunPS := runPowerShell
	defer func() { runPowerShell = origRunPS }()
	t.Setenv("CC_SUPERVISED", "")

	enabled := true
	var lastSetScript string
	runPowerShell = func(script string) (string, error) {
		if strings.Contains(script, "Set-ScheduledTask") {
			lastSetScript = script
			enabled = strings.Contains(script, "$t.Enabled = $true")
			return "", nil
		}
		if strings.Contains(script, "$task.Actions") {
			// installerTaskAutostart query
			if enabled {
				return "TRUE", nil
			}
			return "FALSE", nil
		}
		return "TRUE", nil
	}

	st, err := CurrentAutostart()
	if err != nil {
		t.Fatalf("CurrentAutostart: %v", err)
	}
	if st.Supervisor != SupervisorSelf || !st.Enabled || st.Label != "bothouse-autostart" {
		t.Fatalf("expected switchable installer task (self, on, bothouse-autostart), got %+v", st)
	}

	st, err = SetCurrentAutostart(false)
	if err != nil {
		t.Fatalf("SetCurrentAutostart(false): %v", err)
	}
	if st.Enabled || !strings.Contains(lastSetScript, "-TaskName 'bothouse-autostart'") || !strings.Contains(lastSetScript, "$t.Enabled = $false") {
		t.Fatalf("SetAutostart(false) did not target bothouse-autostart: st=%+v script=%s", st, lastSetScript)
	}
	for _, bad := range []string{"Unregister-ScheduledTask", "Stop-ScheduledTask", "Stop-Process", "Register-ScheduledTask "} {
		if strings.Contains(lastSetScript, bad) {
			t.Fatalf("installer autostart toggle must never contain %q:\n%s", bad, lastSetScript)
		}
	}

	// Switch back on.
	st, err = SetCurrentAutostart(true)
	if err != nil || !st.Enabled || !strings.Contains(lastSetScript, "$t.Enabled = $true") {
		t.Fatalf("SetAutostart(true) failed: st=%+v err=%v script=%s", st, err, lastSetScript)
	}
}

func TestNonInstallerTaskLeavesSupervisorNone(t *testing.T) {
	origRunPS := runPowerShell
	defer func() { runPowerShell = origRunPS }()
	t.Setenv("CC_SUPERVISED", "")
	runPowerShell = func(string) (string, error) { return "MISSING", nil }

	st, err := CurrentAutostart()
	if err != nil || st.Supervisor != SupervisorNone {
		t.Fatalf("expected SupervisorNone when no installer task exists, got %+v err=%v", st, err)
	}
	if _, err := SetCurrentAutostart(true); err != ErrAutostartNotSelf {
		t.Fatalf("expected ErrAutostartNotSelf when no installer task exists, got %v", err)
	}
}
