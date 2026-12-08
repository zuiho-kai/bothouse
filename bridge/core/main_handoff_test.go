package core

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// forkAgent forks sessions whose one turn plays reply (a tool call when tool is set).
type forkAgent struct {
	stubAgent
	h       *SessionHandoff
	mu      sync.Mutex
	reply   string
	tool    bool
	forks   int
	prompts []string
	deleted []string
}

func (a *forkAgent) ReadSessionHandoff(string) (*SessionHandoff, error) { return a.h, nil }

func (a *forkAgent) StartForkedSession(_ context.Context, id string) (AgentSession, error) {
	if id != "old" {
		return nil, errors.New("unknown session")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.forks++
	return &forkSession{a: a, events: make(chan Event, 4)}, nil
}

func (a *forkAgent) DeleteSession(_ context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.deleted = append(a.deleted, id)
	return nil
}

func (a *forkAgent) count() (forks, deleted int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.forks, len(a.deleted)
}

type forkSession struct {
	a      *forkAgent
	events chan Event
}

func (s *forkSession) Send(prompt string, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.a.mu.Lock()
	s.a.prompts = append(s.a.prompts, prompt)
	reply, tool := s.a.reply, s.a.tool
	s.a.mu.Unlock()
	if tool {
		s.events <- Event{Type: EventToolUse, ToolName: "Bash"}
		return nil
	}
	s.events <- Event{Type: EventText, Content: reply}
	s.events <- Event{Type: EventResult, Content: reply, Done: true}
	return nil
}
func (s *forkSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *forkSession) Events() <-chan Event                             { return s.events }
func (s *forkSession) CurrentSessionID() string                         { return "fork-1" }
func (s *forkSession) Alive() bool                                      { return true }
func (s *forkSession) Close() error                                     { return nil }

const mainHandoffReply = "用户原话：\n- [12-08 10:00] 把 #1011 做完\n当前任务和验收标准：\n- #1011 测试全过\n正在等什么：\n- bgrun 42"

func newMainHandoffEngine(t *testing.T, ag Agent) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	e := NewEngine("p", ag, nil, "", LangChinese)
	e.dataDir = dir
	e.coldFreshEnabled = true
	e.coldFreshIdle = time.Hour
	e.coldFreshMinTokens = 80000
	e.coldFreshMaxTokens = 300000
	return e, dir
}

func stubCheapDigest(t *testing.T, calls *int) {
	old := sealDigestFn
	t.Cleanup(func() { sealDigestFn = old })
	sealDigestFn = func(context.Context, string) (string, error) { *calls++; return "目标：\n- 把 #1011 做完", nil }
}

// over the size limit: the turn that crossed it writes the handoff on a fork; the fresh context takes it
func TestMainHandoffOverLimitWritten(t *testing.T) {
	at := time.Now().Add(-20 * time.Minute)
	h := &SessionHandoff{Path: "/tmp/old.jsonl", ContextTokens: 320000, LastActivity: time.Now().Add(-time.Minute),
		Tail: []HistoryEntry{{Role: "user", Content: "把 #1011 做完", Timestamp: at}}}
	ag := &forkAgent{h: h, reply: mainHandoffReply}
	e, dir := newMainHandoffEngine(t, ag)
	key := "discord:1"
	writeSealEvents(t, dir, key, at, 3)
	cheap := 0
	stubCheapDigest(t, &cheap)

	e.writeHandoffAhead(key, "old", &Session{}, h)
	if forks, deleted := ag.count(); forks != 1 || deleted != 1 || ag.deleted[0] != "fork-1" {
		t.Fatalf("forks=%d deleted=%v, want one fork, deleted after", forks, ag.deleted)
	}
	if !strings.Contains(ag.prompts[0], "/tmp/old.jsonl") || !strings.Contains(ag.prompts[0], "正在等什么") {
		t.Fatalf("prompt misses the transcript path or the waiting section:\n%s", ag.prompts[0])
	}
	r := e.sealWithMainHandoff(key, "old", h)
	if !r.ByMain || r.Digest != mainHandoffReply || cheap != 0 {
		t.Fatalf("by_main=%v cheap=%d digest=%q", r.ByMain, cheap, r.Digest)
	}
	if forks, _ := ag.count(); forks != 1 {
		t.Fatalf("forks=%d: the stored handoff was written again", forks)
	}
	if sec := sealSections(r); !strings.Contains(sec, "主模型换新前自己写的") {
		t.Fatalf("label:\n%s", sec)
	}
	if _, err := os.Stat(mainHandoffPath(dir, "p", key)); !os.IsNotExist(err) {
		t.Fatalf("stored handoff kept after use: %v", err)
	}
}

// over the size limit, the fork calls a tool: it fails and the cheap minutes are used, without a second fork
func TestMainHandoffOverLimitFailsBack(t *testing.T) {
	at := time.Now().Add(-20 * time.Minute)
	h := &SessionHandoff{ContextTokens: 320000, LastActivity: time.Now().Add(-time.Minute),
		Tail: []HistoryEntry{{Role: "user", Content: "把 #1011 做完", Timestamp: at}}}
	ag := &forkAgent{h: h, tool: true}
	e, dir := newMainHandoffEngine(t, ag)
	key := "discord:1"
	writeSealEvents(t, dir, key, at, 3)
	cheap := 0
	stubCheapDigest(t, &cheap)

	e.writeHandoffAhead(key, "old", &Session{}, h)
	if cheap != 1 {
		t.Fatalf("cheap=%d: the failed fork must fall back to the cheap minutes ahead", cheap)
	}
	r := e.sealWithMainHandoff(key, "old", h)
	if r.ByMain || !r.ByModel || cheap != 1 {
		t.Fatalf("by_main=%v by_model=%v cheap=%d, want the cheap minutes written ahead", r.ByMain, r.ByModel, cheap)
	}
	if forks, deleted := ag.count(); forks != 1 || deleted != 1 {
		t.Fatalf("forks=%d deleted=%d, want one failed fork (not retried), deleted", forks, deleted)
	}
}

