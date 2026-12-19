package core

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestNextClockTimerHeartbeatDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := newTestNextClock(t)
		dir := t.TempDir()
		store, err := NewTimerStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
		as := newCapModeSession("reminder received", "heartbeat received", "resumed beat")
		e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
		defer e.Stop()
		ts := NewTimerScheduler(store)
		ts.UseNextClock(clock)
		ts.RegisterEngine(e.name, e)
		defer ts.Stop()
		hs := NewHeartbeatScheduler(dir)
		hs.UseNextClock(clock)
		hs.Register(e.name, HeartbeatConfig{Prompt: "check in", Silent: true}, e, "")
		defer hs.Stop()
		if err := hs.Start(); err != nil {
			t.Fatal(err)
		}
		key := "test:chat"
		if err := hs.Set(e.name, true, 2, key); err != nil {
			t.Fatal(err)
		}
		job := &TimerJob{ID: e.name, Project: e.name, Prompt: "reminder", SessionKey: key, ScheduledAt: time.Now().Add(time.Minute)}
		if err := ts.AddJob(job); err != nil {
			t.Fatal(err)
		}
		if !clock.Next("timer:role").Equal(job.ScheduledAt) || !clock.Next("heartbeat:role").Equal(time.Now().Add(2*time.Minute)) || hs.entries[e.name].ticker != nil {
			t.Fatal("timer and heartbeat must be separate registrations on the same clock")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := store.Get(job.ID); !got.Fired || got.LastError != "" || !clock.Next("timer:role").IsZero() {
			t.Fatalf("timer receipt: %+v", got)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := hs.Status(e.name); got.RunCount != 1 || got.ErrorCount != 0 {
			t.Fatalf("heartbeat: %+v", got)
		}
		if !hs.Pause(e.name) || !clock.Next("heartbeat:role").IsZero() || !hs.SetInterval(e.name, 1) {
			t.Fatal("paused heartbeat stayed registered")
		}
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		if as.sends() != 2 || !hs.Resume(e.name) {
			t.Fatal("paused heartbeat fired or resume failed")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		hs.Unregister(e.name)
		if !clock.Next("heartbeat:role").IsZero() {
			t.Fatal("unloaded project still registered")
		}
		out := joined(&p.stubPlatformEngine)
		for _, answer := range []string{"reminder received", "heartbeat received", "resumed beat"} {
			if strings.Count(out, "reply:"+answer) != 1 {
				t.Fatalf("missing or repeated delivery: %s", out)
			}
		}
	})
}

func TestNextClockTimerRestartAndRetire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := newTestNextClock(t)
		dir := t.TempDir()
		store, err := NewTimerStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		ts := NewTimerScheduler(store)
		ts.UseNextClock(clock)
		defer ts.Stop()
		ts.pruneInterval = time.Minute
		for id, delay := range map[string]time.Duration{"missed": -time.Minute, "stale": -time.Hour, "cancel": time.Minute, "pending": time.Hour} {
			if err := store.Add(&TimerJob{ID: id, Project: "offline", SessionKey: "test:chat", Prompt: "wake", ScheduledAt: time.Now().Add(delay), Mute: true}); err != nil {
				t.Fatal(err)
			}
		}
		if err := ts.Start(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !strings.Contains(store.Get("missed").LastError, "not found") || !strings.Contains(store.Get("stale").LastError, "stale") {
			t.Fatal("missed job grace period changed")
		}
		if !ts.RemoveJob("cancel") || !clock.Next("timer:cancel").IsZero() {
			t.Fatal("cancelled job stayed scheduled")
		}
		if err := store.Add(&TimerJob{ID: "old", Fired: true, FiredAt: time.Now().Add(-8 * 24 * time.Hour)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if store.Get("old") != nil || clock.Next("timer-prune").IsZero() {
			t.Fatal("cleanup not running on shared clock")
		}
		ts.Retire()
		if !clock.Next("timer:pending").IsZero() || !clock.Next("timer-prune").IsZero() {
			t.Fatal("retiring scheduler retained deadlines")
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		resumed, err := NewTimerStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := resumed.Get("pending"); got == nil || got.Fired || resumed.Get("cancel") != nil {
			t.Fatalf("handover did not preserve pending job: %+v", got)
		}
	})
}

func TestNextClockTimerDefers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := newTestNextClock(t)
		store, err := NewTimerStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ts := NewTimerScheduler(store)
		ts.UseNextClock(clock)
		defer ts.Stop()
		e := NewEngine("quiet", &stubAgent{}, nil, "", LangEnglish)
		defer e.Stop()
		key := "test:chat"
		e.sessions.GetOrCreateActive(key).LastUserActivity = time.Now()
		ts.RegisterEngine(e.name, e)
		cool := &Engine{name: "cooling"}
		cool.quotaCoolingUntil("RESOURCE_EXHAUSTED quota reached. Resets in 1h")
		ts.RegisterEngine(cool.name, cool)
		for _, name := range []string{e.name, cool.name} {
			if err := ts.AddJob(&TimerJob{ID: name, Project: name, SessionKey: key, Prompt: "check", ScheduledAt: time.Now(), WaitUserQuiet: true, OwnerOnly: true}); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if at := clock.Next("timer:quiet"); !at.Equal(time.Now().Add(leadWakeQuiet)) || !store.Get("quiet").ScheduledAt.Equal(at) {
			t.Fatalf("quiet period deadline: %v", at)
		}
		if at := clock.Next("timer:cooling"); !at.After(time.Now()) || store.Get("cooling").Fired {
			t.Fatalf("cooldown deadline: %v", at)
		}
	})
}

