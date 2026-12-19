package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// Observe the real queue after its commit and before the caller starts waiting.
type pendingTestQueue struct {
	NextRuntime
	reserved chan NextReply
	after    func()
}

func (q *pendingTestQueue) Call(req NextRequest) (NextReply, error) {
	out, err := q.NextRuntime.Call(req)
	if (req.Op == "enqueue" || req.Op == "defer") && err == nil && out.Run {
		if q.after != nil {
			q.after()
		}
		q.reserved <- out
	}
	return out, err
}

type pendingTestSession struct {
	*resultAgentSession
	started chan string
}

func (s *pendingTestSession) Send(prompt string, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.started <- prompt
	return nil
}

func pendingTestSetup(t *testing.T) (*Engine, *stubCronReplyTargetPlatform, *Session, *pendingTestSession, *pendingTestQueue) {
	t.Helper()
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := &pendingTestSession{newResultAgentSession(""), make(chan string, 3)}
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	q := &pendingTestQueue{NextRuntime: nativeTestQueue(t), reserved: make(chan NextReply, 3)}
	t.Cleanup(func() { _ = e.Stop() })
	BindNextRuntime(e, q)
	session, _ := busySessionWithLiveState(t, e, p, "test:room", as)
	return e, p, session, as, q
}

type pendingTestRow struct {
	ID, Status string
	Usage      struct{ Input, Output int }
}

func (q *pendingTestQueue) row(t *testing.T, id, status string) pendingTestRow {
	t.Helper()
	reply, err := q.Call(NextRequest{Op: "list", Project: "role"})
	var rows []pendingTestRow
	if err != nil || json.Unmarshal(reply.Rows, &rows) != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Status != status {
		t.Fatalf("want one %s row with id %s, got %s (%v)", status, id, reply.Rows, err)
	}
	return rows[0]
}

func TestNextScheduledBusyWaitsForCompletion(t *testing.T) {
	e, p, session, as, q := pendingTestSetup(t)
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := &CronJob{ID: "digest", Project: "role", SessionKey: "test:room", Prompt: "daily digest", Enabled: true, CronExpr: "0 1 * * *"}
	if err = store.Add(job); err != nil {
		t.Fatal(err)
	}
	cs := NewCronScheduler(store)
	cs.SetDefaultSilent(true)
	cs.RegisterEngine("role", e)
	e.SetCronScheduler(cs)
	defer cs.Stop()
	done := make(chan struct{})
	go func() { cs.runJob(job, false); close(done) }()
	assertPending := func() {
		t.Helper()
		select {
		case <-done:
			t.Fatal("scheduler returned before the model finished")
		default:
		}
		if !store.Get(job.ID).LastRun.IsZero() || len(p.getSent()) != 0 {
			t.Fatal("reported success before the model finished")
		}
	}
	var ticket NextReply
	select {
	case ticket = <-q.reserved:
	case <-done:
		t.Fatal("scheduler returned without reserving the busy turn")
	case <-time.After(5 * time.Second):
		t.Fatal("job not reserved")
	}
	assertPending()
	q.row(t, ticket.ID, "queued")
	if len(as.started) != 0 {
		t.Fatal("CLI started on a busy session")
	}
	session.Unlock()
	select {
	case prompt := <-as.started:
		if !strings.Contains(prompt, job.Prompt) {
			t.Fatalf("wrong prompt %q", prompt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CLI did not start")
	}
	assertPending()
	q.row(t, ticket.ID, "running")
	as.events <- Event{Type: EventResult, Content: "digest done", Done: true, UsageKnown: true, InputTokens: 11, OutputTokens: 3}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("scheduler did not receive completion")
	}
	ended := store.Get(job.ID)
	if ended.LastRun.IsZero() || ended.LastError != "" || len(as.started) != 0 || strings.Join(p.getSent(), "|") != "digest done" {
		t.Fatalf("completion: %v, %q, extra calls=%d, messages=%v", ended.LastRun, ended.LastError, len(as.started), p.getSent())
	}
	if usage := q.row(t, ticket.ID, "done").Usage; usage.Input != 11 || usage.Output != 3 {
		t.Fatalf("usage on the scheduled turn: %+v", usage)
	}
}

func TestNextScheduledBusyTimer(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "releaseDuringEnqueue", true: "retire"}[cancel], func(t *testing.T) {
			e, _, session, as, q := pendingTestSetup(t)
			if !cancel {
				q.after = session.UnlockWithoutUpdate
			}
			stop := make(chan struct{})
			job := &TimerJob{ID: "timer", SessionKey: "test:room", Prompt: "daily digest", Mute: true, waitStop: stop}
			done := make(chan error, 1)
			go func() { done <- e.ExecuteTimerJob(job) }()
			var ticket NextReply
			select {
			case ticket = <-q.reserved:
			case <-time.After(5 * time.Second):
				t.Fatal("timer not reserved")
			}
			if cancel {
				close(stop)
			} else {
				select {
				case <-as.started:
					as.events <- Event{Type: EventResult, Content: "timer done", Done: true}
				case <-time.After(5 * time.Second):
					t.Fatal("timer missed session release during enqueue")
				}
			}
			select {
			case err := <-done:
				if cancel {
					if !errors.Is(err, context.Canceled) || !session.Busy() || len(as.started) != 0 {
						t.Fatalf("cancelled busy timer: %v, busy=%v, calls=%d", err, session.Busy(), len(as.started))
					}
					session.Unlock()
					q.row(t, ticket.ID, "cancelled")
				} else {
					if err != nil || session.Busy() || len(as.started) != 0 {
						t.Fatalf("unlocked during enqueue: %v, busy=%v, calls=%d", err, session.Busy(), len(as.started))
					}
					q.row(t, ticket.ID, "done")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timer missed session release or cancellation")
			}
		})
	}
}

