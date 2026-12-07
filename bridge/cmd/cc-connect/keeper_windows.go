//go:build windows

package main

import "os"

// The keeper (keeper_unix.go) is for the macOS launchd job; Windows restarts as before.
var retireSignals = make(chan os.Signal)

func keeperWanted() bool { return false }

func runKeeper() int { return 0 }
