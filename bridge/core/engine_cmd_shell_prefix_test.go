package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type commandPrefixTestPlatform struct{ stubPlatformEngine }

// Keep shell progress messages out of the recorded replies.
func (*commandPrefixTestPlatform) Send(context.Context, any, string) error { return nil }

func TestCommandPrefixRest(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"/shell ls -la", "ls -la"},
		{" \t/ru \techo \"a  b\" \t", `echo "a  b"`},
	} {
		if got := commandRest(tt.raw); got != tt.want {
			t.Errorf("commandRest(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestShellAndDiffCommandPrefixes(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package example\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init"}, {"add", "-N", "--", "a.go", "b.go"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	for _, tt := range []struct {
		raw  string
		want string
	}{
		{"/shel echo hi", "✅ `echo hi`\n```\nhi\n```"},
		{"/ru  git status", "✅ `git status`"},
		{"/exe\techo hi", "✅ `echo hi`\n```\nhi\n```"},
		{"/shell echo hi", "✅ `echo hi`\n```\nhi\n```"},
		{"/sh echo hi", "✅ `echo hi`\n```\nhi\n```"},
		{"/sh", "Usage: /shell"},
		{"!echo hi", "✅ `echo hi`\n```\nhi\n```"},
		{"/dif a.go", "diff --git a/a.go b/a.go"},
	} {
		t.Run(tt.raw, func(t *testing.T) {
			p := &commandPrefixTestPlatform{stubPlatformEngine{n: "test"}}
			e := NewEngine("test", &stubWorkDirAgent{workDir: dir}, []Platform{p}, "", LangEnglish)
			defer e.Stop()
			e.SetAdminFrom("admin")
			if runtime.GOOS == "windows" {
				e.SetShell("cmd.exe", "/C", "")
			}
			e.ReceiveMessage(p, &Message{SessionKey: "test:ch:admin", Platform: "test", UserID: "admin", Content: tt.raw, ReplyCtx: "ctx"})

			got := waitForSentText(t, &p.stubPlatformEngine)
			if !strings.Contains(got, tt.want) {
				t.Fatalf("reply to %q = %q, want it to contain %q", tt.raw, got, tt.want)
			}
			if strings.Contains(got, "diff --git a/b.go b/b.go") {
				t.Fatalf("reply to %q includes the unrequested b.go diff", tt.raw)
			}
		})
	}
}
