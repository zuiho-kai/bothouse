package gemini

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// PATH lacks gemini; a fake one sits in <HOME>/.local/bin. New finds it there (core.ResolveCLI, like
// claudecode and codex) and keeps its absolute path instead of failing with ErrCLINotFound.
func TestNew_FindsGeminiOutsidePATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix install dirs")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(bin, "gemini")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin") // no gemini

	ag, err := New(map[string]any{"work_dir": t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if a := ag.(*Agent); a.cmd != fake {
		t.Fatalf("cmd = %q, want %q", a.cmd, fake)
	}
}
