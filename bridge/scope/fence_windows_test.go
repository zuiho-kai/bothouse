//go:build windows

package scope

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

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

// TestWindowsInsideResolvesJunctions verifies that NTFS directory junctions (which unprivileged
// users can create via mklink /J without symlink privilege) are resolved before boundary checks.
func TestWindowsInsideResolvesJunctions(t *testing.T) {
	root := t.TempDir()
	in, out := filepath.Join(root, "in"), filepath.Join(root, "out")
	for _, d := range []string{in, out} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	junc := filepath.Join(in, "junc")
	if outCmd, err := exec.Command("cmd", "/c", "mklink", "/J", junc, out).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, outCmd)
	}
	dangling := filepath.Join(in, "dangling")
	if outCmd, err := exec.Command("cmd", "/c", "mklink", "/J", dangling, filepath.Join(root, "gone")).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J dangling failed: %v (%s)", err, outCmd)
	}

	if got, err := Inside(filepath.Join(in, "ok.txt"), []string{in}); err != nil || !got {
		t.Errorf("Inside(ok.txt) = %v, %v; want true, nil", got, err)
	}
	if got, err := Inside(junc, []string{in}); err != nil || got {
		t.Errorf("Inside(junction) = %v, %v; want false, nil", got, err)
	}
	if got, err := Inside(filepath.Join(junc, "new", "escape.txt"), []string{in}); err != nil || got {
		t.Errorf("Inside(junction/new/escape.txt) = %v, %v; want false, nil", got, err)
	}
	if got, err := Inside(filepath.Join(dangling, "escape.txt"), []string{in}); err == nil || got {
		t.Errorf("Inside(dangling junction) = %v, %v; want false, error", got, err)
	}
}
