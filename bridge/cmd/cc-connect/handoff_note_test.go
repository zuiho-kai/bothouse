package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestHandoffNoteCommandStoresForAgentSession(t *testing.T) {
	dir := t.TempDir()
	writeSessionFileAt(t, filepath.Join(dir, "sessions", "mybot.json"), newTestSessionFileData("discord:1:2", "uuid-1"))
	var out bytes.Buffer
	err := handoffCommand([]string{"note", "--data-dir", dir, "--project", "mybot", "--session-key", "discord:1:2",
		"--done", "修好了", "--gotchas", strings.Repeat("坑", 700)}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "gotchas") {
		t.Fatalf("cut field not reported: %q", out.String())
	}
	files, _ := filepath.Glob(filepath.Join(core.SealMemoryDir(dir), "note-*.json"))
	if len(files) != 1 {
		t.Fatalf("note files = %v", files)
	}
	b, _ := os.ReadFile(files[0])
	if !strings.Contains(string(b), "修好了") || !strings.Contains(string(b), `"for":"uuid-1"`) {
		t.Fatalf("note = %s", b)
	}
	if err := handoffCommand([]string{"note", "--data-dir", dir, "--project", "mybot", "--session-key", "discord:1:2"}, &out); err == nil {
		t.Fatal("empty note accepted")
	}
}
