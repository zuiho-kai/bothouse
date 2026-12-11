package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// outcomeLines returns the "turn outcome" records logged so far.
func (b *lockedBuffer) outcomeLines() []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(b.buf.String(), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == "turn outcome" {
			out = append(out, rec)
		}
	}
	return out
}

func captureOutcomeLog(t *testing.T) *lockedBuffer {
	t.Helper()
	prev := slog.Default()
	buf := &lockedBuffer{}
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func TestTurnOutcomeClassification(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	set := outcomeDone(OutcomeReasonResult)
	for _, tc := range []struct {
		name           string
		got            TurnOutcome
		kind           TurnOutcomeKind
		reason, class  string
		retryAt        time.Time
		recovery, hint string
	}{
		{name: "recorded wins over stop", got: resolveTurnOutcome(&set, true, OutcomeReasonUserStop, true), kind: TurnOutcomeDone, reason: OutcomeReasonResult},
		{name: "shutdown", got: resolveTurnOutcome(nil, true, OutcomeReasonUserStop, true), kind: TurnOutcomeBroken, reason: OutcomeReasonShutdown},
		{name: "user stop", got: resolveTurnOutcome(nil, false, OutcomeReasonUserStop, true), kind: TurnOutcomeStopped, reason: OutcomeReasonUserStop},
		{name: "gate abort", got: resolveTurnOutcome(nil, false, OutcomeReasonGateAbort, false), kind: TurnOutcomeStopped, reason: OutcomeReasonGateAbort},
		{name: "spend cap", got: outcomeForStop(OutcomeReasonSpendCap), kind: TurnOutcomeStopped, reason: OutcomeReasonSpendCap},
		{name: "scheduled time limit is broken", got: outcomeForStop(OutcomeReasonScheduledLimit), kind: TurnOutcomeBroken, reason: OutcomeReasonScheduledLimit},
		{name: "stopped without reason", got: resolveTurnOutcome(nil, false, "", true), kind: TurnOutcomeBroken, reason: OutcomeReasonSessionClosed},
		{name: "nothing recorded", got: resolveTurnOutcome(nil, false, "", false), kind: TurnOutcomeBroken, reason: OutcomeReasonNoResult},
		{name: "rate limit with retry-after", got: brokenFromError(Event{Type: EventError, Error: errors.New("429 Too Many Requests: rate limit exceeded, retry after 30s")}, OutcomeReasonError, now),
			kind: TurnOutcomeBroken, reason: OutcomeReasonError, class: "rate_limit", retryAt: now.Add(30 * time.Second)},
		{name: "rate limit by kind", got: brokenFromError(Event{Type: EventError, ErrorKind: ErrorKindRateLimit, Error: errors.New("slow down")}, OutcomeReasonError, now),
			kind: TurnOutcomeBroken, reason: OutcomeReasonError, class: "rate_limit"},
		{name: "quota reset time", got: brokenFromError(Event{Type: EventError, Error: errors.New("quota"), Metadata: map[string]any{MetaQuotaExhausted: "2026-12-11T12:00:00Z"}}, OutcomeReasonQuotaExhausted, now),
			kind: TurnOutcomeBroken, reason: OutcomeReasonQuotaExhausted, class: "quota", retryAt: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)},
		{name: "quota reset text", got: brokenFromError(Event{Type: EventError, Error: errors.New("quota"), Metadata: map[string]any{MetaQuotaExhausted: "tomorrow 9am"}}, OutcomeReasonQuotaExhausted, now),
			kind: TurnOutcomeBroken, reason: OutcomeReasonQuotaExhausted, class: "quota", hint: "tomorrow 9am"},
		{name: "plain error", got: brokenFromError(Event{Type: EventError, Error: errors.New("tool failure diagnostic")}, OutcomeReasonError, now),
			kind: TurnOutcomeBroken, reason: OutcomeReasonError, class: "other"},
		{name: "result done", got: resultOutcome(Event{Type: EventResult, Done: true, Content: "ok"}, now), kind: TurnOutcomeDone, reason: OutcomeReasonResult},
		{name: "is_error result", got: resultOutcome(Event{Type: EventResult, Done: true, Content: "API Error: 529 overloaded", Metadata: map[string]any{MetaResultIsError: true}}, now),
			kind: TurnOutcomeBroken, reason: OutcomeReasonResultError, class: "transient"},
		{name: "capacity deferred redelivers", got: capacityDeferredOutcome("discord:1", 0), kind: TurnOutcomeBroken, reason: OutcomeReasonCapacityDefer, class: "capacity", recovery: OutcomeRecoveryCapacityRedeliv},
		{name: "retry recovery", got: outcomeBroken(OutcomeReasonCapacityRetry).withRecovery(OutcomeRecoveryCapacityRetry), kind: TurnOutcomeBroken, reason: OutcomeReasonCapacityRetry, recovery: OutcomeRecoveryCapacityRetry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := tc.got
			if g.Kind != tc.kind || g.Reason != tc.reason {
				t.Fatalf("got %s/%s, want %s/%s", g.Kind, g.Reason, tc.kind, tc.reason)
			}
			if tc.class != "" && g.Class != tc.class {
				t.Errorf("class %q, want %q", g.Class, tc.class)
			}
			if !tc.retryAt.IsZero() && !g.RetryAt.Equal(tc.retryAt) {
				t.Errorf("retry_at %v, want %v", g.RetryAt, tc.retryAt)
			}
			if tc.hint != "" && g.RetryHint != tc.hint {
				t.Errorf("retry_hint %q, want %q", g.RetryHint, tc.hint)
			}
			if g.Recovery != tc.recovery {
				t.Errorf("recovery %q, want %q", g.Recovery, tc.recovery)
			}
		})
	}
}

