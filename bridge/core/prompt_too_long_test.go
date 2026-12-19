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

// The provider's error as cc-connect logged it for jingyu on 2026-10-19.
const tooLongErrText = `{"error":{"message":"{\"code\":11115,\"msg\":\"prompt is too long: 1227574 tokens > 1048576 maximum\",\"requestId\":\"x\"}"}}`

const tooManyImagesErrText = `json-rpc -32603: Internal error: turn failed: 400: {"message":"Too many images in a single chat request (17 provided, maximum 16 allowed).","type":"new_api_error","param":"","code":"invalid_request"}`

const scrubbedInvalidReqErrText = `json-rpc -32603: Internal error: turn failed: 原模型请求失败：上游拒绝请求参数；已完成的工具操作可能已生效，请先核对成果。`

const scrubbedTooManyImagesErrText = `json-rpc -32603: Internal error: turn failed: 原模型请求失败：请求图片数量超出模型单次上限；已完成的工具操作可能已生效，请先核对成果。`

const scrubbedOverflowErrText = `json-rpc -32603: Internal error: turn failed: 原模型请求失败：上下文超出模型容量；已完成的工具操作可能已生效，请先核对成果。`

// tooLongAgent starts a new session (ID s1, s2, …) on every StartSession and
// answers the sends of all its sessions from one script: "long" → the
// too-long turn error, "toomany" → the too-many-images turn error, "hold:<x>" →
// wait for release, anything else → a result.
type tooLongAgent struct {
	mu       sync.Mutex
	script   []string
	sent     []string          // prompts, in order, across sessions
	sentBy   []string          // session ID per send
	sentImgs [][]ImageAttachment // images per send
	starts   []string          // resume ID per StartSession
	settings []SessionSettings // per StartSession (#1562: which provider a workspace started on)
	release  chan struct{}
	handoffs map[string]*SessionHandoff
}

func (a *tooLongAgent) Name() string { return "stub" }
func (a *tooLongAgent) StartSession(ctx context.Context, resume string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts = append(a.starts, resume)
	st, _ := SessionSettingsFromContext(ctx)
	a.settings = append(a.settings, st)
	return &tooLongSession{a: a, id: fmt.Sprintf("s%d", len(a.starts)), events: make(chan Event, 8), alive: true}, nil
}
func (a *tooLongAgent) ListSessions(_ context.Context) ([]AgentSessionInfo, error) { return nil, nil }
func (a *tooLongAgent) Stop() error                                                { return nil }
func (a *tooLongAgent) ReadSessionHandoff(id string) (*SessionHandoff, error) {
	if h, ok := a.handoffs[id]; ok {
		return h, nil
	}
	return nil, errNotFound
}
func (a *tooLongAgent) snapshot() (sent, by, starts []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.sent...), append([]string(nil), a.sentBy...), append([]string(nil), a.starts...)
}

type tooLongSession struct {
	a      *tooLongAgent
	id     string
	events chan Event
	mu     sync.Mutex
	alive  bool
}

