package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test User",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test User",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "main.go", ".gitignore")
	runGit("commit", "-m", "initial commit")
	return dir
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestGitCheckpointCreateListAndIsolateFromBranchHistory(t *testing.T) {
	repo := initTestGitRepo(t)
	headBefore := gitOutput(t, repo, "rev-parse", "HEAD")

	// Stage one change in the real index, leave another unstaged, and add an untracked file.
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2-staged\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", "main.go")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2-worktree\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("untracked turn 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "ignored.tmp"), []byte("ignore me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cp, err := CreateGitCheckpoint(repo, GitCheckpointOptions{
		SessionKey: "web:session-alpha",
		Project:    "demo",
		TurnID:     "turn-001",
		Label:      "before turn 1 edits",
	})
	if err != nil {
		t.Fatalf("CreateGitCheckpoint failed: %v", err)
	}
	if !strings.HasPrefix(cp.Ref, GitCheckpointRefPrefix) {
		t.Fatalf("expected private ref prefix %q, got %q", GitCheckpointRefPrefix, cp.Ref)
	}
	if cp.Commit == "" || cp.BaseCommit != headBefore {
		t.Fatalf("unexpected commit metadata: %+v (headBefore=%s)", cp, headBefore)
	}

	// Branch HEAD and history must be completely untouched.
	headAfter := gitOutput(t, repo, "rev-parse", "HEAD")
	if headAfter != headBefore {
		t.Fatalf("branch HEAD mutated: before=%s after=%s", headBefore, headAfter)
	}
	if logCount := gitOutput(t, repo, "rev-list", "--count", "HEAD"); logCount != "1" {
		t.Fatalf("expected 1 commit on branch history, got %s", logCount)
	}

	// User's real staging area must remain intact (main.go still has v2-staged in index, notes.txt still untracked).
	staged := gitOutput(t, repo, "show", ":main.go")
	if !strings.Contains(staged, "v2-staged") {
		t.Fatalf("real git index was clobbered; staged main.go=%q", staged)
	}
	status := gitOutput(t, repo, "status", "--porcelain")
	if !strings.Contains(status, "?? notes.txt") {
		t.Fatalf("expected notes.txt to remain untracked in real index, got:\n%s", status)
	}

	// Private refs must not be pushed by default push to a bare remote.
	remote := t.TempDir()
	gitOutput(t, remote, "init", "--bare")
	gitOutput(t, repo, "remote", "add", "origin", remote)
	gitOutput(t, repo, "push", "origin", "main")
	remoteRefs := gitOutput(t, remote, "for-each-ref", "--format=%(refname)")
	if strings.Contains(remoteRefs, "bothouse/checkpoints") {
		t.Fatalf("private checkpoint refs leaked to remote:\n%s", remoteRefs)
	}

	// Listing checkpoints returns the saved turn with metadata.
	list, err := ListGitCheckpoints(repo, "web:session-alpha")
	if err != nil {
		t.Fatalf("ListGitCheckpoints failed: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 checkpoint, got %d", len(list))
	}
	if list[0].Ref != cp.Ref || list[0].TurnID != "turn-001" || list[0].Label != "before turn 1 edits" {
		t.Fatalf("unexpected listed checkpoint: %+v", list[0])
	}
}

func TestGitCheckpointRollbackRestoresExactTreeAndCleansNewFiles(t *testing.T) {
	repo := initTestGitRepo(t)

	// Turn 1 state
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"turn-1\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("from turn 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp1, err := CreateGitCheckpoint(repo, GitCheckpointOptions{
		SessionKey: "chat:rollback-test",
		TurnID:     "turn-1",
		Label:      "turn 1 snapshot",
	})
	if err != nil {
		t.Fatalf("create cp1: %v", err)
	}

	// Agent mutates existing file and introduces a brand new file in turn 2
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"broken-turn-2\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "extra.go"), []byte("package main\n// unwanted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	// Ignored file should NOT be deleted on rollback.
	if err := os.WriteFile(filepath.Join(repo, "local.tmp"), []byte("keep ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := RollbackGitCheckpoint(repo, cp1.Ref, "chat:rollback-test")
	if err != nil {
		t.Fatalf("RollbackGitCheckpoint failed: %v", err)
	}
	if res.TargetRef != cp1.Ref {
		t.Fatalf("unexpected target ref: %+v", res)
	}
	if res.SafetyCheckpoint == nil || !strings.HasPrefix(res.SafetyCheckpoint.Ref, GitCheckpointRefPrefix) {
		t.Fatalf("expected safety pre-rollback checkpoint, got %+v", res.SafetyCheckpoint)
	}

	gotMain, err := os.ReadFile(filepath.Join(repo, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotMain), "turn-1") {
		t.Fatalf("main.go not restored to turn-1, got:\n%s", string(gotMain))
	}
	gotKeep, err := os.ReadFile(filepath.Join(repo, "keep.txt"))
	if err != nil || string(gotKeep) != "from turn 1\n" {
		t.Fatalf("keep.txt not restored, err=%v got=%q", err, string(gotKeep))
	}
	if _, err := os.Stat(filepath.Join(repo, "extra.go")); !os.IsNotExist(err) {
		t.Fatalf("expected extra.go added after checkpoint to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "local.tmp")); err != nil {
		t.Fatalf("expected gitignored local.tmp to survive rollback, stat err=%v", err)
	}

	// Safety checkpoint allows rolling forward again if the user changes their mind.
	list, err := ListGitCheckpoints(repo, "chat:rollback-test")
	if err != nil {
		t.Fatalf("ListGitCheckpoints: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 checkpoints (turn-1 + safety pre-rollback), got %d", len(list))
	}
}

func TestGitCheckpointNonGitDirAndInvalidRef(t *testing.T) {
	nonGit := t.TempDir()
	if _, err := CreateGitCheckpoint(nonGit, GitCheckpointOptions{SessionKey: "s1"}); err == nil {
		t.Fatal("expected error for non-git directory")
	}

	repo := initTestGitRepo(t)
	if _, err := RollbackGitCheckpoint(repo, "refs/heads/main", "s1"); err == nil {
		t.Fatal("expected error refusing rollback to non-checkpoint ref")
	}
}
