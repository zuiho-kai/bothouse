package core

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A user is still talking when the bridge retires. Reopen the same Next database
// and jobs.json, then let the new clock dispatch the pending reminder exactly once.
func TestNextClockTimerHandoverWhileBusy(t *testing.T) {
	e, _, session, _, q := pendingTestSetup(t)
	dir := t.TempDir()
	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	schedule := func(runtime NextRuntime, engine *Engine, store *TimerStore) *TimerScheduler {
		clock := NewNextClock(runtime)
		t.Cleanup(clock.Close)
		ts := NewTimerScheduler(store)
		ts.UseNextClock(clock)
		ts.RegisterEngine(engine.name, engine)
		ts.SetDefaultSilent(true)
		engine.SetTimerScheduler(ts)
		t.Cleanup(ts.Stop)
		return ts
	}
	ts := schedule(q, e, store)
	job := &TimerJob{ID: "upcoming", Project: e.name, SessionKey: "test:room", Prompt: "day ahead", CreatedAt: time.Now(), ScheduledAt: time.Now()}
	if err := ts.AddJob(job); err != nil {
		t.Fatal(err)
	}
	select {
	case <-q.reserved:
	case <-time.After(5 * time.Second):
		t.Fatal("job not reserved")
	}
	ts.Retire()
	waitFor(t, "queued ticket released", func() bool {
		reply, err := q.Call(NextRequest{Op: "list", Project: e.name})
		return err == nil && !strings.Contains(string(reply.Rows), `"status":"queued"`)
	})
	session.Unlock()
	if store.Get(job.ID).Fired {
		t.Fatal("unstarted timer marked as fired by retiring bridge")
	}

	first := q.NextRuntime.(*NextProcess)
	ts.clock.Close()
	first.Close()
	again, err := StartNextRuntime(first.node, first.script, filepath.Dir(filepath.Dir(first.file)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.Close)
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newResultAgentSession("day ready")
	e2 := NewEngine(e.name, &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e2.Stop() })
	BindNextRuntime(e2, again)
	// Read the pending file twice. The second snapshot models a crash after Next
	// saved completion but before the timer store saved its own fired marker.
	var snapshots [2]*TimerStore
	for i := range snapshots {
		snapshots[i], err = NewTimerStore(dir)
		if err != nil {
			t.Fatal(err)
		}
	}
	for i, reopened := range snapshots {
		next := schedule(again, e2, reopened)
		if err := next.Start(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "resumed timer completion", func() bool { return reopened.Get(job.ID).Fired })
		next.Stop()
		next.clock.Close()
		if got := reopened.Get(job.ID); got.LastError != "" || len(as.sentPrompts) != 1 || strings.Join(p.getSent(), "|") != "day ready" {
			t.Fatalf("restore %d error=%q calls=%d replies=%v", i, got.LastError, len(as.sentPrompts), p.getSent())
		}
	}
}
