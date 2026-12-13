//go:build !darwin && !windows

package scope

// osShellFence reports whether this OS has a sandbox that holds the shell commands of cli inside
// the folders its adapter passes. Not verified on this OS, so Level falls back to FenceHalf or
// FenceRemind.
func osShellFence(string) bool {
	return false
}
