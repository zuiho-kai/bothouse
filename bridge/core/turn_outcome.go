package core

import (
	"log/slog"
	"time"
)

// Turn outcome: every end of a journaled turn names how it ended (journalTurnEnd). A broken
// turn nobody else picks up keeps its journal entry and goes to the break supervisor
// (turn_supervise.go), which resumes it or hands it to whoever started it (#2885 step 2).

// turnOutcomeKind is how a turn ended.
type turnOutcomeKind string

const (
	// turnOutcomeDone: the agent finished the turn (a terminal result).
	turnOutcomeDone turnOutcomeKind = "done"
	// turnOutcomeStopped: someone stopped it on purpose (/stop, a stop word, the gate,
	// the spend cap, the task withdrawn or refused).
	turnOutcomeStopped turnOutcomeKind = "stopped"
	// turnOutcomeSuperseded: a newer message took its place (a stop-and-redirect).
	turnOutcomeSuperseded turnOutcomeKind = "superseded"
	// turnOutcomeBroken: it ended without finishing and nobody meant to stop it
	// (agent error, process exit, no events, time limit, bridge stopping).
	turnOutcomeBroken turnOutcomeKind = "broken"
)

// Reasons (turnOutcome.Reason). Fixed strings: the "turn outcome" log line is grepped by them.
const (
	// broken
	outcomeReasonBridgeStopping   = "bridge_stopping"
	outcomeReasonAgentError       = "agent_error"
	outcomeReasonProcessExit      = "process_exit"
	outcomeReasonIdleTimeout      = "idle_timeout"
	outcomeReasonMaxTurnTime      = "max_turn_time"
	outcomeReasonScheduledLimit   = "scheduled_time_limit"
	outcomeReasonSendFailed       = "send_failed"
	outcomeReasonStartFailed      = "start_failed"
	outcomeReasonCapacityRetry    = "capacity_retry"
	outcomeReasonCapacityDeferred = "capacity_deferred"
	outcomeReasonPromptTooLong    = "prompt_too_long"
	outcomeReasonResumeFailed     = "resume_failed"
	outcomeReasonRefused          = "refused"
	outcomeReasonCheapLaneFailed  = "cheap_lane_failed"
	outcomeReasonNoResult         = "ended_without_result"
	outcomeReasonQuotaExhausted   = "quota_exhausted" // the provider's quota is spent (an agent error)
	outcomeReasonQuotaCooling     = "quota_cooling"   // never sent: the role is cooling down; the caller was told
	// stopped
	outcomeReasonUserStop         = "user_stop"
	outcomeReasonStopWord         = "stop_word"
	outcomeReasonGateAbort        = "gate_abort"
	outcomeReasonSpendCap         = "spend_cap"
	outcomeReasonTaskWithdrawn    = "task_withdrawn"
	outcomeReasonStopAll          = "stop_all"
	outcomeReasonRecalled         = "message_recalled"
	outcomeReasonAuthorization    = "authorization_revoked"
	outcomeReasonWorkspaceRefused = "workspace_refused"
	outcomeReasonWorkspaceNoTask  = "workspace_no_task"
	outcomeReasonAdmission        = "admission_rejected"
	outcomeReasonStop             = "stop"
	outcomeReasonLimitStop        = "limit_stop"
	outcomeReasonSessionStopped   = "session_stopped"
	// superseded
	outcomeReasonRedirect   = "redirect"
	outcomeReasonNewMessage = "new_message"
)

// turnOutcome is how one turn ended. The zero value means "not known yet".
// A broken one is kept on its journal entry (TurnJournalEntry.Outcome), hence the tags.
type turnOutcome struct {
	Kind   turnOutcomeKind `json:"kind"`
	Reason string          `json:"reason,omitempty"`
	// ErrClass: the error class of a broken turn (capacity, rate_limit, …); "" if none.
	ErrClass string `json:"err_class,omitempty"`
	// RetryAt: when the other side said it can take the work again (quota reset, cooldown
	// end); zero when it said nothing. RetryHint keeps an unparsed reset text.
	RetryAt   time.Time `json:"retry_at,omitempty"`
	RetryHint string    `json:"retry_hint,omitempty"`
	// CallerTold: the error reply already mentioned the role that called this one, with
	// whom to give the work to instead (quotaDiedOnCall); the supervisor does not tell it again.
	CallerTold bool `json:"caller_told,omitempty"`
	// card: the turn's progress card it closed as failed (not stored; turn_break_cards.go).
	card *compactProgressWriter
	// A terminal error ends the turn but cannot clear a prior failed card.
	resultFailed bool
}

