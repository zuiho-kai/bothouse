package core

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// #3053 用户 2026-12-14「炸了唤醒llm自己修啊」: the data disk was full, timers/jobs.json
// could not be written and the cron failure wake was dropped. The wake now runs from
// memory when the save fails, and its prompt carries the job id, exit code and output.
func TestCronFailureWakeRunsWhenTimerStoreCannotSave(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh syntax")
	}
	engines, agents, _, _ := quotaReassignFixture(t)
	e := engines["caihongmao"]
	ts := e.timerScheduler
	// Every write of jobs.json fails, like ENOSPC: its directory does not exist.
	ts.Store().path = filepath.Join(t.TempDir(), "gone", "jobs.json")

	cs, job := standInCron(t, engines)
	timeout := 0
	job.Exec = "echo 'cp: write error: No space left on device' >&2; exit 7"
	job.Prompt = ""
	job.TimeoutMins = &timeout
	job.Mute = true
	cs.runJob(cs.store.Get(job.ID), false)

	prompt := inputPrompt(t, agents["caihongmao"])
	inputDone(agents["caihongmao"], "查了")
	for _, want := range []string{"任务 id：c2650", "开盘前定向", "exit code 7", "No space left on device",
		"df -h /System/Volumes/Data", "命令：echo"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("wake prompt missing %q:\n%s", want, prompt)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		w := ts.Store().ListBySessionKey("discord:chat")
		if len(w) == 1 && w[0].Fired {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("wake not fired from memory: %+v", w)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// #3053: when the first wake of a streak could not be queued, the next failure of
// the same streak wakes instead; once one is queued the streak stays quiet.
func TestCronFailureWakeRetriesWithinStreakUntilQueued(t *testing.T) {
	p := &cronFailurePlatform{n: "qq", normalGroup: true}
	e := NewEngine("p3053", &stubAgent{}, []Platform{p}, "", LangChinese)
	t.Cleanup(e.cancel)
	dir := t.TempDir()
	tstore, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(tstore)
	job := &CronJob{ID: "w3053", Project: "p3053", SessionKey: "qq:g:3053", Description: "盯盘",
		Exec: "false", LastRun: time.Now()}
	runErr := errors.New("shell: exit code 1")
	wakes := func() int { return len(tstore.ListBySessionKey("qq:g:3053")) }

	// Streak 1: the scheduler is stopped, so the wake cannot be queued.
	e.timerScheduler = ts
	ts.Stop()
	wakeOnCronFailure(e, job, runErr, 1)
	if n := wakes(); n != 0 {
		t.Fatalf("stopped scheduler queued %d wakes", n)
	}
	if sent := p.getSent(); len(sent) != 1 || !strings.Contains(sent[0], "没能叫醒") {
		t.Fatalf("missed wake notice: %q", sent)
	}

	// Streak 2: a working scheduler; the missed wake is made up.
	ts2 := NewTimerScheduler(tstore)
	t.Cleanup(ts2.Stop)
	e.timerScheduler = ts2
	job.LastRun = job.LastRun.Add(time.Minute)
	wakeOnCronFailure(e, job, runErr, 2)
	if n := wakes(); n != 1 {
		t.Fatalf("streak 2 after a missed wake: %d wakes, want 1", n)
	}
	if w := tstore.ListBySessionKey("qq:g:3053")[0]; !strings.Contains(w.Prompt, "连续失败 2 次") {
		t.Fatalf("make-up wake prompt: %s", w.Prompt)
	}

	// Streak 3: already woken in this streak, no repeat.
	job.LastRun = job.LastRun.Add(time.Minute)
	wakeOnCronFailure(e, job, runErr, 3)
	if n := wakes(); n != 1 {
		t.Fatalf("streak 3 after a delivered wake: %d wakes, want still 1", n)
	}
}
