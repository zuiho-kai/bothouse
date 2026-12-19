package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/chenhg5/cc-connect/core"
)

// The Next package brings its own runtime. A standalone CLI or a standard
// installation never searches the user's PATH or home directory for code.
func bundledNext(dataDir string) (*core.NextProcess, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return nextInBundle(exe, dataDir)
}

func nextInBundle(exe, dataDir string) (*core.NextProcess, error) {
	mac := filepath.Dir(exe)
	if filepath.Base(mac) != "MacOS" || filepath.Base(filepath.Dir(mac)) != "Contents" {
		return nil, nil
	}
	assets := filepath.Join(filepath.Dir(mac), "Resources")
	script := filepath.Join(assets, "next", "runtime", "serve.mjs")
	if _, err := os.Stat(script); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return core.StartNextRuntime(filepath.Join(assets, "bin", "node"), script, dataDir)
}