func TestNextScheduledCronSpendCap(t *testing.T) {
	e, p, _, w, spend := spendStopFixture(t, TurnTriggerCron)
	e.next = &nativeTurnQueue{}
	e.forgetScheduledTurn(w.id, w.iKey)
	e.noteScheduledTurn(w.id+":first", "test:another-session")
	e.noteScheduledTurn(w.id+":second", w.iKey)
	spend(40_000)
	if e.checkTurnSpend(w) || takeTurnSpendStop(e, w.iKey) == nil || len(p.getSent()) != 0 {
		t.Fatalf("the scheduler must report the stopped run exactly once, messages=%v", p.getSent())
	}
	if takeTurnSpendStop(e, "test:another-session") != nil {
		t.Fatal("spend stop leaked to another invocation")
	}
}

func TestNextScheduledStartNoticeOnce(t *testing.T) {
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newCapModeSession("cron result", "timer result")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	at := time.Now()
	cron := &CronJob{ID: "digest", SessionKey: "test:room", Prompt: "daily digest", scheduledAt: at}
	timer := &TimerJob{ID: "review", SessionKey: "test:room", Prompt: "daily review", CreatedAt: at}
	for _, run := range []func() error{
		func() error { return e.ExecuteCronJob(cron) },
		func() error { return e.ExecuteTimerJob(timer) },
	} {
		p.clearSent()
		if err := run(); err != nil {
			t.Fatal(err)
		}
		if err := run(); !errors.Is(err, errScheduledCompleted) {
			t.Fatalf("replayed occurrence: %v", err)
		}
		if sent := p.getSent(); len(sent) != 2 || !strings.HasPrefix(sent[0], "⏰ ") || !strings.HasSuffix(sent[1], " result") {
			t.Errorf("want one notice followed by one answer, got %v", sent)
		}
	}
}

func TestNextScheduledInjectOnce(t *testing.T) {
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newResultAgentSession("timer done")
	e := NewEngine("role", midTurnResultAgent{&resultAgent{session: as}}, []Platform{p}, "", LangEnglish)
	defer e.cancel()
	q := nativeTestQueue(t)
	e.next = q
	key := "test:room"
	session, state := busySessionWithLiveState(t, e, p, key, as)
	defer session.Unlock()
	job := &TimerJob{ID: "first", CreatedAt: time.Now(), SessionKey: key, Prompt: "report back", InjectIfBusy: true}
	if err := e.ExecuteTimerJob(job); err != nil {
		t.Fatal(err)
	}
	if err := e.ExecuteTimerJob(job); !errors.Is(err, errScheduledCompleted) {
		t.Errorf("replay of injected timer: %v", err)
	}
	e.next = offlineNext{}
	job.ID = "offline"
	if err := e.ExecuteTimerJob(job); !errors.Is(err, errNextUnavailable) {
		t.Errorf("offline timer: %v", err)
	}
	out, err := q.Call(NextRequest{Op: "list", Project: e.name})
	if err != nil || strings.Count(string(out.Rows), `"status":"done"`) != 1 || len(as.sentPrompts) != 1 || len(state.injectedReplyCtxs) != 1 || len(p.getSent()) != 1 || len(state.pendingMessages) != 0 || !session.Busy() {
		t.Fatalf("injected %d times, notices=%v, rows=%s (%v)", len(as.sentPrompts), p.getSent(), out.Rows, err)
	}
}

