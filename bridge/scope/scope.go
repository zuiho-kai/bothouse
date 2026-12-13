// Package scope is the one place where a session's folder rules and its bridge tools are turned
// into what each CLI understands.
//
// A. Folder rules. Scope carries what the engine already decides for a session: the working
// folder, the channel's extra folders, the role directory kept when the session runs in a
// channel folder (core/channel_folder.go), and the configured permission mode. Each CLI adapter
// has one file (agent/<cli>/scope.go) with a fence function that turns a Scope into that CLI's
// flags. The folder fence (#3204) is in fence.go: the levels, which level really holds for a CLI
// (Level), the folders a fenced session may write and the path check; fence_<os>.go says what
// the OS sandbox can hold.
//
// B. Bridge tools. MCPServers says which MCP servers a session mounts; ClaudeArgs, CodexArgs and
// ACPServers render that list for each CLI. The one server is the bridge itself, started as
// `<bridge binary> mcp-tap` over stdio (Serve). It finds its caller through CC_PROJECT and
// CC_SESSION_KEY, which the engine already sets for every session (core/role_env.go).
//
// This package imports core; core never imports it.
package scope

import (
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// Scope is a session's folder rules as the engine decided them.
type Scope struct {
	// WorkDir is the session's working folder (agent option work_dir).
	WorkDir string
	// AddDirs are the channel's extra folders (core.OptChannelAddDirs).
	AddDirs []string
	// RoleDir is the role's own directory when the session runs in a channel folder
	// (core.OptChannelRoleDir); empty otherwise.
	RoleDir string
	// Mode is the configured permission mode (agent option mode), as the CLI adapter reads it.
	Mode string
}

// FromOptions reads a Scope from agent options, the same options the engine sets on a
// per-channel-folder agent (core/engine_turn.go).
func FromOptions(opts map[string]any) Scope {
	roleDir, addDirs := core.ChannelFolderOptions(opts)
	workDir, _ := opts["work_dir"].(string)
	mode, _ := opts["mode"].(string)
	return Scope{
		WorkDir: strings.TrimSpace(workDir),
		AddDirs: addDirs,
		RoleDir: roleDir,
		Mode:    strings.TrimSpace(mode),
	}
}

// InChannel reports whether the session runs in a channel's folder (a per-channel-folder agent).
// Sessions outside a channel folder mount nothing new and keep their flags as before.
func (s Scope) InChannel() bool {
	return s.RoleDir != "" || len(s.AddDirs) > 0
}
