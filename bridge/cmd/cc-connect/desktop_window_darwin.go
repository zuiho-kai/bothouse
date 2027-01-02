//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
void bhHookReopen(void);
*/
import "C"

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// windowHelperName is the standalone WKWebView helper binary (contrib/macos-window),
// installed next to the main bridge executable (Bothouse.app/Contents/MacOS/BothouseWindow
// or ~/.local/bin/BothouseWindow).
const windowHelperName = "BothouseWindow"

var (
	locateDesktopWindowExe = defaultLocateDesktopWindowExe
	darwinLaunchMu         sync.Mutex
	darwinWindowMu         sync.Mutex
	darwinWindow           *darwinWindowProc
)

type darwinWindowProc struct {
	cmd     *exec.Cmd
	writeMu sync.Mutex
	stdin   io.WriteCloser
	closed  bool
	done    chan struct{}
}

func (p *darwinWindowProc) writeLine(line string) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.closed {
		return errors.New("desktop window stdin closed")
	}
	_, err := io.WriteString(p.stdin, line)
	return err
}

func (p *darwinWindowProc) sendQuitAndClose() {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.closed {
		return
	}
	_, _ = io.WriteString(p.stdin, "QUIT\n")
	p.closed = true
	_ = p.stdin.Close()
}

func (p *darwinWindowProc) closeStdin() {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	_ = p.stdin.Close()
}

func defaultLocateDesktopWindowExe() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe := filepath.Join(filepath.Dir(self), windowHelperName)
	info, err := os.Stat(exe)
	if err != nil {
		return "", errors.New(windowHelperName + " is not installed next to bothouse")
	}
	if info.IsDir() {
		return "", errors.New(windowHelperName + " path is a directory")
	}
	return exe, nil
}

func sanitizeWindowURL(rawURL string) string {
	return strings.ReplaceAll(strings.ReplaceAll(rawURL, "\r", ""), "\n", "")
}

func formatShowCommand(rawURL string) string {
	clean := sanitizeWindowURL(rawURL)
	if clean == "" {
		return "SHOW\n"
	}
	return "SHOW " + clean + "\n"
}

func darwinWindowIPCDir() string {
	desktopMu.Lock()
	cfgPath := desktopConfig
	desktopMu.Unlock()
	if cfgPath == "" {
		return ""
	}
	dir := filepath.Join(filepath.Dir(cfgPath), "run")
	// Keep well below macOS AF_UNIX sun_path limit (104 bytes) after appending "/window.sock".
	if len(filepath.Join(dir, "window.sock")) >= 100 {
		return ""
	}
	return dir
}

// openDesktopWindow starts (or activates) the standalone macOS BothouseWindow helper.
// URLs carrying panel tokens are written over stdin instead of argv or environment variables.
func openDesktopWindow(rawURL string, changed bool) error {
	cleanURL := sanitizeWindowURL(rawURL)

	// Serialize the nil-check, helper launch, and handle publication so concurrent callers
	// reuse the first helper instead of spawning two processes that race on window.lock.
	darwinLaunchMu.Lock()
	defer darwinLaunchMu.Unlock()

	darwinWindowMu.Lock()
	proc := darwinWindow
	darwinWindowMu.Unlock()
	if proc != nil {
		line := "SHOW\n"
		if changed && cleanURL != "" {
			line = formatShowCommand(cleanURL)
		}
		if err := proc.writeLine(line); err == nil {
			return nil
		}
		// Helper exited or closed stdin between calls; clear stale handle and relaunch.
		proc.closeStdin()
		clearDarwinWindowIfCurrent(proc)
	}

	exe, err := locateDesktopWindowExe()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--ipc")
	if ipcDir := darwinWindowIPCDir(); ipcDir != "" {
		cmd.Env = append(os.Environ(), "BOTHOUSE_WINDOW_IPC_DIR="+ipcDir)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("desktop window stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("desktop window stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return fmt.Errorf("desktop window stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return fmt.Errorf("start %s: %w", windowHelperName, err)
	}

	newProc := &darwinWindowProc{
		cmd:   cmd,
		stdin: stdin,
		done:  make(chan struct{}),
	}

	darwinWindowMu.Lock()
	prev := darwinWindow
	darwinWindow = newProc
	darwinWindowMu.Unlock()
	if prev != nil {
		// Another goroutine raced and started a window; tell the older one to exit.
		go stopDarwinWindowProc(prev)
	}

	go watchDarwinWindowStdout(newProc, stdout)
	go watchDarwinWindowStderr(stderr)
	go waitDarwinWindowProc(newProc)

	// A brand-new helper always needs the URL even when changed==false (reopening after close).
	if err := newProc.writeLine(formatShowCommand(cleanURL)); err != nil {
		stopDarwinWindowProc(newProc)
		return fmt.Errorf("send initial URL to %s: %w", windowHelperName, err)
	}
	return nil
}

func watchDarwinWindowStdout(proc *darwinWindowProc, r io.ReadCloser) {
	defer r.Close()
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		switch strings.TrimSpace(scanner.Text()) {
		case "QUIT":
			requestDesktopShutdown()
		case "CLOSED":
			clearDarwinWindowAndMarkClosed(proc)
		}
	}
}

func watchDarwinWindowStderr(r io.ReadCloser) {
	defer r.Close()
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			slog.Debug("desktop window stderr", "line", line)
		}
	}
}

func waitDarwinWindowProc(proc *darwinWindowProc) {
	err := proc.cmd.Wait()
	if err != nil {
		slog.Debug("desktop window exited with error", "error", err)
	}
	clearDarwinWindowAndMarkClosed(proc)
	close(proc.done)
}

func clearDarwinWindowIfCurrent(proc *darwinWindowProc) {
	darwinWindowMu.Lock()
	if darwinWindow == proc {
		darwinWindow = nil
	}
	darwinWindowMu.Unlock()
}

func clearDarwinWindowAndMarkClosed(proc *darwinWindowProc) {
	darwinWindowMu.Lock()
	isCurrent := darwinWindow == proc
	if isCurrent {
		darwinWindow = nil
	}
	darwinWindowMu.Unlock()
	if isCurrent {
		markDesktopWindowClosed()
	}
}

func stopDarwinWindowProc(proc *darwinWindowProc) {
	if proc == nil {
		return
	}
	clearDarwinWindowIfCurrent(proc)
	go proc.sendQuitAndClose()
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-proc.done:
	case <-timer.C:
		if proc.cmd != nil && proc.cmd.Process != nil {
			_ = proc.cmd.Process.Kill()
		}
		// Wait briefly for Wait() and any blocked writer to unwind once the child exits.
		select {
		case <-proc.done:
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// closeDesktopWindow terminates the helper cleanly during bridge shutdown or restart.
func closeDesktopWindow() {
	darwinWindowMu.Lock()
	proc := darwinWindow
	darwinWindow = nil
	darwinWindowMu.Unlock()
	stopDarwinWindowProc(proc)
}

// hookDesktopReopen: opening Bothouse.app again, or clicking its Dock icon, shows the window.
func hookDesktopReopen() { C.bhHookReopen() }

//export bhDesktopReopen
func bhDesktopReopen() { go showDesktopWindow("") }
