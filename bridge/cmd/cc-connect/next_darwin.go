//go:build darwin && cgo && nextmac

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// The dedicated Mac build cannot run the bridge outside its application or
// with missing resources. Never search PATH, a working directory or a profile.
func bundledNext(dataDir string) (*core.EmbeddedNext, *core.NextClock, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	return nextInBundle(exe, dataDir)
}

func nextInBundle(exe, dataDir string) (*core.EmbeddedNext, *core.NextClock, error) {
	mac := filepath.Dir(exe)
	if filepath.Base(mac) != "MacOS" || filepath.Base(filepath.Dir(mac)) != "Contents" {
		return nil, nil, errors.New("Next requires the Mac application bundle")
	}
	script, err := os.ReadFile(filepath.Join(filepath.Dir(mac), "Resources", "next", "core.js"))
	if err != nil {
		return nil, nil, fmt.Errorf("load bundled Next: %w", err)
	}
	next, err := core.OpenEmbeddedNext(dataDir, script)
	if err != nil {
		return nil, nil, err
	}
	clock := core.NewNextClock(next)
	if err := checkNextClock(clock); err != nil {
		clock.Close()
		next.Close()
		return nil, nil, fmt.Errorf("start Next clock: %w", err)
	}
	clock.EnableMacHandover(dataDir)
	return next, clock, nil
}

// Exercise scheduling, reading and firing on this instance before admitting
// any real projects. The probe only runs a local callback and creates no job.
func checkNextClock(clock *core.NextClock) error {
	const key = "startup"
	at := time.Now().Add(time.Hour)
	if err := clock.Set(key, at, nil, func(time.Time) {}); err != nil {
		return err
	}
	if !clock.Next(key).Equal(at) {
		return errors.New("deadline was not registered")
	}
	fired := make(chan struct{})
	if err := clock.Set(key, time.Now(), nil, func(time.Time) { close(fired) }); err != nil {
		return err
	}
	select {
	case <-fired:
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("deadline did not fire")
	}
}

// Packaging invokes this before any keeper, tray, configuration or update
// handling. Use a fresh private directory even if the caller has a live HOME.
func runNextSelfCheck() bool {
	if len(os.Args) != 2 || os.Args[1] != "next-self-check" {
		return false
	}
	dir, err := os.MkdirTemp("", "bothouse-next-")
	if err == nil {
		var next *core.EmbeddedNext
		var clock *core.NextClock
		next, clock, err = bundledNext(dir)
		if err == nil {
			clock.Close()
			next.Close()
		}
		os.RemoveAll(dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(`{"next_ready":true,"next_runtime":"in_process","next_clock":true}`)
	return true
}
