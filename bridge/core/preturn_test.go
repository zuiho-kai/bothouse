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

// preTurnAgent starts sess, after started is closed (a cold CLI start), and reads an old context for the handoff.
type preTurnAgent struct {
	sess    AgentSession
	started chan struct{} // nil: start at once
	calls   chan struct{} // gets a value when StartSession is entered
}

func (a *preTurnAgent) Name() string { return "preturn" }
func (a *preTurnAgent) StartSession(context.Context, string) (AgentSession, error) {
	if a.calls != nil {
		a.calls <- struct{}{}
	}
	if a.started != nil {
		<-a.started
	}
	return a.sess, nil
}
func (a *preTurnAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) { return nil, nil }
func (a *preTurnAgent) Stop() error                                              { return nil }
func (a *preTurnAgent) ReadSessionHandoff(string) (*SessionHandoff, error) {
	return &SessionHandoff{ContextTokens: 338000}, nil
}

// preTurnSession answers every prompt at once. acp: it is an ACP backend, whose SendMidTurn fails with no turn
// running (antigravity, 2026-12-10); otherwise it is Claude Code, which takes stdin at any time.
type preTurnSession struct {
	mu      sync.Mutex
	acp     bool
	prompts []string
	midTurn atomic.Int32
	events  chan Event
}

func (s *preTurnSession) Send(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.prompts = append(s.prompts, prompt)
	s.mu.Unlock()
	s.events <- Event{Type: EventResult, Content: "ok", Done: true}
	return nil
}
func (s *preTurnSession) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.prompts...)
}
func (s *preTurnSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *preTurnSession) Events() <-chan Event                             { return s.events }
func (s *preTurnSession) CurrentSessionID() string                         { return "new-session" }
func (s *preTurnSession) Alive() bool                                      { return true }
func (s *preTurnSession) Close() error                                     { return nil }

type preTurnACPSession struct{ *preTurnSession }

func (s preTurnACPSession) SendMidTurn(string, string, []ImageAttachment, []FileAttachment) error {
	s.midTurn.Add(1)
	return errors.New("antigravity: no turn running")
}

// #2711 (彩虹猫 2026-12-10): a context swap held the turn for 62 s before anything reached the backend; two
// messages the gate put into that turn queued behind it. Now they go out with the turn's first prompt, for an ACP
// backend and for Claude Code; the minutes that do not come in time do not hold the turn past sealDigestTimeout,
// and the turn that answers them at once is the only one (nothing is queued again).
func TestPreTurnMessagesJoinFirstPromptDuringSessionSwap(t *testing.T) {
	for _, acp := range []bool{true, false} {
		name := "claudecode"
		if acp {
			name = "acp"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			key := "test:chan"
			ps := &preTurnSession{acp: acp, events: make(chan Event, 4)}
			var sess AgentSession = ps
			if acp {
				sess = preTurnACPSession{ps}
			}
			p := &stubPlatformEngine{n: "test"}
			e := NewEngine("p", &preTurnAgent{sess: sess}, []Platform{p}, dir+"/sessions.json", LangChinese)
			t.Cleanup(func() { _ = e.Stop() })
			e.SetDataDir(dir)
			writeSealEvents(t, dir, key, time.Now().Add(-time.Hour), 3)

			oldFn, oldT := sealDigestFn, sealDigestTimeout
			t.Cleanup(func() { sealDigestFn, sealDigestTimeout = oldFn, oldT })
			sealDigestTimeout = 300 * time.Millisecond
			sealing := make(chan struct{}, 1)
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			sealDigestFn = func(ctx context.Context, _ string) (string, error) {
				sealing <- struct{}{}
				select { // the cheap model hangs (magpie: context deadline exceeded after 5 min)
				case <-release:
				case <-ctx.Done():
				}
				return "", ctx.Err()
			}

			s := e.sessions.GetOrCreateActive(key)
			s.SetHandoffFrom("old-session", "上下文约 33.8 万 token")
			if !s.TryLock() {
				t.Fatal("busy")
			}
			done := make(chan struct{})
			start := time.Now()
			go func() {
				defer close(done)
				e.processInteractiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "u", UserName: "zuiho", Content: "可以", ReplyCtx: "rc0"}, s)
			}()
			select {
			case <-sealing:
			case <-time.After(5 * time.Second):
				t.Fatal("the turn never sealed the old context")
			}
			for i, text := range []string{"你再派工作区思考一下，再去真的做", "我怕像你之前虚假优化计划"} {
				msg := &Message{SessionKey: key, Platform: "test", UserID: "u", UserName: "zuiho", Content: text, ReplyCtx: i}
				if r := injectOrHold(e, p, s, msg, key, e.buildSenderPrompt(text, "u", "zuiho", "test", key, ""), nil, nil); r != injectHeldFresh {
					t.Fatalf("message %d during the swap: %v, want held for a fresh session", i, r)
				}
				if got := insertReceipt(e, injectHeldFresh, "↪ 已插入"); got != "↪ 她正在开新会话，你的话会并进这一轮" {
					t.Fatalf("receipt = %q", got)
				}
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the turn waited for the minutes")
			}
			if took := time.Since(start); took > 3*time.Second {
				t.Fatalf("first turn held %s by the minutes, bound is %s", took, sealDigestTimeout)
			}
			sent := ps.sent()
			if len(sent) != 1 {
				t.Fatalf("backend got %d prompts, want the one first prompt: %q", len(sent), sent)
			}
			for _, want := range []string{"可以", "你再派工作区思考一下", "我怕像你之前虚假优化计划", "交接"} {
				if !strings.Contains(sent[0], want) {
					t.Fatalf("first prompt lacks %q:\n%s", want, sent[0])
				}
			}
			if n := ps.midTurn.Load(); n != 0 {
				t.Fatalf("SendMidTurn called %d times during the swap", n)
			}
			// after the turn: nothing held any more, an insert goes the normal way
			if held, _ := holdForStartingTurn(s, key, preTurnInput{content: "x", msg: &Message{}}); held {
				t.Fatal("hold still open after the turn")
			}
		})
	}
}

