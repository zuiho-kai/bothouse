package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type recycleTestAgent struct {
	mu        sync.Mutex
	starts    []string
	sessions  []*recycleTestSession
	holdFirst chan struct{}
	firstSent chan struct{}
}

func (a *recycleTestAgent) Name() string { return "recycle-stub" }

func (a *recycleTestAgent) StartSession(_ context.Context, sessionID string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts = append(a.starts, sessionID)
	convID := sessionID
	if convID == "" {
		convID = fmt.Sprintf("conv-%d", len(a.starts))
	}
	s := &recycleTestSession{
		agent:  a,
		num:    len(a.starts),
		convID: convID,
		events: make(chan Event, 16),
	}
	s.alive.Store(true)
	a.sessions = append(a.sessions, s)
	return s, nil
}

func (a *recycleTestAgent) ListSessions(_ context.Context) ([]AgentSessionInfo, error) {
	return nil, nil
}
func (a *recycleTestAgent) Stop() error { return nil }

type recycleTestSession struct {
	agent        *recycleTestAgent
	num          int
	convID       string
	events       chan Event
	alive        atomic.Bool
	needsRecycle atomic.Bool
	closed       atomic.Bool
	mu           sync.Mutex
	sent         []string
}

var _ SessionRecycleChecker = (*recycleTestSession)(nil)

func (s *recycleTestSession) Send(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sent = append(s.sent, prompt)
	callIdx := len(s.sent)
	s.mu.Unlock()

	if s.num == 1 && callIdx == 1 && s.agent.holdFirst != nil {
		if s.agent.firstSent != nil {
			select {
			case <-s.agent.firstSent:
			default:
				close(s.agent.firstSent)
			}
		}
		go func() {
			<-s.agent.holdFirst
			s.events <- Event{Type: EventResult, Content: fmt.Sprintf("s%d:%s", s.num, strings.TrimSpace(prompt)), SessionID: s.convID, Done: true}
		}()
		return nil
	}
	s.events <- Event{Type: EventResult, Content: fmt.Sprintf("s%d:%s", s.num, strings.TrimSpace(prompt)), SessionID: s.convID, Done: true}
	return nil
}

func (s *recycleTestSession) RespondPermission(_ string, _ PermissionResult) error { return nil }
func (s *recycleTestSession) Events() <-chan Event                                 { return s.events }
func (s *recycleTestSession) CurrentSessionID() string                             { return s.convID }
func (s *recycleTestSession) Alive() bool                                          { return s.alive.Load() }
func (s *recycleTestSession) NeedsRecycle() bool                                   { return s.needsRecycle.Load() }
func (s *recycleTestSession) Close() error {
	s.alive.Store(false)
	s.closed.Store(true)
	return nil
}

func (s *recycleTestSession) sentPrompts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

