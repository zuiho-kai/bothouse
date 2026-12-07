//go:build !darwin

package daemon

// OpenedAsApp: only macOS starts the bridge through LaunchServices (handoff_darwin.go).
func OpenedAsApp() bool { return false }

// HandOffToService: only macOS has an app launch that bypasses the service (handoff_darwin.go).
func HandOffToService() (bool, error) { return false, nil }
