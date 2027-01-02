package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// windowExe is the WebView2 window (contrib/webview2-window), which install.ps1 puts next to
// bothouse.exe. It keeps a single instance: a second start hands its URL to the open window.
const windowExe = "BothouseWindow.exe"

// openDesktopWindow starts BothouseWindow.exe on rawURL. The URL carries the panel token, so it goes
// through the environment, not the command line other processes can read. A window already open
// takes the URL and comes forward (it reloads only when the URL differs from the one it shows).
func openDesktopWindow(rawURL string, _ bool) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	exe := filepath.Join(filepath.Dir(self), windowExe)
	if _, err := os.Stat(exe); err != nil {
		return errors.New(windowExe + " is not installed next to bothouse.exe")
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "BOTHOUSE_WINDOW_URL="+rawURL)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func hookDesktopReopen() {}

func closeDesktopWindow() {}

// showRunningInstanceWindow: bothouse.exe opened again (Start menu, desktop icon) while it already
// runs shows that instance's window instead of failing on the instance lock (main.go).
func showRunningInstanceWindow(configPath string) bool {
	desktopMu.Lock()
	desktopConfig = configPath
	desktopMu.Unlock()
	showDesktopWindow("")
	return true
}
