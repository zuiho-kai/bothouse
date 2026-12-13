package scope

// osShellFence reports whether this OS has a sandbox that holds the shell commands of cli inside
// the folders its adapter passes. Windows: not supported yet, so Level falls back to FenceHalf
// (the CLI's write tools are checked) or FenceRemind. The Windows work (#3204) returns true here
// for a CLI once its shell commands are really held on Windows: through the CLI's own Windows
// sandbox, fed by the same adapter flags, or through a sandbox this package starts for it.
func osShellFence(string) bool {
	return false
}
