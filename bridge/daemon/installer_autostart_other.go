//go:build !windows

package daemon

// installerAutostartTask returns the non-daemon logon task name that the panel may toggle, or "".
func installerAutostartTask() string { return "" }
