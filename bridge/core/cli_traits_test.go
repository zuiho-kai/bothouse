package core

import (
	"reflect"
	"slices"
	"testing"
)

// #2838: the three name lists moved into cliTraitTable. For every row, and for a name the
// table does not have, the three functions answer what the lists they replaced answered.
func TestCLITraitsKeepTheOldLists(t *testing.T) {
	oldResumes := []string{"claudecode", "codex"}                           // turn_resume.go: case "claudecode", "codex"
	oldCodeMaps := []string{"claudecode", "codex", "gemini", "grok", "dsh"} // agent_hooks.go codeMapCLI
	oldMarkers := func(agentType, dataDir string) []string {                // turn_orphans.go orphanMarkers
		switch agentType {
		case "claudecode":
			if dataDir == "" {
				return nil
			}
			return []string{"/data/agent-prompts"}
		case "codex":
			return []string{"exec", "--skip-git-repo-check"}
		}
		return nil
	}
	names := []string{"not-a-cli", ""}
	for name := range cliTraitTable {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if got, want := agentResumesSessions(name), slices.Contains(oldResumes, name); got != want {
			t.Errorf("agentResumesSessions(%q) = %v, before %v", name, got, want)
		}
		if got, want := codeMapCLI(name), slices.Contains(oldCodeMaps, name); got != want {
			t.Errorf("codeMapCLI(%q) = %v, before %v", name, got, want)
		}
		for _, dir := range []string{"", "/data", "/data/"} {
			if got, want := orphanMarkers(name, dir), oldMarkers(name, dir); !reflect.DeepEqual(got, want) {
				t.Errorf("orphanMarkers(%q, %q) = %v, before %v", name, dir, got, want)
			}
		}
		t.Logf("%-12s 重启续原会话=%-5v 遗留进程特征=%v 代码地图=%v", name, agentResumesSessions(name), orphanMarkers(name, "/data"), codeMapCLI(name))
	}
	// Every registered agent type has a row (cli_parity_test.go checks the directories too).
	for _, name := range ListRegisteredAgents() {
		if _, ok := cliTraitTable[name]; !ok {
			t.Errorf("agent type %q has no row in cliTraitTable", name)
		}
	}
}
