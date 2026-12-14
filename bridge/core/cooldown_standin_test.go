package core

import (
	"strings"
	"testing"
	"time"
)

// #2650 用户 2026-12-10「为什么没替换」「切给你吧」: while a project cools down, its due
// model cron/timer runs on a free teammate of the same chat; after the cooldown the
// owner runs it again; with no free teammate the #2644 skip + notice stays.

func standInCron(t *testing.T, engines map[string]*Engine) (*CronScheduler, *CronJob) {
	t.Helper()
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cs := NewCronScheduler(store)
	for name, e := range engines {
		cs.RegisterEngine(name, e)
	}
	job := &CronJob{ID: "c2650", Project: "caihongmao", SessionKey: "discord:chat", CronExpr: "0 23 * * 1-5",
		Prompt: "盘前更新：读卡出单", Description: "开盘前定向", Enabled: true, CreatedAt: time.Now()}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	return cs, job
}

func standInNotice(p *exitTestPlatform, want string) string {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		for _, s := range p.out {
			if strings.Contains(s.text, want) {
				p.mu.Unlock()
				return s.text
			}
		}
		p.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	return ""
}

func TestCooldownStandIn_CronRunsOnTeammateThenBack(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	owner := engines["caihongmao"]
	quotaReassignCool(owner, time.Now().Add(40*time.Hour))
	cs, job := standInCron(t, engines)

	done := make(chan struct{})
	go func() { cs.runJob(job, false); close(done) }()
	prompt := inputPrompt(t, agents["jingyu"])
	if !strings.Contains(prompt, "盘前更新") {
		t.Fatalf("stand-in prompt = %q", prompt)
	}
	inputDone(agents["jingyu"], "单子出好了")
	<-done
	notice := standInNotice(platforms["caihongmao"], "由 鲸鱼娘 代跑")
	if notice == "" || !strings.Contains(notice, "「开盘前定向」") || !strings.Contains(notice, "自动回到 彩虹猫") {
		t.Fatalf("channel notice missing; caihongmao sent %+v", platforms["caihongmao"].out)
	}
	if got := cs.store.Get(job.ID); got.LastRun.IsZero() || got.Project != "caihongmao" {
		t.Fatalf("job after stand-in run = %+v, want run recorded and owner unchanged", got)
	}
	select {
	case <-agents["caihongmao"].requested:
		t.Fatal("cooling owner was asked to run")
	default:
	}

	// Cooldown over: the next run is the owner's again.
	// (the probe then reports the account available again, as quotaTick does).
	owner.recoverQuotaFor(owner.quotaScopeFor(owner.agent, modelOf(owner.agent)))
	owner.quotaMu.Lock()
	owner.quotaState.ProbeStatus = "available"
	owner.quotaMu.Unlock()
	done = make(chan struct{})
	go func() { cs.runJob(job, false); close(done) }()
	if p := inputPrompt(t, agents["caihongmao"]); !strings.Contains(p, "盘前更新") {
		t.Fatalf("owner prompt = %q", p)
	}
	inputDone(agents["caihongmao"], "回来了")
	<-done
	select {
	case p := <-agents["jingyu"].session.prompts:
		t.Fatalf("teammate still ran after the cooldown: %q", p)
	default:
	}
}

func TestCooldownStandIn_NoFreeTeammateKeepsSkip(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	until := time.Now().Add(40 * time.Hour)
	for _, n := range []string{"caihongmao", "jingyu", "longniang", "orange"} {
		quotaReassignCool(engines[n], until)
	}
	cs, job := standInCron(t, engines)
	cs.runJob(job, false)
	if notice := standInNotice(platforms["caihongmao"], "这次没跑"); notice == "" {
		t.Fatalf("skip notice missing; sent %+v", platforms["caihongmao"].out)
	}
	if !cs.store.Get(job.ID).LastRun.IsZero() {
		t.Fatal("job must stay skipped")
	}
	for n, a := range agents {
		select {
		case p := <-a.session.prompts:
			t.Fatalf("%s ran %q during an all-team cooldown", n, p)
		default:
		}
	}
}

