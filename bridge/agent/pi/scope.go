package pi

import (
	"path/filepath"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

// pi's entry for the folder fence (#3204, package scope). StartSession calls scopeFence; everything pi gets from a
// Scope is decided here. pi runs in the channel folder, so the role's hook extension (kept in the role dir) is not
// found from the cwd: a fenced session loads it by path, and the fence env tells fence-guard which folders hold.

// scopeFence returns the extra args and env of a fenced session: the role's hook extension and scope.FenceEnv.
// Nil when the fence is off (no channel folder, or full access). env is the session's env.
func scopeFence(sc scope.Scope, env []string) (args, fenceEnv []string) {
	if !sc.Fenced() {
		return nil, nil
	}
	ext := core.PiHookExtensionArgs(sc.RoleDir)
	if len(ext) == 2 {
		own := core.PiHookExtensionArgs(sc.WorkDir) // the session loads the folder's own one itself
		if len(own) != 2 || !samePath(own[1], ext[1]) {
			args = ext
		}
	}
	return args, scope.FenceEnv(sc, env)
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return ra == rb
}
