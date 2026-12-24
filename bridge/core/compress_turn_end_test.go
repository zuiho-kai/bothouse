package core

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type strictCompressAgent struct {
	mu       sync.Mutex
	cmd      string
	starts   []string
	sessions []*strictCompressSession
	autoResp string
	// strictErr makes StartSessionStrict fail.
	strictErr error
}

func (a *strictCompressAgent) Name() string            { return "strict-compress" }
func (a *strictCompressAgent) CompressCommand() string { return a.cmd }
func (a *strictCompressAgent) SupportsStrictResume() bool {
	return true
}
func (a *strictCompressAgent) StartSession(_ context.Context, id string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts = append(a.starts, id)
	sid := id
	if sid == "" {
		sid = "conv-1"
	}
	s := &strictCompressSession{
		id:       sid,
		events:   make(chan Event, 8),
		autoResp: a.autoResp,
	}
	s.alive.Store(true)
	a.sessions = append(a.sessions, s)
	return s, nil
}
func (a *strictCompressAgent) StartSessionStrict(ctx context.Context, id string) (AgentSession, error) {
	if a.strictErr != nil {
		return nil, a.strictErr
	}
	return a.StartSession(ctx, id)
}
func (a *strictCompressAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) {
	return nil, nil
}
func (a *strictCompressAgent) Stop() error { return nil }

func (a *strictCompressAgent) snapshot() ([]string, []*strictCompressSession) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.starts...), append([]*strictCompressSession(nil), a.sessions...)
}

type strictCompressSession struct {
	id       string
	events   chan Event
	alive    atomic.Bool
	closed   atomic.Bool
	autoResp string

	mu    sync.Mutex
	sends []string
}

func (s *strictCompressSession) Send(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sends = append(s.sends, prompt)
	s.mu.Unlock()
	if s.autoResp != "" {
		s.events <- Event{Type: EventResult, Content: s.autoResp, Done: true}
	}
	return nil
}
func (s *strictCompressSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *strictCompressSession) Events() <-chan Event                             { return s.events }
func (s *strictCompressSession) CurrentSessionID() string                         { return s.id }
func (s *strictCompressSession) Alive() bool                                      { return s.alive.Load() }
func (s *strictCompressSession) Close() error {
	s.alive.Store(false)
	s.closed.Store(true)
	return nil
}
func (s *strictCompressSession) PrepareResumed(string) error { return nil }
func (s *strictCompressSession) SendResumed(prompt, id string, images []ImageAttachment, files []FileAttachment, _ string) error {
	return s.Send(prompt, id, images, files)
}
func (s *strictCompressSession) sendCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sends...)
}

type strictNativeAgent struct {
	*compactingAgent
}

func (strictNativeAgent) SupportsStrictResume() bool { return true }
func (a strictNativeAgent) StartSessionStrict(ctx context.Context, id string) (AgentSession, error) {
	return a.StartSession(ctx, id)
}

func TestCmdCompress_ResumesStrictResumeAgentAfterIdleClose(t *testing.T) {
	agent := &strictCompressAgent{cmd: "/compact", autoResp: "ok"}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	key := "test:chat:u1"
	runTurnLifetimeTurn(t, e, agent, key)
	waitForInteractiveStateRemoved(t, e, key)

	p.clearSent()
	e.cmdCompress(p, &Message{SessionKey: key, Platform: "test", UserID: "u1", Content: "/compress", ReplyCtx: "rc"})

	waitFor(t, "compress completed and session idle", func() bool {
		_, sessions := agent.snapshot()
		return len(sessions) == 2 && sessions[1].closed.Load() && !e.sessions.GetOrCreateActive(key).Busy()
	})
	waitForInteractiveStateRemoved(t, e, key)

	starts, sessions := agent.snapshot()
	if starts[1] != "conv-1" {
		t.Fatalf("resumed session ID = %q, want conv-1", starts[1])
	}
	if got := sessions[1].sendCalls(); len(got) != 1 || got[0] != "/compact" {
		t.Fatalf("resumed session sends = %v, want [/compact]", got)
	}
	sent := strings.Join(p.getSent(), "\n")
	if !strings.Contains(sent, e.i18n.T(MsgCompressing)) || !strings.Contains(sent, "ok") {
		t.Fatalf("unexpected replies: %v", p.getSent())
	}
}

func TestCmdCompress_NoStateNoSessionID_RepliesNoSession(t *testing.T) {
	agent := &strictCompressAgent{cmd: "/compact", autoResp: "ok"}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	e.cmdCompress(p, &Message{SessionKey: "test:chat:empty", Platform: "test", UserID: "u1", Content: "/compress", ReplyCtx: "rc"})

	sent := strings.Join(p.getSent(), "\n")
	if !strings.Contains(sent, e.i18n.T(MsgCompressNoSession)) {
		t.Fatalf("expected MsgCompressNoSession, got %v", p.getSent())
	}
	starts, _ := agent.snapshot()
	if len(starts) != 0 {
		t.Fatalf("unexpected StartSession calls: %v", starts)
	}
}

