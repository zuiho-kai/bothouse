package core

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every outcome kind and reason: bridge_stopping and the breaks the supervisor owns keep the
// journal entry; done, stopped, superseded and the bridge's own retries delete it.
func TestTurnOutcomeKeepsEntryForBreaks(t *testing.T) {
	cases := []struct {
		name string
		out  turnOutcome
		keep bool
	}{
		{"done", outcomeDone(), false},
		{"stopped user", outcomeStopped(outcomeReasonUserStop), false},
		{"stopped stop word", outcomeStopped(outcomeReasonStopWord), false},
		{"stopped gate abort", outcomeStopped(outcomeReasonGateAbort), false},
		{"stopped spend cap", outcomeStopped(outcomeReasonSpendCap), false},
		{"stopped task withdrawn", outcomeStopped(outcomeReasonTaskWithdrawn), false},
		{"stopped session", outcomeStopped(outcomeReasonSessionStopped), false},
		{"superseded redirect", outcomeSuperseded(outcomeReasonRedirect), false},
		{"superseded new message", outcomeSuperseded(outcomeReasonNewMessage), false},
		{"broken bridge stopping", outcomeBroken(outcomeReasonBridgeStopping), true},
		{"broken bridge stopping with class", outcomeBrokenBy(outcomeReasonBridgeStopping, errClassTransient, time.Time{}, ""), true},
		{"broken agent error", outcomeBrokenBy(outcomeReasonAgentError, errClassRateLimit, time.Now().Add(time.Hour), ""), true},
		{"broken process exit", outcomeBroken(outcomeReasonProcessExit), true},
		{"broken idle timeout", outcomeBroken(outcomeReasonIdleTimeout), true},
		{"broken max turn time", outcomeBroken(outcomeReasonMaxTurnTime), true},
		{"broken scheduled limit", outcomeBroken(outcomeReasonScheduledLimit), true},
		{"broken send failed", outcomeBroken(outcomeReasonSendFailed), true},
		{"broken capacity deferred", outcomeBrokenBy(outcomeReasonCapacityDeferred, errClassCapacity, time.Now(), ""), false},
		{"broken no result", outcomeBroken(outcomeReasonNoResult), true},
		{"broken quota exhausted", outcomeBrokenBy(outcomeReasonQuotaExhausted, errClassPermanent, time.Time{}, ""), true},
		{"broken quota cooling (never sent)", outcomeBroken(outcomeReasonQuotaCooling), false},
		{"broken capacity retry", outcomeBrokenBy(outcomeReasonCapacityRetry, errClassCapacity, time.Time{}, ""), false},
		{"broken prompt too long", outcomeBroken(outcomeReasonPromptTooLong), false},
		{"broken resume failed", outcomeBroken(outcomeReasonResumeFailed), false},
		{"broken refused", outcomeBroken(outcomeReasonRefused), false},
		{"broken cheap lane failed", outcomeBroken(outcomeReasonCheapLaneFailed), false},
		{"unknown", turnOutcome{}, false},
		// bridge_stopping is a broken reason; under another kind it keeps nothing.
		{"stopped bridge stopping", outcomeStopped(outcomeReasonBridgeStopping), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := turnOutcomeKeepsEntry(c.out); got != c.keep {
				t.Fatalf("keep(%+v) = %v, want %v", c.out, got, c.keep)
			}
		})
	}
}

