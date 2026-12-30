//go:build darwin && cgo

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeFakeWindowHelper(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), windowHelperName)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func resetDesktopWindowTestState(t *testing.T) {
	t.Helper()
	prevLocate := locateDesktopWindowExe
	prevShutdown := desktopShutdown
	desktopShutdown = make(chan struct{})
	desktopShutdownOnce = sync.Once{}
	t.Cleanup(func() {
		closeDesktopWindow()
		locateDesktopWindowExe = prevLocate
		desktopShutdown = prevShutdown
		desktopShutdownOnce = sync.Once{}
		desktopMu.Lock()
		desktopShown = false
		desktopLoaded = ""
		desktopConfig = ""
		desktopMu.Unlock()
	})
}

func waitForFileLines(t *testing.T, path string, wantAtLeast int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) == 1 && lines[0] == "" {
				lines = nil
			}
			if len(lines) >= wantAtLeast {
				return lines
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	data, _ := os.ReadFile(path)
	t.Fatalf("timed out waiting for %d lines in %s, got: %q", wantAtLeast, path, string(data))
	return nil
}

func TestOpenDesktopWindowUsesStdinAndReusesInstance(t *testing.T) {
	resetDesktopWindowTestState(t)
	dir := t.TempDir()
	logFile := filepath.Join(dir, "cmds.log")
	metaFile := filepath.Join(dir, "meta.log")
	helper := writeFakeWindowHelper(t, `
printf 'ARGS=%s\nENV_URL=%s\n' "$*" "${BOTHOUSE_WINDOW_URL:-}" > "`+metaFile+`"
echo READY
while IFS= read -r line; do
  printf '%s\n' "$line" >> "`+logFile+`"
  if [ "$line" = "QUIT" ]; then
    exit 0
  fi
done
`)
	locateDesktopWindowExe = func() (string, error) { return helper, nil }

	secretURL := "http://127.0.0.1:9820/login?token=super-secret-token&next=%2Fdesktop"
	if err := openDesktopWindow(secretURL, true); err != nil {
		t.Fatalf("first openDesktopWindow: %v", err)
	}
	lines := waitForFileLines(t, logFile, 1)
	if lines[0] != "SHOW "+secretURL {
		t.Fatalf("first command = %q, want %q", lines[0], "SHOW "+secretURL)
	}

	meta, err := os.ReadFile(metaFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(meta), "super-secret-token") {
		t.Fatalf("panel token leaked into argv or env: %s", string(meta))
	}
	if !strings.Contains(string(meta), "ARGS=--ipc") {
		t.Fatalf("expected --ipc arg, got: %s", string(meta))
	}

	// Re-activating without a URL change sends bare SHOW to the existing process.
	if err := openDesktopWindow(secretURL, false); err != nil {
		t.Fatalf("second openDesktopWindow: %v", err)
	}
	lines = waitForFileLines(t, logFile, 2)
	if lines[1] != "SHOW" {
		t.Fatalf("second command = %q, want SHOW", lines[1])
	}

	// Changing URL sends SHOW <newURL> to the same process.
	nextURL := "http://127.0.0.1:9820/login?token=tok2&next=%2Fdesktop%3Fpanel%3D%2Fstatus"
	if err := openDesktopWindow(nextURL, true); err != nil {
		t.Fatalf("third openDesktopWindow: %v", err)
	}
	lines = waitForFileLines(t, logFile, 3)
	if lines[2] != "SHOW "+nextURL {
		t.Fatalf("third command = %q, want %q", lines[2], "SHOW "+nextURL)
	}

	closeDesktopWindow()
	lines = waitForFileLines(t, logFile, 4)
	if lines[3] != "QUIT" {
		t.Fatalf("close command = %q, want QUIT", lines[3])
	}
}