func (s *tooLongSession) Send(prompt string, _ string, images []ImageAttachment, _ []FileAttachment) error {
	a := s.a
	a.mu.Lock()
	a.sent = append(a.sent, prompt)
	a.sentBy = append(a.sentBy, s.id)
	a.sentImgs = append(a.sentImgs, append([]ImageAttachment(nil), images...))
	next := "ok"
	if len(a.script) > 0 {
		next, a.script = a.script[0], a.script[1:]
	}
	a.mu.Unlock()
	emit := func(next string) {
		if step, ok := strings.CutPrefix(next, "aftertool:"); ok {
			s.events <- Event{Type: EventToolUse, ToolName: "Bash", ToolInput: "touch effect"}
			s.events <- Event{Type: EventToolResult, ToolName: "Bash", Content: "ok"}
			next = step
		}
		if next == "long" {
			s.events <- Event{Type: EventError, Error: errors.New(tooLongErrText)}
		} else if next == "toomany" {
			s.events <- Event{Type: EventError, Error: errors.New(tooManyImagesErrText)}
		} else if next == "scrubbed_invalid" {
			s.events <- Event{Type: EventError, Error: errors.New(scrubbedInvalidReqErrText)}
		} else if next == "scrubbed_toomany" {
			s.events <- Event{Type: EventError, Error: errors.New(scrubbedTooManyImagesErrText)}
		} else if next == "scrubbed_overflow" {
			s.events <- Event{Type: EventError, Error: errors.New(scrubbedOverflowErrText)}
		} else if next == "toolarge" { // #1562: the CLI's text for the provider proxy's 413
			s.events <- Event{Type: EventResult, Content: "Request too large (max 32MB). Accumulated images and attachments in the conversation pushed the request over the limit.", Done: true, Metadata: map[string]any{MetaResultIsError: true}}
		} else if next == "refuse" {
			s.events <- Event{Type: EventResult, Content: refusalText, Done: true, Metadata: map[string]any{MetaResultIsError: true}}
		} else {
			s.events <- Event{Type: EventResult, Content: "reply:" + next, Done: true}
		}
	}
	if rest, ok := strings.CutPrefix(next, "hold:"); ok {
		go func() { <-a.release; emit(rest) }()
		return nil
	}
	emit(next)
	return nil
}
func (s *tooLongSession) RespondPermission(_ string, _ PermissionResult) error { return nil }
func (s *tooLongSession) Events() <-chan Event                                 { return s.events }
func (s *tooLongSession) CurrentSessionID() string                             { return s.id }
func (s *tooLongSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}
func (s *tooLongSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}

func newTooLongEngine(t *testing.T, p Platform, script ...string) (*Engine, *tooLongAgent) {
	a := &tooLongAgent{script: script, release: make(chan struct{}), handoffs: map[string]*SessionHandoff{
		"s1": {Path: "/x/s1.jsonl", Tail: []HistoryEntry{{Role: "user", Content: "旧会话里的话"}}},
	}}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.Stop() })
	return e, a
}

func assertNoRawTooLong(t *testing.T, out string) {
	t.Helper()
	if strings.Contains(out, "11115") || strings.Contains(out, "1048576") {
		t.Fatalf("raw provider error reached the channel:\n%s", out)
	}
}

func TestPromptTooLong_FreshSessionRerunsOnce(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e, a := newTooLongEngine(t, p, "long", "second")

	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "hello", ReplyCtx: "ctx"})
	waitFor(t, "re-run reply", func() bool { return strings.Contains(joined(p), "reply:second") })

	sent, by, starts := a.snapshot()
	if len(sent) != 2 || by[0] != "s1" || by[1] != "s2" {
		t.Fatalf("sends = %q on %q, want hello on s1 then once more on s2", sent, by)
	}
	if !strings.HasSuffix(sent[1], "hello") || !strings.Contains(sent[1], handoffHead+" s1") || !strings.Contains(sent[1], "旧会话里的话") {
		t.Fatalf("re-run prompt lacks the message or the handoff:\n%s", sent[1])
	}
	if len(starts) != 2 || starts[1] != "" {
		t.Fatalf("StartSession resume IDs = %q, want the second to start fresh", starts)
	}
	out := joined(p)
	assertNoRawTooLong(t, out)
	if strings.Count(out, "♻️") != 1 {
		t.Fatalf("want one ♻️ notice:\n%s", out)
	}
	s := e.sessions.GetOrCreateActive("test:c1")
	waitFor(t, "session released", func() bool { return !s.Busy() })
	if id := s.GetAgentSessionID(); id != "s2" {
		t.Fatalf("agent session = %q, want s2", id)
	}
	if n := s.HistoryLen(); n != 2 {
		t.Fatalf("history entries = %d, want 2 (one user, one assistant)", n)
	}
}

