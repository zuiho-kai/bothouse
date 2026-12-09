package core

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func countFailureNotices(sent []string) int {
	n := 0
	for _, s := range sent {
		if strings.Contains(s, "⚠️ 定时任务") {
			n++
		}
	}
	return n
}

// 11-26: a job timing out every few minutes posted the same ⚠️ notice 36 times in a day.
// The same job + the same error is posted once; a different error is posted; a success
// clears it and the next failure is posted again.
func TestCronFailureNotice_SameFailurePostedOnceUntilSuccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh syntax")
	}
	dir := t.TempDir()
	store, err := NewCronStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	cs := NewCronScheduler(store)
	p := &cronFailurePlatform{n: "qq", normalGroup: true}
	e := NewEngine("p", &stubAgent{}, []Platform{p}, "", LangChinese)
	t.Cleanup(e.cancel)
	cs.RegisterEngine("p", e)

	flag := filepath.Join(dir, "ok")
	timeout := 0
	job := &CronJob{ID: "optalert", Project: "p", SessionKey: "qq:g:555", CronExpr: "*/5 * * * *",
		Description: "期权大单叫人 optalert.py", Exec: "test -f " + flag + " || { echo boom >&2; exit 1; }",
		Mute: true, Enabled: true, TimeoutMins: &timeout, CreatedAt: time.Now()}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	run := func() { cs.runJob(store.Get(job.ID), false) }

	run()
	run()
	run()
	if n := countFailureNotices(p.getSent()); n != 1 {
		t.Fatalf("3 identical failures posted %d notices, want 1: %q", n, p.getSent())
	}

	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	run()
	_ = os.Remove(flag)
	run()
	if n := countFailureNotices(p.getSent()); n != 2 {
		t.Fatalf("failure after a success: %d notices, want 2: %q", n, p.getSent())
	}
}

func TestCronFailureNotice_DifferentErrorOrJobPostedAgain(t *testing.T) {
	cs, p := newCronFailureFixture(t, nil)
	p.normalGroup = true
	a := &CronJob{ID: "a", Project: "p", SessionKey: "qq:g:555", Description: "A"}
	b := &CronJob{ID: "b", Project: "p", SessionKey: "qq:g:555", Description: "B"}
	cs.notifyFailure(a, errors.New("job timed out after 4m0s"))
	cs.notifyFailure(a, errors.New("job timed out after 4m0s"))
	cs.notifyFailure(b, errors.New("job timed out after 4m0s"))
	cs.notifyFailure(a, errors.New("exit status 2"))
	cs.notifyFailure(a, errors.New("exit status 2"))
	if n := countFailureNotices(p.getSent()); n != 3 {
		t.Fatalf("got %d notices, want 3 (a timeout, b timeout, a exit 2): %q", n, p.getSent())
	}
}
