package core

import (
	"os"
	"path/filepath"
	"testing"
)

// #2397: OpenCode's login is in $XDG_DATA_HOME/opencode/auth.json when the variable is set (xdg-basedir).
func TestOpencodeLoginReadsXDGDataHome(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	var login func(string) string
	for _, s := range cliSpecs {
		if s.agentType == "opencode" {
			login = s.login
		}
	}
	t.Setenv("XDG_DATA_HOME", data)
	if got := login(home); got != "not_logged_in" {
		t.Fatalf("empty: %s", got)
	}
	os.MkdirAll(filepath.Join(data, "opencode"), 0o700)
	os.WriteFile(filepath.Join(data, "opencode", "auth.json"), []byte("{}"), 0o600)
	if got := login(home); got != "logged_in" {
		t.Fatalf("XDG_DATA_HOME: %s", got)
	}
	t.Setenv("XDG_DATA_HOME", "")
	if got := login(home); got != "not_logged_in" {
		t.Fatalf("home only: %s", got)
	}
}
