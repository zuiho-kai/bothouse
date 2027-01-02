//go:build darwin && !cgo

package main

import "errors"

func openDesktopWindow(string, bool) error { return errors.New("built without cgo: no macOS window") }

func hookDesktopReopen() {}

func closeDesktopWindow() {}
