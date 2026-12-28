package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// #2341: a failing cron job wakes its own session once per failure streak with the failure
// details; it fails again → no new wake; after one success a new failure wakes it again.
func TestCronFailureWakesOwnSessionOncePerStreak(t *testing.T) {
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
	tstore, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Not registered with the engine as a runner: the wake is queued, not run, so the test
	// checks what the session would get.
	e.timerScheduler = NewTimerScheduler(tstore)
	// Stop before TempDir cleanup: a queued wake callback can still write timers/ otherwise.
	t.Cleanup(e.timerScheduler.Stop)

	flag := filepath.Join(dir, "ok")
	timeout := 0
	job := &CronJob{ID: "watch1", Project: "p", SessionKey: "qq:g:555", CronExpr: "*/5 * * * *",
		Description: "盯盘 watch.py", Exec: "test -f " + flag + " || { echo boom >&2; exit 1; }",
		Mute: true, Enabled: true, TimeoutMins: &timeout, CreatedAt: time.Now()}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	run := func() { cs.runJob(store.Get(job.ID), false) }
	wakes := func() []*TimerJob { return tstore.ListBySessionKey("qq:g:555") }

	run()
	got := wakes()
	if len(got) != 1 {
		t.Fatalf("first failure: %d wakes, want 1", len(got))
	}
	w := got[0]
	if w.Project != "p" || !w.InjectIfBusy || !w.Forward {
		t.Fatalf("wake fields: %+v", w)
	}
	for _, want := range []string{"watch1", "盯盘 watch.py", "命令：test -f", "boom", "bothouse cron info watch1"} {
		if !strings.Contains(w.Prompt, want) {
			t.Fatalf("wake prompt missing %q:\n%s", want, w.Prompt)
		}
	}
	if sent := p.getSent(); len(sent) != 1 || !strings.Contains(sent[0], "⚠️ 定时任务「[p/cron/watch1] 盯盘 watch.py」失败") {
		t.Fatalf("the ⚠️ notice should still be sent, sent = %q", sent)
	}

	run()
	if n := len(wakes()); n != 1 {
		t.Fatalf("second failure in a row: %d wakes, want still 1", n)
	}
	if s := store.Get(job.ID).FailStreak; s != 2 {
		t.Fatalf("FailStreak = %d, want 2", s)
	}

	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	run()
	if s := store.Get(job.ID).FailStreak; s != 0 {
		t.Fatalf("FailStreak after success = %d, want 0", s)
	}
	_ = os.Remove(flag)
	time.Sleep(1100 * time.Millisecond) // LastRun second differs → a distinct wake id
	run()
	if n := len(wakes()); n != 2 {
		t.Fatalf("failure after recovery: %d wakes, want 2", n)
	}
}