func TestPromptTooLong_RerunFailsAgainNoLoop(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e, a := newTooLongEngine(t, p, "long", "long", "never")

	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "hello", ReplyCtx: "ctx"})
	waitFor(t, "error after re-run", func() bool { return strings.Contains(joined(p), "11115") })
	waitFor(t, "session released", func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() })

	if sent, _, starts := a.snapshot(); len(sent) != 2 || len(starts) != 2 {
		t.Fatalf("sends = %d, starts = %d; want 2 and 2 (one re-run only)", len(sent), len(starts))
	}
	if out := joined(p); strings.Count(out, "♻️") != 1 || strings.Count(out, "11115") != 1 {
		t.Fatalf("want one ♻️ notice and one error:\n%s", out)
	}
}

// A queued message hits the limit: it is the one re-run, and the message queued
// behind it moves to the new session.
func TestPromptTooLong_QueuedMessageRerun(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e, a := newTooLongEngine(t, p, "hold:a", "long", "b", "c")

	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "msgA", ReplyCtx: "ctx"})
	waitFor(t, "A sent", func() bool { sent, _, _ := a.snapshot(); return len(sent) == 1 })
	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "msgB", ReplyCtx: "ctx"})
	// A second sender, so C is not batched into B's turn.
	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u2", UserName: "u2", Content: "msgC", ReplyCtx: "ctx"})
	close(a.release)
	waitFor(t, "C answered", func() bool { return strings.Contains(joined(p), "reply:c") })

	sent, by, _ := a.snapshot()
	if len(sent) != 4 || !strings.HasSuffix(sent[2], "msgB") || by[2] != "s2" || !strings.HasSuffix(sent[3], "msgC") || by[3] != "s2" {
		t.Fatalf("sends = %q on %q, want A, B on s1, then B and C on s2", sent, by)
	}
	assertNoRawTooLong(t, joined(p))
}

// The cron exec path (the 2026-10-19 "produced an empty response" spam) re-runs too.
func TestPromptTooLong_CronJobRerun(t *testing.T) {
	p := &cronHistoryPlatform{historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
	e, a := newTooLongEngine(t, p, "ok", "long", "cron")
	// A first turn binds the session to s1.
	e.handleMessage(p, &Message{SessionKey: "discord:c1", Platform: "discord", UserID: "u", UserName: "u", Content: "hi", ReplyCtx: "ctx"})
	waitFor(t, "first reply", func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "reply:ok") })
	waitFor(t, "session released", func() bool { return !e.sessions.GetOrCreateActive("discord:c1").Busy() })

	if err := e.ExecuteCronJob(&CronJob{ID: "92af21b3", SessionKey: "discord:c1", Prompt: "巡检"}); err != nil {
		t.Fatalf("ExecuteCronJob: %v", err)
	}
	sent, by, _ := a.snapshot()
	if len(sent) != 3 || !strings.HasSuffix(sent[2], "巡检") || by[2] != "s2" {
		t.Fatalf("sends = %q on %q, want the job once more on s2", sent, by)
	}
	out := strings.Join(p.getSent(), "\n")
	assertNoRawTooLong(t, out)
	if !strings.Contains(out, "reply:cron") || strings.Count(out, "♻️") != 1 {
		t.Fatalf("channel:\n%s", out)
	}
}

// A message queued into the old state while the session is being replaced is
// carried to the new session, not lost with the old state.
func TestPromptTooLong_MessageQueuedDuringRecycleKept(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e, a := newTooLongEngine(t, p, "long", "again", "late")
	testHookBeforePromptTooLongRecycle = func() {
		e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "msgLate", ReplyCtx: "ctx"})
	}
	t.Cleanup(func() { testHookBeforePromptTooLongRecycle = nil })

	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "hello", ReplyCtx: "ctx"})
	waitFor(t, "late message answered", func() bool { return strings.Contains(joined(p), "reply:late") })

	sent, by, _ := a.snapshot()
	if len(sent) != 3 || !strings.HasSuffix(sent[1], "hello") || !strings.HasSuffix(sent[2], "msgLate") || by[2] != "s2" {
		t.Fatalf("sends = %q on %q, want hello on s1, then hello and msgLate on s2", sent, by)
	}
}

