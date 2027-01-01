package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// undeliveredRig runs one conversation on a backend that leaves mid-turn input unread.
func undeliveredRig(t *testing.T, p Platform, key string) (*Engine, *Session, *stubUndeliveredMidTurnSession, *interactiveState) {
	t.Helper()
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	session := e.sessions.GetOrCreateActive(key)
	as := newStubUndeliveredMidTurnSession("native-1")
	state := &interactiveState{agentSession: as, platform: p, replyCtx: "turn-ctx"}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()
	return e, session, as, state
}

func injectPerson(t *testing.T, e *Engine, p Platform, s *Session, key, id string) {
	t.Helper()
	msg := &Message{SessionKey: key, Platform: "test", MessageID: id, UserID: "u1", Content: "status?", ReplyCtx: id + "-ctx"}
	if res := injectOrHold(e, p, s, msg, key, msg.Content, nil, nil); res != injectSent {
		t.Fatalf("injectOrHold = %v, want injectSent", res)
	}
}

// A turn can end normally with a message still unread (its Stop hook failed or never ran).
// Settling that turn must not forget who sent it.
func TestMidTurnUndeliveredNotifiedAfterTurnSettled(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	key := "test:undelivered-after-settle"
	e, session, as, state := undeliveredRig(t, p, key)
	injectPerson(t, e, p, session, key, "m-late")

	as.events <- Event{Type: EventResult, Content: "Turn answer.", Done: true}
	e.processInteractiveEvents(state, session, e.sessions, key, "m-first", time.Now(), nil, nil, nil)
	e.cleanupInteractiveState(key, state)

	n := 0
	for _, s := range p.getSent() {
		if strings.Contains(s, "not delivered") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("undelivered notices = %d, want 1; sent=%q", n, p.getSent())
	}
}

// lockProbePlatform records whether the engine-wide state lock can be taken while Send runs.
type lockProbePlatform struct {
	stubPlatformEngine
	e    *Engine
	free chan bool
}

func (p *lockProbePlatform) Send(ctx context.Context, replyCtx any, content string) error {
	ok := false
	for deadline := time.Now().Add(time.Second); !ok && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if ok = p.e.interactiveMu.TryLock(); ok {
			p.e.interactiveMu.Unlock()
		}
	}
	p.free <- ok
	return p.stubPlatformEngine.Send(ctx, replyCtx, content)
}

// Recycling a mismatched session closes it under interactiveMu; the notice is platform I/O and
// must not run under that lock, or one slow chat blocks every conversation of the engine.
func TestMidTurnUndeliveredNoticeOnRecycleDoesNotHoldEngineLock(t *testing.T) {
	p := &lockProbePlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, free: make(chan bool, 4)}
	key := "test:undelivered-recycle"
	e, session, _, _ := undeliveredRig(t, p, key)
	p.e = e
	injectPerson(t, e, p, session, key, "m-recycle")
	session.SetAgentSessionID("native-2", "stub") // the live process no longer matches

	e.getOrCreateInteractiveStateWith(key, p, "next-ctx", session, e.sessions, nil, key)

	select {
	case free := <-p.free:
		if !free {
			t.Fatal("undelivered notice was sent while holding interactiveMu")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no undelivered notice after recycle")
	}
}

// A timer folded into the turn has no sender to ask for a resend, and a bridge note has no reply
// context at all; neither may tell the chat that "the inserted message" needs resending.
func TestMidTurnUndeliveredInternalInputDoesNotAskForResend(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	key := "test:undelivered-internal"
	e, _, _, state := undeliveredRig(t, p, key)
	if res, err := injectWithReceipt(e, nil, key, preTurnInput{content: "scheduled prompt", replyCtx: "timer-ctx"}); res != injectSent {
		t.Fatalf("timer inject = %v, %v", res, err)
	}
	if !e.injectIntoRunningTurn(key, "bridge note", nil, nil, nil) {
		t.Fatal("bridge note not injected")
	}
	e.cleanupInteractiveState(key, state)
	if sent := p.getSent(); len(sent) != 0 {
		t.Fatalf("internal mid-turn input was reported to the chat: %q", sent)
	}
}

