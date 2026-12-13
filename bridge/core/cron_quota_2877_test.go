package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// #2877 (12-12 10:00): grok had no quota and no reset time. The outing tick ran
// `cron exec` every minute; one run got through, failed with 402, and the
// failure wake asked grok herself to look into it — another 402.

// A failed job of a role without quota wakes the chat's primary role, not the
// role itself, and only once per failure streak.
func TestCronFailureWakesLeadNotSelfWhenQuotaExhausted(t *testing.T) {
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
	e := NewEngine("grok", &stubAgent{}, []Platform{p}, "", LangChinese)
	t.Cleanup(e.cancel)
	cs.RegisterEngine("grok", e)
	tstore, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(tstore)
	t.Cleanup(e.timerScheduler.Stop)
	e.recordQuotaProbeFor(e.admissionQuotaScope(e.agent, "qq:g:555"), "exhausted")
	e.quotaUpdates.Wait()

	type leadWake struct{ chat, desc, prompt string }
	var leads []leadWake
	prev := leadAutowakeHook
	leadAutowakeHook = func(_ *Engine, chat, desc, prompt string, _ int) bool {
		leads = append(leads, leadWake{chat, desc, prompt})
		return true
	}
	t.Cleanup(func() { leadAutowakeHook = prev })

	timeout := 0
	job := &CronJob{ID: "tick1", Project: "grok", SessionKey: "qq:g:555", CronExpr: "* * * * *",
		Description: "外出 tick", Exec: "echo 402 >&2; exit 1",
		Mute: true, Enabled: true, TimeoutMins: &timeout, CreatedAt: time.Now()}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	cs.runJob(store.Get(job.ID), false)
	cs.runJob(store.Get(job.ID), false)

	if own := tstore.ListBySessionKey("qq:g:555"); len(own) != 0 {
		t.Fatalf("the exhausted role was woken itself: %+v", own[0])
	}
	if len(leads) != 1 {
		t.Fatalf("primary role woken %d times for one failure streak, want 1", len(leads))
	}
	w := leads[0]
	if w.chat != "qq:g:555" {
		t.Fatalf("lead woken in %q, want the job's chat", w.chat)
	}
	for _, want := range []string{"tick1", "外出 tick", "402", "grok", "没额度"} {
		if !strings.Contains(w.prompt, want) {
			t.Fatalf("lead prompt missing %q:\n%s", want, w.prompt)
		}
	}
}

// `cron exec` of a prompt job is refused while the project has no quota: no
// run, no failure record; once the quota is back it runs as before.
func TestCronExecRefusedWhileQuotaExhausted(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewCronScheduler(store)
	t.Cleanup(scheduler.Stop)
	platform := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}
	engine := NewEngine("test", &resultAgent{session: newResultAgentSession("ran")}, []Platform{platform}, "", LangEnglish)
	defer engine.cancel()
	engine.dataDir = t.TempDir()
	engine.cronScheduler = scheduler
	scheduler.RegisterEngine("test", engine)
	job := &CronJob{ID: "outing-cont", Project: "test", SessionKey: "discord:channel-1:user-1",
		CronExpr: "0 0 31 2 *", Prompt: "接着", Enabled: true}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	scope := engine.admissionQuotaScope(engine.agent, job.SessionKey)
	engine.recordQuotaProbeFor(scope, "exhausted")
	engine.quotaUpdates.Wait()

	if err := scheduler.RunJobNow(job.ID); !errors.Is(err, ErrCronQuotaExhausted) {
		t.Fatalf("RunJobNow while exhausted = %v, want ErrCronQuotaExhausted", err)
	}
	api := &APIServer{engines: map[string]*Engine{"test": engine}, cron: scheduler}
	post := func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"id": job.ID})
		rec := httptest.NewRecorder()
		api.handleCronExec(rec, httptest.NewRequest(http.MethodPost, "/cron/exec", bytes.NewReader(body)))
		return rec
	}
	rec := post()
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "quota exhausted") {
		t.Fatalf("exhausted exec: status %d body %q, want 409 with the reason", rec.Code, rec.Body.String())
	}
	time.Sleep(100 * time.Millisecond)
	got := store.Get(job.ID)
	if got.FailStreak != 0 || !got.LastRun.IsZero() || got.LastError != "" {
		t.Fatalf("refused run left a record: streak=%d last_run=%v err=%q", got.FailStreak, got.LastRun, got.LastError)
	}
	if sent := platform.getSent(); len(sent) != 0 {
		t.Fatalf("refused run sent %q", sent)
	}

	engine.recordQuotaProbeFor(scope, "available")
	engine.quotaUpdates.Wait()
	if rec := post(); rec.Code != http.StatusAccepted {
		t.Fatalf("exec with quota: status %d body %q", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(platform.getSent()) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("job did not run once the quota was back, sent=%v", platform.getSent())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A shell job (the outing tick itself) is not a model run and keeps running.
func TestCronExecShellJobRunsWhileQuotaExhausted(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewCronScheduler(store)
	t.Cleanup(scheduler.Stop)
	engine := NewEngine("test", &stubAgent{}, []Platform{&shellJobPlatform{stubPlatformEngine{n: "test"}}}, "", LangEnglish)
	defer engine.cancel()
	scheduler.RegisterEngine("test", engine)
	job := &CronJob{ID: "tick", Project: "test", SessionKey: "test:channel", CronExpr: "* * * * *", Exec: "true", Mute: true, Enabled: true}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	engine.recordQuotaProbeFor(engine.admissionQuotaScope(engine.agent, job.SessionKey), "exhausted")
	engine.quotaUpdates.Wait()
	if err := scheduler.RunJobNow(job.ID); err != nil {
		t.Fatalf("shell job refused: %v", err)
	}
}
