package scope

import "path/filepath"

// osShellFence reports whether this OS has a sandbox that holds the shell commands of cli inside
// the folders its adapter passes. macOS: Codex and Claude Code both ship a Seatbelt sandbox.
func osShellFence(cli string) bool {
	return cli == "codex" || cli == "claudecode"
}

// claudeToolCheck is only consulted on Windows; on macOS the sandbox holds the session.
func claudeToolCheck() bool { return true }

func evalSymlinks(path string) (string, error) { return filepath.EvalSymlinks(path) }
