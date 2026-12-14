//go:build windows

package scope

import "testing"

// Windows never reports a full fence until a real Windows sandbox is wired (#3204); the levels
// must stay at half/remind so the UI cannot claim that shell commands are held.
func TestWindowsNeverClaimsFull(t *testing.T) {
	sc := Scope{WorkDir: `C:\work`, RoleDir: `C:\role`, Mode: "default"}
	for _, cli := range []string{"claudecode", "codex", "dsh", "pi", "opencode"} {
		if got := Level(cli, sc); got == FenceFull {
			t.Errorf("%s on Windows = full, but osShellFence is false", cli)
		}
	}
	for _, cli := range []string{"dsh", "pi"} {
		if got := Level(cli, sc); got != FenceHalf {
			t.Errorf("%s on Windows = %v, want half", cli, got)
		}
	}
}
