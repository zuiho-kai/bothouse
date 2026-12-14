package opencode

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

// OpenCode's entry for the folder fence (#3204, package scope). StartSession calls scopeFenceEnv; everything
// OpenCode gets from a Scope is decided here. OpenCode loads plugins from the .opencode directories above its cwd,
// and in a channel folder the role's own .opencode (with the bothouse hook plugin) is not one of them. A fenced
// session names it with OPENCODE_CONFIG_DIR (sst/opencode v1.19.4 config/paths.ts:39 adds it to the config
// directories, config/config.ts:438-475 loads plugins from every one), and scope.FenceEnv tells fence-guard
// which folders hold.

// scopeFenceEnv is the env of a fenced session. Nil when the fence is off (no channel folder, or full access), or
// when the role has no hook plugin to load. An OPENCODE_CONFIG_DIR the user already set is left alone, so the
// plugin is not loaded then and the fence stays at what the prompt says (scope.Level cannot see this case).
func scopeFenceEnv(sc scope.Scope, env []string) []string {
	if !sc.Fenced() {
		return nil
	}
	out := scope.FenceEnv(sc, env)
	plugin := core.OpenCodePluginPath(sc.RoleDir)
	if _, err := os.Stat(plugin); err != nil {
		return out
	}
	if !hasEnv(env, "OPENCODE_CONFIG_DIR") && !hasEnv(os.Environ(), "OPENCODE_CONFIG_DIR") {
		out = append(out, "OPENCODE_CONFIG_DIR="+filepath.Dir(filepath.Dir(plugin)))
	}
	return out
}

func hasEnv(env []string, key string) bool {
	for _, e := range env {
		if strings.HasPrefix(e, key+"=") && len(e) > len(key)+1 {
			return true
		}
	}
	return false
}
