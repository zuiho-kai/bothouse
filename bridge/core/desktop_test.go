package core

import (
	"path/filepath"
	"testing"
)

func TestIsDesktopFor(t *testing.T) {
	noEnv := func(string) string { return "" }
	noneExists := func(string) bool { return false }

	t.Run("darwin app bundle without XPC_SERVICE_NAME (launchd service worker)", func(t *testing.T) {
		exe := "/Applications/Bothouse.app/Contents/MacOS/bothouse"
		if !isDesktopFor("darwin", exe, false, noEnv, noneExists) {
			t.Fatal("expected true for Bothouse.app executable")
		}
	})

	t.Run("darwin backup sibling bundle during update", func(t *testing.T) {
		exe := "/Applications/.Bothouse.app.old-7/Contents/MacOS/bothouse"
		if !isDesktopFor("darwin", exe, false, noEnv, noneExists) {
			t.Fatal("expected true for backup sibling bundle")
		}
	})

	t.Run("darwin bare CLI binary even with trayMode true", func(t *testing.T) {
		exe := "/Users/alice/.local/bin/bothouse"
		if isDesktopFor("darwin", exe, true, noEnv, noneExists) {
			t.Fatal("expected false for bare CLI binary on macOS")
		}
	})

	t.Run("darwin LaunchServices launch", func(t *testing.T) {
		env := func(k string) string {
			if k == "XPC_SERVICE_NAME" {
				return "application.ai.bothouse.desktop.12345"
			}
			return ""
		}
		if !isDesktopFor("darwin", "", false, env, noneExists) {
			t.Fatal("expected true when XPC_SERVICE_NAME starts with application.")
		}
	})

	t.Run("windows BothouseWindow.exe present or tray", func(t *testing.T) {
		exe := filepath.Join("C:", "Bothouse", "bothouse.exe")
		hasWin := func(p string) bool { return filepath.Base(p) == "BothouseWindow.exe" }
		if !isDesktopFor("windows", exe, false, noEnv, hasWin) {
			t.Fatal("expected true when BothouseWindow.exe sits beside bothouse.exe")
		}
		if !isDesktopFor("windows", exe, true, noEnv, noneExists) {
			t.Fatal("expected true when tray is running on Windows")
		}
		if isDesktopFor("windows", exe, false, noEnv, noneExists) {
			t.Fatal("expected false for CLI-only Windows binary")
		}
	})

	t.Run("linux always false", func(t *testing.T) {
		if isDesktopFor("linux", "/usr/local/bin/bothouse", true, noEnv, noneExists) {
			t.Fatal("expected false on linux")
		}
	})
}

func TestIsDesktop_HeadlessSuppresses(t *testing.T) {
	prevHeadless := desktopHeadless.Swap(true)
	defer desktopHeadless.Store(prevHeadless)
	if IsDesktop() {
		t.Fatal("expected false when headless is set")
	}
}
