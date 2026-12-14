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

// #3041: the setup wizard starts the channel page before any role exists, then starts the roles in the same
// process. The page keeps the environment it started with, so a page started without the team scope is stale
// once the bridge has one, and a page started on the current scope is not.
func TestChannelPageStaleWhenRuntimeScopeChanges(t *testing.T) {
	channelPageTestHome(t)
	t.Cleanup(func() { hubTeamRuntime.Store(nil) })
	page := ChannelPage{PID: 1, Port: 9830}

	hubTeamRuntime.Store(nil)
	if err := recordChannelPageRuntime(); err != nil {
		t.Fatal(err)
	}
	if channelPageStale(page) {
		t.Fatal("no scope then and now: the page is current")
	}
	SetHubTeamRuntime("lead", "/srv/team", "/srv/wiki/MEMORY.md")
	if !channelPageStale(page) {
		t.Fatal("a page started before the scope existed must be restarted to get it")
	}
	if err := recordChannelPageRuntime(); err != nil {
		t.Fatal(err)
	}
	if channelPageStale(page) {
		t.Fatal("a page started on the current scope is current")
	}
}