// The boundary: a message held while the turn was prepared, and the turn ends without sending (the role is
// cooling down after a quota error). The message is not lost: it is queued like any message behind a turn, waits
// out the cooldown with the queue, and a turn of its own answers it.
func TestPreTurnHeldMessageQueuedWhenTurnEndsUnsent(t *testing.T) {
	dir := t.TempDir()
	key := "test:chan"
	ps := &preTurnSession{events: make(chan Event, 4)}
	p := &stubPlatformEngine{n: "test"}
	agent := &preTurnAgent{sess: ps, started: make(chan struct{}), calls: make(chan struct{}, 1)}
	e := NewEngine("p", agent, []Platform{p}, dir+"/sessions.json", LangChinese)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetDataDir(dir)
	e.recordQuotaWindowFor(e.quotaScopeOfSession(agent, ps), time.Now().Add(time.Second), "", "test")

	s := e.sessions.GetOrCreateActive(key)
	if !s.TryLock() {
		t.Fatal("busy")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// a teammate's turn: it does not probe the cooldown, so it ends without sending
		e.processInteractiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "bot", FromBot: true, Content: "队友的话", ReplyCtx: "rc0"}, s)
	}()
	<-agent.calls // the CLI is starting
	msg := &Message{SessionKey: key, Platform: "test", UserID: "u", UserName: "zuiho", Content: "插一句", ReplyCtx: "rc1", Mentioned: true}
	if r := injectOrHold(e, p, s, msg, key, "插一句", nil, nil); r != injectHeld {
		t.Fatalf("held = %v, want injectHeld (no session swap here)", r)
	}
	close(agent.started)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not end")
	}
	if sent := ps.sent(); len(sent) != 0 {
		t.Fatalf("the cooling turn sent %q", sent)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(ps.sent()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	sent := ps.sent()
	if len(sent) != 1 || !strings.Contains(sent[0], "插一句") || strings.Contains(sent[0], "队友的话") {
		t.Fatalf("prompts = %q, want one turn answering the held message", sent)
	}
}

// Two conversations may be preparing a turn at the same time; the hold belongs to the one whose turn is being
// prepared, so a message said in the other is not taken by it.
func TestPreTurnHoldIsPerConversation(t *testing.T) {
	sessions := NewSessionManager(t.TempDir() + "/sessions.json")
	a := sessions.GetOrCreateActive("test:a")
	b := sessions.GetOrCreateActive("test:b")
	openPreTurn(a)
	if held, fresh := holdForStartingTurn(a, "test:a", preTurnInput{content: "给 A 的", msg: &Message{SessionKey: "test:a"}}); !held || fresh {
		t.Fatalf("A held=%v fresh=%v, want held and no session swap", held, fresh)
	}
	if held, _ := holdForStartingTurn(b, "test:b", preTurnInput{content: "给 B 的", msg: &Message{SessionKey: "test:b"}}); held {
		t.Fatal("B has no turn being prepared, its message must not be held")
	}
	if got := takePreTurn(a); len(got) != 1 || got[0].content != "给 A 的" {
		t.Fatalf("A took %d messages, want only its own one", len(got))
	}
	if got := takePreTurn(b); got != nil {
		t.Fatalf("B took %d messages, it had nothing held", len(got))
	}
	if held, _ := holdForStartingTurn(a, "test:a", preTurnInput{content: "再来一句", msg: &Message{SessionKey: "test:a"}}); held {
		t.Fatal("the hold was already taken; a later message goes the normal way")
	}
}
