//go:build !windows

package main

// showRunningInstanceWindow: only Windows starts a second bothouse when the app is opened again;
// macOS hands the reopen to the running app (desktop_window_darwin.m) and Linux has no window.
func showRunningInstanceWindow(string) bool { return false }
