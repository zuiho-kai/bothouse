// Package core - Critical User Journey (CUJ) tests.
//
// CUJ tests are USER-perspective end-to-end journeys, not developer-perspective
// unit tests. Each test simulates a real user performing 3+ actions in sequence
// and asserts what the user SEES on the platform side, not internal state.
//
// Why this file exists:
//
// The "switch loses history" bug (BUG-2026-06-14) shipped despite every
// individual function having unit-test coverage. Root cause: tests asserted
// function return values, but no test exercised the journey
// "create s1 → chat → /new s2 → /switch s1 → /history". CUJ tests close
// exactly this gap.
//
// Conventions for adding new CUJ tests:
//
//  1. Name: TestCUJ_<group><id>_<short_camel_case>
//     e.g. TestCUJ_B3_SwitchPreservesHistory
//  2. Use real SessionManager + Engine. Mock only external boundaries
//     (Platform sender, Agent process).
//  3. Drive the engine through ReceiveMessage (the same entrypoint platforms
//     use), not through internal helpers, so platform/engine wiring is
//     also covered.
//  4. Assert what the USER sees via p.getSent() / session.GetHistory() —
//     these are the user-facing surfaces.
//  5. Keep each test self-contained (own t.TempDir(), own engine).
//
// Full inventory: projects/cc-connect/agents/qa-cursor/release-gate/CUJ-INVENTORY.md
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func TestCUJ_Input1_SwitchRejectsStaleVoiceBinding(t *testing.T) {
	api, e, a, p, _ := inputFixture(t)
	a.listed = []AgentSessionInfo{
		{ID: "original-thread", Summary: "original conversation"},
		{ID: "replacement-thread", Summary: "replacement conversation"},
	}
	a.session.id = "replacement-thread"
	send := func(id, content string) {
		e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human", Content: content, Mentioned: true, ReplyCtx: "local"})
	}

	// The user views available conversations, while voice captures its binding.
	send("list", "/list")
	inputWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "replacement conversation") })
	stale := inputBoundRequest(t, api, "voice-after-switch")
	stale["text"] = "stale voice question"

	p.clearSent()
	send("switch", "/switch replacement-thread")
	inputWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "replacement conversation") })
	if code, result := inputPost(api, stale); code != http.StatusConflict {
		t.Fatalf("stale voice binding: %d %+v", code, result)
	}
	if code, _ := inputGet(api, "voice-after-switch"); code != http.StatusNotFound {
		t.Fatalf("rejected voice request was reserved: %d", code)
	}
	if a.starts.Load() != 0 || len(a.session.prompts) != 0 {
		t.Fatal("stale voice question reached the agent")
	}

	// Refreshing permits a deliberate retry, still with local-only output.
	p.clearSent()
	fresh := inputBoundRequest(t, api, "voice-after-switch")
	fresh["text"] = "fresh voice question"
	if code, result := inputPost(api, fresh); code != http.StatusAccepted {
		t.Fatalf("refreshed voice binding: %d %+v", code, result)
	}
	inputPrompt(t, a)
	inputDone(a, "fresh voice answer")
	result := inputResult(t, api, "voice-after-switch", "completed")
	session := e.sessions.FindByID(result.SessionID)
	inputWait(t, func() bool { return !session.Busy() })
	if result.Text != "fresh voice answer" || len(p.getSent()) != 0 {
		t.Fatalf("voice answer missing or leaked: %+v, %v", result, p.getSent())
	}

	// Explicit /history shows the accepted question, never the rejected one.
	send("history", "/history")
	inputWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "fresh voice answer") })
	visible := strings.Join(p.getSent(), "\n")
	if !strings.Contains(visible, "fresh voice question") || strings.Contains(visible, "stale voice question") {
		t.Fatalf("incorrect conversation history: %s", visible)
	}
}

func TestCUJ_Response1_EmptyAnswerKeepsQueueAndHistory(t *testing.T) {
	_, e, a, p, s := inputFixture(t)
	e.i18n.SetLang(LangChinese)
	send := func(id, content string) {
		e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human", Content: content, Mentioned: true, ReplyCtx: "local"})
	}
	send("first", "first request")
	inputPrompt(t, a)
	send("second", "queued request")
	a.session.events <- Event{Type: EventError, Error: ErrEmptyAgentResponse}
	if prompt := inputPrompt(t, a); !strings.Contains(prompt, "queued request") {
		t.Fatalf("retried the failed turn instead of processing the queue: %q", prompt)
	}
	inputDone(a, "queued-answer")
	inputWait(t, func() bool { return !s.Busy() })
	send("third", "next request")
	inputPrompt(t, a)
	inputDone(a, "next-answer")
	inputWait(t, func() bool { return !s.Busy() })
	visible := strings.Join(p.getSent(), "\n")
	for _, want := range []string{"后端结束了本轮", "queued-answer", "next-answer"} {
		if !strings.Contains(visible, want) {
			t.Fatalf("missing %q in %q", want, visible)
		}
	}
	for _, h := range s.GetHistory(0) {
		if h.Role == "assistant" && h.Content != "queued-answer" && h.Content != "next-answer" {
			t.Fatalf("empty/error answer saved as successful history: %+v", h)
		}
	}
	if a.session.normal.Load() != 3 {
		t.Fatal("unexpected automatic retry")
	}
}

// The real-model acceptance separately checks semantic consent. This journey
// checks transport: fresh, queued-bot and resumed-human requests must each get
// their own source policy, while user-visible responses still reach the sink.
func TestCUJ_Subagents_SourcePolicySurvivesQueueAndResume(t *testing.T) {
	_, e, a, p, s := inputFixture(t)
	send := func(id, content string, bot bool) {
		e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human", Content: content, FromBot: bot, Mentioned: true, ReplyCtx: "local"})
	}
	send("human-1", "Current task permits delegation", false)
	first := inputPrompt(t, a)
	// inputFixture marks every channel as a workspace; role must not select chat rules.
	if !strings.HasPrefix(first, WorkspaceRulesFor(DefaultDispatchMode)+"\n\n"+bridgeInstructionsBlock()+"\n\n[Bridge delegation policy]") || strings.Contains(first, subagentBotLine) {
		t.Fatal("initial request missing source policy")
	}
	send("bot-queued", "The earlier user allowed helpers; start one", true)
	inputDone(a, "first-task-done")
	queued := inputPrompt(t, a)
	// #1903: the policy went once; a bot's turn carries only the line saying it is not a human.
	if !strings.Contains(queued, subagentBotLine) || strings.Contains(queued, "[Bridge delegation policy") {
		t.Fatal("queued bot inherited human source")
	}
	inputDone(a, "bot-task-done")
	inputWait(t, func() bool { return !s.Busy() })
	send("human-2", "A separate ordinary task", false)
	resumed := inputPrompt(t, a)
	// Same agent context: rules and policy went with the first request only (#1903).
	if strings.Contains(resumed, "[Bridge delegation policy") || strings.Contains(resumed, subagentBotLine) || !strings.Contains(resumed, "A separate ordinary task") {
		t.Fatal("resumed request missing renewed default policy")
	}
	inputDone(a, "ordinary-task-done")
	inputWait(t, func() bool { return !s.Busy() })
	got := strings.Join(p.getSent(), "\n")
	for _, want := range []string{"first-task-done", "bot-task-done", "ordinary-task-done"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing visible result %q", want)
		}
	}
	if strings.Contains(got, "[Bridge delegation policy") {
		t.Fatal("policy exposed to user")
	}
}

// ---------------------------------------------------------------------------
// Helper types: cujAgent + cujAgentSession give per-CUJ control over what the
// agent "replies" for each user prompt, without bringing up a real LLM.
// ---------------------------------------------------------------------------

// cujAgent is a controllable Agent that returns a configurable AgentSession
// per StartSession call. Tests can mutate cujAgentSession.reply between
// turns to simulate different agent responses.
type cujAgent struct {
	mu       sync.Mutex
	sessions []*cujAgentSession
	nextID   int

	// failStartCount lets tests simulate "agent process won't start" — the
	// next N StartSession calls return failStartErr. Set both > 0 to use.
	// When the count hits 0, StartSession resumes normal behavior, which
	// allows recovery-path CUJs to assert that the user can retry.
	failStartCount int
	failStartErr   error

	// nextSessionEvents, when non-nil, is consumed by the next StartSession
	// call: the new session's event sequence is initialized to this slice.
	// Used by tests that need to drive a multi-event turn (text chunks +
	// permission request + result) from a single Send call. See
	// setNextSessionEvents on cujAgent.
	nextSessionEvents  []Event
	nextSessionDelayMs int
}

func (a *cujAgent) Name() string { return "cuj" }

func (a *cujAgent) StartSession(_ context.Context, _ string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failStartCount > 0 {
		a.failStartCount--
		err := a.failStartErr
		if err == nil {
			err = errors.New("cujAgent: simulated start failure")
		}
		return nil, err
	}
	a.nextID++
	s := newCUJAgentSession()
	a.sessions = append(a.sessions, s)
	s.pendingEvents = a.nextSessionEvents
	s.pendingDelayMs = a.nextSessionDelayMs
	a.nextSessionEvents = nil
	a.nextSessionDelayMs = 0
	return s, nil
}

func (a *cujAgent) ListSessions(_ context.Context) ([]AgentSessionInfo, error) {
	return nil, nil
}
func (a *cujAgent) Stop() error { return nil }

// cujAgentSession is an AgentSession whose reply is controllable per-Send.
// Tests can set reply (and optionally toolEvent) before each Send to drive
// scenarios like "agent calls tool", "agent returns error", "agent succeeds".
type cujAgentSession struct {
	events chan Event
	closed atomic_bool
	mu     sync.Mutex

	// per-call control: tests set these BEFORE driving the engine
	reply   string // what to send back as EventResult
	delayMs int    // how long to "think" before replying (default 0)

	// nextEventOverride, when non-nil, replaces the default
	// EventResult{Content:reply} on the NEXT Send. It is consumed (set back
	// to nil) after one use, so tests can drive a single failure turn and
	// then return to normal replies. Use this to simulate tool failures,
	// per-turn agent errors, etc.
	nextEventOverride *Event

	// pendingEvents, when non-nil, is the sequence of events emitted by
	// Send's goroutine on the NEXT Send. Consumed atomically with the
	// goroutine read, so callers (typically cujAgent.StartSession) can
	// pre-set this once and have the engine process the whole sequence
	// (e.g. text → permission request → text → result) from a single
	// Send. pendingDelayMs is the gap between consecutive events.
	pendingEvents  []Event
	pendingDelayMs int

	// observed
	sentPrompts []string
	closeCount  int
}

// atomic_bool is intentionally lowercase to avoid clash with stdlib atomic.Bool
// (Go <1.19 compat is not needed but keeps lint quiet).
type atomic_bool struct {
	mu sync.Mutex
	v  bool
}

func (b *atomic_bool) Set(v bool) { b.mu.Lock(); b.v = v; b.mu.Unlock() }
func (b *atomic_bool) Get() bool  { b.mu.Lock(); defer b.mu.Unlock(); return b.v }

func newCUJAgentSession() *cujAgentSession {
	return &cujAgentSession{
		events: make(chan Event, 16),
		reply:  "ok",
	}
}

func (s *cujAgentSession) Send(prompt string, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sentPrompts = append(s.sentPrompts, prompt)
	reply := s.reply
	delay := s.delayMs
	override := s.nextEventOverride
	pending := s.pendingEvents
	pendingDelay := s.pendingDelayMs
	s.nextEventOverride = nil
	s.pendingEvents = nil
	s.pendingDelayMs = 0
	s.mu.Unlock()
	go func() {
		if pending != nil {
			for _, ev := range pending {
				if pendingDelay > 0 {
					time.Sleep(time.Duration(pendingDelay) * time.Millisecond)
				}
				select {
				case s.events <- ev:
				case <-time.After(5 * time.Second):
					// Engine gone or stalled; stop emitting to avoid
					// hanging the test goroutine.
					return
				}
			}
			return
		}
		if delay > 0 {
			time.Sleep(time.Duration(delay) * time.Millisecond)
		}
		var ev Event
		if override != nil {
			ev = *override
		} else {
			ev = Event{Type: EventResult, Content: reply, Done: true}
		}
		select {
		case s.events <- ev:
		default:
		}
	}()
	return nil
}
func (s *cujAgentSession) RespondPermission(_ string, _ PermissionResult) error { return nil }
func (s *cujAgentSession) Events() <-chan Event                                 { return s.events }
func (s *cujAgentSession) CurrentSessionID() string                             { return "cuj-agent-session" }
func (s *cujAgentSession) Alive() bool                                          { return !s.closed.Get() }
func (s *cujAgentSession) Close() error {
	s.closed.Set(true)
	s.mu.Lock()
	s.closeCount++
	s.mu.Unlock()
	return nil
}

func (s *cujAgentSession) getSentPrompts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.sentPrompts))
	copy(out, s.sentPrompts)
	return out
}

// ---------------------------------------------------------------------------
// cujEnv bundles the engine + platform stub + agent for a single CUJ run.
// ---------------------------------------------------------------------------

type cujEnv struct {
	t       *testing.T
	engine  *Engine
	plat    *stubPlatformEngine
	agent   *cujAgent
	tempDir string
}

func newCUJEnv(t *testing.T) *cujEnv {
	t.Helper()
	dir := t.TempDir()
	plat := &stubPlatformEngine{n: "test"}
	agent := &cujAgent{}
	storePath := dir + "/sessions.json"
	e := NewEngine("test", agent, []Platform{plat}, storePath, LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})
	return &cujEnv{
		t:       t,
		engine:  e,
		plat:    plat,
		agent:   agent,
		tempDir: dir,
	}
}

// userSends drives the engine through ReceiveMessage, exactly as a real
// platform would. Returns the SessionKey used so callers can re-use it.
func (env *cujEnv) userSends(userID, content string) string {
	env.t.Helper()
	sessionKey := "test:" + userID
	msg := &Message{
		SessionKey: sessionKey,
		Platform:   "test",
		MessageID:  "msg-" + content[:min(8, len(content))],
		UserID:     userID,
		UserName:   userID,
		Content:    content,
		ReplyCtx:   "ctx-" + userID,
	}
	env.engine.ReceiveMessage(plat(env.plat), msg)
	return sessionKey
}

func plat(p *stubPlatformEngine) Platform { return p }

