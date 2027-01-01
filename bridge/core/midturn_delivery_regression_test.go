package core

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// stubUndeliveredMidTurnSession simulates a backend (like Antigravity stream transport)
// that accepts mid-turn input into an inbox, cannot cancel a single turn without closing,
// and reports which mid-turn message IDs remained unread when Close ran.
type stubUndeliveredMidTurnSession struct {
	*controllableAgentSession
	mu          sync.Mutex
	acceptedIDs []string
	delivered   map[string]bool
	undelivered []string
	cancelErr   error
	closeCalled chan struct{}
	closeOnce   sync.Once
}

func newStubUndeliveredMidTurnSession(id string) *stubUndeliveredMidTurnSession {
	return &stubUndeliveredMidTurnSession{
		controllableAgentSession: newControllableSession(id),
		delivered:                map[string]bool{},
		cancelErr:                errors.New("stream transport cannot cancel a single turn"),
		closeCalled:              make(chan struct{}),
	}
}

func (s *stubUndeliveredMidTurnSession) SendMidTurn(prompt, messageID string, images []ImageAttachment, files []FileAttachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.Alive() {
		return errors.New("session is closed")
	}
	s.acceptedIDs = append(s.acceptedIDs, messageID)
	return nil
}

func (s *stubUndeliveredMidTurnSession) markDelivered(messageID string) {
	s.mu.Lock()
	s.delivered[messageID] = true
	s.mu.Unlock()
}

func (s *stubUndeliveredMidTurnSession) CancelTurn() error {
	return s.cancelErr
}

func (s *stubUndeliveredMidTurnSession) Close() error {
	s.mu.Lock()
	for _, id := range s.acceptedIDs {
		if id != "" && !s.delivered[id] {
			s.undelivered = append(s.undelivered, id)
		}
	}
	s.acceptedIDs = nil
	s.mu.Unlock()
	err := s.controllableAgentSession.Close()
	s.closeOnce.Do(func() { close(s.closeCalled) })
	return err
}

func (s *stubUndeliveredMidTurnSession) DrainUndeliveredMidTurn() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.undelivered
	s.undelivered = nil
	return out
}