// 2026-12-11 11:00 60cc2f25 (project=maomao, stood in by jingyu): the prompt kept
// ~/.bothouse/roles/maomao/diary.md and .../maomao/bin/say, so the teammate was
// sent to the owner's diary and say. Both spellings must follow the stand-in,
// while the stored job keeps the owner's.
func TestCooldownStandIn_CronPromptUsesStandInRoleDir(t *testing.T) {
	engines, agents, _, _ := quotaReassignFixture(t)
	quotaReassignCool(engines["caihongmao"], time.Now().Add(40*time.Hour))
	cs, job := standInCron(t, engines)
	job.Prompt = "读 ~/.bothouse/roles/caihongmao/diary.md，再用 /Users/zuiho/.bothouse/roles/caihongmao/bin/say 发消息；" +
		"相对路径 roles/caihongmao/bin/say 也别漏；顺带看 /Users/zuiho/.bothouse/roles/orange/notes.md"

	done := make(chan struct{})
	go func() { cs.runJob(job, false); close(done) }()
	prompt := inputPrompt(t, agents["jingyu"])
	inputDone(agents["jingyu"], "好了")
	<-done

	for _, want := range []string{
		"~/.bothouse/roles/jingyu/diary.md",
		"/Users/zuiho/.bothouse/roles/jingyu/bin/say",
		"相对路径 roles/jingyu/bin/say",
		"/Users/zuiho/.bothouse/roles/orange/notes.md",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("stand-in prompt missing %q: %q", want, prompt)
		}
	}
	if strings.Contains(prompt, "roles/caihongmao") {
		t.Fatalf("stand-in prompt still points at the owner's role dir: %q", prompt)
	}
	if got := cs.store.Get(job.ID).Prompt; !strings.Contains(got, "roles/caihongmao") || strings.Contains(got, "roles/jingyu") {
		t.Fatalf("stored job prompt was rewritten: %q", got)
	}
}

func TestCooldownStandIn_TimerRunsOnTeammate(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	quotaReassignCool(engines["caihongmao"], time.Now().Add(40*time.Hour))
	ts := engines["caihongmao"].timerScheduler
	job := &TimerJob{ID: "t2650", Project: "caihongmao", SessionKey: "discord:chat", ScheduledAt: time.Now(),
		Prompt: "凌晨提醒平仓", Description: "提醒平仓", CreatedAt: time.Now()}
	if err := ts.Store().Add(job); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { ts.executeJob(job.ID); close(done) }()
	if p := inputPrompt(t, agents["jingyu"]); !strings.Contains(p, "凌晨提醒平仓") {
		t.Fatalf("stand-in prompt = %q", p)
	}
	inputDone(agents["jingyu"], "提醒了")
	<-done
	if standInNotice(platforms["caihongmao"], "定时提醒「提醒平仓」由 鲸鱼娘 代跑") == "" {
		t.Fatalf("timer stand-in notice missing; sent %+v", platforms["caihongmao"].out)
	}
	if got := ts.Store().Get(job.ID); got == nil || !got.Fired {
		t.Fatalf("timer after stand-in = %+v, want fired", got)
	}
}

// An owner-only job is nobody else's to run: during the owner's cooldown no teammate
// stands in and the chat gets neither the stand-in nor the skip notice. The same job
// without the flag still goes to a teammate (TestCooldownStandIn_CronRunsOnTeammateThenBack).
func TestCooldownStandIn_OwnerOnlyCronIsSkipped(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	quotaReassignCool(engines["caihongmao"], time.Now().Add(40*time.Hour))
	cs, job := standInCron(t, engines)
	if !cs.store.Update(job.ID, "owner_only", true) {
		t.Fatal("cron edit owner_only refused")
	}
	for _, manual := range []bool{false, true} { // true: "cron exec", how an outing is triggered
		cs.runJob(cs.store.Get(job.ID), manual)
	}
	time.Sleep(100 * time.Millisecond) // a notice would be posted from a goroutine
	platforms["caihongmao"].mu.Lock()
	for _, s := range platforms["caihongmao"].out {
		if strings.Contains(s.text, "代跑") || strings.Contains(s.text, "没跑") {
			t.Errorf("owner-only job posted %q", s.text)
		}
	}
	platforms["caihongmao"].mu.Unlock()
	if !cs.store.Get(job.ID).LastRun.IsZero() {
		t.Error("owner-only job must stay skipped")
	}
	for n, a := range agents {
		select {
		case p := <-a.session.prompts:
			t.Errorf("%s ran the owner-only job: %q", n, p)
		default:
		}
	}
}
