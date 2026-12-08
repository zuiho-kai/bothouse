package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// #2482: every team member gets the reply-exit ask check from one list at start, whatever its CLI; a role that has
// it already, or switched it off, is left alone.
func TestEnsureTeamAgentHooks(t *testing.T) {
	useRepoHooks(t)
	data := t.TempDir()
	for _, cli := range []string{"claudecode", "codex", "antigravity", "grok"} {
		t.Run(cli, func(t *testing.T) {
			wd := t.TempDir()
			if _, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: cli, Only: []string{"bash-guard"}}); err != nil {
				t.Fatal(err)
			}
			added, err := EnsureTeamAgentHooks(data, cli, wd)
			if err != nil || !slices.Equal(added, []string{"choice-ask-guard"}) {
				t.Fatalf("added %v, err %v", added, err)
			}
			on, _ := AgentHooksEnabled(cli, wd)
			if !slices.Contains(on, "choice-ask-guard") || !slices.Contains(on, "bash-guard") {
				t.Fatalf("enabled %v", on)
			}
			if added, _ = EnsureTeamAgentHooks(data, cli, wd); added != nil {
				t.Fatalf("second start added %v", added)
			}
		})
	}
	wd := t.TempDir()
	os.MkdirAll(filepath.Join(wd, ".bothouse"), 0o755)
	os.WriteFile(AgentHookSwitchFile(wd), []byte(`{"off":["choice-ask-guard"]}`), 0o600)
	if added, err := EnsureTeamAgentHooks(data, "claudecode", wd); err != nil || added != nil {
		t.Fatalf("switched off by the user, still added %v (%v)", added, err)
	}
}
