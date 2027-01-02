package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRegularFilePathOfFD(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("fd path resolution is unix-only")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "main.log")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	got := RegularFilePathOfFD(f)
	wantReal, _ := filepath.EvalSymlinks(p)
	gotReal, _ := filepath.EvalSymlinks(got)
	if got == "" || gotReal != wantReal {
		t.Fatalf("RegularFilePathOfFD = %q (real %q), want %q", got, gotReal, wantReal)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if pipePath := RegularFilePathOfFD(w); pipePath != "" {
		t.Fatalf("RegularFilePathOfFD(pipe) = %q, want empty", pipePath)
	}
}

func TestRotatingWriterBindFDAndOversizeOnStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dup2 fd binding is unix-only")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "main.log")
	// Pre-populate oversized file to verify startup rotation.
	if err := os.WriteFile(logPath, []byte(strings.Repeat("X", 600)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	target, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()

	w, err := NewRotatingWriter(logPath, 200, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.BindFD(int(target.Fd()))
	w.RotateIfOversize()

	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected initial oversize rotation to create .1: %v", err)
	}

	// Direct writes to the bound target FD must land in the new active log file, not the rotated .1.
	if _, err := target.WriteString("direct-after-rotate\n"); err != nil {
		t.Fatal(err)
	}
	active, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(active), "direct-after-rotate") {
		t.Fatalf("bound FD write did not follow rotated active file; active=%q", string(active))
	}
}

func TestWatchFileRotationRotatesErrLogAndCapsBackups(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dup2 fd binding is unix-only")
	}
	dir := t.TempDir()
	errPath := filepath.Join(dir, "main.err.log")
	target, err := os.OpenFile(errPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := WatchFileRotation(ctx, errPath, int(target.Fd()), 120, 2, 15*time.Millisecond)
	defer stop()

	// Write enough chunks via the FD to force multiple rotations.
	for i := 0; i < 4; i++ {
		if _, err := target.WriteString(strings.Repeat("E", 160) + "\n"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(35 * time.Millisecond)
	}

	if _, err := os.Stat(errPath + ".1"); err != nil {
		t.Fatalf("expected .1 backup: %v", err)
	}
	if _, err := os.Stat(errPath + ".2"); err != nil {
		t.Fatalf("expected .2 backup: %v", err)
	}
	if _, err := os.Stat(errPath + ".3"); !os.IsNotExist(err) {
		t.Fatalf("expected .3 backup to be pruned with maxBackups=2, err=%v", err)
	}

	// Final write after rotations must appear in the active file.
	if _, err := target.WriteString("final-marker\n"); err != nil {
		t.Fatal(err)
	}
	active, err := os.ReadFile(errPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(active), "final-marker") {
		t.Fatalf("final write did not land in rotated active file; active=%q", string(active))
	}
}
