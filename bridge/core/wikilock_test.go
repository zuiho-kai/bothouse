package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #2716: a second wiki writer waits for the first instead of running beside it.
func TestLockWikiSetupExcludes(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockWikiSetup(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan time.Time, 1)
	go func() {
		u, err := lockWikiSetup(dir)
		if err != nil {
			t.Error(err)
			got <- time.Time{}
			return
		}
		got <- time.Now()
		u()
	}()
	time.Sleep(300 * time.Millisecond)
	released := time.Now()
	unlock()
	select {
	case at := <-got:
		if at.Before(released) {
			t.Fatal("second holder got the lock while the first held it")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second holder never got the lock")
	}
}

// another process holds the file lock (a second open file stands in for it): the wait ends in an error
func TestLockWikiSetupTimesOut(t *testing.T) {
	old := wikiSetupLockWait
	wikiSetupLockWait = 300 * time.Millisecond
	defer func() { wikiSetupLockWait = old }()
	dir := t.TempDir()
	f, err := os.OpenFile(filepath.Join(dir, ".wiki-setup.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if !tryLockFile(f) {
		t.Fatal("could not take the file lock")
	}
	defer unlockFile(f)
	if u, err := lockWikiSetup(dir); err == nil {
		u()
		t.Fatal("want a timeout while another holder keeps the lock")
	}
	u, err := func() (func(), error) { unlockFile(f); return lockWikiSetup(dir) }()
	if err != nil {
		t.Fatalf("free again: %v", err)
	}
	u()
}
