package core

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// An absent project records exactly one failure per invocation, without a
// provider, shell or platform. The clock uses the same keys as a live bridge.
func TestNextCronOneClockAndReload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		store, err := NewCronStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		cs := NewCronScheduler(store)
		defer cs.Stop()
		clock := newTestNextClock(t)
		cs.UseNextClock(clock)
		job := &CronJob{ID: "one", Project: "offline", SessionKey: "test:a", CronExpr: "@every 1m", Enabled: true}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(cs.AddJob(job))
		must(cs.AddJob(&CronJob{ID: "event", Project: "offline", SessionKey: "test:a", Event: "workspace.report", Enabled: true}))
		time.Sleep(time.Minute)
		synctest.Wait()
		if !store.Get(job.ID).LastRun.IsZero() || !cs.NextRun(job.ID).IsZero() {
			t.Fatal("live shared clock fired before Start")
		}
		must(cs.Start())
		must(cs.Start())
		first := time.Now().Add(time.Minute)
		if len(cs.cron.Entries()) != 0 || !cs.NextRun(job.ID).Equal(first) || !cs.NextRun("event").IsZero() {
			t.Fatal("wrong deadline, event scheduled, or legacy scheduler active")
		}
		if cs.FireEvent(TriggerEvent{Name: "workspace.report"}) != 1 {
			t.Fatal("event did not run")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := store.Get(job.ID); got.FailStreak != 1 || !got.LastRun.Equal(first) || got.occurrenceKey() != "" || store.Get("event").FailStreak != 1 {
			t.Fatalf("unexpected first tick or leaked invocation: %+v", got)
		}
		old := cs.entries[job.ID]
		must(cs.UpdateJob(job.ID, "cron_expr", "@every 2m"))
		cs.runTick(job.ID, old, first) // an already dispatched callback lost the edit race
		if cs.UpdateJob(job.ID, "cron_expr", "invalid") == nil || !cs.NextRun(job.ID).Equal(first.Add(2*time.Minute)) {
			t.Fatal("refused edit changed the registration")
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if store.Get(job.ID).FailStreak != 2 {
			t.Fatal("stale registration fired or edited job missed")
		}
		must(cs.DisableJob(job.ID))
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if !cs.NextRun(job.ID).IsZero() || store.Get(job.ID).FailStreak != 2 {
			t.Fatal("disabled registration fired")
		}
		must(cs.EnableJob(job.ID))
		must(cs.AddJob(&CronJob{ID: "extra", Project: "offline", SessionKey: "test:a", CronExpr: "@every 1m", Enabled: true}))
		if cs.NextRun("extra").IsZero() || !cs.RemoveJob("extra") || !clock.Next("cron:extra").IsZero() {
			t.Fatal("hot add/remove registration wrong")
		}
		other := false
		must(clock.Set("timer:one", time.Now().Add(time.Minute), nil, func(time.Time) { other = true }))
		cs.Stop()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if !other || !clock.Next("cron:one").IsZero() || store.Get(job.ID).FailStreak != 2 || cs.FireEvent(TriggerEvent{Name: "workspace.report"}) != 0 {
			t.Fatal("Stop left a cron live or stopped another scheduler")
		}

		// The original scheduler must be able to consume the same jobs.json.
		reopened, err := NewCronStore(dir)
		must(err)
		legacy := NewCronScheduler(reopened)
		defer legacy.Stop()
		must(legacy.Start())
		if len(legacy.cron.Entries()) != 1 || !legacy.NextRun(job.ID).Equal(time.Now().Add(2*time.Minute)) || reopened.Get(job.ID).FailStreak != 2 {
			t.Fatal("legacy fallback lost schedule or history")
		}
	})
}

type rejectCronSet struct {
	NextRuntime
	refuse bool
}

func (rt *rejectCronSet) Call(req NextRequest) (NextReply, error) {
	if rt.refuse && strings.Contains(req.Text, `"action":"set"`) {
		return NextReply{}, errors.New("registration failed")
	}
	return rt.NextRuntime.Call(req)
}

