package core

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 2026-12-03: Grok gives no reset time, so the record read probe_status=exhausted
// with cooling_until zero. The deadline check did not see it and the every-minute
// cron started the agent 412 times.
func markExhaustedNoDeadline(e *Engine) {
	e.recordQuotaProbeFor(e.admissionQuotaScope(e.agent, "test:channel"), "exhausted")
	e.quotaUpdates.Wait()
}

func TestCronSkippedWhileQuotaExhaustedWithoutDeadline(t *testing.T) {
	platform := &shellJobPlatform{stubPlatformEngine{n: "test"}}
	engine := NewEngine("test", &stubAgent{}, []Platform{platform}, "", LangEnglish)
	markExhaustedNoDeadline(engine)
	if !engine.quotaCoolingFor(engine.admissionQuotaScope(engine.agent, "test:channel")).IsZero() {
		t.Fatal("setup: the record must have no deadline")
	}

	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	job := &CronJob{ID: "prompt", SessionKey: "test:channel", Prompt: "go", CronExpr: "* * * * *", Enabled: true}
	for i := 0; i < 3; i++ {
		if err := engine.ExecuteCronJob(job); err != nil {
			t.Fatalf("skip must not be an error: %v", err)
		}
	}
	if n := strings.Count(buf.String(), "cron skipped until the quota"); n != 1 {
		t.Fatalf("want one skip log per exhausted period, got %d:\n%s", n, buf.String())
	}
	if strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("skip logged an error:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "cron: ") { // processing started
		t.Fatalf("job went on to run:\n%s", buf.String())
	}
}

