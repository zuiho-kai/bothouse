package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

// desktopMarked is set by the desktop entry (cmd/cc-connect tray) for a process it started.
var desktopMarked atomic.Bool

// MarkDesktopApp records that this process was started as the desktop app (the tray entry).
func MarkDesktopApp() { desktopMarked.Store(true) }

// desktopExecutable is the running program; a variable so tests can fix it.
var desktopExecutable = func() (string, error) { return installedProgramPath() }

// IsDesktopApp reports whether this bridge is the desktop build: the one that has an app identity
// the system can grant permissions to (Accessibility, Screen Recording). It is the one check for
// "desktop only" features (computer use #3205, built-in browser #3206).
//
//   - macOS: the program runs from inside a .app bundle (Bothouse.app; the launchd service runs
//     that same program), or LaunchServices opened it as an app. A program installed as a bare
//     file by install.sh is not the desktop app: no bundle, no identity of its own.
//   - Windows: the tray entry marked this process (MarkDesktopApp).
//   - Elsewhere: never.
func IsDesktopApp() bool {
	if desktopMarked.Load() {
		return true
	}
	if runtime.GOOS != "darwin" {
		return false
	}
	if strings.HasPrefix(strings.TrimSpace(os.Getenv("XPC_SERVICE_NAME")), "application.") {
		return true // same test as daemon.OpenedAsApp; core does not import daemon
	}
	exe, err := desktopExecutable()
	if err != nil || exe == "" {
		return false
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	_, ok := appBundleOf(exe)
	return ok
}