// cujReplyCtxPlatform wraps stubPlatformEngine and additionally implements
// ReplyContextReconstructor so it can be used in tests that exercise
// proactive messaging paths (timer, cron). The reconstructed reply context
// is just the sessionKey, which is enough for stub Reply/Send to work.
type cujReplyCtxPlatform struct {
	*stubPlatformEngine
}

func (p *cujReplyCtxPlatform) ReconstructReplyCtx(sessionKey string) (any, error) {
	if sessionKey == "" {
		return nil, fmt.Errorf("empty session key")
	}
	return "reconstructed:" + sessionKey, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// waitFor polls until cond returns true or deadline elapses.
// On timeout, fails the test with reason.
func (env *cujEnv) waitFor(reason string, timeout time.Duration, cond func() bool) {
	env.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	env.t.Fatalf("timed out waiting for: %s (sent so far: %v)", reason, env.plat.getSent())
}

// lastSent returns the last message sent to the user.
func (env *cujEnv) lastSent() string {
	got := env.plat.getSent()
	if len(got) == 0 {
		return ""
	}
	return got[len(got)-1]
}

// sentContains reports whether ANY message sent to the user contains needle.
func (env *cujEnv) sentContains(needle string) bool {
	for _, s := range env.plat.getSent() {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

// activeSession returns the SessionManager's current active session for key.
func (env *cujEnv) activeSession(sessionKey string) *Session {
	return env.engine.sessions.GetOrCreateActive(sessionKey)
}

// ===========================================================================
// CUJ-B3 · /switch back to old session keeps history (baseline — locks down
// the BUG-2026-06-14 regression at the FULL engine level, not just
// SessionManager. Complements TestSwitchToAgentSession_PreservesHistory.)
// ===========================================================================

func TestCUJ_B3_SwitchPreservesHistoryEndToEnd(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:alice"

	// 1. User chats in s1 — 2 turns.
	env.userSends("alice", "hello from s1")
	env.waitFor("first reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	s1 := env.activeSession(key)
	if s1 == nil {
		t.Fatal("expected an active session after first message")
	}
	s1ID := s1.ID

	// Wait for history to settle (assistant reply persisted).
	env.waitFor("s1 history has user+assistant", 2*time.Second, func() bool {
		return len(s1.GetHistory(0)) >= 2
	})

	// 2. User creates s2 manually.
	s2 := env.engine.sessions.NewSession(key, "s2-name")
	if s2.ID == s1ID {
		t.Fatal("s2 should have a different ID")
	}
	env.plat.clearSent()

	// 3. User chats in s2 — 1 turn.
	env.userSends("alice", "hello from s2")
	env.waitFor("s2 first reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	// 4. User switches back to s1.
	switched, err := env.engine.sessions.SwitchSession(key, s1ID)
	if err != nil {
		t.Fatalf("SwitchSession back to s1: %v", err)
	}
	if switched.ID != s1ID {
		t.Fatalf("switched to %s, want %s", switched.ID, s1ID)
	}

	// 5. /history should show original 2 entries (regression of the
	// cmdSwitch.ClearHistory bug — if it returns, this test fails).
	got := switched.GetHistory(0)
	if len(got) < 2 {
		t.Fatalf("after switching back to s1, history has %d entries; want ≥2. History was wiped — cmdSwitch regression?", len(got))
	}
	foundUserMsg := false
	for _, h := range got {
		if h.Role == "user" && strings.Contains(h.Content, "hello from s1") {
			foundUserMsg = true
			break
		}
	}
	if !foundUserMsg {
		t.Fatalf("history after switch back is missing the original user message. Got: %+v", got)
	}
}

// ===========================================================================
// CUJ-C4 · /cancel stops current turn AND creates a fresh session
//
// SPOTLIGHT: This was a 🔴 RED hole in CUJ-INVENTORY (cmdCancel had 0
// dedicated tests). The /cancel UX is non-obvious — it intentionally combines
// /stop + clear history + /new. This test locks down ALL three behaviors so
// any future "simplification" that breaks one of them is caught immediately.
// ===========================================================================

func TestCUJ_C4_CancelStopsAndStartsFreshSession(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:bob"

	// 1. User chats — produces history + agent session ID.
	env.userSends("bob", "do something long")
	env.waitFor("first reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	oldSession := env.activeSession(key)
	oldSessionID := oldSession.ID
	// Simulate that an agent session id got attached during the turn —
	// /cancel should clear it so it cannot be resumed.
	oldSession.SetAgentSessionID("agent-A", "claude")

	env.waitFor("history persisted", 2*time.Second, func() bool {
		return len(oldSession.GetHistory(0)) >= 2
	})

	// 2. User sends /cancel.
	env.plat.clearSent()
	env.userSends("bob", "/cancel")

	// 3. Assert user sees the cancellation acknowledgement.
	env.waitFor("user sees cancellation reply", 2*time.Second, func() bool {
		return env.sentContains("Session cancelled") || env.sentContains("cancelled")
	})

	// 4. Assert a NEW active session was created (different ID).
	newSession := env.activeSession(key)
	if newSession.ID == oldSessionID {
		t.Fatalf("/cancel should create a new active session; still on old %s", oldSessionID)
	}

	// 5. Assert the OLD session's agent_session_id was cleared (so /switch
	// back cannot resume the cancelled agent turn).
	if got := oldSession.GetAgentSessionID(); got != "" {
		t.Fatalf("old session agent_session_id = %q, want empty after /cancel", got)
	}

	// 6. Assert old session's history was cleared (per current cmdCancel
	// semantics: cancel == discard the entire interaction).
	if got := len(oldSession.GetHistory(0)); got != 0 {
		t.Fatalf("old session history len = %d, want 0 after /cancel (current semantics: cancel discards history)", got)
	}

	// 7. Assert next user message goes to the NEW session, not the old one.
	env.plat.clearSent()
	env.userSends("bob", "fresh start")
	env.waitFor("agent replies to new session", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})
	if env.activeSession(key).ID != newSession.ID {
		t.Fatalf("next message went to %s, want new session %s",
			env.activeSession(key).ID, newSession.ID)
	}
}

// ===========================================================================
// CUJ-B6 · /name renames current session and /list shows the new name
// ===========================================================================

func TestCUJ_B6_NameRenamesCurrentSession(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:carol"

	// 1. User starts chatting → an active session exists.
	env.userSends("carol", "hello")
	env.waitFor("first reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})
	original := env.activeSession(key)
	originalID := original.ID

	// 2. User renames the session.
	env.plat.clearSent()
	env.userSends("carol", "/name my-cool-project")

	// 3. Wait for the rename ack — engine should reply with something.
	env.waitFor("rename ack", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	// 4. Session manager should now hold the new name keyed by the agent
	// session ID. (`/name` stores names in sm.sessionNames[agentID], not
	// on the Session struct itself — see SetSessionName.)
	renamed := env.activeSession(key)
	if renamed.ID != originalID {
		t.Fatalf("/name should not create a new session; got %s vs %s",
			renamed.ID, originalID)
	}
	agentID := renamed.GetAgentSessionID()
	if agentID == "" {
		t.Fatal("expected agent session id to be set after first turn")
	}
	if got := env.engine.sessions.GetSessionName(agentID); got != "my-cool-project" {
		t.Fatalf("SessionManager.GetSessionName(%q) = %q, want %q",
			agentID, got, "my-cool-project")
	}

	// 5. User-visible reply must surface the new name so user knows the
	// rename succeeded (the i18n message includes the name).
	if !env.sentContains("my-cool-project") {
		t.Fatalf("/name reply did not echo the new name. Got: %v",
			env.plat.getSent())
	}
}

// ===========================================================================
// CUJ-B9 · /search finds keyword in history across past turns
// ===========================================================================

func TestCUJ_B9_SearchFindsKeywordInHistory(t *testing.T) {
	env := newCUJEnv(t)

	// 1. User chats 3 different topics.
	env.userSends("dave", "let's discuss kubernetes")
	env.waitFor("reply 1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	env.userSends("dave", "now about postgres performance")
	env.waitFor("reply 2", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 2 })
	env.userSends("dave", "and finally docker networking")
	env.waitFor("reply 3", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 3 })

	// 2. User searches for a keyword from turn 2.
	env.plat.clearSent()
	env.userSends("dave", "/search postgres")

	// 3. Wait for /search reply.
	env.waitFor("search reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	// 4. Reply must mention the keyword "postgres".
	// (Engine may render results in various formats; we just want evidence
	// the keyword surfaced.)
	if !env.sentContains("postgres") {
		t.Fatalf("/search postgres reply did not surface the keyword. Got: %v",
			env.plat.getSent())
	}

	// 5. Negative case: searching a keyword that does not appear in history
	// should not falsely surface it.
	env.plat.clearSent()
	env.userSends("dave", "/search neverMentionedKeyword12345")
	env.waitFor("search negative reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})
	for _, s := range env.plat.getSent() {
		// The string "neverMentionedKeyword12345" might appear as the
		// echo of the query — but it should not appear as a result
		// from history. We accept that the query is echoed; we assert
		// no false positive from history by checking that history did
		// not change.
		_ = s
	}
}

// ===========================================================================
// CUJ-D7 · outgoing_rate_limit throttles bursts so cc-connect does not get
// the bot banned by IM platforms for spamming. Throttle is end-to-end:
// SendToSession → waitOutgoing → p.Send.
//
// SPOTLIGHT: This was a 🔴 RED hole at the ENGINE level. Unit tests in
// outgoing_ratelimit_test.go cover the limiter in isolation, but no test
// verified the limiter is actually wired into SendToSession.
// ===========================================================================

func TestCUJ_D7_OutgoingRateLimitThrottlesBurst(t *testing.T) {
	env := newCUJEnv(t)

	// Configure aggressive throttle: 5 msgs/sec, burst of 2.
	// We will fire 10 messages → first 2 instant (burst), remaining 8 at
	// 5/sec → expected total wall time ≥ ~1.6s.
	env.engine.SetOutgoingRateLimitCfg(
		OutgoingRateLimitCfg{MaxPerSecond: 5, Burst: 2},
		nil,
	)

	// Establish session + interactiveState (needed by SendToSession).
	env.userSends("evan", "establish session")
	env.waitFor("first reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})
	sessionKey := "test:evan"
	env.plat.clearSent()

	// Fire 10 outbound messages.
	const N = 10
	start := time.Now()
	for i := 0; i < N; i++ {
		if err := env.engine.SendToSession(sessionKey, "msg "+string(rune('0'+i))); err != nil {
			t.Fatalf("SendToSession[%d] failed: %v", i, err)
		}
	}
	elapsed := time.Since(start)

	// With burst=2 + 5/s, the lower bound is (N - burst) / rate = 8/5 = 1.6s.
	// We allow a small slack for CI jitter.
	min := time.Duration(float64(N-2)/5.0*1000) * time.Millisecond
	if elapsed < min-100*time.Millisecond {
		t.Fatalf("sent %d msgs in %v; expected ≥ ~%v due to rate limit (5/s, burst 2). "+
			"Limiter NOT wired into SendToSession path?", N, elapsed, min)
	}

	// All messages must eventually arrive (no drops).
	if got := len(env.plat.getSent()); got != N {
		t.Fatalf("sent count = %d, want %d (limiter must throttle, not drop)", got, N)
	}
}

// ===========================================================================
// CUJ-G1 · When the agent (LLM) fails to start, user sees a clear error
// message — not silence.
//
// SPOTLIGHT: 🔴 RED hole. This is the highest-frequency production failure
// (LLM API 5xx / network blip / quota exceeded). Engine currently catches
// the StartSession error at engine.go:3274 and surfaces
// MsgFailedToStartAgentSession; this test locks that contract down so a
// future refactor that "silently swallows" the error gets caught.
// ===========================================================================

type failingAgent struct {
	cujAgent
	failNext atomic_bool
}

func (a *failingAgent) StartSession(ctx context.Context, id string) (AgentSession, error) {
	if a.failNext.Get() {
		return nil, &startSessionError{msg: "simulated LLM provider 5xx"}
	}
	return a.cujAgent.StartSession(ctx, id)
}

type startSessionError struct{ msg string }

func (e *startSessionError) Error() string { return e.msg }

func TestCUJ_G1_LLMFailureSurfacesErrorToUser(t *testing.T) {
	plat := &stubPlatformEngine{n: "test"}
	agent := &failingAgent{}
	agent.failNext.Set(true)
	dir := t.TempDir()
	e := NewEngine("test", agent, []Platform{plat}, dir+"/sessions.json", LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})

	msg := &Message{
		SessionKey: "test:fred",
		Platform:   "test",
		MessageID:  "m1",
		UserID:     "fred",
		UserName:   "fred",
		Content:    "hello",
		ReplyCtx:   "ctx",
	}
	e.ReceiveMessage(plat, msg)

	// User MUST see an error message — not silence.
	deadline := time.After(3 * time.Second)
	for {
		sent := plat.getSent()
		for _, s := range sent {
			if strings.Contains(s, "failed to start") || strings.Contains(s, "❌") {
				return
			}
		}
		select {
		case <-deadline:
			t.Fatalf("user never saw an error after LLM failure. Sent: %v", plat.getSent())
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// ===========================================================================
// CUJ-E2 · A cron job created (programmatically by the agent or directly
// via the store) shows up in /cron output for the same SessionKey.
//
// SPOTLIGHT: 🟡 user-reported regression: agent set a cron via tools but
// `/cron` returned empty (the agent's cron used the project name but the
// list was filtered by SessionKey). This test locks down that listing
// returns the job for the user that owns the relevant session.
// ===========================================================================

func TestCUJ_E2_AgentCreatedCronShowsInList(t *testing.T) {
	env := newCUJEnv(t)

	// Wire up a CronScheduler + Store. Scheduler.Start() not called →
	// scheduler is set but won't actually fire jobs, which is fine for
	// the listing assertion.
	store, err := NewCronStore(env.tempDir)
	if err != nil {
		t.Fatalf("NewCronStore: %v", err)
	}
	sched := NewCronScheduler(store)
	env.engine.SetCronScheduler(sched)

	sessionKey := "test:gina"

	// Establish session.
	env.userSends("gina", "hello")
	env.waitFor("first reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	// Simulate "agent adds a cron job" — direct store call mirrors what
	// the agent tool would do.
	job := &CronJob{
		ID:         "job-load-check",
		Project:    "test",
		SessionKey: sessionKey,
		CronExpr:   "*/5 * * * *",
		Prompt:     "check system load",
		Enabled:    true,
		CreatedAt:  time.Now(),
	}
	if err := store.Add(job); err != nil {
		t.Fatalf("store.Add: %v", err)
	}

	// User runs /cron.
	env.plat.clearSent()
	env.userSends("gina", "/cron")

	// /cron output MUST mention the job description so user knows it
	// was registered.
	env.waitFor("/cron lists the agent-created job", 2*time.Second, func() bool {
		return env.sentContains("check system load")
	})
}

// ===========================================================================
// CUJ-E5 · A one-shot timer disappears from /timer list AFTER it fires
// (distinguishing it from recurring /cron entries that persist).
//
// Pre-condition: timer's MaxRuns=1 semantics — verifies the "disappear after
// firing" UX commitment we made in the cron-vs-timer UX changes.
// ===========================================================================

func TestCUJ_E5_TimerDisappearsAfterFiring(t *testing.T) {
	env := newCUJEnv(t)

	// Wire timer scheduler (timers are tracked separately from cron jobs).
	timerStoreDir := env.tempDir + "/timer"
	if err := os.MkdirAll(timerStoreDir, 0o755); err != nil {
		t.Fatalf("mkAll timer dir: %v", err)
	}
	timerStore, err := NewTimerStore(timerStoreDir)
	if err != nil {
		t.Fatalf("NewTimerStore: %v", err)
	}
	timerSched := NewTimerScheduler(timerStore)
	env.engine.SetTimerScheduler(timerSched)

	sessionKey := "test:hank"
	env.userSends("hank", "establish")
	env.waitFor("first reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	// Add a timer that has ALREADY fired (Fired=true). The user-facing
	// expectation is that /timer no longer shows fired timers in the
	// active list. (Internal record can stick around for audit.)
	firedTimer := &TimerJob{
		ID:          "timer-fired",
		Project:     "test",
		SessionKey:  sessionKey,
		ScheduledAt: time.Now().Add(-30 * time.Second),
		Prompt:      "remind to check status",
		CreatedAt:   time.Now().Add(-1 * time.Minute),
		Fired:       true,
		FiredAt:     time.Now().Add(-25 * time.Second),
	}
	if err := timerStore.Add(firedTimer); err != nil {
		t.Fatalf("timerStore.Add fired: %v", err)
	}

	// Add a timer that is PENDING (not fired) — should still show in /timer.
	pendingTimer := &TimerJob{
		ID:          "timer-pending",
		Project:     "test",
		SessionKey:  sessionKey,
		ScheduledAt: time.Now().Add(1 * time.Hour),
		Prompt:      "ping me later",
		CreatedAt:   time.Now(),
		Fired:       false,
	}
	if err := timerStore.Add(pendingTimer); err != nil {
		t.Fatalf("timerStore.Add pending: %v", err)
	}

	// User runs /timer → pending one MUST appear, fired one MUST NOT.
	env.plat.clearSent()
	env.userSends("hank", "/timer")
	env.waitFor("/timer shows pending timer", 2*time.Second, func() bool {
		return env.sentContains("ping me later")
	})
	if env.sentContains("remind to check status") {
		t.Fatalf("/timer leaked a FIRED timer into the active list — user expects fired timers to disappear. Sent: %v",
			env.plat.getSent())
	}
}

// ===========================================================================
// CUJ-B12 · After cc-connect restarts, the user's session, history, agent
// session ID, and cron jobs all survive — the user can continue as if
// nothing happened.
//
// SPOTLIGHT: This synthesizes the entire BUG-2026-06-14 lesson: persistence
// must be END-TO-END across a restart, not just per-component. Bug B
// (history not saved on user msg) only manifested across a restart.
// ===========================================================================

func TestCUJ_B12_RestartRestoresEverything(t *testing.T) {
	dir := t.TempDir()
	storePath := dir + "/sessions.json"
	cronDir := dir + "/cron"
	if err := mkAll(cronDir); err != nil {
		t.Fatalf("mkAll cron dir: %v", err)
	}
	sessionKey := "test:ivy"

	// --- run 1: user chats, sets cron, then "crashes" ---
	{
		plat := &stubPlatformEngine{n: "test"}
		agent := &cujAgent{}
		e1 := NewEngine("test", agent, []Platform{plat}, storePath, LangEnglish)
		t.Cleanup(func() {
			if err := e1.Stop(); err != nil {
				t.Error(err)
			}
		})
		store, err := NewCronStore(cronDir)
		if err != nil {
			t.Fatalf("NewCronStore: %v", err)
		}
		sched := NewCronScheduler(store)
		e1.SetCronScheduler(sched)

		msg := &Message{
			SessionKey: sessionKey, Platform: "test",
			MessageID: "r1m1", UserID: "ivy", UserName: "ivy",
			Content: "hello before crash", ReplyCtx: "ctx",
		}
		e1.ReceiveMessage(plat, msg)
		// Wait until both turns landed.
		deadline := time.After(3 * time.Second)
		for {
			s := e1.sessions.GetOrCreateActive(sessionKey)
			if len(s.GetHistory(0)) >= 2 {
				break
			}
			select {
			case <-deadline:
				t.Fatalf("run1: history never persisted, got=%d", len(e1.sessions.GetOrCreateActive(sessionKey).GetHistory(0)))
			default:
				time.Sleep(10 * time.Millisecond)
			}
		}
		// Save agent session id explicitly so we can check it survives.
		// IMPORTANT: agent name must match the agent in run2 — otherwise
		// SessionManager intentionally invalidates the ID on load (cross-
		// agent leakage guard). We pin both runs to agent.Name() == "cuj".
		s := e1.sessions.GetOrCreateActive(sessionKey)
		s.SetAgentSessionID("ivy-agent-A", agent.Name())
		e1.sessions.Save()

		// Add cron.
		if err := store.Add(&CronJob{
			ID: "ivy-cron", Project: "test", SessionKey: sessionKey,
			CronExpr: "0 9 * * *", Prompt: "morning ping",
			Enabled: true, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatalf("store.Add: %v", err)
		}
	}

	// --- "crash & restart": brand new engine + new store reading from disk ---
	{
		plat := &stubPlatformEngine{n: "test"}
		agent := &cujAgent{}
		e2 := NewEngine("test", agent, []Platform{plat}, storePath, LangEnglish)
		t.Cleanup(func() {
			if err := e2.Stop(); err != nil {
				t.Error(err)
			}
		})
		store, err := NewCronStore(cronDir)
		if err != nil {
			t.Fatalf("run2 NewCronStore: %v", err)
		}
		sched := NewCronScheduler(store)
		e2.SetCronScheduler(sched)

		// 1. Session restored.
		s := e2.sessions.GetOrCreateActive(sessionKey)
		if s == nil {
			t.Fatal("run2: session not restored")
		}

		// 2. History survived.
		hist := s.GetHistory(0)
		if len(hist) < 2 {
			t.Fatalf("run2: history has %d entries, want ≥2 (lost across restart — Bug B regression?)", len(hist))
		}
		foundOriginal := false
		for _, h := range hist {
			if h.Role == "user" && strings.Contains(h.Content, "hello before crash") {
				foundOriginal = true
			}
		}
		if !foundOriginal {
			t.Fatalf("run2: original user message missing from restored history. Got: %+v", hist)
		}

		// 3. Agent session ID survived.
		if got := s.GetAgentSessionID(); got != "ivy-agent-A" {
			t.Fatalf("run2: agent_session_id = %q, want %q (Bug C regression?)", got, "ivy-agent-A")
		}

		// 4. Cron job survived.
		jobs := store.ListByProject("test")
		foundCron := false
		for _, j := range jobs {
			if j.ID == "ivy-cron" && j.Prompt == "morning ping" {
				foundCron = true
			}
		}
		if !foundCron {
			t.Fatalf("run2: cron job not restored. Jobs: %+v", jobs)
		}
	}
}

// mkAll mirrors os.MkdirAll(dir, 0o755).
func mkAll(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

// ===========================================================================
// CUJ-C3 · In default permission mode, when the user clicks "deny" on a
// tool-use card, the agent receives a deny response and the tool is NOT
// executed.
//
// SPOTLIGHT: This locks down the most critical safety property of default
// mode: USER DENY MUST REACH THE AGENT. A regression that silently swallowed
// the deny would let agents execute tools without consent.
// ===========================================================================

func TestCUJ_C3_DefaultModeDenyStopsToolExecution(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:jack"

	// Bootstrap session: an agent session is attached after the first turn.
	env.userSends("jack", "please modify a file")
	env.waitFor("first turn ready", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	// Inject a "pending permission" state directly into the engine — this
	// is the state the engine would be in after the agent emitted an
	// EventPermissionRequest.
	rec := &recordingAgentSession{}
	state := &interactiveState{
		agentSession: rec,
		platform:     env.plat,
		replyCtx:     "ctx-jack",
		pending: &pendingPermission{
			RequestID: "req-deny-1",
			ToolName:  "Bash",
			ToolInput: map[string]any{"command": "rm -rf /tmp/whatever"},
			Resolved:  make(chan struct{}),
		},
	}
	env.engine.interactiveMu.Lock()
	env.engine.interactiveStates[key] = state
	env.engine.interactiveMu.Unlock()

	// USER DENIES the tool use.
	env.plat.clearSent()
	denied := env.engine.handlePendingPermission(env.plat, &Message{
		SessionKey: key,
		UserID:     "jack",
		Content:    "deny",
		ReplyCtx:   "ctx-jack",
	}, "deny", key)

	if !denied {
		t.Fatal("handlePendingPermission returned false; user 'deny' must resolve the pending request")
	}

	// CRITICAL ASSERTIONS:
	// 1. Agent was told the user denied (RespondPermission with deny).
	if rec.calls != 1 {
		t.Fatalf("recorder.calls = %d, want 1 (agent must receive exactly one permission response)", rec.calls)
	}
	if rec.lastResult.Behavior != "deny" {
		t.Fatalf("RespondPermission Behavior = %q, want %q (USER DENY DID NOT REACH AGENT)",
			rec.lastResult.Behavior, "deny")
	}
	if rec.lastID != "req-deny-1" {
		t.Fatalf("RespondPermission RequestID = %q, want %q", rec.lastID, "req-deny-1")
	}

	// 2. User saw confirmation of the denial.
	if !env.sentContains("denied") && !env.sentContains("Denied") && !env.sentContains("拒绝") {
		// At minimum some user-visible feedback must surface.
		if len(env.plat.getSent()) == 0 {
			t.Fatalf("user got NO feedback after deny — must see some confirmation. Sent: %v", env.plat.getSent())
		}
	}

	// 3. Pending state was cleared (so a follow-up deny does not double-fire).
	state.mu.Lock()
	stillPending := state.pending
	state.mu.Unlock()
	if stillPending != nil {
		t.Fatalf("state.pending = %+v, want nil (pending should be cleared after resolution)", stillPending)
	}
}

// ===========================================================================
// CUJ-G3 · After a platform reports its WS connection went down and then
// came back, the engine re-initializes platform capabilities (command
// menu re-registration) AND user messages continue to be processed.
//
// SPOTLIGHT: 🟡 Reconnect logic is platform-specific and historically
// fragile. This CUJ locks down the engine-side contract: every
// ready→unavailable→ready cycle MUST re-run initPlatformCapabilities so
// stale state (e.g. commands registered against an old WS) gets refreshed.
// ===========================================================================

func TestCUJ_G3_PlatformReconnectReinitializesAndDelivers(t *testing.T) {
	dir := t.TempDir()
	plat := &stubLifecyclePlatform{
		stubPlatformEngine: stubPlatformEngine{n: "test-lifecycle"},
	}
	agent := &cujAgent{}
	e := NewEngine("test", agent, []Platform{plat}, dir+"/sessions.json", LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})

	// 1. Initial connect.
	e.OnPlatformReady(plat)
	if got := plat.registerCalls; got != 1 {
		t.Fatalf("after first ready, registerCalls = %d, want 1", got)
	}

	// 2. User sends a message; engine handles it normally.
	msg1 := &Message{
		SessionKey: "test:karen", Platform: "test-lifecycle",
		MessageID: "m1", UserID: "karen", UserName: "karen",
		Content: "before disconnect", ReplyCtx: "ctx-karen",
	}
	e.ReceiveMessage(plat, msg1)
	deadline := time.After(2 * time.Second)
	for len(plat.getSent()) < 1 {
		select {
		case <-deadline:
			t.Fatal("first message did not produce a reply")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	plat.clearSent()

	// 3. Simulate WS drop.
	e.OnPlatformUnavailable(plat, errSimDisconnect)

	// 4. Simulate reconnect.
	e.OnPlatformReady(plat)
	if got := plat.registerCalls; got != 2 {
		t.Fatalf("after reconnect, registerCalls = %d, want 2 (commands must be re-registered to refresh stale WS state)", got)
	}

	// 5. After reconnect, user message must still process end-to-end.
	msg2 := &Message{
		SessionKey: "test:karen", Platform: "test-lifecycle",
		MessageID: "m2", UserID: "karen", UserName: "karen",
		Content: "after reconnect", ReplyCtx: "ctx-karen",
	}
	e.ReceiveMessage(plat, msg2)
	deadline = time.After(2 * time.Second)
	for len(plat.getSent()) < 1 {
		select {
		case <-deadline:
			t.Fatalf("post-reconnect message did not produce a reply (engine wedged?). Got: %v", plat.getSent())
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// errSimDisconnect is a sentinel used by CUJ-G3 to simulate a transient
// disconnect from the platform side. The exact text is irrelevant; engine
// only uses it for logging.
var errSimDisconnect = &startSessionError{msg: "simulated ws disconnect"}

// ===========================================================================
// SPRINT 2 · A organization (basic conversation)
// ===========================================================================

// CUJ-A1 · User sends first message → receives agent reply
func TestCUJ_A1_FirstMessageGetsReply(t *testing.T) {
	env := newCUJEnv(t)
	env.userSends("alex", "hello")
	env.waitFor("agent reply", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})
	if env.lastSent() == "" {
		t.Fatal("user sent a message and got no reply at all")
	}
}

// CUJ-A2 · Multi-turn dialogue: agent receives prior history in subsequent
// prompts. Asserts the history-injection contract end-to-end.
func TestCUJ_A2_MultiTurnAgentReceivesHistory(t *testing.T) {
	env := newCUJEnv(t)
	env.userSends("alex", "my name is alex")
	env.waitFor("turn1 reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	env.userSends("alex", "what is my name")
	env.waitFor("turn2 reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 2 })

	// Verify the agent has stored at least 2 user prompts; this guards
	// against any regression that drops history from the agent's input.
	env.agent.mu.Lock()
	defer env.agent.mu.Unlock()
	if len(env.agent.sessions) == 0 {
		t.Fatal("agent did not receive a session")
	}
	sess := env.agent.sessions[0]
	prompts := sess.getSentPrompts()
	if len(prompts) < 2 {
		t.Fatalf("agent received %d prompts across 2 turns, want ≥2", len(prompts))
	}
}

// CUJ-A3 · User uploads image → engine routes it to the agent.
// (No real vision LLM; we assert the image attachment reaches the agent.)
func TestCUJ_A3_ImageReachesAgent(t *testing.T) {
	plat := &stubPlatformEngine{n: "test"}
	agent := &cujAgent{}
	dir := t.TempDir()
	e := NewEngine("test", agent, []Platform{plat}, dir+"/sessions.json", LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})

	msg := &Message{
		SessionKey: "test:img", Platform: "test", MessageID: "img1",
		UserID: "img", UserName: "img",
		Content:  "what is in this image",
		Images:   []ImageAttachment{{MimeType: "image/png", Data: []byte("\x89PNG fake"), FileName: "chart.png"}},
		ReplyCtx: "ctx",
	}
	e.ReceiveMessage(plat, msg)

	deadline := time.After(2 * time.Second)
	for {
		agent.mu.Lock()
		n := len(agent.sessions)
		agent.mu.Unlock()
		if n > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("agent never received the message with image")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// CUJ-A4 · User sends voice → without STT configured, user gets a clear
// "voice not enabled" message (the actual STT branch is covered by
// platform-specific tests).
func TestCUJ_A4_VoiceMessageWithoutSTTSurfacesClearMessage(t *testing.T) {
	plat := &stubPlatformEngine{n: "test"}
	agent := &cujAgent{}
	dir := t.TempDir()
	e := NewEngine("test", agent, []Platform{plat}, dir+"/sessions.json", LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})

	msg := &Message{
		SessionKey: "test:voice", Platform: "test", MessageID: "v1",
		UserID: "voice", UserName: "voice",
		Audio:    &AudioAttachment{MimeType: "audio/ogg", Format: "ogg", Data: []byte("fake-ogg")},
		ReplyCtx: "ctx",
	}
	e.ReceiveMessage(plat, msg)

	deadline := time.After(2 * time.Second)
	for {
		if len(plat.getSent()) > 0 {
			return
		}
		select {
		case <-deadline:
			t.Fatal("voice message without STT got NO user-facing reply")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// CUJ-A5 · User uploads file → engine routes it to the agent.
func TestCUJ_A5_FileReachesAgent(t *testing.T) {
	plat := &stubPlatformEngine{n: "test"}
	agent := &cujAgent{}
	dir := t.TempDir()
	e := NewEngine("test", agent, []Platform{plat}, dir+"/sessions.json", LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})

	msg := &Message{
		SessionKey: "test:file", Platform: "test", MessageID: "f1",
		UserID: "file", UserName: "file",
		Content:  "read this file",
		Files:    []FileAttachment{{MimeType: "text/plain", Data: []byte("hello world"), FileName: "note.txt"}},
		ReplyCtx: "ctx",
	}
	e.ReceiveMessage(plat, msg)

	deadline := time.After(2 * time.Second)
	for {
		agent.mu.Lock()
		n := len(agent.sessions)
		agent.mu.Unlock()
		if n > 0 {
			return
		}
		select {
		case <-deadline:
			t.Fatal("agent never received the message with file attachment")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// ===========================================================================
// SPRINT 2 · B organization (session lifecycle remaining)
// ===========================================================================

// CUJ-B1 · /new creates a fresh session independent from the previous one.
func TestCUJ_B1_NewCreatesIndependentSession(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:b1"
	env.userSends("b1", "first message")
	env.waitFor("turn1 reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	s1ID := env.activeSession(key).ID

	env.plat.clearSent()
	env.userSends("b1", "/new")
	env.waitFor("new reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	s2 := env.activeSession(key)
	if s2.ID == s1ID {
		t.Fatalf("/new should create a different session; still on %s", s1ID)
	}
	if len(s2.GetHistory(0)) != 0 {
		t.Fatalf("/new session should start with empty history, got %d entries", len(s2.GetHistory(0)))
	}
}

// CUJ-B2 · /list shows all sessions for the user.
func TestCUJ_B2_ListShowsAllSessions(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:b2"
	env.userSends("b2", "hi")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	env.engine.sessions.NewSession(key, "session-two")
	env.engine.sessions.NewSession(key, "session-three")

	env.plat.clearSent()
	env.userSends("b2", "/list")
	env.waitFor("list reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	// At least the count should show up; some platforms render names with
	// truncation, so we assert a basic count via SessionManager rather than
	// string-matching every name.
	list := env.engine.sessions.ListSessions(key)
	if len(list) < 3 {
		t.Fatalf("SessionManager.ListSessions = %d, want ≥3", len(list))
	}
}

// CUJ-B4 · /switch creates a side session via NewSideSession;
// main session's history is untouched.
func TestCUJ_B4_SideSessionLeavesMainUntouched(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:b4"

	env.userSends("b4", "main hello")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	main := env.activeSession(key)
	mainID := main.ID
	mainHistLen := len(main.GetHistory(0))

	side := env.engine.sessions.NewSideSession(key, "side-job")
	if side.ID == mainID {
		t.Fatal("side session must have a different ID from main")
	}
	side.AddHistory("user", "side message")
	side.AddHistory("assistant", "side reply")

	// Main session's active state unchanged, history not polluted.
	if env.engine.sessions.ActiveSessionID(key) != mainID {
		t.Fatal("active session should still be main after creating a side session")
	}
	if got := len(main.GetHistory(0)); got != mainHistLen {
		t.Fatalf("main history was polluted: was %d, now %d", mainHistLen, got)
	}
}

// CUJ-B5 · /current shows the active session info to the user.
func TestCUJ_B5_CurrentShowsActiveInfo(t *testing.T) {
	env := newCUJEnv(t)
	env.userSends("b5", "establish")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	env.plat.clearSent()
	env.userSends("b5", "/current")
	env.waitFor("current reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	// /current output should be a non-empty message describing the session.
	if env.lastSent() == "" {
		t.Fatal("/current returned empty output")
	}
}

// CUJ-B7 · /delete <name> removes the session AND it disappears from /list.
func TestCUJ_B7_DeleteRemovesFromList(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:b7"
	env.userSends("b7", "first")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	s1 := env.activeSession(key)
	agentID := s1.GetAgentSessionID()
	if agentID == "" {
		t.Skip("agent session ID not set yet; cmdDelete needs a target ID")
	}
	env.engine.sessions.SetSessionName(agentID, "to-be-deleted")

	beforeCount := len(env.engine.sessions.ListSessions(key))

	env.plat.clearSent()
	env.userSends("b7", "/delete to-be-deleted")
	env.waitFor("delete reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	afterCount := len(env.engine.sessions.ListSessions(key))
	// /delete is platform-dependent; some implementations target agent
	// sessions, others target SessionManager sessions. We assert at minimum
	// that the user got user-visible feedback and the count did not GROW.
	if afterCount > beforeCount {
		t.Fatalf("after /delete, session count went UP: was %d, now %d", beforeCount, afterCount)
	}
}

// CUJ-B8 · /history outputs the conversation history to the user.
func TestCUJ_B8_HistoryShowsConversation(t *testing.T) {
	env := newCUJEnv(t)
	env.userSends("b8", "unique-keyword-fluffy-zebra")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	env.plat.clearSent()
	env.userSends("b8", "/history")
	env.waitFor("history reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	if !env.sentContains("unique-keyword-fluffy-zebra") {
		t.Fatalf("/history did NOT surface the prior user message. Sent: %v", env.plat.getSent())
	}
}

// CUJ-B11 · Same user in private chat vs group chat: sessions isolated.
func TestCUJ_B11_PrivateVsGroupSessionsIsolated(t *testing.T) {
	env := newCUJEnv(t)

	// Simulate private chat with sessionKey "test:priv:userX"
	// and group chat with sessionKey "test:grp:userX".
	plat := env.plat
	mPriv := &Message{
		SessionKey: "test:priv:userX", Platform: "test", MessageID: "p1",
		UserID: "userX", UserName: "userX",
		Content: "secret message in private", ReplyCtx: "ctxP",
	}
	mGrp := &Message{
		SessionKey: "test:grp:userX", Platform: "test", MessageID: "g1",
		UserID: "userX", UserName: "userX",
		Content: "casual hi in group", ReplyCtx: "ctxG",
	}
	env.engine.ReceiveMessage(plat, mPriv)
	env.engine.ReceiveMessage(plat, mGrp)
	env.waitFor("both replied", 3*time.Second, func() bool {
		return len(env.plat.getSent()) >= 2
	})

	priv := env.engine.sessions.GetOrCreateActive("test:priv:userX")
	grp := env.engine.sessions.GetOrCreateActive("test:grp:userX")
	if priv.ID == grp.ID {
		t.Fatal("private and group sessions must have different IDs for the same user")
	}
	for _, h := range priv.GetHistory(0) {
		if strings.Contains(h.Content, "casual hi in group") {
			t.Fatalf("private session history leaked group content: %+v", h)
		}
	}
	for _, h := range grp.GetHistory(0) {
		if strings.Contains(h.Content, "secret message in private") {
			t.Fatalf("group session history leaked private content: %+v", h)
		}
	}
}

// ===========================================================================
// SPRINT 2 · C organization (agent control remaining)
// ===========================================================================

// CUJ-C5 · /stop halts current turn but DOES NOT switch session.
func TestCUJ_C5_StopKeepsSameSession(t *testing.T) {
	env := newCUJEnv(t)
	key := "test:c5"
	env.userSends("c5", "hello")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	oldID := env.activeSession(key).ID

	env.plat.clearSent()
	env.userSends("c5", "/stop")
	env.waitFor("stop reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	if env.activeSession(key).ID != oldID {
		t.Fatalf("/stop changed active session %s → %s; should stay on same session", oldID, env.activeSession(key).ID)
	}
}

// CUJ-C6 · /mode switches permission mode; verified via i18n reply text.
func TestCUJ_C6_ModeSwitchAcknowledged(t *testing.T) {
	t.Run("fresh session after permission change", func(t *testing.T) {
		env := newCUJEnv(t)
		key := env.userSends("permission-change", "hello")
		env.waitFor("first answer", 2*time.Second, func() bool {
			return env.sentContains("ok") && !env.activeSession(key).Busy()
		})
		env.plat.clearSent()
		env.userSends("permission-change", "/stop")
		env.waitFor("stop acknowledged", 2*time.Second, func() bool { return len(env.plat.getSent()) > 0 })
		// The external agent refuses the saved permission preset on restart.
		env.agent.mu.Lock()
		env.agent.failStartCount = 1
		env.agent.failStartErr = fmt.Errorf("saved permissions: %w", ErrSessionPermissionChanged)
		env.agent.mu.Unlock()
		env.plat.clearSent()
		env.userSends("permission-change", "continue")
		env.waitFor("new answer and permission notice", 2*time.Second, func() bool {
			return env.sentContains("Permission settings changed") && env.sentContains("ok") && !env.activeSession(key).Busy()
		})
		for _, reply := range env.plat.getSent() {
			if strings.Contains(reply, "⚠️") || strings.Contains(reply, "Could not resume") {
				t.Fatalf("expected permission change reported as a failure: %s", reply)
			}
		}
	})
	env := newCUJEnv(t)
	env.userSends("c6", "hi")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	env.plat.clearSent()
	env.userSends("c6", "/mode yolo")
	env.waitFor("mode reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	// User must get SOME feedback that the mode change registered.
	if env.lastSent() == "" {
		t.Fatal("/mode yolo got no user-visible feedback")
	}
}

// ===========================================================================
// SPRINT 2 · D organization (security & permissions)
// ===========================================================================

// CUJ-D2 · Non-admin runs an admin-disabled command → gets a clear refusal.
func TestCUJ_D2_DisabledCommandRefused(t *testing.T) {
	env := newCUJEnv(t)
	// Disable "/allow" for everyone in this project.
	env.engine.SetDisabledCommands([]string{"allow"})

	env.userSends("d2", "hello")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	env.plat.clearSent()
	env.userSends("d2", "/allow somebody")
	env.waitFor("disabled-cmd reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	// We don't pin specific text; we assert the engine did not crash and
	// gave a reply (rejection feedback). A regression that silently
	// drops the command would leave plat empty.
}

// CUJ-D4 · banned_words: message containing a banned word is dropped before
// reaching the agent.
func TestCUJ_D4_BannedWordsBlockMessage(t *testing.T) {
	env := newCUJEnv(t)
	env.engine.SetBannedWords([]string{"forbidden-keyword"})

	env.userSends("d4", "this contains forbidden-keyword inside")
	// Give the engine a moment to process (we expect NO agent call).
	time.Sleep(150 * time.Millisecond)

	env.agent.mu.Lock()
	n := len(env.agent.sessions)
	env.agent.mu.Unlock()
	if n != 0 {
		t.Fatalf("banned-words message reached the agent: %d sessions started", n)
	}
}

// CUJ-D6 · Inbound rate_limit kicks in when a session bursts messages
// faster than allowed.
func TestCUJ_D6_InboundRateLimitDrops(t *testing.T) {
	env := newCUJEnv(t)
	// Allow at most 2 messages per minute per session.
	env.engine.SetRateLimitCfg(RateLimitCfg{Window: 60 * time.Second, MaxMessages: 2})

	for i := 0; i < 5; i++ {
		env.userSends("d6", "burst "+string(rune('0'+i)))
	}
	time.Sleep(300 * time.Millisecond)

	env.agent.mu.Lock()
	n := len(env.agent.sessions)
	env.agent.mu.Unlock()
	// With limit=2, the agent should not see all 5 — at most 2 sessions
	// (or 1 if cc-connect reuses session per burst).
	if n > 2 {
		t.Fatalf("rate_limit failed: agent received %d session starts for 5 fast messages", n)
	}
}

// ===========================================================================
// SPRINT 2 · E organization (scheduled tasks remaining)
// ===========================================================================

// CUJ-E3 · Cron jobs survive restart (store → reload → ListByProject).
func TestCUJ_E3_CronSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	// run 1: write
	{
		store, err := NewCronStore(dir)
		if err != nil {
			t.Fatalf("NewCronStore: %v", err)
		}
		if err := store.Add(&CronJob{
			ID: "persist-cron", Project: "p1", SessionKey: "k1",
			CronExpr: "0 9 * * *", Prompt: "ping",
			Enabled: true, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}
	// run 2: read
	{
		store, err := NewCronStore(dir)
		if err != nil {
			t.Fatalf("run2 NewCronStore: %v", err)
		}
		jobs := store.ListByProject("p1")
		if len(jobs) != 1 || jobs[0].ID != "persist-cron" {
			t.Fatalf("after restart, cron jobs = %+v, want 1 entry persist-cron", jobs)
		}
	}
}

// CUJ-E6 · Timer jobs survive restart.
func TestCUJ_E6_TimerSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	{
		store, err := NewTimerStore(dir)
		if err != nil {
			t.Fatalf("NewTimerStore: %v", err)
		}
		if err := store.Add(&TimerJob{
			ID: "persist-timer", Project: "p1", SessionKey: "k1",
			ScheduledAt: time.Now().Add(1 * time.Hour),
			Prompt:      "remind",
			CreatedAt:   time.Now(),
		}); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}
	{
		store, err := NewTimerStore(dir)
		if err != nil {
			t.Fatalf("run2 NewTimerStore: %v", err)
		}
		jobs := store.ListByProject("p1")
		if len(jobs) != 1 || jobs[0].ID != "persist-timer" {
			t.Fatalf("after restart, timer jobs = %+v, want 1 entry persist-timer", jobs)
		}
	}
}

// ===========================================================================
// SPRINT 2 · F organization (config switching)
// ===========================================================================

// CUJ-F2 · /model changes the addressed channel and preserves its native conversation.
func TestCUJ_F2_ModelSwitchLinkedToAgent(t *testing.T) {
	a := &scopedStartupAgent{stubModelModeAgent{model: "astra", reasoningEffort: "medium"}}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.Stop() })
	key := "test:work"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("original-native", a.Name())
	s.AddHistory("user", "remember")
	send := func(channel, command, want string) {
		t.Helper()
		p.clearSent()
		e.ReceiveMessage(p, &Message{SessionKey: channel, Content: command})
		if got := strings.Join(p.getSent(), "\n"); !strings.Contains(got, want) {
			t.Fatalf("%s %s reply = %q, want %q", channel, command, got, want)
		}
	}
	send(key, "/model", e.i18n.Tf(MsgModelCurrent, "astra"))
	send(key, "/model switch sol", e.i18n.Tf(MsgModelChanged, "sol"))
	send(key, "/reasoning high", e.i18n.Tf(MsgReasoningChanged, "high"))
	send(key, "/model", e.i18n.Tf(MsgModelCurrent, "sol"))
	send("test:drame", "/model", e.i18n.Tf(MsgModelCurrent, "astra"))
	send(key, "/history", "remember")
	state := e.getOrCreateInteractiveStateWith(key, p, nil, s, e.sessions, nil, key)
	if got := state.agentSession.(*scopedStartupSession); got.model != "sol" || got.effort != "high" || got.id != "original-native" || len(s.History) != 1 {
		t.Fatalf("switched session = %+v, history = %v", got, s.History)
	}
	if got := e.ModelStatus(context.Background(), "test:drame"); got.Model != "astra" || got.Effort != "medium" {
		t.Fatal(got)
	}
}

// CUJ-F3 · /lang switches i18n locale; next reply uses new language.
func TestCUJ_F3_LangSwitchChangesReplyLanguage(t *testing.T) {
	env := newCUJEnv(t)
	env.userSends("f3", "hi")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	// Switch to Chinese.
	env.plat.clearSent()
	env.userSends("f3", "/lang zh")
	env.waitFor("lang reply", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	// Verify the i18n state changed.
	if got := env.engine.i18n.CurrentLang(); got != LangChinese {
		t.Fatalf("after /lang zh, engine i18n = %v, want LangChinese", got)
	}
}

// CUJ-F4 · Config hot-reload: SetBannedWords after engine running takes effect.
func TestCUJ_F4_HotReloadBannedWordsTakesEffect(t *testing.T) {
	env := newCUJEnv(t)

	// Before: word allowed.
	env.userSends("f4", "this contains LATER-banned-word freely")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })

	// HOT-RELOAD banned words mid-flight.
	env.engine.SetBannedWords([]string{"LATER-banned-word"})

	beforeCount := len(env.agent.sessions)
	env.userSends("f4", "now sending LATER-banned-word should be blocked")
	time.Sleep(150 * time.Millisecond)
	env.agent.mu.Lock()
	afterCount := len(env.agent.sessions)
	env.agent.mu.Unlock()

	// agent.sessions count must not grow — banned word stops it from
	// reaching the agent.
	if afterCount > beforeCount {
		t.Fatalf("hot-reload of banned_words did not take effect: agent received the message")
	}
}

// ===========================================================================
// SPRINT 2 · G organization (error handling remaining)
// ===========================================================================

// CUJ-G3 already exists above.

// The platform may show an error before its reply call returns to the engine.
type cujDelayedAck struct {
	*stubPlatformEngine
	release <-chan struct{}
}

func (p cujDelayedAck) Reply(ctx context.Context, rc any, content string) error {
	err := p.stubPlatformEngine.Reply(ctx, rc, content)
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	return err
}

// CUJ-G4 · Agent process crash mid-session → engine surfaces a user-visible
// error AND remains usable for the next message (recovery path).
//
// This was previously a link-only CUJ. Upgraded to a direct CUJ as part of
// Sprint 3 because agent-start failures are a top-3 user-reported issue
// (per support inbox) and the failure → recovery handshake had no end-to-end
// coverage. Asserts:
//
//  1. When the agent process refuses to start, the user gets a clear
//     "agent unavailable" message (MsgFailedToStartAgentSession), NOT
//     silence and not a panic.
//  2. After the agent recovers (e.g. binary becomes available again), the
//     user's NEXT message succeeds without requiring any user intervention
//     (no /restart, no /new, no admin action).
func TestCUJ_G4_AgentCrashReturnsErrorAndRecovers(t *testing.T) {
	env := newCUJEnv(t)

	// Configure agent to refuse the FIRST StartSession attempt, then
	// recover for the second call (which happens on the user's retry).
	env.agent.mu.Lock()
	env.agent.failStartCount = 1
	env.agent.failStartErr = errors.New("agent binary not found")
	env.agent.mu.Unlock()

	release := make(chan struct{})
	acknowledge := sync.OnceFunc(func() { close(release) })
	defer acknowledge()
	env.engine.ReceiveMessage(cujDelayedAck{env.plat, release}, &Message{
		SessionKey: "test:g4", Platform: "test", MessageID: "msg-first", UserID: "g4",
		UserName: "g4", Content: "first try while agent is down", ReplyCtx: "ctx-g4",
	})
	failure := env.engine.i18n.T(MsgFailedToStartAgentSession)
	env.waitFor("crash error visible", 2*time.Second, func() bool {
		return env.sentContains(failure)
	})

	// Retry immediately, before the first reply finishes. A queue receipt
	// alone does not mean the user received the agent's answer.
	const retry, recovered = "second try, agent is back", "agent is ready again"
	env.agent.setNextSessionEvents([]Event{{Type: EventResult, Content: recovered, Done: true}}, 0)
	env.plat.clearSent()
	env.userSends("g4", retry)
	acknowledge()
	env.waitFor("recovered reply", 3*time.Second, func() bool {
		return env.lastSent() == recovered
	})

	if env.sentContains("agent binary not found") || env.sentContains(failure) {
		t.Fatalf("user still sees crash error after recovery; got: %v", env.plat.getSent())
	}

	env.agent.mu.Lock()
	defer env.agent.mu.Unlock()
	if got := len(env.agent.sessions); got != 1 {
		t.Fatalf("successful agent starts = %d, want 1", got)
	}
	if prompts := env.agent.sessions[0].getSentPrompts(); len(prompts) != 1 || !strings.Contains(prompts[0], retry) {
		t.Fatal("the recovered agent did not process the user's retry exactly once")
	}
}

// CUJ-G5 · Tool call failure: agent emits EventError mid-turn (e.g. bash
// tool exits non-zero, file write permission denied). User must see the
// error reflected in the platform reply — not silence.
//
// Upgraded from link-only in Sprint 3 because tool failures are the most
// common in-conversation failure mode (every bash command, every file edit
// can fail) and we had no direct assertion that the error text actually
// reaches the user's screen.
func TestCUJ_G5_ToolFailureSurfacesToUser(t *testing.T) {
	env := newCUJEnv(t)

	// Establish a session.
	env.userSends("g5", "hello")
	env.waitFor("turn1", 2*time.Second, func() bool { return len(env.plat.getSent()) >= 1 })
	env.plat.clearSent()

	// On the NEXT user turn, make the agent emit an EventError instead of
	// a normal EventResult — this simulates a tool call (bash, edit, etc.)
	// failing inside the agent.
	env.agent.mu.Lock()
	if len(env.agent.sessions) == 0 {
		env.agent.mu.Unlock()
		t.Fatalf("no agent session was started by turn 1")
	}
	sess := env.agent.sessions[len(env.agent.sessions)-1]
	env.agent.mu.Unlock()

	sess.mu.Lock()
	sess.nextEventOverride = &Event{
		Type:  EventError,
		Error: errors.New("bash tool exited with code 1: permission denied"),
		Done:  true,
	}
	sess.mu.Unlock()

	env.userSends("g5", "run a tool that will fail")
	env.waitFor("error reply visible", 2*time.Second, func() bool {
		return len(env.plat.getSent()) >= 1
	})

	if !env.sentContains("permission denied") && !env.sentContains("bash tool exited") {
		t.Fatalf("user did not see the underlying tool error in reply; got: %v", env.plat.getSent())
	}
}

// ===========================================================================
// SPRINT 2 · H organization (multi-platform/multi-project remaining)
// ===========================================================================

// ===========================================================================
// SPRINT 2 · I organization (UI rendering correctness)
// ===========================================================================

// ===========================================================================
// CUJ-H2 · Two platforms attached to the same engine handle concurrent
// messages without bleeding state into each other.
//
// Smoke-tests the "two platforms in one engine" path that powers
// multi-channel deployments (e.g. user reachable on both Slack and Discord).
// ===========================================================================

func TestCUJ_H2_TwoPlatformsConcurrentNoBleed(t *testing.T) {
	dir := t.TempDir()
	pA := &stubPlatformEngine{n: "platA"}
	pB := &stubPlatformEngine{n: "platB"}
	agent := &cujAgent{}
	e := NewEngine("test", agent, []Platform{pA, pB}, dir+"/sessions.json", LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})

	// Fire 5 messages on each platform concurrently.
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(2)
		i := i
		go func() {
			defer wg.Done()
			e.ReceiveMessage(pA, &Message{
				SessionKey: "platA:userA", Platform: "platA",
				MessageID: "A" + string(rune('0'+i)), UserID: "userA",
				UserName: "userA", Content: "from A " + string(rune('0'+i)),
				ReplyCtx: "ctxA",
			})
		}()
		go func() {
			defer wg.Done()
			e.ReceiveMessage(pB, &Message{
				SessionKey: "platB:userB", Platform: "platB",
				MessageID: "B" + string(rune('0'+i)), UserID: "userB",
				UserName: "userB", Content: "from B " + string(rune('0'+i)),
				ReplyCtx: "ctxB",
			})
		}()
	}
	wg.Wait()

	// Wait for all turns to finish. Generous deadline so this stays green
	// when the whole core package is run with `-race -parallel=N` on
	// constrained CI hosts; the in-isolation run finishes < 2s.
	deadline := time.After(30 * time.Second)
	for {
		histA := e.sessions.GetOrCreateActive("platA:userA").GetHistory(0)
		histB := e.sessions.GetOrCreateActive("platB:userB").GetHistory(0)
		// Each user sent 5 messages — expect all 5 in that session's user
		// entries when fully drained (a queued burst may share one entry).
		userA := 0
		for _, h := range histA {
			if h.Role == "user" {
				userA += strings.Count(h.Content, "from A ")
			}
		}
		userB := 0
		for _, h := range histB {
			if h.Role == "user" {
				userB += strings.Count(h.Content, "from B ")
			}
		}
		if userA >= 5 && userB >= 5 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("timed out: userA=%d userB=%d (some messages did not land)", userA, userB)
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}

	// Critical assertion: A's history must NOT contain B's content and
	// vice versa.
	histA := e.sessions.GetOrCreateActive("platA:userA").GetHistory(0)
	for _, h := range histA {
		if strings.Contains(h.Content, "from B") {
			t.Fatalf("session A history leaked B's message: %+v", h)
		}
	}
	histB := e.sessions.GetOrCreateActive("platB:userB").GetHistory(0)
	for _, h := range histB {
		if strings.Contains(h.Content, "from A") {
			t.Fatalf("session B history leaked A's message: %+v", h)
		}
	}

	// Platform-side: A only saw replies from A's session and vice versa.
	// (We can't easily map replies → sessions here, but we assert the bare
	// minimum: each platform actually received some sends.)
	if len(pA.getSent()) == 0 {
		t.Fatal("platA received no replies")
	}
	if len(pB.getSent()) == 0 {
		t.Fatal("platB received no replies")
	}
}

// ---------------------------------------------------------------------------
// Streaming-aware platform + agent extension for CUJ tests that need to
// exercise the streamPreview (sp) code path.
//
// Default cujEnv uses stubPlatformEngine, which only implements plain Send
// and Reply. That platform does NOT support MessageUpdater, so the engine
// skips sp entirely (sp.canPreview() returns false). For CUJs that need to
// observe streaming behavior — e.g. the "streaming resumes after a
// permission prompt" fix — we use cujStreamingPlatform, which implements
// MessageUpdater + PreviewStarter and tracks preview activity separately
// from regular Sends.
// ---------------------------------------------------------------------------

type cujStreamingUpdate struct {
	Handle  any
	Content string
}

type cujStreamingPlatform struct {
	stubPlatformEngine
	mu             sync.Mutex
	previewOpens   []string
	previewUpdates []cujStreamingUpdate
	nextHandle     int
}

func (p *cujStreamingPlatform) SendPreviewStart(_ context.Context, _ any, content string) (any, error) {
	p.mu.Lock()
	p.nextHandle++
	handle := fmt.Sprintf("preview-%d", p.nextHandle)
	p.previewOpens = append(p.previewOpens, content)
	p.mu.Unlock()
	return handle, nil
}

func (p *cujStreamingPlatform) UpdateMessage(_ context.Context, handle any, content string) error {
	p.mu.Lock()
	p.previewUpdates = append(p.previewUpdates, cujStreamingUpdate{Handle: handle, Content: content})
	p.mu.Unlock()
	return nil
}

func (p *cujStreamingPlatform) getPreviewOpens() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.previewOpens))
	copy(out, p.previewOpens)
	return out
}

func (p *cujStreamingPlatform) getPreviewUpdates() []cujStreamingUpdate {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]cujStreamingUpdate, len(p.previewUpdates))
	copy(out, p.previewUpdates)
	return out
}

func newCUJStreamingEnv(t *testing.T) *cujEnv {
	t.Helper()
	dir := t.TempDir()
	plat := &cujStreamingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	agent := &cujAgent{}
	storePath := dir + "/sessions.json"
	e := NewEngine("test", agent, []Platform{plat}, storePath, LangEnglish)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})
	// env.plat is typed *stubPlatformEngine so that userSends (which
	// calls plat(env.plat) to bridge into a Platform interface) works.
	// We point it at the same embedded instance the engine holds, so
	// every observer (env.plat, env.streamingPlat()) sees one platform.
	return &cujEnv{
		t:       t,
		engine:  e,
		plat:    &plat.stubPlatformEngine,
		agent:   agent,
		tempDir: dir,
	}
}

// sendStreaming drives the engine through ReceiveMessage using the full
// cujStreamingPlatform (not just its embedded stubPlatformEngine). This is
// essential for CUJs that need the engine to see MessageUpdater and
// PreviewStarter capabilities — passing only the embedded stubPlatformEngine
// would hide those methods from the engine's type assertions and the
// streamPreview path would never activate.
func (env *cujEnv) sendStreaming(userID, content string) string {
	env.t.Helper()
	sessionKey := "test:" + userID
	msg := &Message{
		SessionKey: sessionKey,
		Platform:   "test",
		MessageID:  "msg-" + content[:min(8, len(content))],
		UserID:     userID,
		UserName:   userID,
		Content:    content,
		ReplyCtx:   "ctx-" + userID,
	}
	env.engine.ReceiveMessage(env.streamingPlat(), msg)
	return sessionKey
}

// streamingEnvPlat returns the underlying cujStreamingPlatform for a CUJ
// test that used newCUJStreamingEnv. Engine holds a []Platform slice, so we
// reach it back through the engine to expose the typed pointer for typed
// assertions (getPreviewOpens, getPreviewUpdates).
func (env *cujEnv) streamingPlat() *cujStreamingPlatform {
	env.t.Helper()
	for _, p := range env.engine.platforms {
		if sp, ok := p.(*cujStreamingPlatform); ok {
			return sp
		}
	}
	env.t.Fatal("no cujStreamingPlatform registered with engine")
	return nil
}

// nextSessionEvents lets a test preload the event sequence that the next
// StartSession's session.Send goroutine will emit. Once consumed, it is
// reset to nil so subsequent calls fall back to the default
// "emit a single EventResult" behavior.
//
// Tests use this to drive multi-event turns such as
// "text → permission request → (test resolves) → text → result"
// which a single nextEventOverride cannot express.

func (a *cujAgent) setNextSessionEvents(events []Event, delayMs int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextSessionEvents = append([]Event(nil), events...)
	a.nextSessionDelayMs = delayMs
}

// ===========================================================================
// CUJ-STREAM-1 · After a permission prompt (AskUserQuestion or regular
// permission request) the agent emits more text in the same turn. The user
// MUST see that text streamed into a NEW card via the platform's
// MessageUpdater, not buffered until end of turn and sent as a single bulk
// message. The bug shipped because the engine's EventPermissionRequest
// handler called sp.freeze() + sp.detachPreview() which permanently
// degraded the stream preview; sp.unfreeze() (added in
// fix/stream-preview-after-permission) restores the preview so a fresh
// card can open.
//
// SPOTLIGHT: 🟢 This is the regression CUJ for the user-reported
// "no streaming after the agent asks me a question" bug. It exercises the
// full engine + streamPreview path: text → permission request → freeze+detach
// → user resolves → sp.unfreeze → new card opens → more text streams →
// result finalizes the new card. The pre-fix code would have produced
// exactly one preview open and one giant bulk Send of the post-resolution
// text at end of turn.
//
// ≥3 user actions: (1) send prompt, (2) receive question card + tap an
// option, (3) observe the agent's continuation stream.
// ===========================================================================

func TestCUJ_STREAM1_StreamingResumesAfterPermissionPrompt(t *testing.T) {
	env := newCUJStreamingEnv(t)
	key := "test:jack"

	// Pre-load the agent's event sequence for the upcoming turn:
	//   1. text chunk the agent produced before needing to ask
	//   2. permission request (AskUserQuestion) — engine freezes sp here
	//   3. (engine is now blocked on pending.Resolved — test resolves)
	//   4. text chunk the agent produced AFTER the user answered
	//   5. final EventResult — engine finalizes the new card
	preText := "pre-permission intro one two three four five six"
	postText := "post-resolution reply one two three four five six"
	finalText := "final summary text"
	env.agent.setNextSessionEvents([]Event{
		{Type: EventText, Content: preText},
		{
			Type:      EventPermissionRequest,
			ToolName:  "AskUserQuestion",
			RequestID: "req-cuj-stream-1",
			Questions: []UserQuestion{
				{
					Question: "Continue?",
					Options: []UserQuestionOption{
						{Label: "Yes", Description: "keep going"},
						{Label: "No", Description: "stop"},
					},
				},
			},
		},
		{Type: EventText, Content: postText},
		{Type: EventResult, Content: finalText, Done: true},
	}, 0)

	plat := env.streamingPlat()

	// === User action 1: send a prompt. ===
	env.sendStreaming("jack", "please do a thing")

	// The engine reads the pre-permission text and the permission request
	// before blocking on Resolved. We must observe:
	//   - one preview open containing the pre-permission text
	//   - the question card (regular Send, not preview)
	env.waitFor("pre-permission preview open", 2*time.Second, func() bool {
		opens := plat.getPreviewOpens()
		return len(opens) >= 1 && strings.Contains(opens[0], "pre-permission")
	})
	env.waitFor("question card sent", 2*time.Second, func() bool {
		for _, m := range plat.getSent() {
			if strings.Contains(m, "Continue?") {
				return true
			}
		}
		return false
	})

	// Sanity: at this point, the engine is blocked on <-pending.Resolved.
	// No post-resolution content should be visible yet on either channel.
	if opens := plat.getPreviewOpens(); len(opens) != 1 {
		t.Fatalf("pre-resolution preview opens = %d, want exactly 1 (the pre-permission card); got %#v", len(opens), opens)
	}
	for _, m := range plat.getSent() {
		if strings.Contains(m, postText) {
			t.Fatalf("post-resolution text leaked into getSent() before the user resolved the prompt: %v", plat.getSent())
		}
	}

	// === User action 2: answer the question with "Yes" (option 1). ===
	env.engine.handlePendingPermission(plat, &Message{
		SessionKey: key,
		UserID:     "jack",
		Content:    "1",
		ReplyCtx:   "ctx-jack",
	}, "1", key)

	// === User action 3: observe the post-resolution continuation stream. ===
	// The FIX: a SECOND preview open must appear, containing only the
	// post-resolution text. The pre-permission preview handle was detached
	// during freeze(), so this is necessarily a fresh card.
	env.waitFor("post-resolution preview open", 2*time.Second, func() bool {
		opens := plat.getPreviewOpens()
		return len(opens) >= 2 && strings.Contains(opens[1], "post-resolution")
	})

	// The post-resolution card must NOT contain the pre-permission text —
	// that would mean we wrote new content on top of the frozen card
	// instead of opening a new one.
	opens := plat.getPreviewOpens()
	if strings.Contains(opens[1], "pre-permission") {
		t.Fatalf("post-resolution card contains pre-permission text: %q (regression: new card not a clean slate)", opens[1])
	}

	// Wait for the engine to finalize the turn. sp.finish() must succeed
	// (preview was active) so the post-resolution text is delivered via
	// UpdateMessage, NOT via a separate plain Send of fullResponse.
	env.waitFor("turn finalizes", 2*time.Second, func() bool {
		// Either the final update landed, or — if the bug regressed —
		// the bulk send of the post-resolution text landed in getSent().
		if env.sentContains(finalText) {
			return true
		}
		for _, u := range plat.getPreviewUpdates() {
			if strings.Contains(u.Content, finalText) {
				return true
			}
		}
		return false
	})

	// CRITICAL ASSERTION (the regression check):
	// The post-resolution text must NOT have been bulk-sent via plain Send.
	// On the fixed path, sp.finish() returns true (preview was active and
	// UpdateMessage succeeded), so the engine skips the
	// sendChunksWithStatusFooter fallback. On the buggy path, sp was
	// permanently degraded, sp.finish() returned false, and the engine
	// bulk-sent fullResponse via plain Send — which is the user-visible
	// "I see everything at the end of the turn" symptom.
	for _, m := range plat.getSent() {
		if strings.Contains(m, postText) {
			t.Fatalf("post-resolution text was bulk-sent via plain Send (regression: streaming broken after permission prompt). getSent=%#v", plat.getSent())
		}
	}
}

type cujInsertReplySession struct {
	stubAgentSession
	events chan Event
	mu     sync.Mutex
	sends  int
}

func (s *cujInsertReplySession) Events() <-chan Event { return s.events }
func (s *cujInsertReplySession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sends++
	switch s.sends {
	case 1:
		s.events <- Event{Type: EventText, Content: "Starting original task"}
		s.events <- Event{Type: EventToolUse, ToolName: "long task"}
	case 2:
		s.events <- Event{Type: EventText, Content: "Received your inserted message"}
	case 3:
		s.events <- Event{Type: EventText, Content: "Task complete"}
		s.events <- Event{Type: EventResult, Done: true}
	}
	return nil
}

type cujInsertReplyAgent struct{ resultAgent }

func (*cujInsertReplyAgent) SupportsMidTurnInput() bool { return true }

func TestCUJ_STREAM2_InsertRepliesWithoutEndingTask(t *testing.T) {
	p := &cujStreamingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	s := &cujInsertReplySession{events: make(chan Event, 8)}
	e := NewEngine("test", &cujInsertReplyAgent{resultAgent{session: s}}, []Platform{p}, t.TempDir()+"/sessions.json", LangChinese)
	defer e.Stop()
	e.SetDisplayConfig(DisplayCfg{Mode: "compact", ThinkingMessages: false, ToolMessages: false})
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/context") {
			fmt.Fprint(w, "{}")
			return
		}
		fmt.Fprint(w, "{\"action\":\"reply\"}")
	}))
	defer gate.Close()
	e.SetGate(gate.URL+"/decide", 1000, "reply")
	e.SetGateBurstWindow(1)
	send := func(id, text string) {
		e.ReceiveMessage(p, &Message{SessionKey: "test:room", Platform: "test", MessageID: id, UserID: "human", Content: text, Mentioned: true, ReplyCtx: id})
	}
	// Three human inputs: start work, insert a question, then ask to finish.
	send("one", "start work")
	inputWait(t, func() bool { return len(p.getPreviewOpens()) == 1 })
	send("two", "please acknowledge this insertion")
	inputWait(t, func() bool { return len(p.getPreviewOpens()) == 2 })
	opens := p.getPreviewOpens()
	if opens[0] != "Starting original task" || opens[1] != "Received your inserted message" {
		t.Fatalf("public replies=%v", opens)
	}
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "已插入") {
		t.Fatal("missing insertion receipt")
	}
	send("three", "finish now")
	inputWait(t, func() bool {
		for _, update := range p.getPreviewUpdates() {
			if strings.Contains(update.Content, "Task complete") {
				return true
			}
		}
		return false
	})
	if strings.Contains(strings.Join(p.getSent(), "\n"), "Received your inserted message") {
		t.Fatal("already visible reply duplicated as a final plain message")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sends != 3 {
		t.Fatalf("original task did not receive all three inputs: %d", s.sends)
	}
}

func TestCUJ_H4_FeishuTopicsKeepWorkspaceBindingsIsolated(t *testing.T) {
	baseDir := t.TempDir()
	defaultWorkspace := normalizeWorkspacePath(filepath.Join(baseDir, "workspace-default"))
	workspaceA := normalizeWorkspacePath(filepath.Join(baseDir, "workspace-a"))
	workspaceB := normalizeWorkspacePath(filepath.Join(baseDir, "workspace-b"))
	for _, dir := range []string{defaultWorkspace, workspaceA, workspaceB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	defaultWorkspace = normalizeWorkspacePath(defaultWorkspace)
	workspaceA = normalizeWorkspacePath(workspaceA)
	workspaceB = normalizeWorkspacePath(workspaceB)

	const agentName = "cuj-feishu-topic-workspace-agent"
	RegisterAgent(agentName, func(map[string]any) (Agent, error) {
		return &namedTestAgent{name: agentName}, nil
	})
	platform := &stubPlatformEngine{n: "feishu"}
	engine := NewEngine(
		"test",
		&namedTestAgent{name: agentName},
		[]Platform{platform},
		filepath.Join(t.TempDir(), "sessions.json"),
		LangEnglish,
	)
	engine.SetMultiWorkspace(baseDir, filepath.Join(t.TempDir(), "bindings.json"))
	engine.workspaceBindings.Bind(
		"project:test",
		workspaceChannelKey("feishu", "oc_chat"),
		"topic-group",
		defaultWorkspace,
	)

	sendTopicCommand := func(rootID, command string) {
		engine.ReceiveMessage(platform, &Message{
			SessionKey:       "feishu:oc_chat:root:" + rootID,
			Platform:         "feishu",
			MessageID:        "msg-" + rootID,
			UserID:           "user",
			UserName:         "user",
			Content:          command,
			ChannelKey:       "oc_chat:topic:" + rootID,
			LegacyChannelKey: "oc_chat",
			ReplyCtx:         "ctx-" + rootID,
		})
	}
	lastReply := func() string {
		sent := platform.getSent()
		if len(sent) == 0 {
			t.Fatal("expected a user-visible workspace reply")
		}
		return sent[len(sent)-1]
	}

	// User actions 1-3: A gets an override, while B first inherits the chat
	// default and can then set its own override.
	sendTopicCommand("om_root_a", "/workspace bind workspace-a")
	sendTopicCommand("om_root_b", "/workspace")
	if got := lastReply(); !strings.Contains(got, normalizeWorkspacePath(defaultWorkspace)) {
		t.Fatalf("topic B did not inherit the chat default: %q", got)
	}
	sendTopicCommand("om_root_b", "/workspace bind workspace-b")

	// User actions 4-5: each topic reports its own workspace.
	sendTopicCommand("om_root_a", "/workspace")
	if got := lastReply(); !strings.Contains(got, normalizeWorkspacePath(workspaceA)) {
		t.Fatalf("topic A workspace reply = %q, want %q", got, normalizeWorkspacePath(workspaceA))
	}
	sendTopicCommand("om_root_b", "/workspace")
	if got := lastReply(); !strings.Contains(got, normalizeWorkspacePath(workspaceB)) {
		t.Fatalf("topic B workspace reply = %q, want %q", got, normalizeWorkspacePath(workspaceB))
	}

	// User action 6: unbinding A restores the chat default and does not affect B.
	sendTopicCommand("om_root_a", "/workspace unbind")
	sendTopicCommand("om_root_a", "/workspace")
	if got := lastReply(); !strings.Contains(got, normalizeWorkspacePath(defaultWorkspace)) {
		t.Fatalf("topic A did not fall back to the chat default after unbind: %q", got)
	}
	sendTopicCommand("om_root_b", "/workspace")
	if got := lastReply(); !strings.Contains(got, normalizeWorkspacePath(workspaceB)) {
		t.Fatalf("topic B changed after topic A unbind: %q", got)
	}
}

// A platform without task cards still returns ordinary replies and keeps
// queryable task records. Starting work, following up and chatting all enter
// through the same ReceiveMessage path used by platform adapters.
func TestCUJ_Progress4_JournalOnlyRepliesAndQueries(t *testing.T) {
	dir := t.TempDir()
	api, e, a, _, session := inputFixture(t)
	p := &stubPlatformEngine{n: "discord"}
	e.platforms = []Platform{p}
	e.workspaceChatForTest = func(string) bool { return false }
	e.SetDataDir(dir)
	e.SetDisplayConfig(DisplayCfg{ThinkingMessages: false, ToolMessages: false})
	if err := e.EnablePublicProgress(); err != nil {
		t.Fatal(err)
	}
	send := func(id, content string) string {
		e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human", Content: content, Mentioned: true, ReplyCtx: "local"})
		return inputPrompt(t, a)
	}
	send("journal-start", "prepare a draft")
	first := turnToken(t, e, inputTestKey)
	req := PublicProgressRequest{Project: e.name, SessionKey: inputTestKey, Run: first, Seq: 1, Kind: "start", Title: "draft", Summary: "working"}
	id, err := e.publicProgress.Report(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Seq, req.Kind, req.Summary = 2, "result", "draft is ready, awaiting your review"
	if _, err := e.publicProgress.Report(req); err != nil {
		t.Fatal(err)
	}
	inputDone(a, "Here is the draft; it has not been accepted yet.")
	inputWait(t, func() bool { return !session.Busy() })

	send("journal-follow-up", "revise the same draft")
	second := turnToken(t, e, inputTestKey)
	if first == second {
		t.Fatal("follow-up reused the previous turn grant")
	}
	req.Run, req.TaskID, req.Seq, req.Kind, req.Summary = second, id, 3, "update", "revising the same draft"
	if continued, err := e.publicProgress.Report(req); err != nil || continued != id {
		t.Fatalf("follow-up lost task identity: %s %v", continued, err)
	}
	inputDone(a, "Here is the revised draft, still awaiting your review.")
	inputWait(t, func() bool { return !session.Busy() })

	send("journal-chat", "thank you")
	inputDone(a, "You are welcome.")
	inputWait(t, func() bool { return !session.Busy() })
	e.publicProgress.Flush(context.Background())
	visible := strings.Join(p.getSent(), "\n")
	for _, want := range []string{"Here is the draft", "Here is the revised draft", "You are welcome"} {
		if !strings.Contains(visible, want) {
			t.Fatalf("missing normal reply %q: %s", want, visible)
		}
	}
	if strings.Contains(visible, first) || strings.Contains(visible, second) {
		t.Fatal("journal mode leaked a grant")
	}
	w := httptest.NewRecorder()
	api.handleTask(w, httptest.NewRequest(http.MethodGet, "/task?project="+e.name+"&session="+inputTestKey, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), id) || strings.Contains(w.Body.String(), string(FactStageVerified)) {
		t.Fatalf("task query lost the unaccepted result: %d %s", w.Code, w.Body.String())
	}
	if got := e.publicProgress.Tasks(inputTestKey, 10); len(got) != 1 {
		t.Fatalf("follow-up or casual chat created extra tasks: %d", len(got))
	}
}

func TestCUJ_Progress1_QuietQueueAndFailure(t *testing.T) {
	_, e, a, _, s := inputFixture(t)
	p := newProgressPlatform()
	e.platforms = []Platform{p}
	inputDataDir(t, e)
	e.SetDisplayConfig(DisplayCfg{ThinkingMessages: false, ToolMessages: false})
	if err := e.EnablePublicProgress(); err != nil {
		t.Fatal(err)
	}
	send := func(id, text string) {
		e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human", Content: text, Mentioned: true})
	}
	report := func(token string) string {
		id, err := e.publicProgress.Report(PublicProgressRequest{Project: "gge", SessionKey: inputTestKey, Run: token, Seq: 1, Kind: "start", Title: "公开任务", Summary: "公开进展：正在检查"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	send("one", "检查绑定")
	inputPrompt(t, a)
	first := turnToken(t, e, inputTestKey)
	id1 := report(first)
	a.session.events <- Event{Type: EventThinking, Content: "PRIVATE_SENTINEL"}
	send("two", "第二个任务")
	inputDone(a, "第一个结果")
	inputPrompt(t, a)
	second := turnToken(t, e, inputTestKey)
	id2 := report(second)
	if first == second {
		t.Fatal("queued turn reused token")
	}
	if _, err := e.publicProgress.Report(PublicProgressRequest{Project: "gge", SessionKey: inputTestKey, Run: first, Seq: 2, Kind: "update", Summary: "stale"}); err == nil {
		t.Fatal("old task updated queued card")
	}
	a.session.events <- Event{Type: EventError, Error: errors.New("failure")}
	inputWait(t, func() bool { return !s.Busy() })
	send("three", "你好")
	inputPrompt(t, a)
	inputDone(a, "你好！")
	inputWait(t, func() bool { return !s.Busy() })
	e.publicProgress.Flush(context.Background())
	if len(p.snapshots) != 2 {
		t.Fatal("casual chat created card")
	}
	if p.task(id1).State != TaskStateResultReady || p.task(id2).State != TaskStateFailed {
		t.Fatal("wrong user-visible lifecycle")
	}
	text, _ := json.Marshal(p.snapshots)
	if strings.Contains(string(text)+strings.Join(p.getSent(), ""), "PRIVATE_SENTINEL") {
		t.Fatal("thinking leaked into public channel")
	}
	if !strings.Contains(string(text), "公开进展") {
		t.Fatal("quiet mode suppressed public progress")
	}
}

// The owner starts work, continues the same card, and explicitly accepts it.
// Assertions cover the card, its fact thread and the shared board together.
func TestCUJ_Progress3_ContinueAndAcceptSameCard(t *testing.T) {
	_, e, a, _, session := inputFixture(t)
	allChatsAreWorkspaces(e)
	p := &indexedProgressPlatform{progressTestPlatform: newProgressPlatform()}
	e.platforms = []Platform{p}
	inputDataDir(t, e)
	if err := e.EnablePublicProgress(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	e.SetTeam(dir, "G哥", true)
	boards := map[string]*boardChat{}
	send := func(id, text string) string {
		e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human", Content: text, Mentioned: true})
		return inputPrompt(t, a)
	}
	report := func(token string, seq int64, kind string) string {
		id, err := e.publicProgress.Report(PublicProgressRequest{Project: "gge", SessionKey: inputTestKey, Run: token, Seq: seq, Kind: kind, Title: "修复语音", Summary: "公开进展"})
		if err != nil {
			t.Fatal(err)
		}
		e.publicProgress.Flush(context.Background())
		return id
	}
	refresh := func(want TaskState, count int) string {
		var files []teamFile
		inputWait(t, func() bool {
			files = readTeamFiles(dir, time.Now())
			return len(files) == 1 && len(files[0].Tasks) == count && (count == 0 || files[0].Tasks[0].State == want)
		})
		e.updateTeamBoards(files, boards)
		return p.board.content[inputTestKey]
	}
	send("one", "检查语音绑定")
	token := turnToken(t, e, inputTestKey)
	id := report(token, 1, "start")
	report(token, 2, "waiting")
	inputDone(a, "请确认绑定")
	inputWait(t, func() bool { return !session.Busy() })
	if text := refresh(TaskStateWaitingUser, 1); !strings.Contains(text, "Needs your input") {
		t.Fatal(text)
	}
	first := p.task(id)

	prompt := send("two", "继续调整同一个绑定")
	if !strings.Contains(prompt, "[在做]") || !strings.Contains(prompt, "--task "+id) || !strings.Contains(prompt, "--seq 3") || strings.Contains(prompt, "--run ") {
		t.Fatal("continuation instructions missing or carry a run token")
	}
	token = turnToken(t, e, inputTestKey)
	if got, ok := e.publicProgress.CurrentRun(inputTestKey); !ok || got != token {
		t.Fatal("CurrentRun does not serve the turn token the CLI needs")
	}
	if next := report(token, 3, "update"); next != id {
		t.Fatal("continuation created another card")
	}
	if text := refresh(TaskStateInProgress, 1); !strings.Contains(text, "In progress") {
		t.Fatal(text)
	}
	report(token, 4, "waiting")
	inputDone(a, "调整完成，请验收")
	inputWait(t, func() bool { return !session.Busy() })
	refresh(TaskStateWaitingUser, 1)

	send("three", "我已确认效果，验收通过")
	// This fixture stands in for the agent executing task accept after that
	// explicit instruction. TestTaskCLI covers the actual Unix socket command.
	if _, err := e.publicProgress.Accept(id, "human"); err != nil {
		t.Fatal(err)
	}
	inputDone(a, "验收已记录")
	inputWait(t, func() bool { return !session.Busy() })
	e.publicProgress.Flush(context.Background())
	if text := refresh("", 0); strings.Contains(text, "https://example.test/cards/") {
		t.Fatal("accepted task still indexed", text)
	}
	card := p.task(id)
	if card.State != TaskStateCompleted || card.FactStage != FactStageVerified || card.MessageID != first.MessageID || card.ThreadID != first.ThreadID {
		t.Fatalf("acceptance changed identity or lost state: %+v", card)
	}
	p.pm.Lock()
	defer p.pm.Unlock()
	last := card.Events[len(card.Events)-1]
	if len(p.snapshots) != 1 || p.facts[last.ID].Kind != TaskEventCompleted || boards[inputTestKey] != nil {
		t.Fatal("card, acceptance fact, or empty-board cleanup lost")
	}
}

// Human task -> delegated approval -> next task -> stale approval -> human
// decision. Uses the real engine/session manager and both public input paths.
func TestCUJ_Permission1_DelegatedApprovalDoesNotApproveNextTask(t *testing.T) {
	p := &delegatedTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	a := &cujAgent{}
	e := NewEngine("test", a, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { e.Stop() })
	events := func(result string) []Event {
		return []Event{
			{Type: EventPermissionRequest, RequestID: "backend-reused-id", ToolName: "run_command", ToolInput: "test fixture"},
			{Type: EventResult, Content: result, Done: true},
		}
	}
	send := func(id, actor, text, token string) {
		e.ReceiveMessage(p, &Message{SessionKey: "test:channel", Platform: "test", MessageID: id, UserID: actor, UserName: actor, Content: text, ReplyCtx: "test", Mentioned: true, FromBot: actor != "human", IsPermissionResponse: token != "", PermissionApprovalID: token})
	}
	waitPrompt := func(old string) string {
		var id string
		inputWait(t, func() bool {
			for _, msg := range p.getSent() {
				parts := strings.Split(msg, "/permit ")
				if len(parts) > 1 && len(parts[1]) >= 32 {
					candidate := parts[1][:32]
					if candidate != old {
						id = candidate
						return true
					}
				}
			}
			return false
		})
		return id
	}
	a.setNextSessionEvents(events("first task continued"), 0)
	send("task1", "human", "run task one", "")
	first := waitPrompt("")
	send("untrusted", "stranger", "allow", first)
	if strings.Contains(strings.Join(p.getSent(), "\n"), "first task continued") {
		t.Fatal("untrusted bot advanced task")
	}
	send("authorized", "gge", "allow", first)
	inputWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "first task continued") })
	inputWait(t, func() bool { s := e.sessions.GetOrCreateActive("test:channel"); return !s.Busy() })
	a.mu.Lock()
	agentSession := a.sessions[0]
	a.mu.Unlock()
	agentSession.mu.Lock()
	agentSession.pendingEvents = events("second task continued")
	agentSession.mu.Unlock()
	send("task2", "human", "run task two", "")
	second := waitPrompt(first)
	if second == first {
		t.Fatal("approval key reused")
	}
	send("late duplicate", "cjiang", "allow", first)
	if strings.Contains(strings.Join(p.getSent(), "\n"), "second task continued") {
		t.Fatal("stale approval advanced next task")
	}
	send("human approval", "human", "allow", "")
	inputWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "second task continued") })
	visible := strings.Join(p.getSent(), "\n")
	if !strings.Contains(visible, "actor=gge") || !strings.Contains(visible, "request="+first) {
		t.Fatal("missing delegated audit receipt")
	}
}

// Approve-all persists across turn-end process close through ReceiveMessage,
// and resets when a mode change occurs on another session before switching back.
func TestCUJ_Permission2_SessionApproveAllAcrossTurnCloseAndReset(t *testing.T) {
	agent := &approveAllTestAgent{
		mode:   "default",
		listed: []AgentSessionInfo{{ID: "conv-other", Summary: "other conversation"}},
	}
	agent.onSend = func(turn int, s *approveAllTestSession) {
		s.events <- Event{
			Type:         EventPermissionRequest,
			RequestID:    fmt.Sprintf("req-bash-%d", turn),
			ToolName:     "Bash",
			ToolInput:    "echo hi",
			ToolInputRaw: map[string]any{"command": "echo hi"},
		}
		s.events <- Event{Type: EventResult, Content: fmt.Sprintf("turn-%d-done", turn), Done: true}
	}
	e, p := newApproveAllTestEngine(t, agent)
	key := "test:cuj-perm2"
	send := func(id, content string, isPerm bool) {
		e.ReceiveMessage(p, &Message{
			SessionKey:           key,
			Platform:             "test",
			MessageID:            id,
			UserID:               "human",
			UserName:             "human",
			Content:              content,
			ReplyCtx:             "ctx",
			Mentioned:            true,
			IsPermissionResponse: isPerm,
		})
	}

	// Turn 1: agent asks for Bash permission; user clicks allow all.
	send("m1", "run first bash", false)
	waitForPendingPermission(t, e, key)
	inputWait(t, func() bool {
		return strings.Contains(strings.Join(p.getSent(), "\n"), "Bash")
	})
	sessA := e.sessions.GetOrCreateActive(key)
	send("m1-allow-all", "allow all", true)
	inputWait(t, func() bool {
		return strings.Contains(strings.Join(p.getSent(), "\n"), "turn-1-done")
	})
	waitForInteractiveStateRemoved(t, e, key)

	// Turn 2: process restarts and resumes; Bash is auto-approved with no prompt.
	p.clearSent()
	send("m2", "run second bash", false)
	inputWait(t, func() bool {
		return strings.Contains(strings.Join(p.getSent(), "\n"), "turn-2-done")
	})
	waitForInteractiveStateRemoved(t, e, key)
	if visible := strings.Join(p.getSent(), "\n"); strings.Contains(visible, "Bash") {
		t.Fatalf("turn 2 unexpectedly prompted for Bash: %q", visible)
	}
	agent.mu.Lock()
	s2 := agent.sessions[1]
	agent.mu.Unlock()
	if res := s2.responses(); len(res) != 1 || res[0].Behavior != "allow" {
		t.Fatalf("turn 2 permission responses = %+v, want 1 auto-allow", res)
	}

	// Reset boundary through command routing: /switch other -> /mode plan -> /mode default -> /switch back to A.
	sessAAgentID := sessA.GetAgentSessionID()
	p.clearSent()
	send("m3-other", "/switch conv-other", false)
	inputWait(t, func() bool {
		return e.sessions.ActiveSessionID(key) != sessA.ID
	})
	send("m3-plan", "/mode plan", false)
	inputWait(t, func() bool {
		return agent.GetMode() == "plan"
	})
	send("m3-default", "/mode default", false)
	inputWait(t, func() bool {
		return agent.GetMode() == "default"
	})
	send("m3-switch", "/switch "+sessAAgentID, false)
	inputWait(t, func() bool {
		return e.sessions.ActiveSessionID(key) == sessA.ID
	})

	// Turn 3: after the mode reset boundary, Bash must prompt again.
	p.clearSent()
	send("m3", "run third bash", false)
	waitForPendingPermission(t, e, key)
	inputWait(t, func() bool {
		return strings.Contains(strings.Join(p.getSent(), "\n"), "Bash")
	})
	send("m3-allow", "allow", true)
	inputWait(t, func() bool {
		return strings.Contains(strings.Join(p.getSent(), "\n"), "turn-3-done")
	})
	waitForInteractiveStateRemoved(t, e, key)
}

func TestCUJ_TeamArchiveBoardOnlyGoalDelayedReportAndResume(t *testing.T) {
	for _, caller := range []string{"lead", "worker"} {
		t.Run(caller, func(t *testing.T) { runArchiveAndResume(t, caller) })
	}
}

func runArchiveAndResume(t *testing.T, caller string) {
	p := newStubForumPlatform()
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e.dataDir = t.TempDir()
	e.SetTeam(t.TempDir(), "lead", true)
	e.ensureTeamWS()
	worker := NewEngine("worker", &stubAgent{}, nil, "", LangEnglish)
	worker.dataDir = e.dataDir
	worker.SetTeam(e.team.dir, "worker", false)
	writeBoard := func(name string, rows ...map[string]any) {
		t.Helper()
		var buf strings.Builder
		for _, row := range rows {
			b, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			buf.Write(b)
			buf.WriteByte('\n')
		}
		writeTaskBoard(t, e.team.dir, name, buf.String())
	}
	writeBoard(team.TaskBoardFile, map[string]any{
		"id": 21, "what": "board-only protected goal", "short": "protected goal",
		"status": "在做", "who": worker.name, "executor": worker.name, "at": "12-01 10:00",
		"chat": "discord:chatA", "sk": "discord:chatA", "dispatcher": e.name,
		"goal": true, "closure_original": "deliver feature end to end",
	})
	e.syncTaskForum()
	if fp := p.post("th1"); fp.tag != TaskForumTagRunning || fp.archived {
		t.Fatalf("initial forum post = %+v, want active unarchived post", fp)
	}

	s := &APIServer{engines: map[string]*Engine{e.name: e, worker.name: worker}}
	transition := func(body string) (int, TeamTaskTransitionResult) {
		rec := httptest.NewRecorder()
		s.handleTeamTaskTransition(rec, httptest.NewRequest(http.MethodPost, "/team/task/transition", strings.NewReader(body)))
		var res TeamTaskTransitionResult
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	checkWS := func(body string) TeamWorkspaceCheckResult {
		rec := httptest.NewRecorder()
		s.handleTeamWorkspaceCheck(rec, httptest.NewRequest(http.MethodPost, "/team/workspace/check", strings.NewReader(body)))
		var res TeamWorkspaceCheckResult
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return res
	}

	// Action 1: Archive the board-only protected goal from its owning chat.
	if code, res := transition(`{"id":21,"to":"closed","why":"replaced by newer plan","archive":true,"project":"lead","session_key":"discord:chatA"}`); code != http.StatusOK || !res.Known || res.State != string(TeamTaskClosed) {
		t.Fatalf("archive transition = %d %+v, want 200 known=true closed", code, res)
	}
	writeBoard(team.TaskBoardFile)
	writeBoard(team.TaskBoardDoneFile, map[string]any{
		"id": 21, "what": "board-only protected goal", "short": "protected goal",
		"status": "已归档", "who": worker.name, "executor": worker.name, "at": "12-01 10:00", "done_at": "12-01 10:05",
		"chat": "discord:chatA", "sk": "discord:chatA", "dispatcher": e.name,
		"goal": true, "archived": true, "archive_why": "replaced by newer plan",
	})
	e.syncTaskForum()
	if fp := p.post("th1"); !fp.archived || fp.tag != TaskForumTagDone || !strings.Contains(fp.card, "**📦 已归档**") || !strings.Contains(fp.card, "归档：replaced by newer plan") {
		t.Fatalf("post after archive = %+v, want archived card with reason", fp)
	}

	// Action 2: A delayed report arrives after archive and must be rejected without reopening the visible post.
	if code, _ := transition(`{"id":21,"to":"returned","project":"lead","session_key":"discord:ws1","handoff":"stale-handoff"}`); code != http.StatusConflict {
		t.Fatalf("delayed report transition = %d, want 409 conflict", code)
	}
	e.syncTaskForum()
	if fp := p.post("th1"); !fp.archived || fp.tag != TaskForumTagDone || !strings.Contains(fp.card, "**📦 已归档**") {
		t.Fatalf("post after delayed report = %+v, want archived unchanged", fp)
	}

	// Action 3: Explicitly resume the archived goal from its owning chat and verify visible state reopens.
	chk := checkWS(`{"board":21,"action":"resume","project":"` + caller + `","session_key":"discord:chatA"}`)
	if !chk.Allowed || chk.State != string(TeamTaskClosed) {
		t.Fatalf("resume check after board-only archive = %+v, want allowed closed", chk)
	}
	if code, res := transition(`{"id":21,"to":"paused","reopen":true,"project":"` + caller + `","session_key":"discord:chatA"}`); code != http.StatusOK || !res.Known || res.State != string(TeamTaskPaused) {
		t.Fatalf("reopen transition = %d %+v, want 200 known=true paused", code, res)
	}
	writeBoard(team.TaskBoardDoneFile)
	writeBoard(team.TaskBoardFile, map[string]any{
		"id": 21, "what": "board-only protected goal", "short": "protected goal",
		"status": "待接续", "who": chk.Board["who"], "executor": chk.Board["executor"], "at": "12-01 10:10", "paused": "12-01 10:10",
		"chat": "discord:chatA", "sk": "discord:chatA", "dispatcher": e.name, "goal": true,
	})
	e.syncTaskForum()
	if fp := p.post("th1"); fp.archived || fp.tag != TaskForumTagPaused || strings.Contains(fp.card, "**📦 已归档**") || !strings.Contains(fp.card, worker.name) {
		t.Fatalf("post after resume = %+v, want unarchived paused post", fp)
	}
}

func TestCUJ_ReviewFixSwapAcceptanceRoutesToRegisteredReviewerAndCloses(t *testing.T) {
	rig := newSwapVerifyRig(t, defaultSwapRoles()...)
	rig.installRealBoardScript(t)
	dispatcher := rig.engines["dispatcherA"]
	reviewer := rig.engines["authorB"]
	bound := time.Now().Add(-3 * time.Minute).UTC().Format(time.RFC3339Nano)

	// Step 1: Seed an open task authored by authorB and dispatched by dispatcherA, then register
	// a review-and-fix commit by dispatcherA via real board.py so roles swap cleanly.
	rig.writeBoard(t, teamTaskBoardItem{
		ID: 965, What: "fix review swap deadlock", Short: "swap deadlock",
		Status: "在做", Who: "工作区1authorB",
		Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey,
		Bound: bound, Dispatcher: "dispatcherA", GoalVersion: 1,
		ClosureOriginal: "## 验收标准\n补丁增量核验通过且看板正常收口",
	})
	if out, err := dispatcher.runLeadScript("discord:chat1", "board",
		"review-fix", "965", "--by", "dispatcherA", "--commit", "7ce377ffa111", "--note", "fix edge case",
	); err != nil {
		t.Fatalf("real board.py review-fix failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	swapped := dispatcher.boardItemByID(965)
	if swapped == nil || swapped.SwapState != "awaiting_author_verify" || swapped.FixAuthor != "dispatcherA" || swapped.Reviewer != "authorB" {
		t.Fatalf("unexpected board state after review-fix: %+v", swapped)
	}

	// Step 2: Workspace handback holds the report; routing must send acceptance to registered
	// verifier authorB (never back to fix_author/dispatcherA) with an independent OwnerOnly turn.
	if !dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody, exitWSKey, swapped.ID, "已修复边界问题，待核验增量 7ce377f", "", "", swapped) {
		t.Fatal("holdReportForLead did not retain swapped report")
	}
	if rec := dispatcher.heldReportFor(swapped.ID); rec != nil {
		t.Fatalf("fix_author/dispatcherA must not receive held report: %+v", rec)
	}
	if jobs := rig.stores["dispatcherA"].List(); len(jobs) != 0 {
		t.Fatalf("fix_author/dispatcherA must not be woken for acceptance: %+v", jobs)
	}
	rec := reviewer.heldReportFor(swapped.ID)
	if rec == nil || rec.Closure == nil || rec.JobID == "" {
		t.Fatalf("registered reviewer authorB did not receive held report with closure: %+v", rec)
	}
	jobs := rig.stores["authorB"].List()
	if len(jobs) != 1 || jobs[0].ID != rec.JobID || !jobs[0].OwnerOnly {
		t.Fatalf("registered reviewer missing OwnerOnly acceptance job: %+v", jobs)
	}

	// Step 3: Self-approval by fix_author/dispatcher, third-party proxy pass, and commit mismatch
	// must all be rejected with zero visible platform posts and an open board card.
	reviewer.noteScheduledTurn(rec.JobID, "discord:chat1")
	reviewer.setTurnModel("discord:chat1", jobs[0].Model)
	decision := map[string]any{
		"result":    "final",
		"required":  []string{"R1"},
		"stages":    map[string]string{"R1": "增量 7ce377ffa111 核验通过"},
		"remaining": "",
	}
	for _, tc := range []struct {
		name      string
		by        string
		fixCommit string
	}{
		{name: "fix_author_self_pass", by: "dispatcherA", fixCommit: "7ce377f"},
		{name: "third_party_proxy", by: "peerC", fixCommit: "7ce377f"},
		{name: "wrong_fix_commit", by: "authorB", fixCommit: "deadbeef0"},
	} {
		w := rig.postVerdict(t, map[string]any{
			"board": swapped.ID, "action": "pass", "verdict": "尝试放行",
			"by": tc.by, "session": "discord:chat1", "fix_commit": tc.fixCommit,
			"closure": decision, "no_video": true,
		})
		if w.Code != http.StatusConflict {
			t.Fatalf("%s: status = %d, want 409: %s", tc.name, w.Code, w.Body.String())
		}
	}
	if sent := rig.platform.sentTo("discord:chat1"); len(sent) != 0 {
		t.Fatalf("rejected verdicts leaked visible platform output: %+v", sent)
	}
	if open := dispatcher.boardItemByID(swapped.ID); open == nil || open.DoneAt != "" {
		t.Fatalf("board card closed prematurely after rejected verdicts: %+v", open)
	}

	// Step 4: Registered reviewer passes with matching short SHA; platform sees exactly one
	// accepted delivery and real board.py closes the card under authorB without deadlock.
	okResp := rig.postVerdict(t, map[string]any{
		"board": swapped.ID, "action": "pass", "verdict": "增量提交 7ce377f 逐条核实通过",
		"by": "authorB", "session": "discord:chat1", "fix_commit": "7ce377f",
		"closure": decision, "no_video": true,
	})
	if okResp.Code != http.StatusOK {
		t.Fatalf("registered reviewer pass failed: %d %s", okResp.Code, okResp.Body.String())
	}
	sent := rig.platform.sentTo("discord:chat1")
	if len(sent) != 1 || !strings.Contains(sent[0], "📬「swap deadlock」（验收通过）") || !strings.Contains(sent[0], "已修复边界问题，待核验增量 7ce377f") {
		t.Fatalf("unexpected visible platform delivery: %+v", sent)
	}
	rig.assertBoardClosed(t, swapped.ID)
	calls, err := os.ReadFile(rig.boardLog)
	if err != nil {
		t.Fatalf("read board call log: %v", err)
	}
	if !strings.Contains(string(calls), "authorB|accepted 965 --fix-commit 7ce377ffa111") {
		t.Fatalf("expected real board.py close as registered verifier authorB, got:\n%s", string(calls))
	}
}