func TestCmdCompress_StrictResumeFailureKeepsBinding(t *testing.T) {
	agent := &strictCompressAgent{cmd: "/compact", autoResp: "ok"}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	key := "test:chat:strict-fail"
	runTurnLifetimeTurn(t, e, agent, key)
	waitForInteractiveStateRemoved(t, e, key)

	agent.mu.Lock()
	agent.strictErr = errors.New("transcript missing")
	agent.mu.Unlock()
	p.clearSent()
	e.cmdCompress(p, &Message{SessionKey: key, Platform: "test", UserID: "u1", Content: "/compress", ReplyCtx: "rc"})

	session := e.sessions.GetOrCreateActive(key)
	waitFor(t, "compress start failure released the session", func() bool {
		return !session.Busy() && strings.Contains(strings.Join(p.getSent(), "\n"), "transcript missing")
	})
	if starts, _ := agent.snapshot(); len(starts) != 1 {
		t.Fatalf("StartSession calls = %v, want only the first turn (no fresh fallback)", starts)
	}
	if got := session.GetAgentSessionID(); got != "conv-1" {
		t.Fatalf("saved agent session ID = %q, want conv-1", got)
	}
}

func TestCmdCompress_NonStrictAgentWithoutLiveStateRepliesNoSession(t *testing.T) {
	agent := &stubCompressorAgent{cmd: "/compact"}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	key := "test:chat:non-strict"
	e.sessions.GetOrCreateActive(key).SetAgentSessionID("conv-1", agent.Name())
	e.cmdCompress(p, &Message{SessionKey: key, Platform: "test", UserID: "u1", Content: "/compress", ReplyCtx: "rc"})

	if sent := strings.Join(p.getSent(), "\n"); !strings.Contains(sent, e.i18n.T(MsgCompressNoSession)) {
		t.Fatalf("expected MsgCompressNoSession, got %v", p.getSent())
	}
}

func TestAutoCompress_CommandAgentRespectsMinGapAcrossTurnEndClose(t *testing.T) {
	agent := &strictCompressAgent{cmd: "/compact", autoResp: "ok"}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetAutoCompressConfig(true, 4, 30*time.Minute)

	key := "test:chat:gap"
	sess := e.sessions.GetOrCreateActive(key)
	sess.AddHistory("user", strings.Repeat("long context ", 20))

	runTurnLifetimeTurn(t, e, agent, key)
	waitForInteractiveStateRemoved(t, e, key)

	runTurnLifetimeTurn(t, e, agent, key)
	waitForInteractiveStateRemoved(t, e, key)

	_, sessions := agent.snapshot()
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(sessions))
	}
	first := sessions[0].sendCalls()
	if len(first) != 2 || first[1] != "/compact" {
		t.Fatalf("turn 1 sends = %v, want [hi /compact]", first)
	}
	second := sessions[1].sendCalls()
	if len(second) != 1 || strings.Contains(second[0], "/compact") {
		t.Fatalf("turn 2 sends = %v, want single non-compact prompt (min_gap must suppress repeat /compact)", second)
	}
}

func TestAutoCompress_CommandAgentUsesStateAgent(t *testing.T) {
	// Engine default agent does not implement ContextCompressor, while the
	// turn's bound workspace agent does.
	p := &stubPlatformEngine{n: "test"}
	sess := newQueuingSession("auto-compress-ws")
	wsAgent := &stubCompressorAgent{cmd: "/ws-compact"}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetAutoCompressConfig(true, 4, 0)

	key := "/ws:test:user1"
	state := &interactiveState{
		agent:        wsAgent,
		agentSession: sess,
		platform:     p,
		replyCtx:     "ctx",
	}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()

	session := e.sessions.GetOrCreateActive(key)
	session.AddHistory("user", "hello world")

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.processInteractiveEvents(state, session, e.sessions, key, "msg1", time.Now(), func() {}, nil, nil)
	}()
	sess.events <- Event{Type: EventResult, Content: "response", Done: true}

	waitFor(t, "/ws-compact sent using state.agent", func() bool {
		sess.sendMu.Lock()
		defer sess.sendMu.Unlock()
		return len(sess.sendCalls) > 0 && sess.sendCalls[len(sess.sendCalls)-1] == "/ws-compact"
	})
	sess.events <- Event{Type: EventResult, Done: true}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("processInteractiveEvents did not exit after compress result")
	}
}