func TestTurnOutcomeClassification(t *testing.T) {
	reset := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	cases := []struct {
		name          string
		out           turnOutcome
		kind          turnOutcomeKind
		reason, class string
		retryAt       time.Time
	}{
		{"done", outcomeDone(), turnOutcomeDone, "", "", time.Time{}},
		{"stopped", outcomeStopped(outcomeReasonUserStop), turnOutcomeStopped, "user_stop", "", time.Time{}},
		{"superseded", outcomeSuperseded(outcomeReasonRedirect), turnOutcomeSuperseded, "redirect", "", time.Time{}},
		{"broken plain", outcomeBroken(outcomeReasonIdleTimeout), turnOutcomeBroken, "idle_timeout", "", time.Time{}},
		{"broken rate limit", outcomeBrokenBy(outcomeReasonAgentError, errClassRateLimit, reset, ""), turnOutcomeBroken, "agent_error", "rate_limit", reset},
		{"broken capacity", outcomeBrokenBy(outcomeReasonCapacityRetry, errClassCapacity, time.Time{}, ""), turnOutcomeBroken, "capacity_retry", "capacity", time.Time{}},
		{"broken other", outcomeBrokenBy(outcomeReasonAgentError, errClassOther, time.Time{}, ""), turnOutcomeBroken, "agent_error", "other", time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.out.Kind != c.kind || c.out.Reason != c.reason || c.out.ErrClass != c.class || !c.out.RetryAt.Equal(c.retryAt) {
				t.Fatalf("got %+v", c.out)
			}
		})
	}

	classes := map[errorClass]string{errClassOther: "other", errClassCapacity: "capacity", errClassRateLimit: "rate_limit",
		errClassTransient: "transient", errClassRetryOnce: "retry_once", errClassPermanent: "permanent"}
	for c, want := range classes {
		if got := c.String(); got != want {
			t.Errorf("errorClass(%d).String() = %q, want %q", c, got, want)
		}
	}

	if got := parseRetryHint("2026-12-11T15:00:00Z"); !got.Equal(reset) {
		t.Errorf("parseRetryHint RFC3339 = %v", got)
	}
	if got := parseRetryHint("in 3 hours"); !got.IsZero() {
		t.Errorf("parseRetryHint free text = %v, want zero", got)
	}
}

func TestTurnOutcomeResolveAndFinal(t *testing.T) {
	cases := []struct {
		name     string
		recorded turnOutcome
		stopped  bool
		stopping bool
		final    turnOutcome
		prior    turnOutcome
	}{
		{"recorded wins", outcomeDone(), true, false, outcomeDone(), turnOutcome{}},
		{"none, session stopped", turnOutcome{}, true, false, outcomeStopped(outcomeReasonSessionStopped), turnOutcome{}},
		{"none, not stopped", turnOutcome{}, false, false, outcomeBroken(outcomeReasonNoResult), turnOutcome{}},
		{"bridge stopping overrides done", outcomeDone(), false, true, outcomeBroken(outcomeReasonBridgeStopping), outcomeDone()},
		{"bridge stopping overrides user stop", outcomeStopped(outcomeReasonUserStop), true, true, outcomeBroken(outcomeReasonBridgeStopping), outcomeStopped(outcomeReasonUserStop)},
		{"bridge stopping already", outcomeBroken(outcomeReasonBridgeStopping), false, true, outcomeBroken(outcomeReasonBridgeStopping), turnOutcome{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			final, prior := finalTurnOutcome(resolveOutcome(c.recorded, c.stopped), c.stopping)
			if final != c.final || prior != c.prior {
				t.Fatalf("final %+v prior %+v, want %+v %+v", final, prior, c.final, c.prior)
			}
		})
	}
}

func TestTurnOutcomeFirstCauseWinsAndResetsPerTurn(t *testing.T) {
	var nilState *interactiveState
	nilState.noteOutcome(outcomeDone()) // nil-safe
	if got := nilState.endedOutcome(); got != outcomeBroken(outcomeReasonNoResult) {
		t.Fatalf("nil state: %+v", got)
	}

	s := &interactiveState{}
	s.noteOutcome(outcomeBroken(outcomeReasonIdleTimeout))
	s.noteOutcome(outcomeStopped(outcomeReasonStop)) // the stop that follows the timeout
	if got := s.endedOutcome(); got != outcomeBroken(outcomeReasonIdleTimeout) {
		t.Fatalf("first cause: %+v", got)
	}

	// A capacity retry is replaced by the next attempt's own end.
	s.mu.Lock()
	s.markTurnStartLocked()
	s.mu.Unlock()
	if got := s.endedOutcome(); got != outcomeBroken(outcomeReasonNoResult) {
		t.Fatalf("not reset at turn start: %+v", got)
	}
	s.noteOutcome(outcomeBrokenBy(outcomeReasonCapacityRetry, errClassCapacity, time.Time{}, ""))
	s.replaceOutcome(outcomeReasonAgentError, outcomeDone()) // other reason: untouched
	if got := s.endedOutcome(); got.Reason != outcomeReasonCapacityRetry {
		t.Fatalf("replace with other reason changed it: %+v", got)
	}
	s.replaceOutcome(outcomeReasonCapacityRetry, turnOutcome{})
	s.noteOutcome(outcomeDone())
	if got := s.endedOutcome(); got != outcomeDone() {
		t.Fatalf("retry then success: %+v", got)
	}
}

