package daemon

import (
	"fmt"
	"os"
	"strings"
)

// OpenedAsApp: launchd started this process for LaunchServices (Finder, Dock, Spotlight, `open`, or
// System Settings' "Quit & Reopen" after a privacy switch): XPC_SERVICE_NAME is application.<bundle id>.*.
// Such a start gets launchd's short default PATH and no CC_LOG_FILE, unlike the service.
func OpenedAsApp() bool {
	return strings.HasPrefix(strings.TrimSpace(os.Getenv("XPC_SERVICE_NAME")), "application.")
}

// HandOffToService starts the installed bothouse launchd service instead of running the bridge in this
// app-launched process, so every way of starting bothouse ends in the same process with the service's
// PATH and log file (#2539). It returns false (and does nothing) when this process is not an app launch
// or no service is installed. kickstart has no -k: a service that is already up is left running.
func HandOffToService() (bool, error) {
	if !OpenedAsApp() {
		return false, nil
	}
	plist := launchdPlistPath()
	if _, err := os.Stat(plist); err != nil {
		return false, nil
	}
	if _, target, _, ok := loadedLaunchdTarget(); ok {
		if out, err := runLaunchctl("kickstart", target); err != nil {
			return true, fmt.Errorf("kickstart %s: %s (%w)", target, strings.TrimSpace(out), err)
		}
		return true, nil
	}
	domain := preferredLaunchdDomain()
	if out, err := runLaunchctl("bootstrap", domain, plist); err != nil {
		if out2, err2 := runLaunchctl("kickstart", launchdTarget(domain)); err2 != nil {
			return true, fmt.Errorf("bootstrap %s: %s (%w); kickstart: %s", plist, strings.TrimSpace(out), err, strings.TrimSpace(out2))
		}
	}
	return true, nil
}
