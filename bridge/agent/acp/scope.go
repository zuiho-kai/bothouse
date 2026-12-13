package acp

import (
	"github.com/chenhg5/cc-connect/scope"
)

// The ACP entry for a session's folder rules and bridge tools (package scope).
// startSessionWithEnv calls both functions; everything an ACP agent gets from a Scope is decided
// here.

// scopeFenceArgs turns a Scope into extra command-line args for the ACP agent. ACP agents get
// only the working folder as the session cwd, as before, so this adds nothing yet.
func scopeFenceArgs(scope.Scope) []string {
	return nil
}

// scopeMCPServers mounts the session's bridge tools as the "mcpServers" list of session/new and
// session/load. env is the session's env (CC_PROJECT, CC_SESSION_KEY), passed to the server
// explicitly as ACP requires. An empty list when the session mounts nothing (scope.MCPServers).
func scopeMCPServers(sc scope.Scope, env []string) []any {
	return scope.ACPServers(scope.MCPServersForCLI(sc, agentName), env)
}

// scopeFenceEnv is the folder fence (#3204) for an ACP agent whose own hook bridge runs the fence-guard hook (DSH,
// via SetFenceHook): scope.FenceEnv in the session env. Nil for other ACP agents, which only get the prompt rules,
// and when the fence is off. env is the session's env.
func scopeFenceEnv(sc scope.Scope, env []string, hook bool) []string {
	if !hook {
		return nil
	}
	return scope.FenceEnv(sc, env)
}
