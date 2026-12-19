package core

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNextNativeReplayAndRepeat(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	as := newCapModeSession("first", "second")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	send := func(room, id string) {
		e.handlePlatformMessage(p, &Message{SessionKey: "test:" + room, ChannelID: room, Platform: p.Name(), UserID: "private-user", MessageID: id, Content: "private same task", Mentioned: true, ReplyCtx: "ctx"})
		waitFor(t, "turn released", func() bool { return !e.sessions.GetOrCreateActive("test:" + room).Busy() })
	}
	send("private-channel", "private-message")
	send("private-channel", "private-message")
	if got := as.sends(); got != 1 {
		t.Errorf("replayed event sent %d times, want one", got)
	}
	send("private-channel", "private-new")
	if got := as.sends(); got != 2 {
		t.Errorf("want one send per distinct event, got %d", got)
	}
	out, err := e.next.Call(NextRequest{Op: "list", Project: e.name})
	if err != nil || strings.Contains(string(out.Rows), "private") || strings.Count(string(out.Rows), `"status":"done"`) != 2 {
		t.Fatalf("rows: %s (%v)", out.Rows, err)
	}
}

func TestNextNativeOfflineDoesNotDispatch(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	as := newCapModeSession("must not run")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = offlineNext{}
	sendRetryTestMessage(e, p, "id", "private")
	waitFor(t, "turn released", func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() })
	if got := as.sends(); got != 0 {
		t.Errorf("unconfirmed event made %d native calls", got)
	}
}

type offlineNext struct{}

func (offlineNext) Call(req NextRequest) (NextReply, error) {
	if req.Op == "open" {
		return NextReply{}, errNextUnavailable
	}
	return NextReply{}, errors.New("unexpected call")
}

func TestNextNativeEventScope(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e := &Engine{name: "role", agent: &resultAgent{}}
	msg := Message{SessionKey: "one", MessageID: "source", Content: "private"}
	event := func() string { return nextTurnRequest(e, &msg, p, nil).Event }
	initial := event()
	msg.Content = "changed"
	if event() != initial {
		t.Fatal("changing the prompt must not bypass deduplication")
	}
	msg.SessionKey = "two"
	other := event()
	msg.SessionKey = "one"
	msg.freshRetried = true
	fresh := event()
	msg.freshRetried = false
	msg.resumedFrom = "turn"
	resumed := event()
	if len(map[string]bool{initial: true, other: true, fresh: true, resumed: true}) != 4 || resumed != event() {
		t.Fatal("event scope lost on another session, fresh retry or journal resume")
	}
	job := &TimerJob{ID: "first", resume: &turnResumeDelivery{resumedFrom: "turn"}}
	if nativeEvent("chat", job.occurrenceKey()) != resumed {
		t.Fatal("timer resume should identify the same continuation")
	}
}

func TestNextNativeShellOccurrence(t *testing.T) {
	e := &Engine{name: "role", next: nativeTestQueue(t)}
	n := 0
	run := func() error { n++; return nil }
	timer := &TimerJob{ID: "private", CreatedAt: time.Now()}
	if err := nextShell(e, "test", timer.occurrenceKey(), run); err != nil {
		t.Fatal(err)
	}
	timer.ScheduledAt = time.Now().Add(time.Hour)
	if err := nextShell(e, "test", timer.occurrenceKey(), run); !errors.Is(err, errScheduledCompleted) || n != 1 {
		t.Fatalf("replayed timer ran %d times: %v", n, err)
	}
	timer.CreatedAt = timer.CreatedAt.Add(time.Hour)
	if err := nextShell(e, "test", timer.occurrenceKey(), run); err != nil || n != 2 {
		t.Fatalf("new timer: %d calls, %v", n, err)
	}
	for range 2 {
		if err := nextShell(e, "test", "", run); err != nil {
			t.Fatal(err)
		}
	}
	if n != 4 {
		t.Fatalf("want two independent manual calls: %d", n)
	}
}

func TestNextNativeCapacityRecovery(t *testing.T) {
	for _, chained := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "queued"}[chained], func(t *testing.T) {
			p := &stubPlatformEngine{n: "test"}
			as := newCapModeSession("cap", "cap", "cap", "completed")
			if chained {
				as.script = append([]string{"hold:first", "cap"}, as.script...)
			}
			e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
			defer e.Stop()
			e.next = nativeTestQueue(t)
			if chained {
				sendRetryTestMessage(e, p, "one", "first")
				waitFor(t, "first sent", func() bool { return as.sends() == 1 })
			}
			sendRetryTestMessage(e, p, "two", "second")
			if chained {
				close(as.release)
			}
			idle := func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() }
			waitFor(t, "capacity deferral", idle)
			if e.capacityWait() == 0 {
				t.Fatalf("lost capacity retry after %d sends", as.sends())
			}
			e.capacityRecover("test")
			waitFor(t, "retry released", idle)
			if !strings.Contains(joined(p), "reply:completed") {
				t.Fatalf("no response after recovery (%d sends)", as.sends())
			}
			before := as.sends()
			sendRetryTestMessage(e, p, "two", "second")
			waitFor(t, "replay released", idle)
			if as.sends() != before {
				t.Fatal("recovery reopened the original event")
			}
		})
	}
}

