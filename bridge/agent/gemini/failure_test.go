package gemini

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

const notFoundLine = `Attempt 1 failed with status 503. Retrying with backoff... _ApiError: ` +
	`{"error":{"code":"model_not_found","message":"no channel for model [\"google\",\"m\"]"}}`

// runTurn runs one turn against a shell script standing in for gemini and returns the first event that is
// not text, the session, and the script's directory.
func runTurn(t *testing.T, model, body string) (core.Event, *geminiSession, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script stand-in")
	}
	dir := t.TempDir()
	cmd := filepath.Join(dir, "gemini")
	script := "#!/bin/sh\nif [ \"$1\" = --help ]; then echo --skip-trust; exit 0; fi\ncd '" + dir + "'\n" +
		"echo 'YOLO mode is enabled. All tool calls will be automatically approved.' >&2\n" +
		"echo 'Approval mode overridden to default.' >&2\n" + body + "\n"
	if err := os.WriteFile(cmd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	gs, err := newGeminiSession(context.Background(), cmd, nil, t.TempDir(), model, "yolo", "", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gs.Close() })
	if err := gs.Send("hi", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(8 * time.Second)
	for {
		select {
		case ev := <-gs.Events():
			if ev.Type != core.EventText {
				return ev, gs, dir
			}
		case <-deadline:
			t.Fatal("the turn did not end")
		}
	}
}

func wantError(t *testing.T, ev core.Event, want string) {
	t.Helper()
	if ev.Type != core.EventError || ev.Error == nil || ev.Error.Error() != want {
		t.Fatalf("event = %v %v, want error %q", ev.Type, ev.Error, want)
	}
}

func TestExitWithErrorReportsIt(t *testing.T) {
	ev, _, _ := runTurn(t, "m", "cat >&2 <<'EOF'\nreal error {\n    at f (file:///x.js:1:2)\n  status: 400\n}\nEOF\nexit 55")
	wantError(t, ev, "real error")
}

func TestExitWithoutAnswer(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"exit 0":           {"exit 0", "gemini exited without answering"},
		"notices, exit 55": {"exit 55", "gemini exited without answering: exit status 55"},
		"init then exit 0": {`echo '{"type":"init","session_id":"s"}'; exit 0`, "gemini exited without answering"},
		"error on stdout":  {"echo plain failure; exit 1", "plain failure"},
	} {
		t.Run(name, func(t *testing.T) {
			ev, _, _ := runTurn(t, "m", tc.body)
			wantError(t, ev, tc.want)
		})
	}
}

func TestFatalRetryEndsTheProcess(t *testing.T) {
	ev, gs, dir := runTurn(t, `["google","m"]`, "echo $$ > pid\necho '{\"type\":\"init\",\"session_id\":\"s\"}'\n"+
		"while :; do cat >&2 <<'EOF'\n"+notFoundLine+"\n    at f (file:///x.js:1:2)\nEOF\nsleep 0.2; done")
	wantError(t, ev, strings.SplitN(notFoundLine, "backoff... ", 2)[1])
	gs.wg.Wait()
	b, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if p, _ := os.FindProcess(pid); p.Signal(syscall.Signal(0)) == nil {
		t.Errorf("gemini (pid %d) still runs", pid)
	}
}

// An answer already under way is not cut off, and the result is the turn's only end.
func TestRetryAfterOutputIsLeftAlone(t *testing.T) {
	ev, gs, _ := runTurn(t, `["google","m"]`, "echo '{\"type\":\"message\",\"role\":\"assistant\",\"content\":\"hi\",\"delta\":true}'\nsleep 0.5\n"+
		"cat >&2 <<'EOF'\n"+notFoundLine+"\nEOF\nsleep 0.5\necho '{\"type\":\"result\",\"status\":\"success\"}'\nexit 1")
	if ev.Type != core.EventResult || ev.Error != nil {
		t.Fatalf("event = %v %v, want the result", ev.Type, ev.Error)
	}
	gs.wg.Wait()
	select {
	case ev := <-gs.Events():
		t.Fatalf("event after the result: %v %v", ev.Type, ev.Error)
	default:
	}
}

func TestFatalRetry(t *testing.T) {
	const retry = "Attempt 2 failed with status 503. Retrying with backoff... "
	for _, tc := range []struct {
		line, model string
		want        bool
	}{
		{notFoundLine, `["google","m"]`, true},
		{notFoundLine, "another-model", false}, // a helper model
		{notFoundLine, "", false},
		{retry + "_ApiError: API key not valid", "", true},
		{"Attempt 1 failed with status 401. Retrying with backoff... _ApiError: x", "", true},
		{retry + "_ApiError: overloaded", "m", false},
		{"Attempt 1 failed with status 429. Retrying with backoff... quota", "m", false},
		{"tool output: model_not_found m, API key not valid", "m", false}, // not a retry line
	} {
		if got := fatalRetry(tc.line, tc.model) != ""; got != tc.want {
			t.Errorf("fatalRetry(%q, %q) = %v, want %v", tc.line, tc.model, got, tc.want)
		}
	}
}
