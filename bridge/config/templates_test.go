package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadTeamAndSessionSealTemplateOverrides(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	raw := `
[team]
exit_rules_file = "~/custom-exit-rules.json"

[session_seal]
prompt_file = "/etc/bothouse/seal-prompt.md"

[[projects]]
name = "demo"
[projects.agent]
type = "codex"
[projects.agent.options]
work_dir = "."
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "dummy"
`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Team.ExitRulesFile != "~/custom-exit-rules.json" {
		t.Fatalf("Team.ExitRulesFile = %q", cfg.Team.ExitRulesFile)
	}
	if cfg.SessionSeal.PromptFile != "/etc/bothouse/seal-prompt.md" {
		t.Fatalf("SessionSeal.PromptFile = %q", cfg.SessionSeal.PromptFile)
	}
}