func TestNextCronFailedRegistrationKeepsPreviousSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, err := NewCronStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		clock := newTestNextClock(t)
		rt := &rejectCronSet{NextRuntime: clock.runtime, refuse: true}
		clock.runtime = rt
		cs := NewCronScheduler(store)
		defer cs.Stop()
		cs.UseNextClock(clock)
		job := &CronJob{ID: "one", Project: "offline", SessionKey: "test:a", CronExpr: "@every 1m", Enabled: true}
		if err := cs.AddJob(job); err != nil {
			t.Fatal(err)
		}
		if cs.Start() == nil || len(cs.entries) != 0 || len(cs.cron.Entries()) != 0 {
			t.Fatal("clock failure silently accepted or started legacy loop")
		}
		rt.refuse = false
		if err := cs.Start(); err != nil {
			t.Fatal(err)
		}
		before := cs.NextRun(job.ID)
		rt.refuse = true
		if cs.UpdateJob(job.ID, "cron_expr", "@every 2m") == nil {
			t.Fatal("unexpected success")
		}
		other := *job
		other.ID = "other"
		if cs.AddJob(&other) == nil || store.Get(other.ID) != nil {
			t.Fatal("persisted an unregistered job")
		}
		rt.refuse = false
		if !cs.NextRun(job.ID).Equal(before) || store.Get(job.ID).CronExpr != "@every 1m" {
			t.Fatal("previous schedule or definition lost")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if store.Get(job.ID).FailStreak != 1 {
			t.Fatal("previous job did not run once after recovery")
		}
	})
}

// Exercise the actual native queue with a model and platform double. A replay
// must leave both the delivered answer and the original run status alone.
func TestNextCronOneAnswerPerOccurrence(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newCapModeSession("first tick", "second tick", "manual one", "manual two")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	cs := NewCronScheduler(store)
	cs.UseNextClock(newTestNextClock(t))
	cs.SetDefaultSilent(true)
	cs.RegisterEngine(e.name, e)
	e.SetCronScheduler(cs)
	defer cs.Stop()
	job := &CronJob{ID: "digest", Project: e.name, SessionKey: "test:room", Prompt: "daily digest", Enabled: true, CronExpr: "@every 1h"}
	if err := cs.AddJob(job); err != nil {
		t.Fatal(err)
	}
	if err := cs.Start(); err != nil {
		t.Fatal(err)
	}
	at, seq := cs.NextRun(job.ID), cs.entries[job.ID]
	cs.runTick(job.ID, seq, at)
	first := store.Get(job.ID)
	cs.runTick(job.ID, seq, at)
	if got := store.Get(job.ID); first.LastRun.IsZero() || got.LastRun != first.LastRun || got.LastError != "" || got.FailStreak != 0 || as.sends() != 1 {
		t.Fatalf("replayed a completed tick: sends=%d job=%+v", as.sends(), got)
	}
	cs.runTick(job.ID, seq, at.Add(time.Hour))
	if err := cs.DisableJob(job.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := cs.RunJobNow(job.ID); err != nil {
			t.Fatal(err)
		}
		cs.runs.Wait()
	}
	if got := strings.Join(p.getSent(), "|"); got != "reply:first tick|reply:second tick|reply:manual one|reply:manual two" {
		t.Fatalf("delivered answers: %q", got)
	}
}

func TestNextCronCardReenablesLegacyDefinition(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	legacy := &CronJob{ID: "legacy", CronExpr: "@every 1h"}
	cs := NewCronScheduler(store)
	cs.UseNextClock(newTestNextClock(t))
	defer cs.Stop()
	if err := cs.AddJob(legacy); err == nil {
		t.Fatal("new job without session key accepted")
	}
	if err := store.Add(legacy); err != nil {
		t.Fatal(err)
	}
	if err := cs.Start(); err != nil {
		t.Fatal(err)
	}
	e := &Engine{cronScheduler: cs}
	e.executeCardAction("/cron", "enable legacy", "test:room")
	if !store.Get(legacy.ID).Enabled || cs.NextRun(legacy.ID).IsZero() {
		t.Fatal("card did not restore the existing schedule")
	}
	e.executeCardAction("/cron", "disable legacy", "test:room")
	if store.Get(legacy.ID).Enabled || !cs.NextRun(legacy.ID).IsZero() {
		t.Fatal("card did not disable the schedule")
	}
}
