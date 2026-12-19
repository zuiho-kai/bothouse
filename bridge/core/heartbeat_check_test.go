package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// heartbeatCheckAnswerSession answers every prompt; sent counts model-boundary calls in
// these scheduler tests, not real provider calls.
type heartbeatCheckAnswerSession struct {
	events chan Event
	mu     sync.Mutex
	sent   []string
}

func newHeartbeatCheckAnswerSession() *heartbeatCheckAnswerSession {
	return &heartbeatCheckAnswerSession{events: make(chan Event, 16)}
}

func (s *heartbeatCheckAnswerSession) Send(prompt string, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sent = append(s.sent, prompt)
	s.mu.Unlock()
	s.events <- Event{Type: EventResult, Content: "inspected", Done: true}
	return nil
}

func (s *heartbeatCheckAnswerSession) RespondPermission(_ string, _ PermissionResult) error {
	return nil
}
func (s *heartbeatCheckAnswerSession) Events() <-chan Event { return s.events }
func (s *heartbeatCheckAnswerSession) CurrentSessionID() string {
	return "heartbeat-check-session"
}
func (s *heartbeatCheckAnswerSession) Alive() bool { return true }
func (s *heartbeatCheckAnswerSession) Close() error {
	return nil
}

func (s *heartbeatCheckAnswerSession) sentCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

type heartbeatCheckAgent struct {
	session AgentSession
	mu      sync.Mutex
	starts  int
}

func (a *heartbeatCheckAgent) Name() string { return "stub" }
func (a *heartbeatCheckAgent) StartSession(_ context.Context, _ string) (AgentSession, error) {
	a.mu.Lock()
	a.starts++
	a.mu.Unlock()
	return a.session, nil
}
func (a *heartbeatCheckAgent) ListSessions(_ context.Context) ([]AgentSessionInfo, error) {
	return nil, nil
}
func (a *heartbeatCheckAgent) Stop() error { return nil }
func (a *heartbeatCheckAgent) startCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.starts
}

type heartbeatCheckFixture struct {
	engine       *Engine
	platform     *stubCronReplyTargetPlatform
	agent        *heartbeatCheckAgent
	agentSession *heartbeatCheckAnswerSession
	scheduler    *HeartbeatScheduler
	entry        *heartbeatEntry
	storePath    string
	key          string
}

func newHeartbeatCheckFixture(t *testing.T, check string) *heartbeatCheckFixture {
	t.Helper()
	dataDir := t.TempDir()
	workDir := t.TempDir()
	key := "discord:c1"
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}
	as := newHeartbeatCheckAnswerSession()
	agent := &heartbeatCheckAgent{session: as}
	storePath := filepath.Join(dataDir, "sessions", "role.json")
	e := NewEngine("role", agent, []Platform{p}, storePath, LangEnglish)
	t.Cleanup(e.cancel)
	hs := NewHeartbeatScheduler(dataDir)
	hs.Register("role", HeartbeatConfig{
		Enabled:      true,
		SessionKey:   key,
		IntervalMins: 30,
		OnlyWhenIdle: true,
		Silent:       true,
		TimeoutMins:  1, // test only: keeps a stuck probe or turn finite without waiting for the default
		Prompt:       "heartbeat prompt",
		Check:        check,
	}, e, workDir)
	entry := hs.entries["role"]
	if entry == nil {
		t.Fatal("heartbeat entry was not registered")
	}
	return &heartbeatCheckFixture{
		engine: e, platform: p, agent: agent, agentSession: as, scheduler: hs, entry: entry,
		storePath: storePath, key: key,
	}
}

func (f *heartbeatCheckFixture) beat() {
	f.scheduler.execute(f.entry, false)
}