// An upstream too-many-images error rotates to a fresh session without
// re-attaching old channel images onto the retry turn.
func TestTooManyImages_FreshSessionRerunsWithoutOldImages(t *testing.T) {
	srv := attachmentServer(t, map[string][]byte{"old.png": []byte("OLDIMG")})
	now := time.Now()
	p := &historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}, history: []ChannelHistoryMessage{
		{ID: "100", Author: "u", Time: now, Attachments: []ChannelHistoryAttachment{
			{URL: srv.URL + "/old.png", FileName: "old.png", ContentType: "image/png"},
		}},
		{ID: "101", Author: "u", Content: "earlier", Time: now},
	}}
	e, a := newTooLongEngine(t, p, "ok", "toomany", "recovered")
	e.SetGate(replyWhenMentioned(t).URL, 2000, "reply")
	s := e.sessions.GetOrCreateActive("discord:c1")
	s.SetLastSeenMsgID("101")

	m1 := &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "102", Platform: "discord", UserID: "u", UserName: "u", Content: "hi", Mentioned: true, ReplyCtx: "ctx"}
	m1.burstDone = true
	e.handleMessage(p, m1)
	waitFor(t, "first reply", func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "reply:ok") })
	waitFor(t, "first release", func() bool { return !s.Busy() })

	// Add a newer channel image seen by s1 (or sitting before m2's BackfillFrom)
	// so freshContextImages would re-attach it on a normal fresh start.
	p.history = append(p.history, ChannelHistoryMessage{
		ID: "102", Author: "u", Time: now, Attachments: []ChannelHistoryAttachment{
			{URL: srv.URL + "/old.png", FileName: "old.png", ContentType: "image/png"},
		},
	})
	s.SetLastSeenMsgID("102")

	m2 := &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "103", Platform: "discord", UserID: "u", UserName: "u", Content: "next", Mentioned: true, ReplyCtx: "ctx"}
	m2.burstDone = true
	e.handleMessage(p, m2)
	waitFor(t, "recovered reply", func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "reply:recovered") })
	waitFor(t, "second release", func() bool { return !s.Busy() })

	sent, by, starts := a.snapshot()
	if len(sent) != 3 || by[1] != "s1" || by[2] != "s2" || len(starts) != 2 || starts[1] != "" {
		t.Fatalf("sends=%d by=%v starts=%v, want retry on fresh s2", len(sent), by, starts)
	}
	a.mu.Lock()
	retryImgs := len(a.sentImgs[2])
	a.mu.Unlock()
	if retryImgs != 0 {
		t.Fatalf("retry turn attached %d old channel images, want 0", retryImgs)
	}
	if s.GetAgentSessionID() != "s2" {
		t.Fatalf("agent session = %q, want s2", s.GetAgentSessionID())
	}
}

// When the retry after too-many-images fails again on a quiet group platform,
// the raw provider error stays out of the group chat.
func TestTooManyImages_RerunFailsAgain_KeptOutOfQuietGroup(t *testing.T) {
	p := &groupErrorPlatform{stubPlatformEngine{n: "test"}}
	e, a := newTooLongEngine(t, p, "toomany", "toomany", "never")

	e.handleMessage(p, &Message{SessionKey: "test:group", Platform: "test", UserID: "u", UserName: "u", Content: "hello", ReplyCtx: "group", GroupChat: true})
	waitFor(t, "two attempts", func() bool {
		sent, _, _ := a.snapshot()
		return len(sent) == 2
	})
	waitFor(t, "session released", func() bool { return !e.sessions.GetOrCreateActive("test:group").Busy() })

	for _, s := range p.getSent() {
		if strings.Contains(s, "Too many images") || strings.Contains(s, "invalid_request") {
			t.Fatalf("raw backend error leaked into quiet group: %q", s)
		}
	}
}

