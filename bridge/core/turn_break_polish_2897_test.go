package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

// #2897: the polish of the break supervisor (#2885): hand-off words that do not nest, errors
// waiting does not cure handed on at once (chat and workspace), one cause for a killed process
// whatever the CLI, and the red card of a broken turn settled once its resume finishes the work.

// ---- 1. a chain of breaks keeps the original request ----

func TestTurnBreakPolish2897HandoffSaysTheAskOnce(t *testing.T) {
	const ask = "把 #12 的 PR 合了然后发公告"
	j, err := OpenTurnJournal(TurnJournalPath(t.TempDir(), "p"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := j.Begin(TurnJournalEntry{Project: "p", SessionKey: "discord:c1", InteractiveKey: "discord:c1",
		LastUserMessage: ask, InitiatorKind: TurnInitiatorPerson, InitiatorID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	broke := func(id string) TurnJournalEntry {
		t.Helper()
		if _, err := j.Update(id, func(en *TurnJournalEntry) {
			en.Outcome = &turnOutcome{Kind: turnOutcomeBroken, Reason: outcomeReasonAgentError, ErrClass: "rate_limit"}
			en.BreakCount++
			en.LastStep = "Bash: gh pr merge 12"
		}); err != nil {
			t.Fatal(err)
		}
		en, _ := j.Get(id)
		return en
	}
	en := broke(first.TurnID)
	// Two resumes in a row, each begun with the bridge's resume prompt as its "message".
	for i := range 2 {
		next, err := j.Begin(TurnJournalEntry{Project: "p", SessionKey: "discord:c1", InteractiveKey: "discord:c1",
			ResumedFrom: en.TurnID, LastUserMessage: buildBrokenResumePrompt(en, false)})
		if err != nil {
			t.Fatal(err)
		}
		if next.LastUserMessage != ask {
			t.Fatalf("resume %d: LastUserMessage = %q, want the original request", i+1, next.LastUserMessage)
		}
		en = broke(next.TurnID)
	}
	en.NoProgressCount = turnResumeMaxNoProgress
	d := decideBrokenTurn(en, brokenEnv{now: time.Now()})
	if d.action != brokenHandoff {
		t.Fatalf("action = %s, want handoff", d.action)
	}
	text := brokenHandoffText(en, d) + "\n要你做：" + brokenPersonTodo(en, d)
	if n := strings.Count(text, "在做："); n != 1 {
		t.Fatalf("「在做：」 %d times, want once:\n%s", n, text)
	}
	if strings.Contains(text, "上一轮因") {
		t.Fatalf("the resume prompt leaked into the hand-off:\n%s", text)
	}
	for _, want := range []string{brokenHandoffHead, "原因：限流", "在做：" + ask, "做到：最后一步 Bash: gh pr merge 12", "要你做："} {
		if !strings.Contains(text, want) {
			t.Fatalf("hand-off missing %q:\n%s", want, text)
		}
	}
}

// The queued path (journalQueuedTurn) keeps the request too: a resume that waited in the queue,
// both when it starts a new entry and when it is chained into the running one.
func TestTurnBreakPolish2897QueuedResumeKeepsTheAsk(t *testing.T) {
	const ask = "整理一下 12 月的账单"
	for _, chained := range []bool{false, true} {
		name := "new entry"
		if chained {
			name = "chained"
		}
		t.Run(name, func(t *testing.T) {
			e := NewEngine("p", &stubAgent{}, []Platform{&stubPlatformEngine{n: "test"}}, "", LangChinese)
			t.Cleanup(func() { _ = e.Stop() })
			e.SetDataDir(t.TempDir())
			j := e.turnJournalStore()
			const key = "test:c1"
			old, err := j.Begin(TurnJournalEntry{Project: "p", SessionKey: key, InteractiveKey: "other", LastUserMessage: ask,
				Outcome: &turnOutcome{Kind: turnOutcomeBroken, Reason: outcomeReasonAgentError, ErrClass: "transient"}, BreakCount: 1})
			if err != nil {
				t.Fatal(err)
			}
			if chained {
				e.journalTurnBegin(&Message{SessionKey: key, Content: "previous"}, key, "", nil)
			}
			q := &queuedMessage{msgSessionKey: key, content: buildBrokenResumePrompt(old, false), resumedFrom: old.TurnID}
			id, _ := e.journalQueuedTurn(q, key, "", nil)
			got, ok := j.Get(id)
			if !ok || got.LastUserMessage != ask {
				t.Fatalf("queued resume entry: %q, want the original request", got.LastUserMessage)
			}
		})
	}
}

// ---- 2. errors waiting does not cure ----

func TestTurnBreakPolish2897ClassifyMissingSetupIsPermanent(t *testing.T) {
	for _, msg := range []string{
		`json-rpc -32603: Internal error: turn failed: llm-deepseek: no API key for provider route "deepseek-official"; store RELAY_API_KEY in the keychain or set it in cordis.yml`,
		"Error: not logged in",
		"Not logged in · Please run /login",
		"please run codex login",
		"OPENAI_API_KEY is missing",
		"refresh token has expired",
		"invalid_grant",
		"登录已失效，请先登录",
	} {
		if got := classifyError("", 0, msg); got != errClassPermanent {
			t.Errorf("%q classed %s, want permanent", msg, got)
		}
	}
	for msg, want := range map[string]errorClass{
		"429 Too Many Requests: rate limit exceeded": errClassRateLimit,
		"stream disconnected before completion":      errClassTransient,
		"acp: read closed: EOF":                      errClassTransient,
		"codex app-server exited: unexpected EOF":    errClassTransient,
		"上游请求超时":                                     errClassTransient,
		"connection reset by peer":                   errClassTransient,
	} {
		if got := classifyError("", 0, msg); got != want {
			t.Errorf("%q classed %s, want %s", msg, got, want)
		}
	}
}

func TestTurnBreakPolish2897MissingKeyHandsOffAtOnce(t *testing.T) {
	now := time.Now()
	msg := `json-rpc -32603: Internal error: turn failed: llm-deepseek: no API key for provider route "deepseek-official"; store RELAY_API_KEY`
	class := classifyError("", 0, msg)
	out := outcomeBrokenBy(outcomeReasonAgentError, class, time.Time{}, "")
	en := TurnJournalEntry{TurnID: "t1", SessionKey: "discord:c1", InteractiveKey: "discord:c1", StartedAt: now.Add(-time.Minute),
		InterruptedAt: now, BreakCount: 1, LastUserMessage: "查一下", InitiatorKind: TurnInitiatorPerson, InitiatorID: "u1", Outcome: &out}
	d := decideBrokenTurn(en, brokenEnv{now: now})
	if d.action != brokenHandoff {
		t.Fatalf("first break of a missing key: %s (%s), want handoff", d.action, d.reason)
	}
	if !brokenHopeless(out) {
		t.Fatal("the workspace watch must see this break as hopeless")
	}
	text := brokenHandoffText(en, d) + brokenPersonTodo(en, d)
	if !strings.Contains(text, "登录、密钥或配置") {
		t.Fatalf("the hand-off must name what to fix:\n%s", text)
	}
}

// ---- 2b. the workspace watch: a hopeless failure gives up at the first ----

func TestTurnBreakPolish2897WatchHopelessGivesUpAtOnce(t *testing.T) {
	e, p, _, _ := watchFixture(t, "", "#170 额度用量快捷按钮")
	writeReleaseBoard(t, e, map[string]any{"id": 170, "what": "额度用量快捷按钮", "status": "进行中", "who": "橘", "ws": "discord:ws1", "chat": "discord:chatA"})
	watchTurnEndedHow(e, p, "discord:ws1", "", false, true, true, false, false, time.Time{})
	got := handoffsOf(e, "discord:ws1")[0]
	if got.Idle.Fails != 1 || !got.Idle.Reported || !got.Idle.Hopeless {
		t.Fatalf("one hopeless failure must stop the watch: %+v", got.Idle)
	}
	sent := strings.Join(p.sentTo("discord:chatA"), "\n")
	if !strings.Contains(sent, "等也不会好") && !strings.Contains(sent, "waiting will not fix") {
		t.Fatalf("the chat must hear the hopeless escalation: %q", sent)
	}
}

func TestTurnBreakPolish2897WatchOrdinaryFailureStillNeedsTwo(t *testing.T) {
	e, p, _, _ := watchFixture(t, "", "#170 额度用量快捷按钮")
	writeReleaseBoard(t, e, map[string]any{"id": 170, "what": "额度用量快捷按钮", "status": "进行中", "who": "橘", "ws": "discord:ws1", "chat": "discord:chatA"})
	watchTurnEndedHow(e, p, "discord:ws1", "", false, true, false, false, false, time.Time{})
	got := handoffsOf(e, "discord:ws1")[0]
	if got.Idle.Fails != 1 || got.Idle.Reported {
		t.Fatalf("one ordinary failure must not stop the watch yet: %+v", got.Idle)
	}
	for range watchFailLimit - 1 {
		watchTurnEndedHow(e, p, "discord:ws1", "", false, true, false, false, false, time.Time{})
	}
	if got := handoffsOf(e, "discord:ws1")[0]; !got.Idle.Reported || got.Idle.Hopeless {
		t.Fatalf("%d ordinary failures stop it, not as hopeless: %+v", watchFailLimit, got.Idle)
	}
	if sent := strings.Join(p.sentTo("discord:chatA"), "\n"); strings.Contains(sent, "等也不会好") || strings.Contains(sent, "waiting will not fix") {
		t.Fatalf("an ordinary failure is not hopeless: %q", sent)
	}
}

// ---- 3. a killed process: one cause for Claude, Codex and DSH ----

type deadSession struct{ alive bool }

func (s *deadSession) Send(string, string, []ImageAttachment, []FileAttachment) error { return nil }
func (s *deadSession) RespondPermission(string, PermissionResult) error               { return nil }
func (s *deadSession) Events() <-chan Event                                           { return nil }
func (s *deadSession) CurrentSessionID() string                                       { return "s" }
func (s *deadSession) Alive() bool                                                    { return s.alive }
func (s *deadSession) Close() error                                                   { return nil }

func TestTurnBreakPolish2897ProcessExitSameForAllCLIs(t *testing.T) {
	dead, alive := &deadSession{}, &deadSession{alive: true}
	// what onTurnError records for an error event (Codex, DSH)
	errorEventOutcome := func(as AgentSession, msg string) turnOutcome {
		class := classifyError("", 0, msg)
		out := outcomeBrokenBy(outcomeReasonAgentError, class, time.Time{}, "")
		if processDiedWith(as, class) {
			out = outcomeBroken(outcomeReasonProcessExit)
		}
		return out
	}
	outs := map[string]turnOutcome{
		"claude (events closed)": outcomeBroken(outcomeReasonProcessExit), // finishClosedTurn
		"codex":                  errorEventOutcome(dead, "codex app-server exited: signal: killed"),
		"dsh":                    errorEventOutcome(dead, "acp: read closed: EOF"),
	}
	for who, out := range outs {
		if out.Reason != outcomeReasonProcessExit {
			t.Errorf("%s: reason %q, want %q", who, out.Reason, outcomeReasonProcessExit)
		}
		if c := turnBreakCause(&out); c != "进程退出" {
			t.Errorf("%s: cause %q, want 进程退出", who, c)
		}
	}
	// Alive, the same error is the agent's error; a dead process over a lost login keeps its cause.
	if out := errorEventOutcome(alive, "acp: read closed: EOF"); out.Reason != outcomeReasonAgentError {
		t.Errorf("live session: reason %q, want agent_error", out.Reason)
	}
	login := errorEventOutcome(dead, "please run codex login")
	if login.Reason != outcomeReasonAgentError || turnBreakCause(&login) != "登录、密钥或配置有问题" {
		t.Errorf("dead over a lost login: %+v / %q", login, turnBreakCause(&login))
	}
	if processDiedWith(nil, errClassTransient) {
		t.Error("no session is not a dead process")
	}
}

// ---- 4. the red card of a broken turn settles when its resume finishes ----

func brokenCardEngine(t *testing.T) (*Engine, *stubCompactProgressPlatform) {
	t.Helper()
	p := &stubCompactProgressPlatform{stubPlatformEngine: stubPlatformEngine{n: "cloud_web"}, style: "card", supportPayload: true}
	e := NewEngine("p", &stubAgent{}, []Platform{p}, "", LangChinese)
	e.SetDataDir(t.TempDir())
	t.Cleanup(func() { e.cancel(); stopTurnSupervisor(e); _ = e.Stop() })
	return e, p
}

func failedCard(t *testing.T, p Platform) *compactProgressWriter {
	t.Helper()
	w := newCompactProgressWriter(context.Background(), p, "ctx", "deepseek", LangChinese, nil)
	if !w.Append("🔧 Bash: make test") {
		t.Fatal("the card never opened")
	}
	w.Finalize(ProgressCardStateFailed)
	if w.state != ProgressCardStateFailed {
		t.Fatalf("card state %q, want failed", w.state)
	}
	return w
}

func TestTurnBreakPolish2897ResumeDoneSettlesRedCard(t *testing.T) {
	for _, end := range []struct {
		name string
		out  turnOutcome
		want ProgressCardState
	}{
		{"done", outcomeDone(), ProgressCardStateCompleted},
		{"stopped", outcomeStopped(outcomeReasonUserStop), ProgressCardStateFailed},
	} {
		t.Run(end.name, func(t *testing.T) {
			e, p := brokenCardEngine(t)
			const key = "cloud_web:c1"
			id := e.journalTurnBegin(&Message{SessionKey: key, Platform: "cloud_web", Content: "跑测试", UserID: "u1"}, key, "", nil)
			card := failedCard(t, p)
			broken := outcomeBrokenBy(outcomeReasonAgentError, errClassRateLimit, time.Time{}, "")
			broken.card = card
			e.journalTurnEnd(id, broken)
			// the supervisor's resume begins on that entry and ends with end.out
			resumed := e.journalTurnBegin(&Message{SessionKey: key, Platform: "cloud_web", Content: "（上一轮因限流断了）", resumedFrom: id}, key, "", nil)
			e.journalTurnEnd(resumed, end.out)
			if card.state != end.want {
				t.Fatalf("card after a resume that ended %s: %q, want %q", end.name, card.state, end.want)
			}
		})
	}
}

// A hand-off (the supervisor tells the person instead of resuming: a missing key) leaves the
// card red, and drops it from the chain so nothing settles it later.
func TestTurnBreakPolish2897HandoffLeavesRedCard(t *testing.T) {
	e, p := brokenCardEngine(t)
	const key = "cloud_web:c1"
	id := e.journalTurnBegin(&Message{SessionKey: key, Platform: "cloud_web", Content: "跑测试", UserID: "u1"}, key, "", nil)
	card := failedCard(t, p)
	broken := outcomeBrokenBy(outcomeReasonAgentError, classifyError("", 0, "not logged in"), time.Time{}, "")
	broken.card = card
	e.journalTurnEnd(id, broken)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := e.turnJournalStore().Get(id); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the supervisor never handed the break on")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if card.state != ProgressCardStateFailed {
		t.Fatalf("a handed-off card must stay as it was: %q", card.state)
	}
	s := brokenCardsOf(e)
	s.mu.Lock()
	left := len(s.cards[id])
	s.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d cards still filed under the handed-off turn", left)
	}
}

func TestTurnResumeSummaryDropsLatestMark2897(t *testing.T) {
	got := turnResumeMessageSummary(latestMark + " 请用 shell 依次执行 sleep 20 三次")
	if strings.Contains(got, latestMark) || !strings.HasPrefix(got, "请用 shell") {
		t.Fatalf("summary %q still carries the latest mark", got)
	}
	got = turnResumeMessageSummary(latestMark + "\n请用 shell")
	if strings.Contains(got, latestMark) || !strings.Contains(got, "请用 shell") {
		t.Fatalf("summary %q still carries the latest mark", got)
	}
}
