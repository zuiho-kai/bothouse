package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// #2751: in a channel folder the role dir and extra folders are added, CLAUDE.md is read from
// them, and the role's hooks file is passed with --settings.
func TestChannelFolderArgs(t *testing.T) {
	role := t.TempDir()
	extra := t.TempDir()
	if err := os.MkdirAll(filepath.Join(role, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(role, ".claude", "settings.json")
	if err := os.WriteFile(settings, []byte(`{"hooks":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	args, env := channelFolderArgs(role, []string{extra})
	want := []string{"--add-dir", role, "--add-dir", extra, "--settings", settings}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
	if !slices.Contains(env, "CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1") {
		t.Fatalf("env = %q, want CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1", env)
	}
	if a, e := channelFolderArgs("", nil); a != nil || e != nil {
		t.Fatalf("no channel folder: args=%q env=%q, want none", a, e)
	}
}

func TestNewReadsChannelFolderOptions(t *testing.T) {
	role := t.TempDir()
	folder := t.TempDir()
	a, err := New(map[string]any{"work_dir": folder, "channel_role_dir": role, "channel_add_dirs": []string{folder + "/../x"}})
	if err != nil {
		t.Fatal(err)
	}
	ag := a.(*Agent)
	if ag.channelRoleDir != role || ag.workDir != folder {
		t.Fatalf("agent role=%q work=%q", ag.channelRoleDir, ag.workDir)
	}
}

// #2751: back in a channel folder the saved Claude session resumes: its transcript is found in
// the role's account (CLAUDE_CONFIG_DIR/projects) and under the folder's real path.
func TestValidateSessionIDAccountHomeAndSymlink(t *testing.T) {
	account := t.TempDir()
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(real)
	proj := filepath.Join(account, "projects", encodeClaudeProjectKey(resolved))
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "sess-1.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{workDir: link, accountHome: account}
	if !a.ValidateSessionID(context.Background(), "sess-1") {
		t.Fatal("session in the account's projects under the folder's real path was not recognised")
	}
	if a.ValidateSessionID(context.Background(), "other") {
		t.Fatal("unknown session accepted")
	}
}
