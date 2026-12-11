package scope

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInsideResolvesSymlinks(t *testing.T) {
	root := t.TempDir()
	in, out := filepath.Join(root, "in"), filepath.Join(root, "out")
	for _, d := range []string{in, out} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(out, filepath.Join(in, "link")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.Symlink(filepath.Join(root, "gone"), filepath.Join(in, "dangling")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path string
		want bool
	}{
		{in, true},
		{filepath.Join(in, "new", "deep", "file.txt"), true},
		{filepath.Join(in, "..", "out", "x"), false},
		{filepath.Join(in, "link", "x"), false},
		{filepath.Join(out, "x"), false},
		{in + "-sibling", false},
	}
	for _, c := range cases {
		got, err := Inside(c.path, []string{in})
		if err != nil || got != c.want {
			t.Errorf("Inside(%q) = %v, %v; want %v", c.path, got, err, c.want)
		}
	}
	if got, err := Inside(filepath.Join(in, "dangling"), []string{in}); err == nil || got {
		t.Errorf("a dangling link must be refused, got %v, %v", got, err)
	}
	if got, err := Inside("relative/x", []string{in}); err == nil || got {
		t.Errorf("a relative path must be refused, got %v, %v", got, err)
	}
}

func TestLevel(t *testing.T) {
	channel := Scope{WorkDir: "/w", RoleDir: "/r", Mode: "default"}
	if got := Level("claudecode", Scope{WorkDir: "/w", Mode: "default"}); got != FenceOff {
		t.Errorf("outside a channel folder: %v", got)
	}
	full := channel
	full.Mode = "bypassPermissions"
	if got := Level("claudecode", full); got != FenceOff {
		t.Errorf("full access: %v", got)
	}
	if got := Level("no-such-cli", channel); got != FenceRemind {
		t.Errorf("a CLI without a fence: %v", got)
	}
	old := cliFences
	defer func() { cliFences = old }()
	cliFences = map[string]cliFence{"hooked": {toolCheck: true}, "boxed": {toolCheck: true, sandbox: true}}
	if got := Level("hooked", channel); got != FenceHalf {
		t.Errorf("tool check only: %v", got)
	}
	// "boxed" is not a CLI any OS file knows, so its sandbox does not count.
	if got := Level("boxed", channel); got != FenceHalf {
		t.Errorf("sandbox without OS support: %v", got)
	}
}

func TestAllowsWrite(t *testing.T) {
	root := t.TempDir()
	sc := Scope{WorkDir: filepath.Join(root, "w"), AddDirs: []string{filepath.Join(root, "b")}, RoleDir: filepath.Join(root, "role"), Mode: "default"}
	for _, d := range sc.WriteDirs() {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]bool{
		filepath.Join(sc.WorkDir, "a.txt"):                    true,
		filepath.Join(sc.AddDirs[0], "a.txt"):                 true,
		filepath.Join(sc.RoleDir, "notes", "a.md"):            true,
		filepath.Join(sc.RoleDir, "CLAUDE.md"):                false,
		filepath.Join(sc.RoleDir, ".claude", "settings.json"): false,
		filepath.Join(root, "elsewhere.txt"):                  false,
	} {
		if got := sc.AllowsWrite(path); got != want {
			t.Errorf("AllowsWrite(%q) = %v, want %v", path, got, want)
		}
	}
}
