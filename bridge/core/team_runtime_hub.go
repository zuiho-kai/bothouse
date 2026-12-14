package core

import (
	"encoding/json"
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
	scope := hubTeamRuntime.Load()
	if scope == nil {
		return nil
	}
	encoded, _ := json.Marshal(scope)
	return []string{"CC_TEAM_RUNTIME=" + string(encoded)}
}