func TestShellCronRunsWhileQuotaExhaustedWithoutDeadline(t *testing.T) {
	platform := &shellJobPlatform{stubPlatformEngine{n: "test"}}
	engine := NewEngine("test", &stubAgent{}, []Platform{platform}, "", LangEnglish)
	markExhaustedNoDeadline(engine)

	dir := t.TempDir()
	mark := filepath.Join(dir, "cron")
	if err := engine.ExecuteCronJob(&CronJob{ID: "tick", SessionKey: "test:channel", Exec: "touch " + mark, Mute: true, WorkDir: dir, CronExpr: "* * * * *", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(mark); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("shell cron was blocked by the exhausted verdict")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Recovery: the existing probe ends a verdict that has no deadline, and the job
// is let through again (and the next exhausted period logs again).
func TestCronResumesAfterProbeSeesQuotaAvailable(t *testing.T) {
	e := setupQuotaTestEngine(t)
	scope := e.quotaScopeFor(e.agent, modelOf(e.agent))
	e.recordQuotaProbeFor(scope, "exhausted")
	e.quotaUpdates.Wait()
	job := &CronJob{ID: "prompt", SessionKey: "test:channel", Prompt: "go"}
	if !cronQuotaExhausted(e, job) {
		t.Fatal("job not held while exhausted")
	}
	probes := 0
	e.quotaProbeFn = func(context.Context) (bool, time.Duration, error) { probes++; return true, 0, nil }
	e.quotaTick(time.Now())
	if probes != 1 {
		t.Fatalf("probe calls = %d, want 1", probes)
	}
	if cronQuotaExhausted(e, job) {
		t.Fatal("job still held after the probe reported available")
	}
	if e.quotaState.ProbeStatus != "available" {
		t.Fatalf("probe status = %q", e.quotaState.ProbeStatus)
	}
	e.recordQuotaProbeFor(scope, "exhausted")
	e.quotaUpdates.Wait()
	if !cronQuotaExhausted(e, job) {
		t.Fatal("a new exhausted period must hold the job again")
	}
}

// A role that cannot be probed (stubAgent has no usage query) is let through once
// an hour, so a verdict with no reset time can end without a person's message.
func trialEngine(t *testing.T) (*Engine, quotaScope) {
	t.Helper()
	platform := &shellJobPlatform{stubPlatformEngine{n: "test"}}
	e := NewEngine("test", &stubAgent{}, []Platform{platform}, "", LangEnglish)
	e.dataDir = t.TempDir()
	scope := e.admissionQuotaScope(e.agent, "test:channel")
	e.recordQuotaProbeFor(scope, "exhausted")
	e.quotaUpdates.Wait()
	return e, scope
}

func TestCronTrialOncePerHourWithoutProbe(t *testing.T) {
	e, scope := trialEngine(t)
	t0 := time.Now()
	if cronQuotaTrial(e, scope, t0) {
		t.Fatal("the first held call must only start the interval")
	}
	if cronQuotaTrial(e, scope, t0.Add(59*time.Minute)) {
		t.Fatal("released inside the hour")
	}
	if !cronQuotaTrial(e, scope, t0.Add(61*time.Minute)) {
		t.Fatal("no trial after the hour")
	}
	// Several jobs due in the same minute: one trial, not one each.
	for i := 0; i < 5; i++ {
		if cronQuotaTrial(e, scope, t0.Add(61*time.Minute+time.Duration(i)*time.Second)) {
			t.Fatal("a second job was released in the same minute")
		}
	}
	if !cronQuotaTrial(e, scope, t0.Add(123*time.Minute)) {
		t.Fatal("no trial after the next hour")
	}
	// The stamp is saved, so a restart does not release a trial early.
	b, err := os.ReadFile(e.quotaPath())
	if err != nil || !strings.Contains(string(b), "cron_trial_at") {
		t.Fatalf("trial time not persisted: %v %s", err, b)
	}
}

func TestCronTrialNotForProbeableRole(t *testing.T) {
	e, scope := trialEngine(t)
	e.quotaProbeFn = func(context.Context) (bool, time.Duration, error) { return false, 0, nil }
	t0 := time.Now()
	cronQuotaTrial(e, scope, t0)
	if cronQuotaTrial(e, scope, t0.Add(5*time.Hour)) {
		t.Fatal("a role quotaTick can probe must not get a trial run")
	}
}

func TestCronTrialAnsweredEndsExhaustion(t *testing.T) {
	e, scope := trialEngine(t)
	job := &CronJob{ID: "prompt", SessionKey: "test:channel", Prompt: "go"}
	e.quotaMu.Lock()
	e.quotaState.CronTrialAt = time.Now().Add(-2 * time.Hour)
	e.quotaMu.Unlock()
	if cronQuotaExhausted(e, job) {
		t.Fatal("trial was not let through")
	}
	// What a cron turn does at its end (interactive_turn_events.go): the answer
	// goes through observeQuotaEventFor and clears the record.
	e.observeQuotaEventFor(Event{Type: EventResult, Done: true}, "", nil, scope)
	e.quotaUpdates.Wait()
	if cronQuotaExhausted(e, job) {
		t.Fatal("still held after the trial was answered")
	}
	if !e.quotaState.CronTrialAt.IsZero() {
		t.Fatal("trial stamp survived recovery; the next exhausted period would release at once")
	}
}

func TestCronTrialFailedKeepsHolding(t *testing.T) {
	e, scope := trialEngine(t)
	job := &CronJob{ID: "prompt", SessionKey: "test:channel", Prompt: "go"}
	e.quotaMu.Lock()
	e.quotaState.CronTrialAt = time.Now().Add(-2 * time.Hour)
	e.quotaMu.Unlock()
	if cronQuotaExhausted(e, job) {
		t.Fatal("trial was not let through")
	}
	e.observeQuotaEventFor(Event{Type: EventError, Error: errors.New("grok quota exhausted")}, "", nil, scope)
	e.quotaUpdates.Wait()
	if !cronQuotaExhausted(e, job) {
		t.Fatal("a failed trial must keep the job held until the next hour")
	}
	if !quotaProbeExhausted(e, scope) {
		t.Fatal("verdict lost after a failed trial")
	}
}
