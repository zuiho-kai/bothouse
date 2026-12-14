package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func testlogGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// bgrunTest runs the real bgrun (contrib/lead/bgrun) in repo with runs under runsDir and waits
// for it to finish; it returns the run id that a report would cite.
func bgrunTest(t *testing.T, runsDir, repo string) string {
	t.Helper()
	bg, err := filepath.Abs("../contrib/lead/bgrun")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", bg, "unit", "60", "sh", "-c", "echo ok")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "CC_RUNS_DIR="+runsDir, "BGRUN_NO_WAKE=1", "CC_PROJECT=", "CC_SESSION_KEY=", "CC_SESSION=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bgrun: %v\n%s", err, out)
	}
	id := regexp.MustCompile(`运行号 (\S+)`).FindStringSubmatch(string(out))
	if id == nil {
		t.Fatalf("no run id in %q", out)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(runsDir, id[1], "exit")); err == nil {
			return id[1]
		}
		if time.Now().After(deadline) {
			t.Fatal("bgrun did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func testlogRepo(t *testing.T) string {
	repo := t.TempDir()
	testlogGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testlogGit(t, repo, "add", ".")
	testlogGit(t, repo, "commit", "-q", "-m", "one")
	return repo
}

// The acceptance of #2408: in a git repository a test run by bgrun, then one more commit, then a
// report citing the old log: the acceptor's prompt carries the line. Without the new commit it does not.
func TestReportCitingOldTestLogTellsAcceptor(t *testing.T) {
	for _, c := range []struct {
		name   string
		commit bool
		want   bool
	}{
		{"committed after the test", true, true},
		{"nothing changed after the test", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, a, p := exitFixture(t, mapParent{"ws1": "chat1"})
			e.SetTeam(t.TempDir(), "橘", true)
			e.platformReady = map[Platform]bool{p: true}
			e.dataDir = t.TempDir()
			store, err := NewTimerStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			e.timerScheduler = NewTimerScheduler(store)
			notes := filepath.Join(t.TempDir(), "handoff.md")
			if err := os.WriteFile(notes, []byte("# 交接\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(e.team.dir, team.TaskBoardFile), []byte(fmt.Sprintf("{\"id\":2408,\"what\":\"测试日志\",\"where\":%q,\"status\":\"在做\",\"who\":\"橘\",\"chat\":\"discord:chat1\"}\n", notes)), 0o600); err != nil {
				t.Fatal(err)
			}
			repo := testlogRepo(t)
			id := bgrunTest(t, e.backgroundRunsDir(), repo)
			if c.commit {
				if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n// later\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				testlogGit(t, repo, "commit", "-q", "-am", "two")
			}
			reply := "[report] #2408 背景：测试日志记提交号。\n改好了，单测已跑。\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n单测已跑，退出码 0，日志 " +
				filepath.Join(e.backgroundRunsDir(), id, "log")
			exitSay(e, p, exitWSKey, "ws1", "开工")
			inputPrompt(t, a)
			inputDone(a, reply)
			exitByCommand(t, e, exitWSKey, reply)
			inputWait(t, func() bool { return e.heldReportFor(2408) != nil })
			var prompt string
			for _, j := range store.List() {
				if j.ReplyBoard == 2408 {
					prompt = j.Prompt
				}
			}
			if prompt == "" {
				t.Fatal("no acceptance prompt queued")
			}
			if got := strings.Contains(prompt, staleTestLogLine); got != c.want {
				t.Fatalf("line in acceptor prompt = %v, want %v:\n%s", got, c.want, prompt)
			}
			if held := e.heldReportFor(2408); strings.Contains(held.Headline+held.Body, staleTestLogLine) {
				t.Fatal("the acceptor's line leaked into the user's parts")
			}
		})
	}
}

// A run over uncommitted changes did not test a commit: the line too, even at the same head.
func TestStaleTestLogNoteDirtyRun(t *testing.T) {
	runs := t.TempDir()
	repo := testlogRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n// wip\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := bgrunTest(t, runs, repo)
	raw, _ := os.ReadFile(filepath.Join(runs, id, "git"))
	if !strings.Contains(string(raw), `"dirty": true`) {
		t.Fatalf("git record = %s", raw)
	}
	if got := staleTestLogNote(runs, "日志 "+id); !strings.Contains(got, staleTestLogLine) || !strings.Contains(got, "未提交") {
		t.Fatalf("note = %q", got)
	}
	// outside a git repository bgrun writes no record and nothing is said
	plain := bgrunTest(t, runs, t.TempDir())
	if _, err := os.Stat(filepath.Join(runs, plain, "git")); err == nil {
		t.Fatal("git record outside a repository")
	}
	if got := staleTestLogNote(runs, "运行号 "+plain); got != "" {
		t.Fatalf("note = %q", got)
	}
}