func TestNextNativeTimerReservationHandover(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("role", &resultAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	timer := &TimerJob{ID: "private", CreatedAt: time.Now()}
	notices := 0
	msg := Message{turnTrigger: TurnTriggerTimer, nextEvent: timer.occurrenceKey(), nextStarted: func() { notices++ }}
	reserve := func() *NextRequest {
		t.Helper()
		if ok, err := reserveNextTurn(e, &msg, p, nil); !ok || err != nil || notices != 0 {
			t.Fatalf("reserve: ok=%v err=%v notices=%d", ok, err, notices)
		}
		return msg.nextTicket
	}
	stale := reserve()
	releaseNextReservation(e, stale)
	active := reserve()
	if stale.ID != active.ID || stale.Revision >= active.Revision {
		t.Fatal("handover did not supersede the old reservation")
	}
	old := msg
	old.nextTicket = stale
	if startNextTurn(e, &interactiveState{platform: p}, &old) || notices != 0 {
		t.Fatal("stale scheduler started the new reservation")
	}
	cancelNextReservation(e, stale)
	state := &interactiveState{platform: p}
	if !startNextTurn(e, state, &msg) || notices != 1 || msg.nextStarted != nil || state.nextRun.Revision != active.Revision {
		t.Fatal("replacement did not start once")
	}
	releaseNextReservation(e, active)
	if ok, err := reserveNextTurn(e, &msg, p, nil); ok || err != nil {
		t.Fatalf("started reservation reopened: ok=%v err=%v", ok, err)
	}
	state.noteOutcome(outcomeDone())
	finishNextTurn(e, state, &Event{})
	if ok, err := reserveNextTurn(e, &msg, p, nil); ok || !errors.Is(err, errScheduledCompleted) {
		t.Fatalf("completed timer reopened: ok=%v err=%v", ok, err)
	}
}

type rejectNativeFinish struct{ NextRuntime }

func (q rejectNativeFinish) Call(req NextRequest) (NextReply, error) {
	if req.Op == "finish" {
		return NextReply{}, errNextUnavailable
	}
	return q.NextRuntime.Call(req)
}

func TestNextNativeCompletionUnconfirmed(t *testing.T) {
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newCapModeSession("done", "done")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = rejectNativeFinish{nativeTestQueue(t)}
	timer := &TimerJob{ID: "timer", SessionKey: "test:room", CreatedAt: time.Now(), Prompt: "timer job", Mute: true}
	cron := &CronJob{ID: "cron", SessionKey: timer.SessionKey, scheduledAt: time.Now(), Prompt: "cron job", Mute: true}
	calls := 0
	for _, run := range []func() error{
		func() error { return nextShell(e, "test", "occurrence", func() error { calls++; return nil }) },
		func() error { return e.ExecuteTimerJob(timer) },
		func() error { return e.ExecuteCronJob(cron) },
	} {
		if err := run(); !errors.Is(err, errNextUnavailable) || !strings.Contains(err.Error(), "unconfirmed") {
			t.Fatalf("missing receipt reported as %v", err)
		}
		if err := run(); !errors.Is(err, errScheduledDuplicate) {
			t.Fatalf("replayed unconfirmed run: %v", err)
		}
	}
	if calls != 1 || as.sends() != 2 {
		t.Fatalf("shell=%d model=%d", calls, as.sends())
	}
	reply, err := e.next.Call(NextRequest{Op: "list", Project: e.name})
	if err != nil || strings.Count(string(reply.Rows), `"status":"running"`) != 3 {
		t.Fatalf("unexpected receipt: %s (%v)", reply.Rows, err)
	}
}

func TestNextNativeHeldGrant(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "busy", true: "cancel"}[cancel], func(t *testing.T) {
			p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			as := &declineTimerInsert{newResultAgentSession("timer done"), make(chan struct{})}
			e := NewEngine("role", midTurnResultAgent{&resultAgent{session: as}}, []Platform{p}, "", LangEnglish)
			defer e.Stop()
			e.next = nativeTestQueue(t)
			key := "test:room"
			session, _ := busySessionWithLiveState(t, e, p, key, as)
			job := &TimerJob{ID: "first", CreatedAt: time.Now(), SessionKey: key, Prompt: "report back", InjectIfBusy: true}
			done := make(chan error, 1)
			go func() { done <- e.ExecuteTimerJob(job) }()
			select {
			case <-as.attempted:
			case <-time.After(5 * time.Second):
				t.Fatal("no injection attempt")
			}
			e.capacityStartCooldown()
			session.Unlock()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("did not wait out cooldown")
			}
			want := "done"
			if cancel {
				cancelCapacityPending(e, func(entry capPendingEntry) bool { return entry.key == key })
				want = "cancelled"
			} else {
				if !session.TryLock() {
					t.Fatal("session still busy")
				}
				e.capacityRecover("ready")
				e.interactiveMu.Lock()
				state := e.interactiveStates[key]
				e.interactiveMu.Unlock()
				e.drainPendingMessages(state, session, e.sessions, key)
				if strings.Join(p.getSent(), "|") != "⏰ report back|timer done" {
					t.Errorf("start notice or response missing: %v", p.getSent())
				}
			}
			reply, err := e.next.Call(NextRequest{Op: "list", Project: e.name})
			if err != nil || !strings.Contains(string(reply.Rows), `"status":"`+want+`"`) {
				t.Fatalf("held timer: %s (%v)", reply.Rows, err)
			}
		})
	}
}
