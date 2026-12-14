package codex

import (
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
	agent := a.(*Agent)
	got := scopeFencePrompt(agent.sessionScope, agent.appendPrompt)
	for _, want := range []string{"你是测试角色小码。", folder, role} {
		if !strings.Contains(got, want) {
			t.Fatalf("append prompt missing %q:\n%s", want, got)
		}
	}
	// The persona is read at each session start: an edit after the agent was built is seen.
	if err := os.WriteFile(filepath.Join(role, "AGENTS.md"), []byte("你是测试角色小码。\n- 新加的一行"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := scopeFencePrompt(agent.sessionScope, agent.appendPrompt); !strings.Contains(got, "新加的一行") {
		t.Fatalf("persona edit not seen at the next session start:\n%s", got)
	}
	if snap := a.(*Agent).WorkspaceAgentOptions(); snap["append_system_prompt"] != nil {
		t.Fatalf("a channel-folder agent must not hand its persona-filled prompt on: %#v", snap["append_system_prompt"])
	}
}

// A Codex role with bothouse hooks gets its own CODEX_HOME whose hooks.json carries them (and the
// usual user hooks), with the login linked, so the hooks run in a channel folder.
func TestChannelFolderCarriesRoleHooks(t *testing.T) {
	role := t.TempDir()
	folder := t.TempDir()
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(role, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	roleHook := "python3 /x/.bothouse/hooks/run.py --conest-hook --codex --role r bash-guard"
	hooks := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"` + roleHook + `"}]}]}}`
	if err := os.WriteFile(filepath.Join(role, ".codex", "hooks.json"), []byte(hooks), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "hooks.json"), []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"user-hook"}]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "auth.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "config.toml"), []byte("model = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(map[string]any{"work_dir": folder, "channel_role_dir": role, "codex_home": base, "cmd": "/bin/echo"})
	if err != nil {
		t.Fatal(err)
	}
	ag := a.(*Agent)
	if ag.channelHooksErr != nil {
		t.Fatal(ag.channelHooksErr)
	}
	home := filepath.Join(role, ".cc-connect", "channel-codex-home")
	if ag.codexHome != home {
		t.Fatalf("codex home = %q, want %q", ag.codexHome, home)
	}
	want, err := bothouseCodexHookCommandsIn(filepath.Join(home, "hooks.json"))
	if err != nil || len(want) != 1 || want[0] != roleHook {
		t.Fatalf("role hooks in the channel codex home = %q, %v", want, err)
	}
	b, _ := os.ReadFile(filepath.Join(home, "hooks.json"))
	if !strings.Contains(string(b), "user-hook") {
		t.Fatalf("user hooks dropped: %s", b)
	}
	if target, err := os.Readlink(filepath.Join(home, "auth.json")); err != nil || target != filepath.Join(base, "auth.json") {
		t.Fatalf("login not linked: %q %v", target, err)
	}
	if fi, err := os.Lstat(filepath.Join(home, "config.toml")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("config.toml must be a copy: %v", err)
	}
	// The engine sets the project's account after creating the agent: the role keeps its own
	// home, now linked to that account's login.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "auth.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ag.SetAccountHome(other)
	if ag.codexHome != home || ag.channelHooksErr != nil {
		t.Fatalf("after SetAccountHome: home=%q err=%v, want %q", ag.codexHome, ag.channelHooksErr, home)
	}
	if target, _ := os.Readlink(filepath.Join(home, "auth.json")); target != filepath.Join(other, "auth.json") {
		t.Fatalf("login link = %q, want the new account's", target)
	}
}
