package dsh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #2751: in a channel folder DSH reads the role's persona from its own agents home, which also
// links the shared one's skills.
func TestChannelFolderPersonaAgentsHome(t *testing.T) {
	role := t.TempDir()
	shared := t.TempDir()
	if err := os.WriteFile(filepath.Join(role, "AGENTS.md"), []byte("你是鲸鱼测试。"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(shared, "skills", "s1"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := withChannelFolderPersona(map[string]any{"channel_role_dir": role, "env": map[string]any{"DSH_AGENTS_HOME": shared, "X": "1"}})
	env := opts["env"].(map[string]any)
	home, _ := env["DSH_AGENTS_HOME"].(string)
	if home != filepath.Join(role, ".cc-connect", "channel-agents-home") || env["X"] != "1" {
		t.Fatalf("env = %#v", env)
	}
	b, err := os.ReadFile(filepath.Join(home, "AGENTS.md"))
	if err != nil || !strings.Contains(string(b), "你是鲸鱼测试。") {
		t.Fatalf("persona in agents home = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(home, "skills", "s1")); err != nil {
		t.Fatalf("shared skills not linked: %v", err)
	}
	if got := withChannelFolderPersona(map[string]any{"x": 1}); got["env"] != nil {
		t.Fatalf("no channel folder must not touch env: %#v", got)
	}
}
