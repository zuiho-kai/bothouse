package scope

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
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

func TestFenceEnvAndCheck(t *testing.T) {
	folder := t.TempDir()
	extra := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	prot := filepath.Join(folder, "prot.md")
	if err := os.WriteFile(prot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sc := Scope{WorkDir: folder, AddDirs: []string{extra}, RoleDir: t.TempDir()}
	env := FenceEnv(sc, nil)
	if len(env) != 4 {
		t.Fatalf("FenceEnv = %v", env)
	}
	get := func(k string) string {
		for _, e := range env {
			if strings.HasPrefix(e, k+"=") {
				return strings.TrimPrefix(e, k+"=")
			}
		}
		return ""
	}
	// /tmp and the temp dir are writable roots too, so the "outside" case uses a path outside both
	dirs := strings.Split(get(EnvFenceDirs), string(os.PathListSeparator))
	for _, d := range []string{folder, extra} {
		if !slices.Contains(dirs, d) {
			t.Fatalf("dirs %v lack %s", dirs, d)
		}
	}
	if FenceEnv(Scope{WorkDir: folder}, nil) != nil || FenceEnv(Scope{WorkDir: folder, RoleDir: "r", Mode: "yolo"}, nil) != nil {
		t.Fatal("env set for an unfenced session")
	}
	getenv := func(k string) string {
		if k == EnvFenceProtected {
			return prot
		}
		return get(k)
	}
	if active, ok := FenceCheckEnv(getenv, filepath.Join(folder, "a.txt")); !active || !ok {
		t.Fatalf("inside: %v %v", active, ok)
	}
	if active, ok := FenceCheckEnv(getenv, filepath.Join(extra, "a.txt")); !active || !ok {
		t.Fatalf("extra folder: %v %v", active, ok)
	}
	if active, ok := FenceCheckEnv(getenv, "rel.txt"); !active || !ok {
		t.Fatalf("relative inside: %v %v", active, ok)
	}
	if _, ok := FenceCheckEnv(getenv, prot); ok {
		t.Fatal("protected file allowed")
	}
	// the temp dirs are writable roots, so the symlink and outside cases name the folder alone
	only := func(k string) string {
		if k == EnvFenceDirs {
			return folder
		}
		return getenv(k)
	}
	if _, ok := FenceCheckEnv(only, filepath.Join(folder, "link", "a.txt")); ok {
		t.Fatal("write through a symlink to outside allowed")
	}
	if _, ok := FenceCheckEnv(only, "../escape.txt"); ok {
		t.Fatal("relative escape allowed")
	}
	if _, ok := FenceCheckEnv(only, filepath.Join(outside, "a.txt")); ok {
		t.Fatal("write outside allowed")
	}
	if active, ok := FenceCheckEnv(func(string) string { return "" }, "/etc/passwd"); active || !ok {
		t.Fatalf("no env: %v %v", active, ok)
	}
}

func TestLevelFenceHookSwitchedOff(t *testing.T) {
	role := t.TempDir()
	sc := Scope{WorkDir: t.TempDir(), RoleDir: role}
	for _, cli := range []string{"dsh", "pi"} {
		if got := Level(cli, sc); got != FenceHalf {
			t.Fatalf("%s = %s", cli, got)
		}
	}
	if got := Level("kimi", sc); got != FenceRemind {
		t.Fatalf("kimi = %s", got)
	}
	if err := os.MkdirAll(filepath.Dir(core.AgentHookSwitchFile(role)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.AgentHookSwitchFile(role), []byte(`{"off": ["fence-guard"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Level("dsh", sc); got != FenceRemind {
		t.Fatalf("dsh with the hook off = %s", got)
	}
}

func TestAccessFenceLevelInjected(t *testing.T) {
	dir := t.TempDir()
	if core.AccessFenceLevel == nil {
		t.Fatal("scope must inject core.AccessFenceLevel")
	}
	if got := core.AccessFenceLevel("claudecode", dir, "bypassPermissions"); got != "off" {
		t.Errorf("full access fence = %q, want off", got)
	}
	if got, want := core.AccessFenceLevel("claudecode", dir, "default"), Level("claudecode", Scope{WorkDir: dir, RoleDir: dir, Mode: "default"}).String(); got != want || got == "off" {
		t.Errorf("ask fence = %q, want %q (not off)", got, want)
	}
}

func TestLevelWindowsClaudeToolCheck(t *testing.T) {
	sc := Scope{WorkDir: "/w", RoleDir: "/r", Mode: "default"}
	if got := levelOn("claudecode", sc, "windows", true); got != FenceHalf {
		t.Errorf("Claude Code 2.1.314+ on Windows = %v, want half", got)
	}
	// An older CLI ignores the setting that would hold its file tools; never claim half.
	if got := levelOn("claudecode", sc, "windows", false); got != FenceRemind {
		t.Errorf("old Claude Code on Windows = %v, want remind", got)
	}
	// The version gate belongs to Claude Code only: DSH and pi are held by their hook.
	for _, cli := range []string{"dsh", "pi"} {
		if got := levelOn(cli, sc, "windows", false); got != FenceHalf {
			t.Errorf("%s on Windows = %v, want half", cli, got)
		}
	}
	// macOS keeps the sandbox answer regardless of the setting's version.
	if got := levelOn("claudecode", sc, "darwin", false); got != FenceFull {
		t.Errorf("Claude Code on macOS = %v, want full", got)
	}
}
