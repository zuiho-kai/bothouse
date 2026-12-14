package core

import (
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
)

// The channel host (the DSH collab plugin inside DSH desktop or dsh web, and the standalone channel page that
// JiuwenSwarm's app also runs) is started by the bridge but has no session of its own. It gets the team half of
// the same TeamRuntimeScope every role process gets (CC_TEAM_RUNTIME): the team status dir its desk and busy/idle
// views read, and the memory index whose wiki its galaxy view shows. Explicit plugin config and the older env
// switches (BOARD_DIR, CONEST_WIKI_DIR) still win there (dsh/collab/team-runtime.mjs).
var hubTeamRuntime atomic.Pointer[TeamRuntimeScope]

// SetHubTeamRuntime records the scope handed to channel hosts started from now on. A scope with neither a team
// dir nor a memory index clears it, so the host keeps its own defaults.
func SetHubTeamRuntime(project, teamDir, memoryIndex string) {
	if teamDir == "" && memoryIndex == "" {
		hubTeamRuntime.Store(nil)
		return
	}
	hubTeamRuntime.Store(&TeamRuntimeScope{Version: 1, Project: project, TeamDir: teamDir, MemoryIndex: memoryIndex})
}

// hubTeamRuntimeEnv is appended after the inherited environment, so it replaces a CC_TEAM_RUNTIME the bridge
// itself inherited from a role session.
func hubTeamRuntimeEnv() []string {
	if value := hubTeamRuntimeValue(); value != "" {
		return []string{"CC_TEAM_RUNTIME=" + value}
	}
	return nil
}

func hubTeamRuntimeValue() string {
	scope := hubTeamRuntime.Load()
	if scope == nil {
		return ""
	}
	encoded, _ := json.Marshal(scope)
	return string(encoded)
}

// channelPageRuntime records the scope the running channel page was started with. The page is detached and
// keeps the environment it started with: the setup wizard starts it before any role exists (no scope), then
// starts the roles in the same process, so without this the page went on with the plugin defaults until it died.
const channelPageRuntime = "standalone.runtime"

func recordChannelPageRuntime() error {
	return os.WriteFile(channelPagePath(channelPageRuntime), []byte(hubTeamRuntimeValue()+"\n"), 0o600)
}

// channelPageRuntimeChanged: the scope now differs from the one the page started with. A page with no record
// (started by an older bridge) counts as started without a scope.
func channelPageRuntimeChanged() bool {
	b, _ := os.ReadFile(channelPagePath(channelPageRuntime))
	return strings.TrimSpace(string(b)) != hubTeamRuntimeValue()
}
