package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChannelHostGetsTeamRuntimeScope(t *testing.T) {
	t.Cleanup(func() { hubTeamRuntime.Store(nil) })
	SetHubTeamRuntime("lead", "/tmp/team", "/tmp/wiki/MEMORY.md")
	for name, env := range map[string][]string{"channel page": channelPageEnv(""), "dsh plugin": dshPluginEnv(t.TempDir())} {
		var raw string
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "CC_TEAM_RUNTIME="); ok {
				raw = v // the last one wins, as in exec.Cmd
			}
		}
		var scope TeamRuntimeScope
		if err := json.Unmarshal([]byte(raw), &scope); err != nil {
			t.Fatalf("%s: CC_TEAM_RUNTIME %q: %v", name, raw, err)
		}
		if scope.Version != 1 || scope.Project != "lead" || scope.TeamDir != "/tmp/team" || scope.MemoryIndex != "/tmp/wiki/MEMORY.md" || scope.SessionKey != "" {
			t.Fatalf("%s: scope = %+v", name, scope)
		}
	}
	SetHubTeamRuntime("lead", "", "")
	if env := hubTeamRuntimeEnv(); env != nil {
		t.Fatalf("empty scope still sent: %v", env)
	}
}