func TestTurnInitiator(t *testing.T) {
	cases := []struct {
		name                      string
		trigger, userID, userName string
		fromBot                   bool
		timerJob, cronJob         string
		kind, id                  string
	}{
		{"person", TurnTriggerUser, "u1", "Alice", false, "", "", TurnInitiatorPerson, "u1"},
		{"role", TurnTriggerUser, "b1", "teammate", true, "", "", TurnInitiatorRole, "teammate"},
		{"role without name", TurnTriggerUser, "b1", "", true, "", "", TurnInitiatorRole, "b1"},
		{"timer job", TurnTriggerTimer, "u1", "", false, "job-7", "", TurnInitiatorTimer, "job-7"},
		{"cron job", TurnTriggerCron, "", "", false, "", "cron-3", TurnInitiatorTimer, "cron-3"},
		{"heartbeat", TurnTriggerHeartbeat, "", "", false, "", "", TurnInitiatorTimer, TurnTriggerHeartbeat},
		{"workspace wake", TurnTriggerWorkspace, "", "", false, "", "", TurnInitiatorTimer, TurnTriggerWorkspace},
		{"bridge", TurnTriggerUser, "", "", false, "", "", TurnInitiatorBridge, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			kind, id := turnInitiator(c.trigger, c.userID, c.userName, c.fromBot, c.timerJob, c.cronJob)
			if kind != c.kind || id != c.id {
				t.Fatalf("got %q %q, want %q %q", kind, id, c.kind, c.id)
			}
		})
	}
	msg := &Message{SessionKey: "test:1", UserID: "u9", UserName: "Bob"}
	if k, id := messageInitiator(msg); k != TurnInitiatorPerson || id != "u9" {
		t.Fatalf("messageInitiator: %q %q", k, id)
	}
}

// An entry written before the initiator fields existed loads unchanged; the new fields
// round-trip and are left out of the JSON when empty.
func TestTurnJournalInitiatorFieldsCompat(t *testing.T) {
	path := TurnJournalPath(t.TempDir(), "p")
	old := `[{"turn_id":"t-old","kind":"turn","project":"p","session_key":"k","interactive_key":"k","trigger":"cron","started_at":"2026-12-01T10:00:00Z","last_user_message":"run it"}]`
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := OpenTurnJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := j.Get("t-old")
	if !ok || got.Trigger != TurnTriggerCron || got.LastUserMessage != "run it" || got.InitiatorKind != "" || got.InitiatorID != "" {
		t.Fatalf("old entry: %+v %v", got, ok)
	}

	en, err := j.Begin(TurnJournalEntry{SessionKey: "k2", InteractiveKey: "k2", Trigger: TurnTriggerUser,
		InitiatorKind: TurnInitiatorRole, InitiatorID: "teammate"})
	if err != nil {
		t.Fatal(err)
	}
	re, _ := OpenTurnJournal(path)
	back, ok := re.Get(en.TurnID)
	if !ok || back.InitiatorKind != TurnInitiatorRole || back.InitiatorID != "teammate" {
		t.Fatalf("round trip: %+v %v", back, ok)
	}

	data, _ := os.ReadFile(path)
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, m := range raw {
		_, hasKind := m["initiator_kind"]
		if m["turn_id"] == "t-old" && hasKind {
			t.Fatalf("empty initiator written for the old entry: %v", m)
		}
		if m["turn_id"] == en.TurnID && (m["initiator_kind"] != "role" || m["initiator_id"] != "teammate") {
			t.Fatalf("new fields on disk: %v", m)
		}
	}
}

