package codexhome

import (
	"path/filepath"
	"testing"
)

func TestDirPrefersCodexHome(t *testing.T) {
	t.Setenv("CODEX_HOME", " /x/codex ")
	if got := Dir(); got != "/x/codex" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("CODEX_HOME", "")
	if got := Dir(); got != filepath.Join(Profile(), ".codex") {
		t.Fatalf("got %q", got)
	}
}
