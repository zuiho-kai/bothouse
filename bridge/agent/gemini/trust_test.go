package gemini

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// fakeGemini prints help on --help; any other run records its arguments and fails with stderr.
func fakeGemini(t *testing.T, help, stderr string) (cmd, argsFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script stand-in")
	}
	dir := t.TempDir()
	cmd, argsFile = filepath.Join(dir, "gemini"), filepath.Join(dir, "args")
	script := "#!/bin/sh\nif [ \"$1\" = --help ]; then echo '" + help + "'; exit 0; fi\n" +
		"echo \"$@\" > '" + argsFile + "'\ncat >&2 <<'EOF'\n" + stderr + "\nEOF\nexit 1\n"
	if err := os.WriteFile(cmd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cmd, argsFile
}

func TestSendSkipsTrustAndReportsTheError(t *testing.T) {
	const stderr = "YOLO mode is enabled. All tool calls will be automatically approved.\n" +
		"Approval mode overridden to \"default\" because the current folder is not trusted.\nreal error"
	for _, tc := range []struct {
		name, help string
		want       bool
	}{
		{"current CLI", "  --skip-trust   Trust the current workspace", true},
		{"older CLI", "  --yolo", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, argsFile := fakeGemini(t, tc.help, stderr)
			gs, err := newGeminiSession(context.Background(), cmd, nil, t.TempDir(), "", "yolo", "", nil, 30*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer gs.Close()
			if err := gs.Send("hi", "", nil, nil); err != nil {
				t.Fatal(err)
			}
			select {
			case ev := <-gs.Events():
				if ev.Type != core.EventError || ev.Error.Error() != "real error" {
					t.Errorf("event = %v %v, want the real error only", ev.Type, ev.Error)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("no event")
			}
			args, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(args), "--skip-trust"); got != tc.want {
				t.Errorf("args %q: --skip-trust = %v, want %v", args, got, tc.want)
			}
		})
	}
}

func TestStderrErrorKeepsNoticesWhenNothingElse(t *testing.T) {
	if got := stderrError("YOLO mode is enabled.\n"); got != "YOLO mode is enabled." {
		t.Fatalf("got %q", got)
	}
}
