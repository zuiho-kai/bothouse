//go:build !windows

package codexhome

// profileDir: off Windows Codex uses $HOME, which os.UserHomeDir reads too.
func profileDir() string { return "" }