func TestGetOrCreateInteractiveStateWith_RecyclesIdleSessionAndResumes(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	agent := &recycleTestAgent{}
	e := NewEngine("test", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.Stop() })

	key := "test:recycle-idle"
	sess := e.sessions.GetOrCreateActive(key)
	state1 := e.getOrCreateInteractiveStateWith(key, p, "ctx1", sess, e.sessions, nil, "")
	if state1.agentSession == nil {
		t.Fatalf("first session failed: %s", state1.startErr)
	}
	s1 := agent.sessions[0]
	if sess.GetAgentSessionID() != "conv-1" {
		t.Fatalf("saved conversation ID = %q, want conv-1", sess.GetAgentSessionID())
	}

	// Without recycle requested, the idle session is reused.
	reused := e.getOrCreateInteractiveStateWith(key, p, "ctx2", sess, e.sessions, nil, "")
	if reused != state1 || len(agent.starts) != 1 || s1.closed.Load() {
		t.Fatalf("idle session unexpectedly recycled: same=%v starts=%v closed=%v", reused == state1, agent.starts, s1.closed.Load())
	}

	// Queue a pending message on state1, enable approveAll, and mark s1 as needing recycle while Alive() stays true.
	state1.mu.Lock()
	state1.approveAll = true
	state1.pendingMessages = append(state1.pendingMessages, queuedMessage{platform: p, replyCtx: "ctx-q", content: "keep-me"})
	state1.mu.Unlock()
	s1.needsRecycle.Store(true)
	if !s1.Alive() {
		t.Fatal("Alive() must stay true when NeedsRecycle() is set")
	}

	state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx3", sess, e.sessions, nil, "")
	if state2 == state1 || state2.agentSession == nil {
		t.Fatalf("expected recycled replacement state, got same=%v startErr=%q", state2 == state1, state2.startErr)
	}
	if !s1.closed.Load() || s1.Alive() {
		t.Fatalf("old session was not closed during recycle: closed=%v alive=%v", s1.closed.Load(), s1.Alive())
	}
	if len(agent.starts) != 2 || agent.starts[1] != "conv-1" {
		t.Fatalf("replacement StartSession resume IDs = %v, want [\"\" \"conv-1\"]", agent.starts)
	}
	state2.mu.Lock()
	pendingLen := len(state2.pendingMessages)
	approveAll := state2.approveAll
	var firstContent string
	if pendingLen > 0 {
		firstContent = state2.pendingMessages[0].content
	}
	state2.mu.Unlock()
	if approveAll {
		t.Fatal("recycled replacement state inherited approveAll from old session")
	}
	if pendingLen != 1 || firstContent != "keep-me" {
		t.Fatalf("pending messages after recycle = %d (%q), want 1 (\"keep-me\")", pendingLen, firstContent)
	}
}

func TestGetOrCreateInteractiveStateWith_ClearedSessionDoesNotCarryApproveAll(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	agent := &recycleTestAgent{}
	e := NewEngine("test", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.Stop() })

	key := "test:cleared-approve-all"
	sess := e.sessions.GetOrCreateActive(key)
	state1 := e.getOrCreateInteractiveStateWith(key, p, "ctx1", sess, e.sessions, nil, "")
	if state1.agentSession == nil {
		t.Fatalf("first session failed: %s", state1.startErr)
	}
	state1.mu.Lock()
	state1.approveAll = true
	state1.pendingMessages = append(state1.pendingMessages, queuedMessage{platform: p, replyCtx: "ctx-q", content: "queued-before-clear"})
	state1.mu.Unlock()

	// Clear the active session ID (as /new does) so getOrCreateInteractiveStateWith
	// recycles the live process into a fresh session.
	sess.SetAgentSessionID("", agent.Name())

	state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx2", sess, e.sessions, nil, "")
	if state2 == state1 || state2.agentSession == nil {
		t.Fatalf("expected fresh replacement state, got same=%v startErr=%q", state2 == state1, state2.startErr)
	}
	if len(agent.starts) != 2 || agent.starts[1] != "" {
		t.Fatalf("StartSession IDs = %v, want [\"\" \"\"]", agent.starts)
	}
	state2.mu.Lock()
	approveAll := state2.approveAll
	pendingLen := len(state2.pendingMessages)
	state2.mu.Unlock()
	if approveAll {
		t.Fatal("new session after clear inherited approveAll=true from previous session")
	}
	if pendingLen != 1 {
		t.Fatalf("pending messages after recycle = %d, want 1", pendingLen)
	}
}

