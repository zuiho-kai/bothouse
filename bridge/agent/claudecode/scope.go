package claudecode

import (
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

// Claude Code's entry for a session's folder rules and bridge tools (package scope). StartSession
// calls both functions; everything Claude Code gets from a Scope is decided here.

// scopeLocked is the Scope of the sessions this agent starts. The caller holds a.mu.
func (a *Agent) scopeLocked() scope.Scope {
	return scope.Scope{WorkDir: a.workDir, AddDirs: a.channelAddDirs, RoleDir: a.channelRoleDir, Mode: a.mode}
}

// scopeFenceArgs turns a Scope into Claude Code's folder flags and env: today the channel-folder
// flags (channelFolderArgs) and nothing else.
func scopeFenceArgs(sc scope.Scope) (args, env []string) {
	return channelFolderArgs(sc.RoleDir, sc.AddDirs)
}

// scopeToolArgs mounts the session's bridge tools (--mcp-config). env is the session's env, so
// the bridge server learns its caller (CC_PROJECT, CC_SESSION_KEY). Nil when the session mounts nothing (scope.MCPServers).
func scopeToolArgs(sc scope.Scope, env []string) []string {
	return scope.ClaudeArgs(scope.MCPServers(sc), env)
}

// scopeArgs runs both for StartSession: the extra CLI args and the env to merge.
func scopeArgs(sc scope.Scope, env []string) (args, mergedEnv []string) {
	args, fenceEnv := scopeFenceArgs(sc)
	mergedEnv = core.MergeEnv(env, fenceEnv)
	return append(args, scopeToolArgs(sc, mergedEnv)...), mergedEnv
}