// Scrubbed ACP/provider image-limit error rotates to a fresh session, drops old
// channel backfill images, and preserves any image attached to the current turn.
func TestScrubbedTooManyImages_FreshSessionPreservesCurrentImageSkipsOldImages(t *testing.T) {
	srv := attachmentServer(t, map[string][]byte{"old.png": []byte("OLDIMG")})
	now := time.Now()
	p := &historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}, history: []ChannelHistoryMessage{
		{ID: "100", Author: "u", Time: now, Attachments: []ChannelHistoryAttachment{
			{URL: srv.URL + "/old.png", FileName: "old.png", ContentType: "image/png"},
		}},
		{ID: "101", Author: "u", Content: "earlier", Time: now},
	}}
	e, a := newTooLongEngine(t, p, "ok", "scrubbed_toomany", "recovered")
	e.SetGate(replyWhenMentioned(t).URL, 2000, "reply")
	s := e.sessions.GetOrCreateActive("discord:c1")
	s.SetLastSeenMsgID("101")

	m1 := &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "102", Platform: "discord", UserID: "u", UserName: "u", Content: "hi", Mentioned: true, ReplyCtx: "ctx"}
	m1.burstDone = true
	e.handleMessage(p, m1)
	waitFor(t, "first reply", func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "reply:ok") })
	waitFor(t, "first release", func() bool { return !s.Busy() })

	p.history = append(p.history, ChannelHistoryMessage{
		ID: "102", Author: "u", Time: now, Attachments: []ChannelHistoryAttachment{
			{URL: srv.URL + "/old.png", FileName: "old.png", ContentType: "image/png"},
		},
	})
	s.SetLastSeenMsgID("102")

	m2 := &Message{
		SessionKey: "discord:c1",
		ChannelID:  "c1",
		MessageID:  "103",
		Platform:   "discord",
		UserID:     "u",
		UserName:   "u",
		Content:    "read this image",
		Mentioned:  true,
		ReplyCtx:   "ctx",
		Images:     []ImageAttachment{{MimeType: "image/png", Data: []byte("CURIMG"), FileName: "cur.png"}},
	}
	m2.burstDone = true
	e.handleMessage(p, m2)
	waitFor(t, "recovered reply", func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "reply:recovered") })
	waitFor(t, "second release", func() bool { return !s.Busy() })

	sent, by, starts := a.snapshot()
	if len(sent) != 3 || by[1] != "s1" || by[2] != "s2" || len(starts) != 2 || starts[1] != "" {
		t.Fatalf("sends=%d by=%v starts=%v, want retry on fresh s2", len(sent), by, starts)
	}
	a.mu.Lock()
	retryImgs := append([]ImageAttachment(nil), a.sentImgs[2]...)
	a.mu.Unlock()
	if len(retryImgs) != 1 || string(retryImgs[0].Data) != "CURIMG" {
		t.Fatalf("retry attached images = %v, want only current turn's CURIMG", retryImgs)
	}
	if s.GetAgentSessionID() != "s2" {
		t.Fatalf("agent session = %q, want s2", s.GetAgentSessionID())
	}
}

// Scrubbed image-limit rejection on a scheduled heartbeat rotates the poisoned
// session automatically and never loops if the fresh session also fails.
func TestScrubbedTooManyImages_HeartbeatRotatesAndStopsLoop(t *testing.T) {
	p := &cronHistoryPlatform{historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
	e, a := newTooLongEngine(t, p, "ok", "scrubbed_toomany", "hb", "scrubbed_toomany", "scrubbed_toomany", "never")

	e.handleMessage(p, &Message{SessionKey: "discord:c1", Platform: "discord", UserID: "u", UserName: "u", Content: "hi", ReplyCtx: "ctx"})
	waitFor(t, "first reply", func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), "reply:ok") })
	s := e.sessions.GetOrCreateActive("discord:c1")
	waitFor(t, "session released", func() bool { return !s.Busy() })

	if err := e.ExecuteHeartbeat("discord:c1", "巡检1", true); err != nil {
		t.Fatalf("ExecuteHeartbeat #1: %v", err)
	}
	sent, by, starts := a.snapshot()
	if len(sent) != 3 || by[1] != "s1" || by[2] != "s2" || len(starts) != 2 || starts[1] != "" {
		t.Fatalf("after hb1 sends=%d by=%v starts=%v, want rotation s1->s2", len(sent), by, starts)
	}
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "reply:hb") {
		t.Fatalf("missing heartbeat recovery reply:\n%s", strings.Join(p.getSent(), "\n"))
	}

	// If even a fresh session fails with the same error, stop after one retry.
	if err := e.ExecuteHeartbeat("discord:c1", "巡检2", true); err != nil {
		t.Fatalf("ExecuteHeartbeat #2: %v", err)
	}
	sent, by, starts = a.snapshot()
	if len(sent) != 5 || by[3] != "s2" || by[4] != "s3" || len(starts) != 3 {
		t.Fatalf("after hb2 sends=%d by=%v starts=%v, want one retry s2->s3 and stop", len(sent), by, starts)
	}
}