// journalTurnBegin records who started the turn; a resumed turn keeps its first initiator.
func TestTurnJournalBeginRecordsInitiator(t *testing.T) {
	e := newTestEngine()
	e.SetDataDir(t.TempDir())
	id := e.journalTurnBegin(&Message{SessionKey: "test:1", Platform: "test", UserID: "u1", Content: "hi"}, "test:1", "", nil)
	en, ok := e.turnJournalStore().Get(id)
	if !ok || en.InitiatorKind != TurnInitiatorPerson || en.InitiatorID != "u1" {
		t.Fatalf("begin: %+v %v", en, ok)
	}
	resumed := e.journalTurnBegin(&Message{SessionKey: "test:1", Platform: "test", Content: "resume", resumedFrom: id}, "test:1", "", nil)
	en, ok = e.turnJournalStore().Get(resumed)
	if !ok || en.InitiatorKind != TurnInitiatorPerson || en.InitiatorID != "u1" {
		t.Fatalf("resumed: %+v %v", en, ok)
	}
}

// journalTurnEnd: every outcome deletes the entry except while the bridge stops (broken:
// bridge_stopping keeps and marks it), and each end writes one "turn outcome" line.
func TestTurnOutcomeJournalEndDeleteOrMark(t *testing.T) {
	buf := &syncLogBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(prev)

	ends := []turnOutcome{
		outcomeDone(),
		outcomeStopped(outcomeReasonUserStop),
		outcomeSuperseded(outcomeReasonRedirect),
		outcomeBrokenBy(outcomeReasonAgentError, errClassRateLimit, time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC), ""),
		outcomeBroken(outcomeReasonProcessExit),
		outcomeBroken(outcomeReasonIdleTimeout),
		outcomeBroken(outcomeReasonMaxTurnTime),
	}
	for _, stopping := range []bool{false, true} {
		for _, out := range ends {
			e := newTestEngine()
			e.SetDataDir(t.TempDir())
			msg := &Message{SessionKey: "test:1", Platform: "test", UserID: "u1", Content: "hi", turnTrigger: TurnTriggerUser}
			id := e.journalTurnBegin(msg, "test:1", "", nil)
			if id == "" {
				t.Fatal("no turn id")
			}
			if stopping {
				e.platformLifecycleMu.Lock()
				e.stopping = true
				e.platformLifecycleMu.Unlock()
			}
			buf.Reset()
			e.journalTurnEnd(id, out)
			re, _ := OpenTurnJournal(TurnJournalPath(e.dataDir, e.name))
			list := re.List()
			if stopping {
				if len(list) != 1 || !list[0].Interrupted {
					t.Fatalf("stopping %s/%s: want kept+marked, got %+v", out.Kind, out.Reason, list)
				}
			} else if out.Kind == turnOutcomeBroken {
				// #2885 step 2: a break is kept, with how it ended, for the supervisor.
				if len(list) != 1 || !list[0].Interrupted || list[0].Outcome == nil || list[0].Outcome.Reason != out.Reason || list[0].BreakCount != 1 {
					t.Fatalf("%s/%s: want kept for the supervisor, got %+v", out.Kind, out.Reason, list)
				}
			} else if len(list) != 0 {
				t.Fatalf("%s/%s: want deleted, got %+v", out.Kind, out.Reason, list)
			}
			line := buf.String()
			if strings.Count(line, `msg="turn outcome"`) != 1 {
				t.Fatalf("want one turn outcome line, got %q", line)
			}
			wantKind, wantReason := string(out.Kind), out.Reason
			if stopping {
				wantKind, wantReason = "broken", outcomeReasonBridgeStopping
			}
			for _, part := range []string{"turn=" + id, "session_key=test:1", "outcome=" + wantKind, "initiator_kind=person", "initiator=u1"} {
				if !strings.Contains(line, part) {
					t.Fatalf("log line misses %q: %s", part, line)
				}
			}
			if wantReason != "" && !strings.Contains(line, "reason="+wantReason) {
				t.Fatalf("log line misses reason %q: %s", wantReason, line)
			}
			if out.ErrClass != "" && !stopping && !strings.Contains(line, "err_class="+out.ErrClass) {
				t.Fatalf("log line misses err_class: %s", line)
			}
			if !out.RetryAt.IsZero() && !stopping && !strings.Contains(line, "retry_at=2026-12-11T15:00:00Z") {
				t.Fatalf("log line misses retry_at: %s", line)
			}
			if stopping && out.Reason != outcomeReasonBridgeStopping && !strings.Contains(line, "prior_outcome="+string(out.Kind)) {
				t.Fatalf("log line misses prior outcome: %s", line)
			}
			e.cancel()
			stopTurnSupervisor(e)
		}
	}
}
