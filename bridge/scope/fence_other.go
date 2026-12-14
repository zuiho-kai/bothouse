//go:build !darwin && !windows

package scope

import "path/filepath"

// osShellFence reports whether this OS has a sandbox that holds the shell commands of cli inside
// the folders its adapter passes. Not verified on this OS, so Level falls back to FenceHalf or
// FenceRemind.
func osShellFence(string) bool {
	return false
}

// claudeToolCheck is only consulted on Windows; elsewhere the CLI's setting is not the only thing
// holding a fenced session.
func claudeToolCheck() bool { return true }

func evalSymlinks(path string) (string, error) { return filepath.EvalSymlinks(path) }
