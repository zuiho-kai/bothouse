//go:build !darwin && !windows

package main

// requestOpenWindowAtStart: there is no desktop window outside macOS and Windows, so nothing to ask the service for.
func requestOpenWindowAtStart(string) {}
