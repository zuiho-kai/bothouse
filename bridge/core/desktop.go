package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

// DesktopAppID is the macOS bundle identifier that owns TCC grants (package-dmg.sh).
const DesktopAppID = "ai.bothouse.desktop"

// ErrDesktopRequired is returned when a desktop-only capability is requested from a CLI-only bridge.
var ErrDesktopRequired = desktopRequiredError{}

type desktopRequiredError struct{}

func (desktopRequiredError) Error() string {
	return "需要桌面版 Bothouse（请从 Bothouse.app 打开，纯命令行版没有系统权限主体）/ requires the Bothouse desktop app"
}

var (
	desktopTray     atomic.Bool
	desktopHeadless atomic.Bool
	desktopOS       = runtime.GOOS
)

// SetDesktopTray records whether the process started the desktop tray loop (cmd/cc-connect).
func SetDesktopTray(on bool) { desktopTray.Store(on) }

// DesktopTray reports whether the process started the desktop tray loop.
func DesktopTray() bool { return desktopTray.Load() }

// SetDesktopHeadless records whether the process was explicitly started with --headless.
func SetDesktopHeadless(headless bool) { desktopHeadless.Store(headless) }

// OpenedAsApp reports whether macOS LaunchServices launched this process for a .app bundle.
func OpenedAsApp() bool { return openedAsAppFor(desktopOS, os.Getenv) }

func openedAsAppFor(goos string, getenv func(string) string) bool {
	if goos != "darwin" || getenv == nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(getenv("XPC_SERVICE_NAME")), "application.")
}

// IsDesktop reports whether this process is running as the Bothouse desktop app rather than a
// bare CLI install. On macOS, a bare CLI binary has no .app bundle to carry TCC permissions even
// when DesktopTray is true, while the launchd service running Bothouse.app/Contents/MacOS/bothouse
// is inside the bundle even though LaunchServices did not launch the worker directly.
func IsDesktop() bool {
	if desktopHeadless.Load() {
		return false
	}
	exe, err := installedProgramPath()
	if err != nil {
		exe = ""
	}
	return isDesktopFor(desktopOS, exe, desktopTray.Load(), os.Getenv, fileExists)
}

func isDesktopFor(goos, exe string, tray bool, getenv func(string) string, exists func(string) bool) bool {
	switch goos {
	case "darwin":
		if exe != "" {
			if _, bundled := appBundleOf(exe); bundled {
				return true
			}
		}
		return openedAsAppFor(goos, getenv)
	case "windows":
		if tray {
			return true
		}
		if exe == "" || exists == nil {
			return false
		}
		return exists(filepath.Join(filepath.Dir(exe), "BothouseWindow.exe"))
	default:
		return false
	}
}
