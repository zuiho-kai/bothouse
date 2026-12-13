package claudecode

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

// Claude Code's entry for a session's folder rules and bridge tools (package scope). StartSession
// calls both functions; everything Claude Code gets from a Scope is decided here.

// scopeLocked is the Scope of the sessions this agent starts. The caller holds a.mu.
func (a *Agent) scopeLocked() scope.Scope {
	return scope.Scope{WorkDir: a.workDir, AddDirs: a.channelAddDirs, RoleDir: a.channelRoleDir, Mode: a.mode}
}

// scopeFenceArgs turns a Scope into Claude Code's folder flags and env: the channel-folder flags
// (channelFolderArgs) and, for a fenced session (#3204), the fence settings merged into the
// role's own settings. env is the session's env.
func scopeFenceArgs(sc scope.Scope, env []string) (args, fenceEnv []string) {
	args, fenceEnv = channelFolderArgs(sc.RoleDir, sc.AddDirs)
	if !sc.Fenced() {
		return args, fenceEnv
	}
	// Claude Code takes one --settings: the role's file (its hooks) and the fence go in together,
	// as inline JSON.
	at := -1
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--settings" {
			at = i + 1
		}
	}
	roleSettings := ""
	if at >= 0 {
		roleSettings = args[at]
	}
	merged := fenceSettings(sc, env, roleSettings)
	if at >= 0 {
		args[at] = merged
	} else {
		args = append(args, "--settings", merged)
	}
	return args, fenceEnv
}

// fenceSettings is the role's settings file (roleSettings, "" = none) with the folder fence set
// on top, as a JSON string for --settings. Field names follow Claude Code's settings reference
// (sandbox.*, permissions.blockWritesOutsideWorkingDirectories):
//   - the Bash sandbox is on and cannot be left (allowUnsandboxedCommands false, and
//     failIfUnavailable so a missing sandbox stops the command instead of running it open). It
//     lets commands write the cwd and the --add-dir folders (the channel's extra folders and the
//     role directory, channelFolderArgs); the temp directories and the task board are added;
//   - the file-writing tools are refused outside those folders, symbolic links resolved;
//   - the persona and hook configuration stay read-only for both;
//   - the network and the bridge's socket stay open, and commands ask for approval as the mode
//     says: the fence is about files only.
func fenceSettings(sc scope.Scope, env []string, roleSettings string) string {
	m := map[string]any{}
	if roleSettings != "" {
		if data, err := os.ReadFile(roleSettings); err != nil {
			slog.Warn("claudecode: folder fence: role settings not read", "path", roleSettings, "err", err)
		} else if err := json.Unmarshal(data, &m); err != nil {
			slog.Warn("claudecode: folder fence: role settings not valid JSON, only the fence is passed", "path", roleSettings, "err", err)
			m = map[string]any{}
		}
	}
	selfDirs, sockets := scope.SelfUse(env)
	allowWrite := append([]string{"/tmp", "/private/tmp"}, selfDirs...)
	protected := sc.ProtectedFiles()
	deny := make([]string, 0, len(protected))
	for _, f := range protected {
		deny = append(deny, "Edit(/"+filepath.ToSlash(f)+")") // "//path" is an absolute path in a permission rule
	}

	// The Bash sandbox only where the OS has it (macOS today); elsewhere the write tools are still
	// held and scope.Level reports "half".
	if scope.ShellFence("claudecode") {
		sandbox := subMap(m, "sandbox")
		sandbox["enabled"] = true
		sandbox["failIfUnavailable"] = true
		sandbox["allowUnsandboxedCommands"] = false
		sandbox["autoAllowBashIfSandboxed"] = false
		fs := subMap(sandbox, "filesystem")
		fs["allowWrite"] = appendStrings(fs["allowWrite"], allowWrite)
		fs["denyWrite"] = appendStrings(fs["denyWrite"], protected)
		network := subMap(sandbox, "network")
		network["allowedDomains"] = []string{"*"}
		network["allowUnixSockets"] = appendStrings(network["allowUnixSockets"], sockets)
	}
	permissions := subMap(m, "permissions")
	permissions["blockWritesOutsideWorkingDirectories"] = true
	permissions["deny"] = appendStrings(permissions["deny"], deny)

	out, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(out)
}

// subMap returns m[key] as an object, creating it (or replacing a value of another type).
func subMap(m map[string]any, key string) map[string]any {
	sub, ok := m[key].(map[string]any)
	if !ok {
		sub = map[string]any{}
		m[key] = sub
	}
	return sub
}

// appendStrings returns the JSON list have (nil or []any) with add appended.
func appendStrings(have any, add []string) []any {
	out, _ := have.([]any)
	out = append([]any(nil), out...)
	for _, s := range add {
		out = append(out, s)
	}
	return out
}

// scopeToolArgs mounts the session's bridge tools (--mcp-config). env is the session's env, so
// the bridge server learns its caller (CC_PROJECT, CC_SESSION_KEY). Nil when the session mounts nothing (scope.MCPServers).
func scopeToolArgs(sc scope.Scope, env []string) []string {
	return scope.ClaudeArgs(scope.MCPServersForCLI(sc, "claudecode"), env)
}

// scopeArgs runs both for StartSession: the extra CLI args and the env to merge.
func scopeArgs(sc scope.Scope, env []string) (args, mergedEnv []string) {
	args, fenceEnv := scopeFenceArgs(sc, env)
	mergedEnv = core.MergeEnv(env, fenceEnv)
	return append(args, scopeToolArgs(sc, mergedEnv)...), mergedEnv
}
