package codex

import (
	"encoding/json"

	"github.com/chenhg5/cc-connect/scope"
)

// Codex's entry for a session's folder rules and bridge tools (package scope). New calls
// scopeFencePrompt; StartSession calls scopeFenceArgs and scopeToolArgs. Everything Codex gets from a Scope is
// decided here.

// scopeFencePrompt turns a Scope into Codex's folder rules: today only the channel-folder
// preamble (channelFolderInstructions) added to appendPrompt, as before.
func scopeFencePrompt(sc scope.Scope, appendPrompt string) string {
	if !sc.InChannel() {
		return appendPrompt
	}
	return channelFolderInstructions(sc.RoleDir, sc.WorkDir, sc.AddDirs, appendPrompt)
}

// scopeFenceArgs is the folder fence (#3204) as `-c` overrides for `codex exec` and
// `codex app-server`, placed after the subcommand (session.go fenceArgs). Codex's own sandbox already keeps a workspace-write session inside its
// cwd and the temp directories; a fenced session also gets the channel's extra folders, the
// role's own directory and the task board as writable roots. Nil when the fence is off (no
// channel folder, or yolo: no sandbox at all). env is the session's env.
func scopeFenceArgs(sc scope.Scope, env []string) []string {
	if !sc.Fenced() {
		return nil
	}
	var roots []string
	selfDirs, _ := scope.SelfUse(env)
	for _, d := range append(sc.WriteDirs(), selfDirs...) {
		if d != sc.WorkDir {
			roots = append(roots, d)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	list, err := json.Marshal(roots) // a JSON list of strings is a valid TOML array
	if err != nil {
		return nil
	}
	return []string{"-c", "sandbox_workspace_write.writable_roots=" + string(list)}
}

// scopeToolArgs mounts the session's bridge tools as global `-c mcp_servers.*` overrides, valid
// for both `codex exec` and `codex app-server`. Nil when the session mounts nothing
// (scope.MCPServers). Codex has computer use built in (#3205), so the bridge's computer tool
// does not count for it (scope.MCPServersFor) and is not listed to it (core.TapTool.NativeIn).
func scopeToolArgs(sc scope.Scope) []string {
	return scope.CodexArgs(scope.MCPServersFor(sc, "codex"))
}