func TestNextClockRejectsNewTimerAndHeartbeat(t *testing.T) {
	clock := newTestNextClock(t)
	clock.Close()
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.UseNextClock(clock)
	defer ts.Stop()
	job := &TimerJob{ID: "rejected", Project: "p", SessionKey: "test:chat", ScheduledAt: time.Now().Add(time.Hour), Prompt: "check"}
	if err := ts.AddJob(job); err == nil || store.Get(job.ID) != nil {
		t.Fatalf("rejected job accepted or left pending: %v", err)
	}
	hs := NewHeartbeatScheduler("")
	hs.UseNextClock(clock)
	hs.Register("p", HeartbeatConfig{}, nil, "")
	defer hs.Stop()
	if err := hs.Start(); err != nil {
		t.Fatal(err)
	}
	if err := hs.Set("p", true, 1, job.SessionKey); err == nil || hs.Status("p") != nil {
		t.Fatalf("rejected heartbeat left on: %v", err)
	}
}

func TestNextClockHeartbeatHotLoadAndRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		clock := newTestNextClock(t)
		first := NewHeartbeatScheduler(dir)
		first.UseNextClock(clock)
		first.Register("project", HeartbeatConfig{}, nil, "")
		if err := first.Start(); err != nil {
			t.Fatal(err)
		}
		if err := first.Set("project", true, 10, "test:chat"); err != nil {
			t.Fatal(err)
		}
		first.Stop()
		time.Sleep(15 * time.Minute)
		hs := NewHeartbeatScheduler(dir)
		hs.UseNextClock(clock)
		defer hs.Stop()
		if err := hs.Start(); err != nil {
			t.Fatal(err)
		}
		p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
		e := NewEngine("project", &stubAgent{}, []Platform{p}, "", LangEnglish)
		defer e.Stop()
		e.SetPaused(true)
		hs.RegisterAndStart("project", HeartbeatConfig{}, e, "")
		const key = "heartbeat:project"
		if !clock.Next(key).Equal(time.Now().Add(time.Minute)) {
			t.Fatal("overdue beat must wait a minute after restart")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if hs.Status("project").RunCount != 0 || !clock.Next(key).Equal(time.Now().Add(10*time.Minute)) {
			t.Fatal("paused member ran or next beat did not use restored interval")
		}
		if !hs.SetInterval("project", 3) || !clock.Next(key).Equal(time.Now().Add(3*time.Minute)) {
			t.Fatal("live interval change did not replace deadline")
		}
		hs.Stop()
		if !clock.Next(key).IsZero() {
			t.Fatal("heartbeat still registered after stop")
		}
	})
}

type retryTimerClock struct {
	testClockRuntime
	sets int
}

func (rt *retryTimerClock) Call(req NextRequest) (NextReply, error) {
	if strings.Contains(req.Text, `"action":"set"`) {
		rt.sets++
		if rt.sets == 2 {
			return NextReply{}, errNextUnavailable
		}
	}
	return rt.testClockRuntime.Call(req)
}

func TestNextClockTimerRecoversDeferredRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := &retryTimerClock{testClockRuntime: testClockRuntime{pending: map[string]int64{}}}
		clock := NewNextClock(rt)
		defer clock.Close()
		store, err := NewTimerStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
		as := newCapModeSession("resumed once")
		e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
		defer e.Stop()
		e.quotaCoolingUntil("RESOURCE_EXHAUSTED quota reached. Resets in 1h")
		ts := NewTimerScheduler(store)
		ts.UseNextClock(clock)
		ts.RegisterEngine(e.name, e)
		defer ts.Stop()
		job := &TimerJob{ID: "deferred", Project: e.name, SessionKey: "test:chat", Prompt: "reminder", ScheduledAt: time.Now(), OwnerOnly: true}
		if err := ts.AddJob(job); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if rt.sets != 2 || as.sends() != 0 {
			t.Fatalf("expected a failed registration during cooldown, sets=%d sends=%d", rt.sets, as.sends())
		}
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		if as.sends() != 0 {
			t.Fatal("reminder ran before cooldown ended")
		}
		time.Sleep(90 * time.Minute)
		synctest.Wait()
		if got := store.Get(job.ID); !got.Fired || got.LastError != "" || as.sends() != 1 {
			t.Fatalf("orphaned reminder after cooldown: fired=%t error=%q sends=%d", got.Fired, got.LastError, as.sends())
		}
	})
}