func TestTurnWithQueuedMessages_RecyclesWithoutDroppingQueue(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	agent := &recycleTestAgent{
		holdFirst: make(chan struct{}),
		firstSent: make(chan struct{}),
	}
	e := NewEngine("test", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.Stop() })

	key := "test:recycle-queue"
	sess := e.sessions.GetOrCreateActive(key)
	if !sess.TryLock() {
		t.Fatal("could not lock session")
	}

	turnDone := make(chan struct{})
	go func() {
		defer close(turnDone)
		e.processInteractiveMessageWith(p, &Message{
			SessionKey: key,
			Platform:   "test",
			MessageID:  "m1",
			UserID:     "u1",
			UserName:   "alice",
			Content:    "first-turn",
			ReplyCtx:   "ctx1",
		}, sess, agent, e.sessions, key, "", key)
	}()

	select {
	case <-agent.firstSent:
	case <-time.After(3 * time.Second):
		t.Fatal("first turn was not sent")
	}

	// Queue two messages from different users while turn 1 is busy so they run
	// as separate drained turns (and test enqueueForBusySession under state.mu).
	if out := e.enqueueForBusySession(p, &Message{
		SessionKey: key,
		Platform:   "test",
		MessageID:  "m2",
		UserID:     "u2",
		UserName:   "bob",
		Content:    "queued-one",
		ReplyCtx:   "ctx2",
	}, key, nil); out != queueAccepted {
		t.Fatalf("enqueue queued-one = %v, want queueAccepted", out)
	}
	if out := e.enqueueForBusySession(p, &Message{
		SessionKey: key,
		Platform:   "test",
		MessageID:  "m3",
		UserID:     "u3",
		UserName:   "carol",
		Content:    "queued-two",
		ReplyCtx:   "ctx3",
	}, key, nil); out != queueAccepted {
		t.Fatalf("enqueue queued-two = %v, want queueAccepted", out)
	}

	// Simulate file-backed credential change while turn 1 is still running.
	agent.mu.Lock()
	s1 := agent.sessions[0]
	agent.mu.Unlock()
	s1.needsRecycle.Store(true)

	// Allow turn 1 to finish; chainQueuedTurn must hand off to drainPendingMessages,
	// which must recycle s1 into s2 resuming conv-1 and deliver both queued messages.
	close(agent.holdFirst)

	select {
	case <-turnDone:
	case <-time.After(5 * time.Second):
		t.Fatal("turn + queued drain did not finish after recycle")
	}

	if sess.Busy() {
		t.Fatal("session remained locked after draining recycled queue")
	}

	agent.mu.Lock()
	starts := append([]string(nil), agent.starts...)
	sessions := append([]*recycleTestSession(nil), agent.sessions...)
	agent.mu.Unlock()

	if len(sessions) != 2 {
		t.Fatalf("started %d sessions (starts=%v), want 2", len(sessions), starts)
	}
	if starts[1] != "conv-1" {
		t.Fatalf("replacement session resume ID = %q, want conv-1", starts[1])
	}
	if !s1.closed.Load() || s1.Alive() {
		t.Fatalf("old session s1 should be closed after recycle: closed=%v alive=%v", s1.closed.Load(), s1.Alive())
	}
	if got := len(s1.sentPrompts()); got != 1 {
		t.Fatalf("old session s1 handled %d turns, want 1 (only first-turn)", got)
	}
	s2Prompts := sessions[1].sentPrompts()
	if len(s2Prompts) != 2 {
		t.Fatalf("replacement session s2 handled %d queued turns (%v), want 2", len(s2Prompts), s2Prompts)
	}
	if !strings.Contains(s2Prompts[0], "queued-one") || !strings.Contains(s2Prompts[1], "queued-two") {
		t.Fatalf("replacement session prompts = %v, want queued-one then queued-two", s2Prompts)
	}

	replies := p.getSent()
	for _, r := range replies {
		if strings.Contains(strings.ToLower(r), "agent session ended") {
			t.Fatalf("queued message was dropped with error: %q (all replies: %v)", r, replies)
		}
	}
	joined := strings.Join(replies, "\n")
	if !strings.Contains(joined, "s1:") || !strings.Contains(joined, "queued-one") || !strings.Contains(joined, "queued-two") {
		t.Fatalf("missing expected replies on platform: %v", replies)
	}
}
