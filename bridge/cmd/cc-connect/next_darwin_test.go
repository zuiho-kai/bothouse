//go:build nextmac && darwin && cgo

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNextBundleNeverFallsBack(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	contents := filepath.Join(root, "Bothouse.app", "Contents")
	exe := filepath.Join(contents, "MacOS", "bothouse")
	fail := func(path string) {
		t.Helper()
		if next, _, err := nextInBundle(path, data); err == nil {
			t.Fatalf("started without a working Next core at %s: %v", path, next)
		}
	}
	fail(exe)
	fail(filepath.Join(root, "bothouse"))
	dir := filepath.Join(contents, "Resources", "next")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{"", "throw Error('damaged')", "() => 'not JSON'", `() => '{"ok":true}'`} {
		if err := os.WriteFile(filepath.Join(dir, "core.js"), []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
		fail(exe)
	}
}