func outcomeDone() turnOutcome { return turnOutcome{Kind: turnOutcomeDone} }

func outcomeStopped(reason string) turnOutcome {
	return turnOutcome{Kind: turnOutcomeStopped, Reason: reason}
}

func outcomeSuperseded(reason string) turnOutcome {
	return turnOutcome{Kind: turnOutcomeSuperseded, Reason: reason}
}

func outcomeBroken(reason string) turnOutcome {
	return turnOutcome{Kind: turnOutcomeBroken, Reason: reason}
}

// outcomeBrokenBy is a broken outcome with the error class and the other side's recovery time.
func outcomeBrokenBy(reason string, class errorClass, retryAt time.Time, retryHint string) turnOutcome {
	return turnOutcome{Kind: turnOutcomeBroken, Reason: reason, ErrClass: class.String(), RetryAt: retryAt, RetryHint: retryHint}
}

func (o turnOutcome) known() bool { return o.Kind != "" }

// turnOutcomeKeepsEntry says whether the journal entry of a turn that ended with out stays on
// disk (marked interrupted) instead of being deleted: a bridge_stopping end (the next start
// resumes it) and every break the supervisor owns (turnOutcomeSupervised). Done, stopped and
// superseded delete it.
func turnOutcomeKeepsEntry(out turnOutcome) bool {
	return out.Kind == turnOutcomeBroken && out.Reason == outcomeReasonBridgeStopping || turnOutcomeSupervised(out)
}

// turnOutcomeSupervised: out is a break the supervisor (turn_supervise.go) owns: it broke off,
// nobody meant it to, and the bridge has no retry of its own under way for it.
func turnOutcomeSupervised(out turnOutcome) bool {
	if out.Kind != turnOutcomeBroken || out.ErrClass == errClassReplyFailure.String() {
		return false
	}
	switch out.Reason {
	case outcomeReasonBridgeStopping: // the restart path's (ResumeInterruptedTurns)
		return false
	case outcomeReasonCapacityRetry, outcomeReasonCapacityDeferred: // re-sent, or re-delivered after the cooldown
		return false
	case outcomeReasonPromptTooLong, outcomeReasonResumeFailed, outcomeReasonRefused, outcomeReasonCheapLaneFailed:
		return false // re-run by the caller (fresh session, lead model)
	case outcomeReasonQuotaCooling: // never sent; the caller was told
		return false
	}
	return true
}

// brokenHopeless: out is a break waiting does not cure: a missing key, a lost login, a plan
// (classed permanent). A spent quota is not: it comes back, and has its own rows.
func brokenHopeless(out turnOutcome) bool {
	return out.Kind == turnOutcomeBroken && out.ErrClass == errClassPermanent.String() && out.Reason != outcomeReasonQuotaExhausted
}

// processDiedWith: the turn's agent process is gone after an error of class, and the error
// is not one that names its own cause (login, quota or public answer failure).
func processDiedWith(as AgentSession, class errorClass) bool {
	return as != nil && !as.Alive() && class != errClassPermanent && class != errClassReplyFailure
}

// String names an error class for logs and outcomes.
func (c errorClass) String() string {
	switch c {
	case errClassCapacity:
		return "capacity"
	case errClassRateLimit:
		return "rate_limit"
	case errClassTransient:
		return "transient"
	case errClassRetryOnce:
		return "retry_once"
	case errClassPermanent:
		return "permanent"
	case errClassReplyFailure:
		return "reply_failed"
	default:
		return "other"
	}
}

