package core

import (
	"strings"
	"testing"
	"time"
)

// A real steer-capable busy turn: record inserts separately from full turns.
// abortTurnSession holds its first result until we release it below.
type secretaryBusySession struct {
	abortTurnSession
	inserts []string
}

func (s *secretaryBusySession) SendMidTurn(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inserts = append(s.inserts, prompt)
	return nil
}

func TestSecretaryIngress(t *testing.T) {
	const key = "test:main:user"
	const assignment = "另外帮我做一个新任务"
	on, off := true, false
	for _, tc := range []struct {
		name    string
		enabled *bool
		count   int
		front   bool
	}{
		{"enabled", &on, 3, true},
		{"default", nil, 3, true},
		{"disabled", &off, 3, false},
		{"two items", nil, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := &secretaryBusySession{abortTurnSession: abortTurnSession{events: make(chan Event, 8)}}
			p := &replyCtxRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			e := NewEngine("lead", &queueTurnAgent{s: main, mid: true}, []Platform{p}, "", LangChinese)
			e.SetTeam(t.TempDir(), "lead", true)
			defer e.Stop()
			e.SetGateLocal(true)
			SetSecretary(e, tc.enabled)
			rows := []teamTaskBoardItem{
				{ID: 1, Chat: "test:main", What: "修复通知", Who: "甲"},
				{ID: 2, Chat: "test:main", What: "验证结果", Who: "乙"},
				{ID: 3, Chat: "test:main", What: "更新文档", Who: "丙"},
			}
			writeReviewBoard(t, e, append(rows[:tc.count], teamTaskBoardItem{ID: 9, Chat: "test:else", What: "另一频道", Who: "丁"})...)
			send := func(id, text string) {
				e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "user", UserName: "用户", MessageID: id, ReplyCtx: id, Content: text, Mentioned: true})
			}
			session := e.sessions.GetOrCreateActive(key)
			send("1", "跑一个很长的任务")
			waitFor(t, "main agent to start", func() bool {
				main.mu.Lock()
				defer main.mu.Unlock()
				return len(main.prompts) == 1
			})
			pending := func() []queuedMessage {
				e.interactiveMu.Lock()
				state := e.interactiveStates[key]
				e.interactiveMu.Unlock()
				state.mu.Lock()
				defer state.mu.Unlock()
				return append([]queuedMessage(nil), state.pendingMessages...)
			}
			send("2", "进度如何")
			if !tc.front {
				main.mu.Lock()
				defer main.mu.Unlock()
				if len(main.inserts) != 1 || !strings.Contains(main.inserts[0], "进度如何") {
					t.Fatalf("ordinary steer was lost: %v", main.inserts)
				}
				main.events <- Event{Type: EventResult, Content: "完成", Done: true}
				return
			}
			send("3", "现在进度怎么样")
			send("3", "现在进度怎么样") // platform redelivery
			checkReplies := func() {
				t.Helper()
				for _, id := range []string{"2", "3"} {
					n := 0
					for _, ev := range p.recordedEvents() {
						if ev.replyCtx != id {
							continue
						}
						n++
						if !strings.Contains(ev.content, "#1") || !strings.Contains(ev.content, "#2") || !strings.Contains(ev.content, "#3") || strings.Contains(ev.content, "#9") {
							t.Fatalf("wrong channel summary: %q", ev.content)
						}
					}
					if n != 1 {
						t.Fatalf("progress question %s got %d replies: %v", id, n, p.recordedEvents())
					}
				}
			}
			checkReplies()
			if len(pending()) != 0 || !session.Busy() || e.sessions.GetOrCreateActive(key) != session {
				t.Fatal("status questions queued, interrupted, or replaced the main session")
			}
			send("4", assignment)
			if q := pending(); len(q) != 1 || q[0].messageID != "4" || !strings.Contains(q[0].content, assignment) {
				t.Fatalf("only the assignment should queue: %+v", q)
			}
			// Keep the same main turn running as the third item closes. The
			// next question should immediately steer that turn again.
			wantInserts := 0
			if tc.enabled == nil {
				writeReviewBoard(t, e, rows[:2]...)
				send("5", "目前任务进度如何")
				wantInserts = 1
				main.mu.Lock()
				restored := len(main.inserts) == 1 && strings.Contains(main.inserts[0], "目前任务进度如何")
				main.mu.Unlock()
				if !restored || len(pending()) != 1 {
					t.Fatal("returning to two items should restore steer and keep the assignment queued")
				}
			}
			main.events <- Event{Type: EventResult, Content: "完成", Done: true}
			waitFor(t, "main agent to finish its queue", func() bool { return !session.Busy() })
			checkReplies()
			main.mu.Lock()
			defer main.mu.Unlock()
			if main.cancels != 0 || len(main.inserts) != wantInserts || len(main.prompts) != 2 || strings.Count(main.prompts[1], assignment) != 1 {
				t.Fatalf("cancels=%d inserts=%q prompts=%q", main.cancels, main.inserts, main.prompts)
			}
		})
	}
}

