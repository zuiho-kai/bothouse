package codex

import (
	"github.com/chenhg5/cc-connect/scope"
)

// Codex's entry for a session's folder rules and bridge tools (package scope). New calls
// scopeFencePrompt; StartSession calls scopeToolArgs. Everything Codex gets from a Scope is
// decided here.

// scopeFencePrompt turns a Scope into Codex's folder rules: today only the channel-folder
// preamble (channelFolderInstructions) added to appendPrompt, as before.
func scopeFencePrompt(sc scope.Scope, appendPrompt string) string {
	if !sc.InChannel() {
		return appendPrompt
	}
	return channelFolderInstructions(sc.RoleDir, sc.WorkDir, sc.AddDirs, appendPrompt)
}

// scopeToolArgs mounts the session's bridge tools as global `-c mcp_servers.*` overrides, valid
// for both `codex exec` and `codex app-server`. Nil when the session mounts nothing
// (scope.MCPServers).
func scopeToolArgs(sc scope.Scope) []string {
	return scope.CodexArgs(scope.MCPServers(sc))
}
