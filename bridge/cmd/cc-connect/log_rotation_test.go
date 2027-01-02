package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupDaemonLogRotationHandlesMainAndErrEnvFiles(t *testing.T) {
	dir := t.TempDir()
	mainLog := filepath.Join(dir, "main.log")
	errLog := filepath.Join(dir, "main.err.log")
	if err := os.WriteFile(mainLog, []byte(strings.Repeat("M", 2048)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(errLog, []byte(strings.Repeat("E", 2048)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CC_LOG_FILE", mainLog)
	t.Setenv("CC_ERR_LOG_FILE", errLog)
	t.Setenv("CC_LOG_MAX_SIZE", "1K")
	t.Setenv("CC_LOG_MAX_BACKUPS", "2")

	w, closer := setupDaemonLogRotation(nil)
	if w == nil || closer == nil {
		t.Fatalf("expected non-nil writer and closer, got writer=%v closer=%v", w, closer)
	}
	defer func() { _ = closer.Close() }()

	if _, err := os.Stat(mainLog + ".1"); err != nil {
		t.Fatalf("expected oversized main.log to rotate on startup: %v", err)
	}
	if _, err := os.Stat(errLog + ".1"); err != nil {
		t.Fatalf("expected oversized main.err.log to rotate on startup: %v", err)
	}
}