func TestTurnOutcomeInitiatorInference(t *testing.T) {
	prev := &TurnInitiator{Kind: InitiatorHuman, ID: "u1", Name: "alice"}
	for _, tc := range []struct {
		name string
		in   initiatorInput
		want TurnInitiator
	}{
		{name: "person", in: initiatorInput{userID: "u1", userName: "alice", trigger: TurnTriggerUser}, want: TurnInitiator{Kind: InitiatorHuman, ID: "u1", Name: "alice"}},
		{name: "role mention", in: initiatorInput{userID: "b1", userName: "bot", fromBot: true, mentioned: true}, want: TurnInitiator{Kind: InitiatorRole, ID: "b1", Name: "bot", Via: "mention"}},
		{name: "role message", in: initiatorInput{userID: "b1", fromBot: true}, want: TurnInitiator{Kind: InitiatorRole, ID: "b1", Via: "message"}},
		{name: "workspace handoff", in: initiatorInput{userID: "handoff", trigger: TurnTriggerWorkspace}, want: TurnInitiator{Kind: InitiatorRole, Via: "handoff"}},
		{name: "wake", in: initiatorInput{userID: "u1", wakeID: "w9"}, want: TurnInitiator{Kind: InitiatorRole, ID: "w9", Via: "wake"}},
		{name: "cron", in: initiatorInput{userID: "cron", cronJobID: "c1", trigger: TurnTriggerCron}, want: TurnInitiator{Kind: InitiatorTimer, ID: "c1", Via: "cron"}},
		{name: "heartbeat", in: initiatorInput{userID: "heartbeat", trigger: TurnTriggerHeartbeat}, want: TurnInitiator{Kind: InitiatorTimer, Via: "heartbeat"}},
		{name: "timer", in: initiatorInput{userID: "timer", timerJobID: "t1", trigger: TurnTriggerTimer}, want: TurnInitiator{Kind: InitiatorTimer, ID: "t1", Via: TurnTriggerTimer}},
		{name: "resumed keeps origin", in: initiatorInput{userID: "system", resumedFrom: prev}, want: TurnInitiator{Kind: InitiatorHuman, ID: "u1", Name: "alice", Via: "resume"}},
		{name: "system", in: initiatorInput{userID: "system"}, want: TurnInitiator{Kind: InitiatorUnknown}},
		{name: "empty", in: initiatorInput{}, want: TurnInitiator{Kind: InitiatorUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := inferTurnInitiator(tc.in); got == nil || *got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestTurnOutcomeJournalEndLogsBroken(t *testing.T) {
	buf := captureOutcomeLog(t)
	e := newTestEngine()
	e.SetDataDir(t.TempDir())
	msg := &Message{SessionKey: "test:1", Platform: "test", Content: "hi", UserID: "u1", UserName: "alice", MessageID: "m1"}
	id := e.journalTurnBegin(msg, "test:1", "", nil)
	if id == "" {
		t.Fatal("no turn id")
	}
	o := brokenFromError(Event{Type: EventError, Error: errors.New("429 rate limit exceeded, retry after 30s")}, OutcomeReasonError, time.Now())
	e.journalTurnEnd(id, o)
	lines := buf.outcomeLines()
	if len(lines) != 1 {
		t.Fatalf("want one outcome line, got %v", lines)
	}
	l := lines[0]
	if l["turn"] != id || l["outcome"] != "broken" || l["reason"] != "error" || l["class"] != "rate_limit" || l["retry_at"] == nil ||
		l["initiator"] != InitiatorHuman || l["initiator_id"] != "u1" || l["session"] != "test:1" || l["message_id"] != "m1" {
		t.Fatalf("outcome line: %v", l)
	}
	// Behaviour is unchanged: the entry is gone (not kept as interrupted).
	if _, ok := e.turnJournalStore().Get(id); ok {
		t.Fatal("entry kept after a non-shutdown end")
	}
}

func TestTurnOutcomeShutdownLogsBroken(t *testing.T) {
	buf := captureOutcomeLog(t)
	e := newTestEngine()
	e.SetDataDir(t.TempDir())
	id := e.journalTurnBegin(&Message{SessionKey: "test:1", Platform: "test", Content: "hi", turnTrigger: TurnTriggerCron, UserID: "cron"}, "test:1", "", nil)
	e.platformLifecycleMu.Lock()
	e.stopping = true
	e.platformLifecycleMu.Unlock()
	e.journalTurnEnd(id, outcomeDone(OutcomeReasonResult))
	lines := buf.outcomeLines()
	if len(lines) != 1 || lines[0]["outcome"] != "broken" || lines[0]["reason"] != OutcomeReasonShutdown ||
		lines[0]["recovery"] != OutcomeRecoveryResumeOnStart || lines[0]["detail"] != "was done/result" || lines[0]["initiator"] != InitiatorTimer {
		t.Fatalf("shutdown outcome: %v", lines)
	}
	if en, ok := e.turnJournalStore().Get(id); !ok || !en.Interrupted {
		t.Fatal("shutdown must still mark the entry interrupted")
	}
}

// A real agent error on a live turn ends with a broken outcome line; the
// next good turn ends done.
func TestTurnOutcomeAgentErrorPathLogsBroken(t *testing.T) {
	buf := captureOutcomeLog(t)
	as := &inputTestSession{events: make(chan Event, 16), prompts: make(chan string, 16), id: "outcome-thread"}
	a := &controllableAgent{nextSession: as}
	p := &stubPlatformEngine{n: "discord"}
	e := NewEngine("outcome-test", a, []Platform{p}, "", LangChinese)
	e.SetDataDir(t.TempDir())
	s := e.sessions.GetOrCreateActive(inputTestKey)
	t.Cleanup(func() { e.cancel(); inputWait(t, func() bool { return !s.Busy() }); _ = e.Stop() })
	send := func(id string) {
		e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human-1", UserName: "alice", Content: id, Mentioned: true, ReplyCtx: "local"})
	}
	ta := &inputTestAgent{session: as}

	send("first")
	inputPrompt(t, ta)
	as.events <- Event{Type: EventError, Error: errors.New("tool failure diagnostic")}
	inputWait(t, func() bool { return !s.Busy() && len(buf.outcomeLines()) >= 1 })
	l := buf.outcomeLines()[0]
	if l["outcome"] != "broken" || l["reason"] != OutcomeReasonError || l["message_id"] != "first" || l["initiator"] != InitiatorHuman || l["initiator_id"] != "human-1" {
		t.Fatalf("error turn outcome: %v", l)
	}
	if d, _ := l["detail"].(string); !strings.Contains(d, "tool failure diagnostic") {
		t.Fatalf("detail: %v", l)
	}

	send("second")
	inputPrompt(t, ta)
	as.events <- Event{Type: EventResult, Content: "fine", SessionID: as.id, Done: true}
	inputWait(t, func() bool { return !s.Busy() && len(buf.outcomeLines()) >= 2 })
	l = buf.outcomeLines()[1]
	if l["outcome"] != "done" || l["reason"] != OutcomeReasonResult || l["message_id"] != "second" {
		t.Fatalf("good turn outcome: %v", l)
	}
}