type declineTimerInsert struct {
	*resultAgentSession
	attempted chan struct{}
}

func (s *declineTimerInsert) SendMidTurn(string, string, []ImageAttachment, []FileAttachment) error {
	close(s.attempted)
	return errors.New("already closing")
}

func TestNextScheduledInjectDeclinedKeepsGrant(t *testing.T) {
	for _, handover := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "handover"}[handover], func(t *testing.T) {
			p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			as := &declineTimerInsert{newResultAgentSession("timer done"), make(chan struct{})}
			e := NewEngine("role", midTurnResultAgent{&resultAgent{session: as}}, []Platform{p}, "", LangEnglish)
			defer e.cancel()
			q := &pendingTestQueue{NextRuntime: nativeTestQueue(t), reserved: make(chan NextReply, 1)}
			e.next = q
			key := "test:room"
			session, _ := busySessionWithLiveState(t, e, p, key, as)
			stop := make(chan struct{})
			job := &TimerJob{ID: "first", CreatedAt: time.Now(), SessionKey: key, Prompt: "report back", InjectIfBusy: true, waitStop: stop, handover: stop}
			done := make(chan error, 1)
			go func() { done <- e.ExecuteTimerJob(job) }()
			var ticket NextReply
			select {
			case ticket = <-q.reserved:
			case err := <-done:
				t.Fatalf("declined insert returned without waiting: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("declined insert never queued")
			}
			if ticket.Revision != 2 {
				t.Fatalf("stale grant after decline: %+v", ticket)
			}
			q.row(t, ticket.ID, "queued")
			if handover {
				close(stop)
			} else {
				session.Unlock()
			}
			select {
			case err := <-done:
				if handover {
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("retiring turn: %v", err)
					}
					q.row(t, ticket.ID, "interrupted")
					session.Unlock()
					job.waitStop, job.handover = nil, nil
					err = e.ExecuteTimerJob(job)
				}
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("declined insert did not resume")
			}
			q.row(t, ticket.ID, "done")
			if len(as.sentPrompts) != 1 || strings.Join(p.getSent(), "|") != "⏰ report back|timer done" {
				t.Fatalf("declined insert: %d calls, messages=%v", len(as.sentPrompts), p.getSent())
			}
		})
	}
}

type lostTimerAck struct {
	*resultAgentSession
	attempts int
}

func (s *lostTimerAck) SendMidTurn(string, string, []ImageAttachment, []FileAttachment) error {
	s.attempts++
	return ErrMidTurnUnconfirmed
}

func TestNextTimerUnconfirmedInjectDoesNotResend(t *testing.T) {
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := &lostTimerAck{resultAgentSession: newResultAgentSession("unexpected follow-up")}
	e := NewEngine("role", midTurnResultAgent{&resultAgent{session: as}}, []Platform{p}, "", LangEnglish)
	defer e.cancel()
	q := &pendingTestQueue{NextRuntime: nativeTestQueue(t), reserved: make(chan NextReply, 1)}
	e.next = q
	session, _ := busySessionWithLiveState(t, e, p, "test:room", as)
	q.after = session.Unlock
	job := &TimerJob{ID: "first", SessionKey: "test:room", CreatedAt: time.Now(), Prompt: "report back", InjectIfBusy: true}
	first := e.ExecuteTimerJob(job)
	replay := e.ExecuteTimerJob(job)
	out, err := q.Call(NextRequest{Op: "list", Project: e.name})
	if !errors.Is(first, ErrMidTurnUnconfirmed) || !errors.Is(replay, errScheduledDuplicate) || err != nil || !strings.Contains(string(out.Rows), "delivery_unconfirmed") || as.attempts != 1 || len(as.sentPrompts) != 0 || len(p.getSent()) != 0 || !session.Busy() {
		t.Fatalf("first=%v replay=%v attempts=%d extra calls=%d rows=%s", first, replay, as.attempts, len(as.sentPrompts), out.Rows)
	}
	// The ordinary gate still treats a mid-turn error as a refusal.
	if e.injectIntoRunningTurn(job.SessionKey, "ordinary message", nil, nil, nil) {
		t.Fatal("ordinary insert changed its fallback")
	}
	session.Unlock()
}