// TestSecretaryIngressDuplicate verifies the idempotency boundary at the core
// ingress. A platform may redeliver the same message after the first reply has
// already been accepted. The second delivery must be consumed locally and must
// not emit a second reply or steer the running turn.
func TestSecretaryIngressDuplicate(t *testing.T) {
	const key = "test:main:user"
	main := &secretaryBusySession{abortTurnSession: abortTurnSession{events: make(chan Event, 8)}}
	p := &replyCtxRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	e := NewEngine("lead", &queueTurnAgent{s: main, mid: true}, []Platform{p}, "", LangChinese)
	e.SetTeam(t.TempDir(), "lead", true)
	defer e.Stop()
	e.SetGateLocal(true)
	SetSecretary(e, nil)
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: "test:main", What: "修复通知", Who: "甲"},
		teamTaskBoardItem{ID: 2, Chat: "test:main", What: "验证结果", Who: "乙"},
		teamTaskBoardItem{ID: 3, Chat: "test:main", What: "更新文档", Who: "丙"},
	)

	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "user", UserName: "用户", MessageID: "start", ReplyCtx: "start", Content: "跑一个很长的任务", Mentioned: true})
	waitFor(t, "main agent to start", func() bool {
		main.mu.Lock()
		defer main.mu.Unlock()
		return len(main.prompts) == 1
	})
	status := &Message{SessionKey: key, Platform: "test", UserID: "user", UserName: "用户", MessageID: "same-status", ReplyCtx: "same-status", Content: "现在进度怎么样", Mentioned: true}
	e.ReceiveMessage(p, status)
	// The board may change before a platform retries a delivered message. The
	// retry still belongs to the already-consumed secretary route and must not
	// fall back to the busy main turn when the count is now below three.
	off := false
	SetSecretary(e, &off)
	e.SetGate("", 0, "") // simulate a gate/config reload after the first reply
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: "test:main", What: "修复通知", Who: "甲"},
		teamTaskBoardItem{ID: 2, Chat: "test:main", What: "验证结果", Who: "乙"},
	)
	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "user", UserName: "用户", MessageID: status.MessageID, ReplyCtx: status.ReplyCtx, Content: status.Content, Mentioned: true})
	waitFor(t, "one secretary reply", func() bool {
		return len(p.recordedEvents()) >= 1
	})
	time.Sleep(10 * time.Millisecond) // let any accidental second delivery surface
	replies := 0
	for _, ev := range p.recordedEvents() {
		if ev.op == "reply" && ev.replyCtx == "same-status" {
			replies++
			if !strings.Contains(ev.content, "#1") || !strings.Contains(ev.content, "#2") || !strings.Contains(ev.content, "#3") {
				t.Fatalf("wrong secretary reply: %q", ev.content)
			}
		}
	}
	if replies != 1 {
		t.Fatalf("same message id got %d replies: %v", replies, p.recordedEvents())
	}
	main.mu.Lock()
	defer main.mu.Unlock()
	if len(main.inserts) != 0 {
		t.Fatalf("duplicate status steered the running turn: %v", main.inserts)
	}
}

func TestSecretaryIngressDuplicateMessageIDIsScopedToChannel(t *testing.T) {
	p := &replyCtxRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangChinese)
	e.SetTeam(t.TempDir(), "lead", true)
	defer e.Stop()
	e.SetGateLocal(true)
	SetSecretary(e, nil)
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: "qq:g:111", What: "一群任务一", Who: "甲"},
		teamTaskBoardItem{ID: 2, Chat: "qq:g:111", What: "一群任务二", Who: "乙"},
		teamTaskBoardItem{ID: 3, Chat: "qq:g:111", What: "一群任务三", Who: "丙"},
		teamTaskBoardItem{ID: 4, Chat: "qq:g:222", What: "二群任务一", Who: "丁"},
		teamTaskBoardItem{ID: 5, Chat: "qq:g:222", What: "二群任务二", Who: "戊"},
		teamTaskBoardItem{ID: 6, Chat: "qq:g:222", What: "二群任务三", Who: "己"},
	)
	for _, key := range []string{"qq:g:111", "qq:g:222"} {
		e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "qq", UserID: "user", UserName: "用户", MessageID: "same-id", ReplyCtx: key, Content: "进度如何", Mentioned: true})
	}
	waitFor(t, "two channel replies", func() bool {
		n := 0
		for _, ev := range p.recordedEvents() {
			if ev.op == "reply" {
				n++
			}
		}
		return n == 2
	})
	seen := map[any]string{}
	for _, ev := range p.recordedEvents() {
		if ev.op != "reply" {
			continue
		}
		seen[ev.replyCtx] = ev.content
	}
	if len(seen) != 2 || !strings.Contains(seen["qq:g:111"], "#1") || strings.Contains(seen["qq:g:111"], "#4") ||
		!strings.Contains(seen["qq:g:222"], "#4") || strings.Contains(seen["qq:g:222"], "#1") {
		t.Fatalf("cross-channel secretary replies leaked or deduped: %#v", seen)
	}
}
