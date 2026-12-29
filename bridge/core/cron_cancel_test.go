package core

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNextCronRevokeWaitingTicks(t *testing.T) {
	for _, action := range []string{"delete", "disable", "patch", "manual", "running"} {
		t.Run(action, func(t *testing.T) {
			e, p, session, as, q := pendingTestSetup(t)
			store, err := NewCronStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cs := NewCronScheduler(store)
			cs.UseNextClock(newTestNextClock(t))
			cs.SetDefaultSilent(true)
			cs.RegisterEngine(e.name, e)
			e.SetCronScheduler(cs)
			defer cs.Stop()
			job := &CronJob{ID: "upcoming", Project: e.name, SessionKey: "test:room", Prompt: "daily digest", Enabled: true, CronExpr: "@every 1h"}
			if err := cs.AddJob(job); err != nil {
				t.Fatal(err)
			}
			if err := cs.Start(); err != nil {
				t.Fatal(err)
			}
			if action == "manual" {
				if err := cs.RunJobNow(job.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				go cs.runTick(job.ID, cs.entries[job.ID], time.Now())
			}
			var ticket NextReply
			select {
			case ticket = <-q.reserved:
			case <-time.After(5 * time.Second):
				t.Fatal("job was not reserved")
			}
			q.row(t, ticket.ID, "queued")
			start := func() {
				t.Helper()
				session.Unlock()
				select {
				case <-as.started:
				case <-time.After(5 * time.Second):
					t.Fatal("expected the model to start")
				}
			}
			if action == "running" {
				start()
				q.row(t, ticket.ID, "running")
			}
			switch action {
			case "delete", "patch":
				m := &ManagementServer{cronScheduler: cs}
				req := httptest.NewRequest(http.MethodDelete, "/api/v1/cron/upcoming", nil)
				if action == "patch" {
					req = httptest.NewRequest(http.MethodPatch, "/api/v1/cron/upcoming", strings.NewReader(`{"enabled":false}`))
				}
				w := httptest.NewRecorder()
				m.handleCronByID(w, req)
				if w.Code != http.StatusOK {
					t.Fatalf("edit: %d %s", w.Code, w.Body.String())
				}
			default:
				if err := cs.DisableJob(job.ID); err != nil {
					t.Fatal(err)
				}
			}
			if action == "manual" || action == "running" {
				if action == "manual" {
					start()
				}
				as.events <- Event{Type: EventResult, Content: "digest done", Done: true}
				cs.runs.Wait()
				q.row(t, ticket.ID, "done")
				if got := store.Get(job.ID); got.Enabled || got.LastRun.IsZero() || got.LastError != "" || len(p.getSent()) != 1 {
					t.Fatalf("interrupted an admitted or manual run: %+v, sent=%v", got, p.getSent())
				}
				return
			}
			session.Unlock()
			done := make(chan struct{})
			go func() { cs.runs.Wait(); close(done) }()
			select {
			case <-done:
			case <-as.started:
				as.events <- Event{Type: EventResult, Content: "unexpected", Done: true}
				t.Fatal("model started after confirmed edit")
			case <-time.After(5 * time.Second):
				t.Fatal("reservation did not end")
			}
			q.row(t, ticket.ID, "cancelled")
			got := store.Get(job.ID)
			if (got == nil) != (action == "delete") || got != nil && (got.Enabled || !got.LastRun.IsZero() || got.LastError != "" || got.FailStreak != 0) || len(p.getSent()) != 0 {
				t.Fatalf("cancelled tick changed history or sent a notice: %+v, sent=%v", got, p.getSent())
			}
		})
	}
}