func TestMidTurnUndeliveredNotifiedOnAbortClose(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangChinese)
	key := "test:midturn-abort-undelivered"
	session := e.sessions.GetOrCreateActive(key)
	as := newStubUndeliveredMidTurnSession("s-abort")
	state := &interactiveState{
		agentSession: as,
		platform:     p,
		replyCtx:     "turn-ctx",
	}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()

	msg := &Message{
		SessionKey: key,
		Platform:   "test",
		MessageID:  "m-undelivered",
		UserID:     "u1",
		Content:    "please check this too",
		ReplyCtx:   "m-undelivered-ctx",
	}
	if res := injectOrHold(e, p, session, msg, key, msg.Content, nil, nil); res != injectSent {
		t.Fatalf("injectOrHold = %v, want injectSent", res)
	}

	// Simulate gate abort falling back from CancelTurn to Close while keeping queued messages.
	if !e.stopInteractiveStateWithQueue(key, state, true, true) {
		t.Fatal("stopInteractiveStateWithQueue returned false")
	}

	deadline := time.After(3 * time.Second)
	for {
		sent := p.getSent()
		for _, text := range sent {
			if strings.Contains(text, "未能送达") || strings.Contains(text, "not delivered") {
				return
			}
		}
		select {
		case <-deadline:
			t.Fatalf("expected undelivered mid-turn notice after abort Close, got sent=%q", p.getSent())
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func TestMidTurnUndeliveredNotifiedOnCleanupAndSkipsDelivered(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	key := "test:midturn-cleanup-undelivered"
	session := e.sessions.GetOrCreateActive(key)
	as := newStubUndeliveredMidTurnSession("s-cleanup")
	state := &interactiveState{
		agentSession: as,
		platform:     p,
		replyCtx:     "turn-ctx",
	}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = state
	e.interactiveMu.Unlock()

	deliveredMsg := &Message{
		SessionKey: key,
		Platform:   "test",
		MessageID:  "m-delivered",
		UserID:     "u1",
		Content:    "first follow-up",
		ReplyCtx:   "ctx-delivered",
	}
	if res := injectOrHold(e, p, session, deliveredMsg, key, deliveredMsg.Content, nil, nil); res != injectSent {
		t.Fatalf("first injectOrHold = %v, want injectSent", res)
	}
	as.mu.Lock()
	if len(as.acceptedIDs) == 1 && as.acceptedIDs[0] != "" {
		as.delivered[as.acceptedIDs[0]] = true
	}
	as.mu.Unlock()

	lostMsg := &Message{
		SessionKey: key,
		Platform:   "test",
		MessageID:  "m-lost",
		UserID:     "u1",
		Content:    "second follow-up",
		ReplyCtx:   "ctx-lost",
	}
	if res := injectOrHold(e, p, session, lostMsg, key, lostMsg.Content, nil, nil); res != injectSent {
		t.Fatalf("second injectOrHold = %v, want injectSent", res)
	}

	e.cleanupInteractiveState(key, state)

	sent := p.getSent()
	if len(sent) != 1 {
		t.Fatalf("expected exactly 1 undelivered notice (for the unread message only), got %d: %q", len(sent), sent)
	}
	if !strings.Contains(sent[0], "not delivered") {
		t.Fatalf("unexpected notice text: %q", sent[0])
	}
}

func TestHumanMidTurnInjectIntoScheduledTurnNotSilenced(t *testing.T) {
	const answer = "Here is the update you asked for."

	t.Run("mid-turn inject bypasses scheduled trailing NO_REPLY suppression", func(t *testing.T) {
		p := &stubPlatformEngine{n: "test"}
		e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
		key := "test:sched-human-inject"
		session := e.sessions.GetOrCreateActive(key)
		as := newControllableSession("sched-human-inject")
		state := &interactiveState{
			agentSession:  as,
			platform:      p,
			replyCtx:      "sched-ctx",
			turnScheduled: true,
		}
		e.interactiveMu.Lock()
		e.interactiveStates[key] = state
		e.interactiveMu.Unlock()

		humanMsg := &Message{
			SessionKey: key,
			Platform:   "test",
			MessageID:  "m-human",
			UserID:     "human-1",
			Content:    "status?",
			ReplyCtx:   "human-ctx",
		}
		if res := injectOrHold(e, p, session, humanMsg, key, humanMsg.Content, nil, nil); res != injectSent {
			t.Fatalf("injectOrHold = %v, want injectSent", res)
		}

		as.events <- Event{Type: EventResult, Content: answer + "\nNO_REPLY", Done: true}
		e.processInteractiveEvents(state, session, e.sessions, key, "m-sched", time.Now(), nil, nil, nil)

		sent := strings.Join(p.getSent(), "\n")
		if !strings.Contains(sent, answer) {
			t.Fatalf("human mid-turn reply in scheduled turn was silently dropped; sent=%q", p.getSent())
		}
	})

	t.Run("bot or timer inject keeps scheduled trailing NO_REPLY suppression", func(t *testing.T) {
		p := &stubPlatformEngine{n: "test"}
		e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
		key := "test:sched-bot-inject"
		session := e.sessions.GetOrCreateActive(key)
		as := newControllableSession("sched-bot-inject")
		state := &interactiveState{
			agentSession:  as,
			platform:      p,
			replyCtx:      "sched-ctx",
			turnScheduled: true,
		}
		e.interactiveMu.Lock()
		e.interactiveStates[key] = state
		e.interactiveMu.Unlock()

		botMsg := &Message{
			SessionKey: key,
			Platform:   "test",
			MessageID:  "m-bot",
			UserID:     "bot-1",
			FromBot:    true,
			Content:    "internal note",
			ReplyCtx:   "bot-ctx",
		}
		if res := injectOrHold(e, p, session, botMsg, key, botMsg.Content, nil, nil); res != injectSent {
			t.Fatalf("injectOrHold = %v, want injectSent", res)
		}

		as.events <- Event{Type: EventResult, Content: answer + "\nNO_REPLY", Done: true}
		e.processInteractiveEvents(state, session, e.sessions, key, "m-sched", time.Now(), nil, nil, nil)

		for _, s := range p.getSent() {
			if strings.TrimSpace(s) != "" {
				t.Fatalf("expected scheduled turn without human injection to stay silent, got %q", p.getSent())
			}
		}
	})

	t.Run("pre-turn held human message bypasses scheduled trailing NO_REPLY suppression", func(t *testing.T) {
		p := &stubPlatformEngine{n: "test"}
		e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
		key := "test:sched-preturn-human"
		session := e.sessions.GetOrCreateActive(key)
		as := newControllableSession("sched-preturn-human")
		state := &interactiveState{
			agentSession:  as,
			platform:      p,
			replyCtx:      "sched-ctx",
			turnScheduled: true,
		}
		openPreTurn(session)
		humanMsg := &Message{
			SessionKey: key,
			Platform:   "test",
			MessageID:  "m-preturn",
			UserID:     "human-1",
			Content:    "any update?",
			ReplyCtx:   "human-ctx",
		}
		if res := injectOrHold(e, p, session, humanMsg, key, humanMsg.Content, nil, nil); res != injectHeld {
			t.Fatalf("injectOrHold = %v, want injectHeld", res)
		}
		mergePreTurn(session, state, key, "scheduled prompt", nil, nil)

		as.events <- Event{Type: EventResult, Content: answer + "\nNO_REPLY", Done: true}
		e.processInteractiveEvents(state, session, e.sessions, key, "m-sched", time.Now(), nil, nil, nil)

		sent := strings.Join(p.getSent(), "\n")
		if !strings.Contains(sent, answer) {
			t.Fatalf("pre-turn held human reply in scheduled turn was silently dropped; sent=%q", p.getSent())
		}
	})
}