// A person's insert decides what the chat sees, not what the task follow-up records.
func TestHumanMidTurnInjectStillRecordsFollowEvent(t *testing.T) {
	text := "下一步：核对构建结果\n执行人：复核者\n检查时间：22:57"
	r, job, _ := sideSessionGoalReviewRig(t, text)
	e := r.roles["longniang"]
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	p := &stubPlatformEngine{n: "discord"}
	key := "discord:123"
	session := e.sessions.GetOrCreateActive(key)
	as := newControllableSession("follow-human")
	state := &interactiveState{agentSession: as, platform: p, replyCtx: "sched-ctx", turnScheduled: true, currentJobID: job.ID}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()
	injectPerson(t, e, p, session, key, "m-follow")

	as.events <- Event{Type: EventResult, Content: text, Done: true}
	e.processInteractiveEvents(state, session, e.sessions, key, "m-sched", time.Now(), nil, nil, nil)

	if sent := strings.Join(p.getSent(), "\n"); !strings.Contains(sent, "核对构建结果") {
		t.Fatalf("reply to the inserted message was suppressed: %q", sent)
	}
	if rec := r.record(job.ReplyBoard); rec.Plan != "核对构建结果" || rec.Pending != "" {
		t.Fatalf("follow-up not recorded: plan=%q pending=%q", rec.Plan, rec.Pending)
	}
}

// unreadInboxSession accepts mid-turn input until Close and never reads any of it.
type unreadInboxSession struct {
	*controllableAgentSession
	mu     sync.Mutex
	closed bool
	unread []string
}

func (s *unreadInboxSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed
}

func (s *unreadInboxSession) SendMidTurn(_, id string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session is closed")
	}
	s.unread = append(s.unread, id)
	return nil
}

func (s *unreadInboxSession) CancelTurn() error { return errors.New("cannot cancel a single turn") }

func (s *unreadInboxSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *unreadInboxSession) DrainUndeliveredMidTurn() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := s.unread
	s.unread = nil
	return ids
}

// Inserts racing a stop and a cleanup: every accepted one is reported exactly once, on its own
// reply context, and a refused one (queued by the caller) is never reported.
func TestMidTurnUndeliveredConcurrentInsertAndClose(t *testing.T) {
	const rounds, inserts = 60, 8
	for round := 0; round < rounds; round++ {
		p := &ctxRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, got: map[string]int{}}
		key := "test:undelivered-concurrent"
		e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
		session := e.sessions.GetOrCreateActive(key)
		state := &interactiveState{platform: p, replyCtx: "turn-ctx",
			agentSession: &unreadInboxSession{controllableAgentSession: newControllableSession("native")}}
		e.interactiveMu.Lock()
		e.interactiveStates[key] = state
		e.interactiveMu.Unlock()

		accepted := make([]bool, inserts)
		start := make(chan struct{})
		var wg sync.WaitGroup
		run := func(f func()) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				f()
			}()
		}
		for i := range accepted {
			run(func() {
				id := fmt.Sprintf("m-%d", i)
				msg := &Message{SessionKey: key, Platform: "test", MessageID: id, UserID: "u1", Content: "status?", ReplyCtx: id}
				accepted[i] = injectOrHold(e, p, session, msg, key, msg.Content, nil, nil) == injectSent
			})
		}
		run(func() { e.stopInteractiveStateWithQueue(key, state, true, true) })
		run(func() { e.cleanupInteractiveState(key, state) })
		close(start)
		wg.Wait()

		want := map[string]int{}
		for i, ok := range accepted {
			if ok {
				want[fmt.Sprintf("m-%d", i)] = 1
			}
		}
		// A stop closes the session in the background.
		for deadline := time.Now().Add(3 * time.Second); p.total() < len(want) && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		e.cancel()
		p.mu.Lock()
		if fmt.Sprint(p.got) != fmt.Sprint(want) {
			t.Fatalf("round %d: notices %v, accepted %v", round, p.got, want)
		}
		p.mu.Unlock()
	}
}

type ctxRecordingPlatform struct {
	stubPlatformEngine
	got map[string]int
}

func (p *ctxRecordingPlatform) Send(_ context.Context, replyCtx any, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got[fmt.Sprint(replyCtx)]++
	return nil
}

func (p *ctxRecordingPlatform) total() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.got)
}
