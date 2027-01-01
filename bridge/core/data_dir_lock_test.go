package core

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestDataDirLock(t *testing.T) {
	dir := t.TempDir()
	first, err := AcquireDataDirLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, alias, relative} {
		if second, err := AcquireDataDirLock(path); err == nil {
			second.Release()
			t.Errorf("same directory accepted twice through %s", path)
		}
	}
	other, err := AcquireDataDirLock(t.TempDir())
	if err != nil {
		t.Fatalf("independent directory: %v", err)
	}
	other.Release()
	first.Release()
	next, err := AcquireDataDirLock(alias)
	if err != nil {
		t.Fatalf("handover after release: %v", err)
	}
	next.Release()
}

func TestOldOwner(t *testing.T) {
	for _, name := range []string{"api.sock", "identity.sock", "member.sock"} {
		// Allocate outside the subtest: macOS Unix socket paths are short.
		dir := t.TempDir()
		t.Run(name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Join(dir, "run"), 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "run", name)
			legacy, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer legacy.Close()
			if lock, err := AcquireDataDirLock(dir); err == nil {
				lock.Release()
				t.Fatal("directory with a live legacy socket was accepted")
			}
			legacy.Close()
			lock, err := AcquireDataDirLock(dir)
			if err != nil {
				t.Fatalf("failed attempt retained the lock: %v", err)
			}
			lock.Release()
		})
	}
}

func TestDataDirLockNilRelease(t *testing.T) {
	var lock *DataDirLock
	lock.Release()
}
