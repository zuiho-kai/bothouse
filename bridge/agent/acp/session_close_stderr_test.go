package acp

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func writeMockACPStderrServer(t *testing.T, dir, afterNewScript string) string {
	t.Helper()
	script := filepath.Join(dir, "mock-acp.sh")
	body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"sess-test-1"}}\n' "$id"
      ` + afterNewScript + `
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestACPIntentionalCloseWithStderrDoesNotEmitErrorOrLogError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell child process test")
	}
	dir := t.TempDir()
	script := writeMockACPStderrServer(t, dir, `
      echo "2027-01-02T00:00:00Z INFO chisel_server::acp: benign startup stderr noise" >&2
      exec sleep 30
`)

	var errLog bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&errLog, &slog.HandlerOptions{Level: slog.LevelError})))
	defer slog.SetDefault(prev)

	s, err := newACPSession(context.Background(), acpSessionConfig{
		command: script,
		workDir: dir,
	})
	if err != nil {
		t.Fatalf("newACPSession: %v", err)
	}
	// Allow child to emit stderr line before closing.
	time.Sleep(80 * time.Millisecond)

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	for ev := range s.Events() {
		if ev.Type == core.EventError {
			t.Fatalf("intentional Close emitted EventError: %v", ev.Error)
		}
	}
	if strings.Contains(errLog.String(), "acp: process exited") {
		t.Fatalf("intentional Close logged ERROR: %s", errLog.String())
	}
}

func TestACPUnexpectedCrashEmitsBoundedStderrError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell child process test")
	}
	dir := t.TempDir()
	// Emit > 100 KiB of stderr noise followed by a distinct crash marker, then exit 1.
	script := writeMockACPStderrServer(t, dir, `
      i=0
      pad="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
      while [ "$i" -lt 1800 ]; do
        echo "noise-$i-$pad" >&2
        i=$((i + 1))
      done
      echo "fatal: crash-tail-marker" >&2
      exit 1
`)

	s, err := newACPSession(context.Background(), acpSessionConfig{
		command: script,
		workDir: dir,
	})
	if err != nil {
		t.Fatalf("newACPSession: %v", err)
	}
	defer func() { _ = s.Close() }()

	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatal("events channel closed without EventError on unexpected crash")
			}
			if ev.Type == core.EventError && ev.Error != nil {
				msg := ev.Error.Error()
				if !strings.Contains(msg, "fatal: crash-tail-marker") {
					t.Fatalf("crash error missing tail marker; len=%d tail=%q", len(msg), msg[max(0, len(msg)-120):])
				}
				if len(msg) > acpStderrMaxBytes+256 {
					t.Fatalf("crash error not bounded: len=%d > %d", len(msg), acpStderrMaxBytes+256)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for EventError on unexpected crash")
		}
	}
}
