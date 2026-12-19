package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func scheduleTestTimers(t *testing.T, runtime NextRuntime, engine *Engine, store *TimerStore) *TimerScheduler {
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

// A user is still talking when the bridge retires. Reopen the same Next database
// and jobs.json, then let the new clock dispatch the pending reminder exactly once.
func TestNextClockTimerHandoverWhileBusy(t *testing.T) {
	e, _, session, _, q := pendingTestSetup(t)
	dir := t.TempDir()
	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := scheduleTestTimers(t, q, e, store)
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
		next := scheduleTestTimers(t, again, e2, reopened)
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

// DELETE must reach a queued ticket even after the clock has fired. Once
// dispatched, the original call may finish but no longer owns the public ID.
func TestNextClockTimerDelete(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(map[bool]string{false: "queued", true: "running"}[running], func(t *testing.T) {
			e, p, session, as, q := pendingTestSetup(t)
			store, err := NewTimerStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ts := scheduleTestTimers(t, q, e, store)
			job := &TimerJob{ID: "replace", Project: e.name, SessionKey: "test:room", Prompt: "original", CreatedAt: time.Now(), ScheduledAt: time.Now()}
			if err := ts.AddJob(job); err != nil {
				t.Fatal(err)
			}
			var ticket NextReply
			select {
			case ticket = <-q.reserved:
			case <-time.After(5 * time.Second):
				t.Fatal("job not reserved")
			}
			q.row(t, ticket.ID, "queued")
			if running {
				session.Unlock()
				select {
				case <-as.started:
				case <-time.After(5 * time.Second):
					t.Fatal("model call not started")
				}
				q.row(t, ticket.ID, "running")
			}
			m := &ManagementServer{timerScheduler: ts}
			w := httptest.NewRecorder()
			m.handleTimerByID(w, httptest.NewRequest(http.MethodDelete, "/api/v1/timer/"+job.ID, nil))
			if w.Code != http.StatusOK || store.Get(job.ID) != nil {
				t.Fatalf("delete: %d %s", w.Code, w.Body)
			}
			next := &TimerJob{ID: job.ID, Project: e.name, SessionKey: job.SessionKey, Prompt: "replacement", CreatedAt: time.Now(), ScheduledAt: time.Now().Add(time.Hour)}
			if err := ts.AddJob(next); err != nil {
				t.Fatal(err)
			}
			want, sent := "cancelled", ""
			if running {
				want, sent = "done", "original completed"
				as.events <- Event{Type: EventResult, Content: sent, Done: true}
			} else {
				session.Unlock()
			}
			done := make(chan struct{})
			go func() { ts.callbacks.Wait(); close(done) }()
			select {
			case <-done:
			case <-as.started:
				t.Fatal("deleted timer started a model call")
			case <-time.After(5 * time.Second):
				t.Fatal("timer callback did not finish")
			}
			q.row(t, ticket.ID, want)
			if got := strings.Join(p.getSent(), "|"); got != sent || len(as.started) != 0 {
				t.Fatalf("unexpected notice or call: sent=%q extra=%d", got, len(as.started))
			}
			if got := store.Get(job.ID); got != next || got.Fired || got.LastError != "" || !ts.clock.Next("timer:"+job.ID).Equal(next.ScheduledAt) {
				t.Fatalf("deleted timer changed its replacement: %+v", got)
			}
		})
	}
}

type cancellingTimerPlatform struct {
	stubPlatformEngine
	stop chan struct{}
}

func (p *cancellingTimerPlatform) ReconstructReplyCtx(string) (any, error) {
	close(p.stop)
	return "ctx", nil
}

func TestNextScheduledCancelledDuringSetup(t *testing.T) {
	p := &cancellingTimerPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newResultAgentSession("unexpected")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	p.stop = make(chan struct{})
	if err := e.ExecuteTimerJob(&TimerJob{ID: "timer", SessionKey: "test:room", Prompt: "reminder", waitStop: p.stop}); err != context.Canceled {
		t.Fatalf("timer cancelled during setup: %v", err)
	}
	p.stop = make(chan struct{})
	if err := e.ExecuteCronJob(&CronJob{ID: "cron", SessionKey: "test:room", Prompt: "digest", waitStop: p.stop}); err != context.Canceled {
		t.Fatalf("cron cancelled during setup: %v", err)
	}
	if len(as.sentPrompts) != 0 || len(p.getSent()) != 0 {
		t.Fatalf("unexpected calls=%d, messages=%v", len(as.sentPrompts), p.getSent())
	}
}
