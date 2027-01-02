//go:build !darwin && !windows

package main

// requestOpenWindowAtStart: there is no desktop window outside macOS and Windows, so nothing to ask the service for.
func requestOpenWindowAtStart(string) {}

// showKeyRequestWindow: no desktop window here; the key request opens in a browser instead.
func showKeyRequestWindow(string) bool { return false }

func closeDesktopWindow() {}