func TestAutoCompressNative_FastIdleCloseDoesNotDropCompaction(t *testing.T) {
	for i := 0; i < 40; i++ {
		as := newCountingResultSession()
		base := newCompactingAgent(as)
		agent := strictNativeAgent{base}
		p := &stubPlatformEngine{n: "test"}
		e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
		e.SetAutoCompressConfig(true, 4, 30*time.Minute)

		key := "test:auto-native-race"
		s := e.sessions.GetOrCreateActive(key)
		s.SetAgentSessionID("thread-1", agent.Name())
		s.AddHistory("user", strings.Repeat("long context ", 50))

		runAutoNativeTurn(t, e, p, key, "hello")

		select {
		case <-base.called:
			base.release <- nil
			waitFor(t, "session idle", func() bool { return !e.sessions.GetOrCreateActive(key).Busy() })
		case <-time.After(1 * time.Second):
			_ = e.Stop()
			t.Fatalf("iteration %d: native auto-compact was dropped by fast turn-end idle close", i)
		}
		_ = e.Stop()
	}
}

func TestAutoCompressNative_DeferredIdleCloseRunsWhenSkipped(t *testing.T) {
	as := newCountingResultSession()
	base := newCompactingAgent(as)
	agent := strictNativeAgent{base}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetAutoCompressConfig(true, 4, 30*time.Minute)

	key := "test:auto-native-skip-close"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("counting", agent.Name())
	e.interactiveMu.Lock()
	e.autoCompressAt = map[string]time.Time{key: time.Now()}
	state := &interactiveState{
		agent:          agent,
		agentSession:   as,
		platform:       p,
		replyCtx:       "rc",
		autoCompactDue: true,
	}
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()

	e.applyPendingAutoCompact(key, key, s, e.sessions, agent, "")
	assertNoNativeCompact(t, base)
	waitForInteractiveStateRemoved(t, e, key)
}

func TestAutoCompressNative_DrainDefersIdleCloseUntilCompactCheck(t *testing.T) {
	as := newCountingResultSession()
	base := newCompactingAgent(as)
	agent := strictNativeAgent{base}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	key := "test:auto-native-defer-close"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("counting", agent.Name())
	if !s.TryLock() {
		t.Fatal("session busy")
	}
	state := &interactiveState{
		agent:          agent,
		agentSession:   as,
		platform:       p,
		replyCtx:       "rc",
		autoCompactDue: true,
	}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()

	if !e.drainPendingMessages(state, s, e.sessions, key) {
		t.Fatal("expected drainPendingMessages to unlock session")
	}
	time.Sleep(50 * time.Millisecond)
	e.interactiveMu.Lock()
	got := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if got != state {
		t.Fatal("drainPendingMessages closed and removed state while autoCompactDue was pending")
	}
	e.applyPendingAutoCompact(key, key, s, e.sessions, agent, "")
	waitCompactCall(t, base)
	base.release <- nil
	waitFor(t, "session idle", func() bool { return !e.sessions.GetOrCreateActive(key).Busy() })
}

func TestRunCompress_ReleasesClaimAndSchedulesIdleCloseOnEarlyReturn(t *testing.T) {
	agent := &strictCompressAgent{cmd: "", autoResp: "ok"}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	key := "test:chat:early-return"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("conv-1", agent.Name())
	as, err := agent.StartSession(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if !s.TryLock() {
		t.Fatal("session busy")
	}
	state := &interactiveState{
		agent:          agent,
		agentSession:   as,
		processClaimed: true,
		platform:       p,
		replyCtx:       "rc",
	}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()

	e.runCompress(state, s, e.sessions, key, p, "rc", false)
	if s.Busy() {
		t.Fatal("session lock not released on early return")
	}
	state.mu.Lock()
	claimed := state.processClaimed
	state.mu.Unlock()
	if claimed {
		t.Fatal("processClaimed left true on early return")
	}
	waitForInteractiveStateRemoved(t, e, key)
}

func TestAutoCompressNative_DrainOrphanedQueueRunsPendingCompact(t *testing.T) {
	as := newCountingResultSession()
	base := newCompactingAgent(as)
	agent := strictNativeAgent{base}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetAutoCompressConfig(true, 4, 30*time.Minute)

	key := "test:auto-native-orphan"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("counting", agent.Name())
	s.AddHistory("user", strings.Repeat("long context ", 50))
	if !s.TryLock() {
		t.Fatal("session busy")
	}
	state := &interactiveState{
		agent:          agent,
		agentSession:   as,
		platform:       p,
		replyCtx:       "rc",
		autoCompactDue: true,
	}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()

	e.drainOrphanedQueue(s, e.sessions, key, agent, "")
	waitCompactCall(t, base)
	base.release <- nil
	waitFor(t, "session idle", func() bool { return !e.sessions.GetOrCreateActive(key).Busy() })
}