func (f *heartbeatCheckFixture) history(t *testing.T) []HistoryEntry {
	t.Helper()
	id := f.engine.sessions.ActiveSessionID(f.key)
	if id == "" {
		return nil
	}
	entries, err := ReadSessionHistory(f.storePath, id)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func countUserHistory(entries []HistoryEntry, text string) int {
	count := 0
	for _, entry := range entries {
		if entry.Role == "user" && strings.Contains(entry.Content, text) {
			count++
		}
	}
	return count
}

func (f *heartbeatCheckFixture) sendHuman(t *testing.T, id, content string) {
	t.Helper()
	f.engine.ReceiveMessage(f.platform, &Message{
		SessionKey: f.key,
		Platform:   "discord",
		MessageID:  id,
		UserID:     "person",
		UserName:   "person",
		Content:    content,
		ReplyCtx:   "base-rctx",
		Mentioned:  true,
	})
}

func (f *heartbeatCheckFixture) waitIdle(t *testing.T, what string) {
	t.Helper()
	session := f.engine.sessions.GetOrCreateActive(f.key)
	waitFor(t, what, func() bool { return !session.Busy() })
}

func TestHeartbeatSchedulerCheck_EmptyOutputSkipsBeforeSessionAndHistory(t *testing.T) {
	f := newHeartbeatCheckFixture(t, "true")
	f.beat()
	f.beat()
	if got := f.agentSession.sentCount(); got != 0 {
		t.Fatalf("model-boundary calls = %d, want 0", got)
	}
	if got := f.agent.startCount(); got != 0 {
		t.Fatalf("agent sessions started = %d, want 0", got)
	}
	if id := f.engine.sessions.ActiveSessionID(f.key); id != "" {
		t.Fatalf("active session = %q, want none started", id)
	}
	if entries := f.history(t); len(entries) != 0 {
		t.Fatalf("history entries = %d, want 0: %#v", len(entries), entries)
	}

	f.sendHuman(t, "after-quiet", "later human message")
	waitFor(t, "human message reached model boundary", func() bool { return f.agentSession.sentCount() == 1 })
	f.waitIdle(t, "human message finished")
	entries := f.history(t)
	if got := countUserHistory(entries, "heartbeat prompt"); got != 0 {
		t.Fatalf("later session inherited skipped heartbeat entries = %d, want 0: %#v", got, entries)
	}
	if got := countUserHistory(entries, "later human message"); got != 1 {
		t.Fatalf("later human message in history = %d, want 1: %#v", got, entries)
	}
}

func TestHeartbeatSchedulerCheck_NonEmptyOutputRunsEveryBeat(t *testing.T) {
	f := newHeartbeatCheckFixture(t, "printf work")
	f.beat()
	f.beat()
	if got := f.agentSession.sentCount(); got != 2 {
		t.Fatalf("model-boundary calls after identical non-empty checks = %d, want 2", got)
	}
	if got := countUserHistory(f.history(t), "heartbeat prompt"); got != 2 {
		t.Fatalf("heartbeat prompts in history = %d, want 2", got)
	}
}

func TestHeartbeatSchedulerCheck_ManualTriggerStillRuns(t *testing.T) {
	f := newHeartbeatCheckFixture(t, "true")
	f.scheduler.execute(f.entry, true)
	if got := f.agentSession.sentCount(); got != 1 {
		t.Fatalf("model-boundary calls after manual trigger = %d, want 1", got)
	}
}

func TestHeartbeatSchedulerCheck_ErrorOrMissingCheckRuns(t *testing.T) {
	for _, tt := range []struct {
		name  string
		check string
	}{
		{name: "check error", check: "exit 1"},
		{name: "unconfigured", check: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newHeartbeatCheckFixture(t, tt.check)
			f.beat()
			if got := f.agentSession.sentCount(); got != 1 {
				t.Fatalf("model-boundary calls = %d, want 1", got)
			}
		})
	}
}

func TestHeartbeatSchedulerCheck_HumanRepeatedIdenticalMessagesStillRun(t *testing.T) {
	f := newHeartbeatCheckFixture(t, "true")
	f.beat()
	if got := f.agentSession.sentCount(); got != 0 {
		t.Fatalf("model-boundary calls after quiet heartbeat = %d, want 0", got)
	}
	for i := 0; i < 2; i++ {
		f.sendHuman(t, fmt.Sprintf("m%d", i+1), "同一句话")
		want := i + 1
		waitFor(t, fmt.Sprintf("human message %d reached model boundary", want), func() bool {
			return f.agentSession.sentCount() == want
		})
		f.waitIdle(t, fmt.Sprintf("human message %d finished", want))
	}
	if got := countUserHistory(f.history(t), "同一句话"); got != 2 {
		t.Fatalf("identical human messages in history = %d, want 2", got)
	}
}

func TestHeartbeatSchedulerCheck_BusySessionSkipsBeforeProbe(t *testing.T) {
	probeLog := filepath.Join(t.TempDir(), "probe-ran")
	probe := "printf x >> " + shellQuoteRelay(probeLog) + "; printf work"
	f := newHeartbeatCheckFixture(t, probe)
	session := f.engine.sessions.GetOrCreateActive(f.key)
	if !session.TryLock() {
		t.Fatal("test session unexpectedly busy")
	}
	f.beat()
	if got := f.agentSession.sentCount(); got != 0 {
		t.Fatalf("model-boundary calls while busy = %d, want 0", got)
	}
	if got := f.entry.skippedBusy; got != 1 {
		t.Fatalf("skippedBusy = %d, want 1", got)
	}
	if raw, err := os.ReadFile(probeLog); !os.IsNotExist(err) || len(raw) != 0 {
		t.Fatalf("probe ran while session was busy: %q, err %v", raw, err)
	}
	session.Unlock()
	f.beat()
	if got := f.agentSession.sentCount(); got != 1 {
		t.Fatalf("model-boundary calls after busy beat = %d, want 1", got)
	}
}
