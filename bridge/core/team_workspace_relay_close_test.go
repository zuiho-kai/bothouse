package core

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// gatedCloseRelaySession is a relay session whose Close waits for release.
type gatedCloseRelaySession struct {
	*blockingRelaySession
	closing chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGatedCloseRelaySession(id string) *gatedCloseRelaySession {
	return &gatedCloseRelaySession{
		blockingRelaySession: newBlockingRelaySession(id),
		closing:              make(chan struct{}),
		release:              make(chan struct{}),
	}
}

func (s *gatedCloseRelaySession) Close() error {
	s.once.Do(func() { close(s.closing) })
	<-s.release
	return s.blockingRelaySession.Close()
}

func waitClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// startGatedRelay runs a relay on discord:ws1 until its prompt is sent. Later
// starts get a session that answers at once.
func startGatedRelay(t *testing.T, stop <-chan struct{}) (*Engine, *scriptedRelayAgent, *gatedCloseRelaySession, <-chan context.Context, <-chan error) {
	t.Helper()
	old := newGatedCloseRelaySession("old-sid")
	ctxs := make(chan context.Context, 1)
	agent := &scriptedRelayAgent{onStart: func(ctx context.Context, call int, _ string) (AgentSession, error) {
		if call == 0 {
			ctxs <- ctx
			return old, nil
		}
		next := newBlockingRelaySession("new-sid")
		next.events <- Event{Type: EventResult, Content: "ok"}
		return next, nil
	}}
	e := NewEngine("peer", agent, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	done := make(chan error, 1)
	go func() {
		_, err := e.handleTrackedRelay(context.Background(), "lead", "discord:ws1", "discord:ws1", "old work",
			agent, e.sessions, "relay:lead:discord:ws1", false, stop, nil)
		done <- err
	}()
	select {
	case <-old.sent:
	case <-time.After(5 * time.Second):
		t.Fatal("relay did not send")
	}
	return e, agent, old, ctxs, done
}

// Engine.Stop must still see a session whose own relay is already closing it,
// or a slow close escapes the budget and the force kill.
func TestStopOwnsRelaySessionThatIsAlreadyClosing(t *testing.T) {
	stop := make(chan struct{})
	e, _, old, _, done := startGatedRelay(t, stop)
	close(stop)
	waitClosed(t, "relay close", old.closing)

	live := e.relaySessions.liveSessions()
	close(old.release)
	<-done
	if len(live) != 1 {
		t.Fatalf("sessions handed to Stop = %d, want the closing one", len(live))
	}
}

// Adapters start their process with this context: cancelling it before Close
// returns kills the process instead of letting it exit cleanly.
func TestWorkspaceResetClosesRelayBeforeCancellingItsContext(t *testing.T) {
	e, _, old, ctxs, done := startGatedRelay(t, nil)
	ctx := <-ctxs
	reset := make(chan int, 1)
	go func() { reset <- e.ResetTeamWorkspaceSessions("discord:ws1") }()
	waitClosed(t, "relay close", old.closing)

	select {
	case <-ctx.Done():
		t.Error("relay context cancelled while the session was still closing")
	case <-time.After(100 * time.Millisecond):
	}
	close(old.release)
	if n := <-reset; n != 1 {
		t.Errorf("reset count = %d, want 1", n)
	}
	if err := <-done; !errors.Is(err, errRelayWorkspaceReset) {
		t.Errorf("old relay error = %v, want %v", err, errRelayWorkspaceReset)
	}
	waitClosed(t, "relay context release", ctx.Done())
}

func TestWorkspaceResetNewRelayDuringSlowCloseStartsClean(t *testing.T) {
	e, agent, old, _, done := startGatedRelay(t, nil)
	reset := make(chan int, 1)
	go func() { reset <- e.ResetTeamWorkspaceSessions("discord:ws1") }()
	waitClosed(t, "relay close", old.closing)

	if _, err := e.HandleRelay(context.Background(), "lead", "discord:ws1", "new work"); err != nil {
		t.Errorf("relay during the slow close: %v", err)
	}
	close(old.release)
	if n := <-reset; n != 1 {
		t.Errorf("reset count = %d, want 1", n)
	}
	<-done
	if got := agent.resumeAt(1); got != "" {
		t.Errorf("new task resumed %q, want a clean context", got)
	}
	if got := e.sessions.GetOrCreateActive("relay:lead:discord:ws1").GetAgentSessionID(); got != "new-sid" {
		t.Errorf("active relay session = %q, want the new task's", got)
	}
}

// Usage import and the /list filter find a session by its past agent IDs.
func TestWorkspaceResetKeepsAgentSessionOwnership(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "sessions", "peer_1.json")
	e := NewEngine("peer", &stubAgent{}, nil, store, LangEnglish)
	t.Cleanup(e.cancel)
	want := map[string]string{
		"discord:ws1":                         "direct-sid",
		"relay:lead:discord:ws1":              "relay-sid",
		"relay:lead:discord:ws1:task:t1:hash": "task-sid",
	}
	for key, id := range want {
		s := e.sessions.GetOrCreateActive(key)
		s.SetAgentSessionID(id+"-earlier", "test")
		s.SetAgentSessionID(id, "test")
	}
	for range 2 {
		e.ResetTeamWorkspaceSessions("discord:ws1")
	}
	known, reloaded := e.sessions.KnownAgentSessionIDs(), NewSessionManager(store).KnownAgentSessionIDs()
	roles := SessionRoles(dir)
	for _, sid := range want {
		for _, id := range []string{sid, sid + "-earlier"} {
			if _, ok := known[id]; !ok {
				t.Errorf("%s is no longer known", id)
			}
			if _, ok := reloaded[id]; !ok {
				t.Errorf("%s is no longer known after a restart", id)
			}
			if roles[id] != "peer" {
				t.Errorf("usage role of %s = %q, want peer", id, roles[id])
			}
		}
	}
}

// A scheduled side run has no agent ID or history until its process answers.
func TestWorkspaceResetKeepsRunningSessions(t *testing.T) {
	e := NewEngine("peer", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	active := e.sessions.GetOrCreateActive("discord:ws1")
	side := e.sessions.NewSideSession("discord:ws1", "cron-1")
	for _, s := range []*Session{active, side} {
		if !s.TryLock() {
			t.Fatal("session busy")
		}
	}
	e.ResetTeamWorkspaceSessions("discord:ws1")
	for name, s := range map[string]*Session{"active": active, "side": side} {
		if e.sessions.FindByID(s.ID) != s {
			t.Errorf("running %s session was dropped by the reset", name)
		}
		s.Unlock()
	}
	e.ResetTeamWorkspaceSessions("discord:ws1")
	if n := len(e.sessions.AllSessions()); n != 1 {
		t.Errorf("sessions after the runs ended and another reset = %d, want 1", n)
	}
}
