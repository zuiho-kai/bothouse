package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// #2401: off macOS agy's login lives in a keychain bothouse cannot read (Windows Credential Manager), so agy is
// asked: `agy usage --json` exits 0 signed in, says "Please sign in" when not, anything else stays unknown.
func TestAgyAsk2401(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stand-in for agy")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name, script, want string
	}{
		{"signed in", `echo '{"status":"SUCCESS"}'; exit 0`, "logged_in"},
		{"not signed in", `echo 'Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.' >&2; exit 1`, "not_logged_in"},
		{"offline", `echo 'Error: retrieving quota summary: connection refused' >&2; exit 1`, "unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(dir, "agy-"+c.want)
			body := "#!/bin/sh\n[ \"$1 $2\" = \"usage --json\" ] || exit 9\n" + c.script + "\n"
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			if got := agyAsk(context.Background(), p); got != c.want {
				t.Fatalf("agyAsk = %q, want %q", got, c.want)
			}
		})
	}
	if got := agyAsk(context.Background(), ""); got != "unknown" {
		t.Fatalf("no path: %q", got)
	}
}
