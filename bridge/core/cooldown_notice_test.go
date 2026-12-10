package core

import (
	"strings"
	"testing"
	"time"
)

// #2644: 12-09 the 22:00/23:00 runs were skipped for the provider cooldown with only a log
// line. The job's chat now gets one notice per job per cooldown.

func waitCooldownSent(p *cronFailurePlatform, n int) []string {
	deadline := time.Now().Add(2 * time.Second)
	for len(p.getSent()) < n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // a duplicate would land by now
	return p.getSent()
}

func TestCooldownNotice_CronSkipPostedOncePerCooldown(t *testing.T) {
	cs, p := newCronFailureFixture(t, nil)
	p.normalGroup = true
	cs.mu.RLock()
	e := cs.engines["p"]
	cs.mu.RUnlock()
	e.quotaCoolingUntil("RESOURCE_EXHAUSTED quota reached. Resets in 1h")
	job := &CronJob{ID: "c2644", Project: "p", SessionKey: "qq:g:555", CronExpr: "0 23 * * 1-5",
		Prompt: "x", Description: "开盘前定向（下单用）", Enabled: true, CreatedAt: time.Now()}
	if err := cs.store.Add(job); err != nil {
		t.Fatal(err)
	}

	cs.runJob(job, false)
	cs.runJob(job, false)

	got := waitCooldownSent(p, 1)
	if len(got) != 1 || !strings.HasPrefix(got[0], "qq:g:555|⏸ 模型额度用完，定时「开盘前定向（下单用）」这次没跑；冷却到 ") {
		t.Fatalf("sent = %q, want one notice in the job's chat naming the job", got)
	}
	if !cs.store.Get(job.ID).LastRun.IsZero() {
		t.Fatal("the job must still be skipped")
	}
}

func TestCooldownNotice_TimerDelayPosted(t *testing.T) {
	cs, p := newCronFailureFixture(t, nil)
	p.normalGroup = true
	cs.mu.RLock()
	e := cs.engines["p"]
	cs.mu.RUnlock()
	e.quotaCoolingUntil("RESOURCE_EXHAUSTED quota reached. Resets in 1h")
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.RegisterEngine("p", e)
	job := &TimerJob{ID: "t2644", Project: "p", SessionKey: "qq:g:555", ScheduledAt: time.Now(),
		Prompt: "x", Description: "凌晨提醒平仓", CreatedAt: time.Now()}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	ts.executeJob(job.ID)
	ts.executeJob(job.ID)
	ts.mu.Lock()
	if tm := ts.timers[job.ID]; tm != nil {
		tm.Stop()
	}
	ts.mu.Unlock()

	got := waitCooldownSent(p, 1)
	if len(got) != 1 || !strings.Contains(got[0], "定时提醒「凌晨提醒平仓」推迟到 ") {
		t.Fatalf("sent = %q, want one delay notice", got)
	}
}

func TestFirstCooldownNotice_OncePerCooldown(t *testing.T) {
	now := time.Now()
	if !firstCooldownNotice("p2644", "j", now.Add(time.Hour)) {
		t.Fatal("first skip in a cooldown must be posted")
	}
	if firstCooldownNotice("p2644", "j", now.Add(time.Hour+2*time.Second)) {
		t.Fatal("a later skip in the same cooldown must not be posted again")
	}
	if !firstCooldownNotice("p2644", "other", now.Add(time.Hour)) {
		t.Fatal("another job in the same cooldown gets its own notice")
	}
	if !firstCooldownNotice("p2644", "j", now.Add(30*time.Hour)) {
		t.Fatal("a new or extended cooldown must be posted again")
	}
}
