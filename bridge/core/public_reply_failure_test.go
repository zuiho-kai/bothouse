package core

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicReplyFailure_DoesNotReplayOrArmFreshResume(t *testing.T) {
	e := NewEngine("test", &resultAgent{}, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	for _, err := range []error{
		ErrNoPublicAnswer,
		errors.New("json-rpc -32603: Internal error: turn failed: 公开答复生成失败；工具操作可能已完成，请核对成果后再要求补充结论。"),
	} {
		t.Run(err.Error(), func(t *testing.T) {
			class := classifyEventError(Event{Type: EventError, Error: err})
			if class.retryable() {
				t.Error("reply failure replays original request")
			}
			out := outcomeBrokenBy(outcomeReasonAgentError, class, time.Time{}, "")
			if turnOutcomeSupervised(out) || turnOutcomeKeepsEntry(out) {
				t.Error("reply failure retained for automatic resume")
			}
			state := &interactiveState{resumeArmed: true}
			if e.takeResumeFirstError(state, err.Error(), nil) {
				t.Error("reply failure arms fresh-session replay")
			}
		})
	}
	if class := classifyError("", 0, "connection reset by peer"); !class.retryable() {
		t.Fatal("transport recovery disabled")
	}
	if !e.takeResumeFirstError(&interactiveState{resumeArmed: true}, "connection reset by peer", nil) {
		t.Fatal("disconnected resumed session cannot recover")
	}
}

type publicReplyFailureSession struct {
	capacityScriptSession
	err      error
	withTool bool
	die      bool
	dead     atomic.Bool
	tools    atomic.Int32
}

func (s *publicReplyFailureSession) Alive() bool { return !s.dead.Load() }
func (s *publicReplyFailureSession) Send(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sent = append(s.sent, prompt)
	first := len(s.sent) == 1
	s.mu.Unlock()
	if !first {
		s.events <- Event{Type: EventResult, Content: "next public answer", Done: true}
		return nil
	}
	if s.withTool {
		s.tools.Add(1)
		s.events <- Event{Type: EventToolUse, ToolName: "fixture-tool"}
		s.events <- Event{Type: EventToolResult, ToolName: "fixture-tool", ToolResult: "completed"}
	}
	s.dead.Store(s.die)
	s.events <- Event{Type: EventError, Error: s.err}
	return nil
}

func TestPublicReplyFailure_ReceiveMessageEndsWithoutReplay(t *testing.T) {
	for _, failure := range []error{
		ErrNoPublicAnswer,
		errors.New("json-rpc -32603: Internal error: turn failed: 公开答复生成失败；工具操作可能已完成，请核对成果后再要求补充结论。"),
	} {
		for _, withTool := range []bool{false, true} {
			for _, die := range []bool{false, true} {
				name := failure.Error()
				if withTool {
					name += "/after_tool"
				}
				if die {
					name += "/process_exited"
				}
				t.Run(name, func(t *testing.T) {
					sess := &publicReplyFailureSession{capacityScriptSession: capacityScriptSession{events: make(chan Event, 8)}, err: failure, withTool: withTool, die: die}
					p := &stubPlatformEngine{n: "test"}
					e := NewEngine("test", &resultAgent{session: sess}, []Platform{p}, "", LangEnglish)
					e.SetDataDir(t.TempDir())
					t.Cleanup(func() { _ = e.Stop() })
					send := func(id, content string) {
						e.ReceiveMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", MessageID: id, Content: content, ReplyCtx: "ctx"})
					}
					send("first", "perform synthetic task")
					waitFor(t, "public failure notice", func() bool { return joined(p) != "" && !e.sessions.GetOrCreateActive("test:c1").Busy() })
					if sess.sends() != 1 {
						t.Fatalf("request replayed: %q", sess.sentPrompts())
					}
					if strings.Contains(joined(p), "连接中断") || strings.Contains(joined(p), "retry") {
						t.Fatalf("reply failure reported as disconnect/retry: %q", joined(p))
					}
					// Busy is released before journal cleanup; inspect the live store after it settles.
					waitFor(t, "journal cleanup", func() bool { return len(e.TurnJournal().List()) == 0 })
					if withTool && sess.tools.Load() != 1 {
						t.Fatal("tool execution repeated")
					}
					if !die {
						send("next", "next question")
						waitFor(t, "next public answer", func() bool { return strings.Contains(joined(p), "next public answer") })
						if sess.sends() != 2 {
							t.Fatalf("next input duplicated: %q", sess.sentPrompts())
						}
					}
				})
			}
		}
	}
}