func TestOpenDesktopWindowRelaunchesWithURLAfterClose(t *testing.T) {
	resetDesktopWindowTestState(t)
	dir := t.TempDir()
	logFile := filepath.Join(dir, "cmds.log")
	helper := writeFakeWindowHelper(t, `
while IFS= read -r line; do
  printf '%s\n' "$line" >> "`+logFile+`"
  if [ "$line" = "CLOSE_NOW" ]; then
    echo CLOSED
    exit 0
  fi
  if [ "$line" = "QUIT" ]; then
    exit 0
  fi
done
`)
	locateDesktopWindowExe = func() (string, error) { return helper, nil }

	rawURL := "http://127.0.0.1:9820/login?token=tok&next=%2Fdesktop"
	if err := openDesktopWindow(rawURL, true); err != nil {
		t.Fatalf("first open: %v", err)
	}
	waitForFileLines(t, logFile, 1)

	// Simulate user closing the window (helper exits cleanly).
	closeDesktopWindow()

	// Reopening when changed==false must still send the URL to the new process.
	if err := openDesktopWindow(rawURL, false); err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	lines := waitForFileLines(t, logFile, 3)
	if lines[2] != "SHOW "+rawURL {
		t.Fatalf("relaunch command = %q, want %q", lines[2], "SHOW "+rawURL)
	}
}

func TestDarwinWindowQuitEventTriggersDesktopShutdown(t *testing.T) {
	resetDesktopWindowTestState(t)
	helper := writeFakeWindowHelper(t, `
IFS= read -r _
echo QUIT
sleep 5
`)
	locateDesktopWindowExe = func() (string, error) { return helper, nil }

	if err := openDesktopWindow("http://127.0.0.1:9820/desktop", true); err != nil {
		t.Fatalf("openDesktopWindow: %v", err)
	}
	select {
	case <-desktopShutdown:
	case <-time.After(3 * time.Second):
		t.Fatal("QUIT event from window helper did not request desktop shutdown")
	}
}

func TestDarwinWindowClosedEventClearsShownState(t *testing.T) {
	resetDesktopWindowTestState(t)
	helper := writeFakeWindowHelper(t, `
IFS= read -r _
echo CLOSED
exit 0
`)
	locateDesktopWindowExe = func() (string, error) { return helper, nil }

	desktopMu.Lock()
	desktopShown = true
	desktopMu.Unlock()
	if err := openDesktopWindow("http://127.0.0.1:9820/desktop", true); err != nil {
		t.Fatalf("openDesktopWindow: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		desktopMu.Lock()
		shown := desktopShown
		darwinWindowMu.Lock()
		proc := darwinWindow
		darwinWindowMu.Unlock()
		desktopMu.Unlock()
		if !shown && proc == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("CLOSED event did not clear desktopShown and helper handle")
}

func TestOpenDesktopWindowMissingHelperReturnsClearError(t *testing.T) {
	resetDesktopWindowTestState(t)
	locateDesktopWindowExe = func() (string, error) {
		return "", os.ErrNotExist
	}
	err := openDesktopWindow("http://127.0.0.1:9820/desktop", true)
	if err == nil {
		t.Fatal("expected error when helper binary is missing")
	}
}

func TestSanitizeWindowURLStripsNewlines(t *testing.T) {
	got := formatShowCommand("http://127.0.0.1:9820/desktop\r\nQUIT")
	want := "SHOW http://127.0.0.1:9820/desktopQUIT\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if formatShowCommand("") != "SHOW\n" {
		t.Fatalf("empty URL should produce bare SHOW")
	}
}

func TestOldHelperExitDoesNotClearReplacementShownState(t *testing.T) {
	resetDesktopWindowTestState(t)
	oldProc := &darwinWindowProc{done: make(chan struct{})}
	newProc := &darwinWindowProc{done: make(chan struct{})}
	darwinWindowMu.Lock()
	darwinWindow = newProc
	darwinWindowMu.Unlock()
	desktopMu.Lock()
	desktopShown = true
	desktopMu.Unlock()

	clearDarwinWindowAndMarkClosed(oldProc)

	darwinWindowMu.Lock()
	cur := darwinWindow
	darwinWindow = nil
	darwinWindowMu.Unlock()
	desktopMu.Lock()
	shown := desktopShown
	desktopMu.Unlock()
	if cur != newProc {
		t.Fatal("old helper exit cleared replacement handle")
	}
	if !shown {
		t.Fatal("old helper exit cleared desktopShown owned by replacement helper")
	}
}