// idle: written before the cache expires; the first message after coldFreshIdle starts fresh with it
func TestMainHandoffIdlePrewriteUsedAfterExpiry(t *testing.T) {
	at := time.Now().Add(-2 * time.Hour)
	h := &SessionHandoff{ContextTokens: 120000, LastActivity: time.Now().Add(-56 * time.Minute),
		Tail: []HistoryEntry{{Role: "user", Content: "把 #1011 做完", Timestamp: at}}}
	ag := &forkAgent{h: h, reply: mainHandoffReply}
	e, dir := newMainHandoffEngine(t, ag)
	key := "discord:1"
	writeSealEvents(t, dir, key, at, 3)
	cheap := 0
	stubCheapDigest(t, &cheap)
	if got := e.mainHandoffIdle(); got != 55*time.Minute {
		t.Fatalf("idle write at %s, want 55m (5m before the 60m idle limit)", got)
	}
	session := &Session{}
	session.SetAgentSessionID("old", "stub")
	if _, idle := e.coldCacheHandoff(ag, "old"); idle != 0 {
		t.Fatal("test setup: the cache must still be warm when the write runs")
	}
	e.armSealAhead(key, session, 0)
	deadline := time.Now().Add(5 * time.Second)
	for loadMainHandoff(mainHandoffPath(dir, "p", key), "old", h.LastActivity) == "" {
		if time.Now().After(deadline) {
			t.Fatal("idle timer wrote no handoff")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// the idle limit passes with no new reply (the stored handoff is keyed on the reply, so the limit moves
	// instead of the clock)
	e.coldFreshIdle = 50 * time.Minute
	if notice := e.freshOnColdCache(ag, session); notice == "" {
		t.Fatal("cold cache did not start fresh")
	}
	block := e.handoffBlock(session, key)
	if !strings.Contains(block, "主模型换新前自己写的") || !strings.Contains(block, "bgrun 42") {
		t.Fatalf("fresh context's handoff does not carry the main model's:\n%s", block)
	}
	if forks, _ := ag.count(); forks != 1 || cheap != 0 {
		t.Fatalf("forks=%d cheap=%d, want only the idle write", forks, cheap)
	}
}

// idle: written, then the user spoke (a new reply): the stored handoff is stale and not used
func TestMainHandoffIdlePrewriteVoidedByNewTurn(t *testing.T) {
	at := time.Now().Add(-3 * time.Hour)
	h := &SessionHandoff{ContextTokens: 120000, LastActivity: time.Now().Add(-90 * time.Minute),
		Tail: []HistoryEntry{{Role: "user", Content: "把 #1011 做完", Timestamp: at}}}
	ag := &forkAgent{h: h, reply: mainHandoffReply}
	e, dir := newMainHandoffEngine(t, ag)
	key := "discord:1"
	writeSealEvents(t, dir, key, at, 3)
	cheap := 0
	stubCheapDigest(t, &cheap)

	e.writeHandoffAhead(key, "old", &Session{}, h)
	if loadMainHandoff(mainHandoffPath(dir, "p", key), "old", h.LastActivity) == "" {
		t.Fatal("no handoff written")
	}
	// the user came back within the idle time: the old context resumed and replied again, then went cold
	h.LastActivity = time.Now().Add(-61 * time.Minute)
	r := e.sealWithMainHandoff(key, "old", h)
	if r.ByMain || strings.Contains(r.Digest, "bgrun 42") {
		t.Fatalf("stale handoff used: by_main=%v digest=%q", r.ByMain, r.Digest)
	}
	if forks, _ := ag.count(); forks != 1 {
		t.Fatalf("forks=%d: a cold context must not be forked at the swap", forks)
	}
	if _, err := os.Stat(mainHandoffPath(dir, "p", key)); !os.IsNotExist(err) {
		t.Fatalf("stale handoff kept: %v", err)
	}
}

// an agent that cannot fork: the cheap minutes, as before
func TestMainHandoffUnsupportedAgentFallsBack(t *testing.T) {
	at := time.Now().Add(-20 * time.Minute)
	h := &SessionHandoff{ContextTokens: 320000, LastActivity: time.Now().Add(-time.Minute),
		Tail: []HistoryEntry{{Role: "user", Content: "把 #1011 做完", Timestamp: at}}}
	e, dir := newMainHandoffEngine(t, &sealAheadAgent{h: h})
	key := "discord:1"
	writeSealEvents(t, dir, key, at, 3)
	cheap := 0
	stubCheapDigest(t, &cheap)

	if err := e.prewriteMainHandoff(key, "old", h, time.Minute); !errors.Is(err, errMainHandoffUnsupported) {
		t.Fatalf("err=%v, want unsupported", err)
	}
	e.writeHandoffAhead(key, "old", &Session{}, h)
	r := e.sealWithMainHandoff(key, "old", h)
	if r.ByMain || !r.ByModel || cheap != 1 {
		t.Fatalf("by_main=%v by_model=%v cheap=%d, want the cheap minutes written ahead", r.ByMain, r.ByModel, cheap)
	}
}