// Scrubbed ACP/provider CONTEXT_WINDOW_EXCEEDED rotates to a fresh session once.
func TestScrubbedOverflow_FreshSessionRerunsOnce(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e, a := newTooLongEngine(t, p, "scrubbed_overflow", "second")

	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "hello", ReplyCtx: "ctx"})
	waitFor(t, "re-run reply", func() bool { return strings.Contains(joined(p), "reply:second") })
	waitFor(t, "session released", func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() })

	sent, by, starts := a.snapshot()
	if len(sent) != 2 || by[0] != "s1" || by[1] != "s2" || len(starts) != 2 || starts[1] != "" {
		t.Fatalf("sends=%q by=%q starts=%q, want s1 -> fresh s2", sent, by, starts)
	}
}

// Generic scrubbed INVALID_REQUEST ("上游拒绝请求参数") must stay on the normal
// error path without resetting the session or resending the prompt.
func TestScrubbedGenericInvalidRequest_NoRotateNoResend(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	e, a := newTooLongEngine(t, p, "scrubbed_invalid", "unexpected_retry")

	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "hello", ReplyCtx: "ctx"})
	waitFor(t, "error delivered", func() bool { return strings.Contains(joined(p), "上游拒绝请求参数") })
	waitFor(t, "session released", func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() })

	sent, by, starts := a.snapshot()
	if len(sent) != 1 || len(by) != 1 || by[0] != "s1" || len(starts) != 1 {
		t.Fatalf("sends=%q by=%q starts=%q, want single attempt on s1 without rotation or retry", sent, by, starts)
	}
	if out := joined(p); strings.Contains(out, "♻️") || strings.Contains(out, "reply:unexpected_retry") {
		t.Fatalf("unexpected recovery or retry in output:\n%s", out)
	}
	if id := e.sessions.GetOrCreateActive("test:c1").GetAgentSessionID(); id != "s1" {
		t.Fatalf("agent session = %q, want s1 preserved", id)
	}
}

// Context/image overflow after a tool step already ran in this turn must not
// automatically replay the whole user turn on a fresh session.
func TestPromptTooLong_PostToolDoesNotReplayTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		step      string
		wantError string
	}{
		{name: "scrubbed_toomany", step: "aftertool:scrubbed_toomany", wantError: "请求图片数量超出模型单次上限"},
		{name: "long", step: "aftertool:long", wantError: "prompt is too long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &stubPlatformEngine{n: "test"}
			e, a := newTooLongEngine(t, p, tc.step, "unexpected_replay")

			e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "run once", ReplyCtx: "ctx"})
			waitFor(t, "error delivered", func() bool { return strings.Contains(joined(p), tc.wantError) })
			waitFor(t, "session released", func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() })

			sent, by, starts := a.snapshot()
			if len(sent) != 1 || len(by) != 1 || by[0] != "s1" || len(starts) != 1 {
				t.Fatalf("sends=%q by=%q starts=%q, want no turn replay after tool execution", sent, by, starts)
			}
			if out := joined(p); strings.Contains(out, "♻️") || strings.Contains(out, "reply:unexpected_replay") {
				t.Fatalf("unexpected fresh-session replay after tool execution:\n%s", out)
			}
			if id := e.sessions.GetOrCreateActive("test:c1").GetAgentSessionID(); id != "s1" {
				t.Fatalf("agent session = %q, want s1 preserved", id)
			}
		})
	}
}