// parseRetryHint reads a provider reset text as a time when it is one (RFC 3339).
func parseRetryHint(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ---- who started a turn ----

// Initiator kinds (TurnJournalEntry.InitiatorKind).
const (
	TurnInitiatorPerson = "person" // a human message
	TurnInitiatorRole   = "role"   // another bot (a teammate role)
	TurnInitiatorTimer  = "timer"  // a timer, cron job, heartbeat or workspace handoff wake
	TurnInitiatorBridge = "bridge" // the bridge itself (no sender)
)

// turnInitiator says who started a turn: kind and id (user id, the role's name, the timer job).
func turnInitiator(trigger, userID, userName string, fromBot bool, timerJobID, cronJobID string) (kind, id string) {
	switch trigger {
	case TurnTriggerTimer, TurnTriggerCron, TurnTriggerHeartbeat, TurnTriggerWorkspace:
		switch {
		case timerJobID != "":
			return TurnInitiatorTimer, timerJobID
		case cronJobID != "":
			return TurnInitiatorTimer, cronJobID
		}
		return TurnInitiatorTimer, trigger
	}
	if fromBot {
		if userName != "" {
			return TurnInitiatorRole, userName
		}
		return TurnInitiatorRole, userID
	}
	if userID == "" {
		return TurnInitiatorBridge, ""
	}
	return TurnInitiatorPerson, userID
}

func messageInitiator(msg *Message) (string, string) {
	return turnInitiator(turnTriggerOf(msg), msg.UserID, msg.UserName, msg.FromBot, msg.timerJobID, msg.cronJobID)
}

func queuedInitiator(q *queuedMessage) (string, string) {
	return turnInitiator(queuedTurnTrigger(q), q.userID, q.userName, q.fromBot, q.timerJobID, q.cronJobID)
}

// ---- the running turn's outcome on its interactive state ----

// noteOutcomeLocked records out as the running turn's outcome unless one is already known:
// the first cause wins (an idle timeout that then stops the session stays an idle timeout).
// Caller holds s.mu.
func (s *interactiveState) noteOutcomeLocked(out turnOutcome) {
	if !s.turnOutcome.known() {
		s.turnOutcome = out
	}
}

func (s *interactiveState) noteOutcome(out turnOutcome) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.noteOutcomeLocked(out)
	s.mu.Unlock()
}

// replaceOutcome overwrites the outcome when it currently has reason from (a capacity retry
// that later succeeds or is deferred).
func (s *interactiveState) replaceOutcome(from string, out turnOutcome) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.turnOutcome.Reason == from {
		s.turnOutcome = out
	}
	s.mu.Unlock()
}

// endedOutcome is the outcome of the turn that just ended on s. A turn that recorded none
// ended without a result: stopped when the session was stopped, otherwise broken.
func (s *interactiveState) endedOutcome() turnOutcome {
	if s == nil {
		return outcomeBroken(outcomeReasonNoResult)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := resolveOutcome(s.turnOutcome, s.stopped)
	out.card = s.failedCard
	return out
}

func resolveOutcome(recorded turnOutcome, stopped bool) turnOutcome {
	if recorded.known() {
		return recorded
	}
	if stopped {
		return outcomeStopped(outcomeReasonSessionStopped)
	}
	return outcomeBroken(outcomeReasonNoResult)
}

// noteTurnOutcome records out on the turn running under iKey (see noteOutcomeLocked).
// A package function, not an Engine method (engine_shape_test.go).
func noteTurnOutcome(e *Engine, iKey string, out turnOutcome) {
	e.interactiveMu.Lock()
	state := e.interactiveStates[iKey]
	e.interactiveMu.Unlock()
	state.noteOutcome(out)
}

// finalTurnOutcome is what journalTurnEnd records: while the bridge stops, every end is
// "broken: bridge_stopping" (the shutdown ended it — the old rule), keeping what the turn
// itself reported as prior.
func finalTurnOutcome(out turnOutcome, stopping bool) (final, prior turnOutcome) {
	if stopping && !(out.Kind == turnOutcomeBroken && out.Reason == outcomeReasonBridgeStopping) {
		return outcomeBroken(outcomeReasonBridgeStopping), out
	}
	return out, turnOutcome{}
}

// logTurnOutcome writes the one "turn outcome" line per journaled turn end (the baseline of
// whether every broken turn gets picked up again).
func logTurnOutcome(project, turnID string, en TurnJournalEntry, hadEntry bool, out, prior turnOutcome, kept bool) {
	attrs := []any{
		"project", project,
		"turn", turnID,
		"session_key", en.SessionKey,
		"interactive_key", en.InteractiveKey,
		"outcome", string(out.Kind),
		"reason", out.Reason,
		"err_class", out.ErrClass,
		"retry_at", formatOutcomeTime(out.RetryAt),
		"retry_hint", out.RetryHint,
		"initiator_kind", en.InitiatorKind,
		"initiator", en.InitiatorID,
		"trigger", en.Trigger,
		"platform", en.Platform,
		"had_entry", hadEntry,
		"kept", kept,
	}
	if prior.known() {
		attrs = append(attrs, "prior_outcome", string(prior.Kind), "prior_reason", prior.Reason)
	}
	if !en.StartedAt.IsZero() {
		attrs = append(attrs, "elapsed", time.Since(en.StartedAt).Round(time.Second).String())
	}
	slog.Info("turn outcome", attrs...)
}

func formatOutcomeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
