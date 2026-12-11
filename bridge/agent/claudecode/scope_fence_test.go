package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/chenhg5/cc-connect/scope"
)

func TestScopeFenceArgsMergesRoleSettings(t *testing.T) {
	role := t.TempDir()
	if err := os.MkdirAll(filepath.Join(role, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	roleSettings := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"true"}]}]},"permissions":{"deny":["Read(//secret)"]}}`
	if err := os.WriteFile(filepath.Join(role, ".claude", "settings.json"), []byte(roleSettings), 0o644); err != nil {
		t.Fatal(err)
	}
	sc := scope.Scope{WorkDir: "/w", AddDirs: []string{"/b"}, RoleDir: role, Mode: "acceptEdits"}
	env := []string{"BOARD_DIR=/board", "CC_DATA_DIR=/data"}

	// Full access: exactly the channel-folder flags, the role's settings file by path.
	open := sc
	open.Mode = "bypassPermissions"
	args, _ := scopeFenceArgs(open, env)
	want, _ := channelFolderArgs(role, sc.AddDirs)
	if !slices.Equal(args, want) {
		t.Fatalf("full access changed the flags:\n got %q\nwant %q", args, want)
	}

	args, _ = scopeFenceArgs(sc, env)
	at := slices.Index(args, "--settings")
	if at < 0 || slices.Index(args[at+1:], "--settings") >= 0 {
		t.Fatalf("want exactly one --settings, got %q", args)
	}
	var got struct {
		Hooks   map[string]any `json:"hooks"`
		Sandbox struct {
			Enabled                  bool  `json:"enabled"`
			AllowUnsandboxedCommands *bool `json:"allowUnsandboxedCommands"`
			Filesystem               struct {
				AllowWrite []string `json:"allowWrite"`
				DenyWrite  []string `json:"denyWrite"`
			} `json:"filesystem"`
			Network struct {
				AllowUnixSockets []string `json:"allowUnixSockets"`
			} `json:"network"`
		} `json:"sandbox"`
		Permissions struct {
			Block bool     `json:"blockWritesOutsideWorkingDirectories"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(args[at+1]), &got); err != nil {
		t.Fatalf("--settings is not JSON: %v", err)
	}
	if got.Hooks["PreToolUse"] == nil || !slices.Contains(got.Permissions.Deny, "Read(//secret)") {
		t.Errorf("the role's own settings were lost: %s", args[at+1])
	}
	// The write tools are held on every OS.
	persona := filepath.Join(role, "CLAUDE.md")
	if !got.Permissions.Block || !slices.Contains(got.Permissions.Deny, "Edit(/"+filepath.ToSlash(persona)+")") {
		t.Errorf("the write tools are not held or the persona is not write-protected: %s", args[at+1])
	}
	// The Bash sandbox is on only where the OS has one.
	if !scope.ShellFence("claudecode") {
		if got.Sandbox.Enabled {
			t.Errorf("the Bash sandbox is on where the OS has none: %s", args[at+1])
		}
		return
	}
	if !got.Sandbox.Enabled || got.Sandbox.AllowUnsandboxedCommands == nil || *got.Sandbox.AllowUnsandboxedCommands {
		t.Errorf("the fence is not on: %s", args[at+1])
	}
	if !slices.Contains(got.Sandbox.Filesystem.DenyWrite, persona) {
		t.Errorf("the persona is not write-protected in the sandbox: %s", args[at+1])
	}
	if !slices.Contains(got.Sandbox.Filesystem.AllowWrite, "/board") || !slices.Contains(got.Sandbox.Network.AllowUnixSockets, "/data/run/api.sock") {
		t.Errorf("the task board or the bridge socket is not reachable: %s", args[at+1])
	}
}
