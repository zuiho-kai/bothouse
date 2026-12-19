package core

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func nextHeartbeatScheduler(t *testing.T, e *Engine, idle, silent bool) *HeartbeatScheduler {
	t.Helper()
	hs := NewHeartbeatScheduler("")
	t.Cleanup(hs.Stop)
	hs.Register(e.name, HeartbeatConfig{Enabled: true, SessionKey: "test:room", Prompt: "daily check",
		OnlyWhenIdle: idle, Silent: silent, TimeoutMins: 1}, e, "")
	return hs
}

func TestNextHeartbeatRequiresAdmission(t *testing.T) {
	for _, op := range []string{"open", "enqueue"} {
		t.Run(op, func(t *testing.T) {
			p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
			as := newCapModeSession("must not run")
			e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
			defer e.Stop()
			e.next = &nativeTurnQueue{fail: op}
			if op == "enqueue" {
				session, _ := busySessionWithLiveState(t, e, p, "test:room", as)
				defer session.Unlock()
			}
			hs := nextHeartbeatScheduler(t, e, false, false)
			hs.tick(hs.entries[e.name], 0)
			got := hs.Status(e.name)
			if got.RunCount != 1 || got.ErrorCount != 1 || got.LastError == "" || as.sends() != 0 || len(p.getSent()) != 0 {
				t.Fatalf("refused execution: %+v, sends=%d messages=%v", got, as.sends(), p.getSent())
			}
		})
	}
}

func TestNextHeartbeatWaitsForResult(t *testing.T) {
	e, p, session, as, q := pendingTestSetup(t)
	hs := nextHeartbeatScheduler(t, e, false, false)
	done := make(chan struct{})
	go func() { hs.tick(hs.entries[e.name], 0); close(done) }()
	var ticket NextReply
	select {
	case ticket = <-q.reserved:
	case <-done:
		t.Fatal("returned before reservation")
	case <-time.After(5 * time.Second):
		t.Fatal("missing reservation")
	}
	q.row(t, ticket.ID, "queued")
	if got := hs.Status(e.name); got.RunCount != 0 || len(p.getSent()) != 0 || len(as.started) != 0 {
		t.Fatalf("premature heartbeat: %+v, messages=%v", got, p.getSent())
	}
	session.Unlock()
	select {
	case <-as.started:
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat did not start")
	}
	q.row(t, ticket.ID, "running")
	if got := hs.Status(e.name); got.RunCount != 0 || strings.Join(p.getSent(), "|") != "💓 heartbeat" {
		t.Fatalf("wrong status while model busy: %+v, messages=%v", got, p.getSent())
	}
	// A paused schedule must let a turn that already started finish normally.
	hs.Pause(e.name)
	as.events <- Event{Type: EventResult, Content: "check done", Done: true}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat did not finish")
	}
	q.row(t, ticket.ID, "done")
	if got := hs.Status(e.name); got.RunCount != 1 || got.ErrorCount != 0 || strings.Join(p.getSent(), "|") != "💓 heartbeat|check done" {
		t.Fatalf("wrong result: %+v, messages=%v", got, p.getSent())
	}
}

func TestNextHeartbeatBusyTimeoutAndStop(t *testing.T) {
	for _, mode := range []string{"idle only", "timeout", "stop", "pause", "disable"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
				as := newCapModeSession("must not run")
				e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
				defer e.Stop()
				q := &nativeTurnQueue{}
				e.next = q
				session, _ := busySessionWithLiveState(t, e, p, "test:room", as)
				hs := nextHeartbeatScheduler(t, e, mode == "idle only", true)
				go hs.tick(hs.entries[e.name], 0)
				synctest.Wait()
				switch mode {
				case "stop":
					hs.Stop()
				case "pause":
					hs.Pause(e.name)
				case "disable":
					if err := hs.Set(e.name, false, 0, ""); err != nil {
						t.Fatal(err)
					}
				default:
					time.Sleep(time.Minute)
				}
				synctest.Wait()
				session.Unlock()
				synctest.Wait()
				got, calls := hs.Status(e.name), q.snapshot()
				if as.sends() != 0 || len(p.getSent()) != 0 {
					t.Fatalf("abandoned heartbeat ran: %+v", got)
				}
				if mode == "idle only" {
					if len(calls) != 0 || got.SkippedBusy != 1 || got.RunCount != 0 {
						t.Fatalf("did not skip busy session: %+v", got)
					}
					return
				}
				if len(calls) != 2 || calls[0].Op != "enqueue" || calls[1].Op != "finish" || calls[1].Status != "cancelled" {
					t.Fatalf("reservation not cancelled: %+v", calls)
				}
				if mode != "timeout" && got.RunCount != 0 || mode == "timeout" && (got.ErrorCount != 1 || !strings.Contains(got.LastError, "timed out")) {
					t.Fatalf("wrong status: %+v", got)
				}
				if mode == "pause" {
					hs.TriggerNow(e.name)
					synctest.Wait()
					if as.sends() != 1 || hs.Status(e.name).RunCount != 1 {
						t.Fatal("pause suppressed a manual heartbeat")
					}
				}
			})
		})
	}
}
