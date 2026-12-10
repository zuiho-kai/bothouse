package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #2751: a Codex member in a channel folder gets its AGENTS.md persona in the prompt preamble.
func TestChannelFolderInstructionsCarryPersona(t *testing.T) {
	role := t.TempDir()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(role, "AGENTS.md"), []byte("你是测试角色小码。"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := New(map[string]any{"work_dir": folder, "channel_role_dir": role, "channel_add_dirs": []any{role}})
	if err != nil {
		t.Fatal(err)
	}
	got := a.(*Agent).appendPrompt
	for _, want := range []string{"你是测试角色小码。", folder, role} {
		if !strings.Contains(got, want) {
			t.Fatalf("append prompt missing %q:\n%s", want, got)
		}
	}
	if snap := a.(*Agent).WorkspaceAgentOptions(); snap["append_system_prompt"] != nil {
		t.Fatalf("a channel-folder agent must not hand its persona-filled prompt on: %#v", snap["append_system_prompt"])
	}
}

// A Codex role with bothouse hooks refuses a channel folder instead of running without them.
func TestChannelFolderRefusesRoleWithHooks(t *testing.T) {
	role := t.TempDir()
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(role, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	hooks := `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"python3 /x/.bothouse/hooks/run.py --conest-hook --codex --role r bash-guard"}]}]}}`
	if err := os.WriteFile(filepath.Join(role, ".codex", "hooks.json"), []byte(hooks), 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := bothouseCodexHookCommands(role)
	if err != nil || len(want) == 0 {
		t.Fatalf("fixture is not recognised as bothouse hooks (%v, %d)", err, len(want))
	}
	a, err := New(map[string]any{"work_dir": folder, "channel_role_dir": role, "cmd": "/bin/echo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.(*Agent).StartSession(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "channel folder") {
		t.Fatalf("StartSession err = %v, want a channel-folder refusal", err)
	}
}
