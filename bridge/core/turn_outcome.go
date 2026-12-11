package core

import (
	"log/slog"
	"time"
)

// TurnOutcomeKind is how a turn ended. Every journalTurnEnd call names one, so
// the "turn outcome" log line can tell a turn that finished from one that broke
// off and needs someone to pick it up.
type TurnOutcomeKind string

const (
	// TurnOutcomeDone: the turn produced its result (or reached a state the
	// bridge treats as finished, see the path table in the PR).
	TurnOutcomeDone TurnOutcomeKind = "done"
	// TurnOutcomeStopped: someone stopped it on purpose (/stop, a gate abort,
	// the spend cap, a withdrawn task, a revoked authorization ...).
	TurnOutcomeStopped TurnOutcomeKind = "stopped"
	// TurnOutcomeSuperseded: a newer run took its place (a fresh-session re-run).
	TurnOutcomeSuperseded TurnOutcomeKind = "superseded"
	// TurnOutcomeBroken: it broke off without a result (error, process exit,
	// idle timeout, turn time limit, delivery failure, bridge shutdown ...).
	TurnOutcomeBroken TurnOutcomeKind = "broken"
)

// Reasons. Free text is allowed, these are the ones the bridge sets itself.
const (
	OutcomeReasonResult          = "result"
	OutcomeReasonResultError     = "result_error"
	OutcomeReasonRefusal         = "refusal"
	OutcomeReasonCompacting      = "auto_compact"
	OutcomeReasonUnrecorded      = "unrecorded"
	OutcomeReasonShutdown        = "shutdown"
	OutcomeReasonError           = "error"
	OutcomeReasonProcessExit     = "process_exit"
	OutcomeReasonIdleTimeout     = "idle_timeout"
	OutcomeReasonMaxTurnTime     = "max_turn_time"
	OutcomeReasonScheduledLimit  = "scheduled_timeout"
	OutcomeReasonSendFailed      = "send_failed"
	OutcomeReasonDeliveryFailed  = "delivery_failed"
	OutcomeReasonCapacityRetry   = "capacity_retry"
	OutcomeReasonCapacityDefer   = "capacity_deferred"
	OutcomeReasonQuotaCooling    = "quota_cooling"
	OutcomeReasonQuotaExhausted  = "quota_exhausted"
	OutcomeReasonStartFailed     = "start_failed"
	OutcomeReasonPromptTooLong   = "prompt_too_long"
	OutcomeReasonResumeError     = "resume_error"
	OutcomeReasonSettleRetry     = "result_rerun"
	OutcomeReasonImageBloat      = "image_bloat"
	OutcomeReasonSessionClosed   = "session_closed"
	OutcomeReasonNoResult        = "ended_without_result"
	OutcomeReasonFreshRerun      = "fresh_session_rerun"
	OutcomeReasonChained         = "chained"
	OutcomeReasonUserStop        = "user_stop"
	OutcomeReasonPersonStop      = "person_stop"
	OutcomeReasonGateAbort       = "gate_abort"
	OutcomeReasonSpendCap        = "spend_cap"
	OutcomeReasonTaskWithdrawn   = "task_withdrawn"
	OutcomeReasonStopAll         = "stop_all"
	OutcomeReasonRecalled        = "message_recalled"
	OutcomeReasonLimit           = "limit"
	OutcomeReasonAuthRevoked     = "authorization_revoked"
	OutcomeReasonAdmission       = "admission_rejected"
	OutcomeReasonWorkspaceNoTask = "workspace_no_task"
	OutcomeReasonResumeRefused   = "resume_refused"
)

// Recovery names what the bridge itself does next about a broken turn ("" =
// nothing: someone has to notice it).
const (
	OutcomeRecoveryCapacityRetry   = "capacity_retry"
	OutcomeRecoveryCapacityRedeliv = "capacity_redeliver"
	OutcomeRecoveryFreshSession    = "fresh_session_retry"
	OutcomeRecoveryReassign        = "reassign_mention"
	OutcomeRecoveryLeadModel       = "lead_model_retry"
	OutcomeRecoveryResumeOnStart   = "resume_on_start"
)

// TurnOutcome is the ending of one turn.
type TurnOutcome struct {
	Kind TurnOutcomeKind
	// Reason: what ended it (OutcomeReason*).
	Reason string
	// Class: for a broken turn caused by an error, the error class
	// (errorClass.String, or "quota" for a spent quota).
	Class string
	// RetryAt / RetryHint: when the other side said it can be tried again
	// (RetryHint keeps the text when it is not a parseable time).
	RetryAt   time.Time
	RetryHint string
	// Detail: free text (the error message, trimmed).
	Detail string
	// Recovery: OutcomeRecovery* when the bridge retries by itself.
	Recovery string
}

func outcomeDone(reason string) TurnOutcome {
	return TurnOutcome{Kind: TurnOutcomeDone, Reason: reason}
}

func outcomeStopped(reason string) TurnOutcome {
	return TurnOutcome{Kind: TurnOutcomeStopped, Reason: reason}
}

func outcomeSuperseded(reason string) TurnOutcome {
	return TurnOutcome{Kind: TurnOutcomeSuperseded, Reason: reason}
}

func outcomeBroken(reason string) TurnOutcome {
	return TurnOutcome{Kind: TurnOutcomeBroken, Reason: reason}
}

func (o TurnOutcome) withRecovery(r string) TurnOutcome {
	o.Recovery = r
	return o
}

func (o TurnOutcome) withDetail(d string) TurnOutcome {
	o.Detail = truncateKeepEnds(d, 300)
	return o
}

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
	}
	return "other"
}

// brokenFromError is the outcome of a turn that ended on the error event ev:
// the error class and, when the error said so, when it can be tried again.
func brokenFromError(ev Event, reason string, now time.Time) TurnOutcome {
	o := outcomeBroken(reason)
	msg := ""
	if ev.Error != nil {
		msg = ev.Error.Error()
		o.Class = classifyEventError(ev).String()
	} else {
		// A failed result (is_error) carries its error as the answer text.
		msg = ev.Content
		o.Class = classifyError(ev.ErrorKind, ev.ErrorStatus, msg).String()
	}
	if reset, ok := QuotaExhaustedReset(ev); ok {
		o.Class = "quota"
		if t, err := time.Parse(time.RFC3339, reset); err == nil {
			o.RetryAt = t
		} else {
			o.RetryHint = reset
		}
	}
	if o.RetryAt.IsZero() {
		if d, ok := rateLimitRetryAfter(msg); ok {
			o.RetryAt = now.Add(d)
		} else if d, ok := QuotaCoolingDuration(msg); ok {
			o.RetryAt = now.Add(d)
			if o.Class == errClassOther.String() || o.Class == errClassPermanent.String() {
				o.Class = "quota"
			}
		}
	}
	return o.withDetail(msg)
}

// resultOutcome is the outcome of a turn that reached its final result
// event: done, unless the result itself reports a failure (an is_error
// result such as an API error the CLI printed as its answer, or a quota
// refusal), which the bridge still delivers but which did no work.
func resultOutcome(ev Event, now time.Time) TurnOutcome {
	if _, ok := QuotaExhaustedReset(ev); ok {
		return brokenFromError(ev, OutcomeReasonQuotaExhausted, now)
	}
	failed, _ := ev.Metadata[MetaResultIsError].(bool)
	if ev.Error != nil || failed {
		return brokenFromError(ev, OutcomeReasonResultError, now)
	}
	return outcomeDone(OutcomeReasonResult)
}

// resolveTurnOutcome is the outcome of a turn whose event loop returned:
// the one a path recorded, else one read from the state it left.
func resolveTurnOutcome(set *TurnOutcome, stopping bool, stopReason string, stopped bool) TurnOutcome {
	switch {
	case set != nil:
		return *set
	case stopping:
		return outcomeBroken(OutcomeReasonShutdown)
	case stopReason != "":
		return outcomeForStop(stopReason)
	case stopped:
		return outcomeBroken(OutcomeReasonSessionClosed)
	}
	return outcomeBroken(OutcomeReasonNoResult)
}

// Initiator kinds.
const (
	InitiatorHuman   = "human"
	InitiatorRole    = "role"
	InitiatorTimer   = "timer"
	InitiatorUnknown = "unknown"
)

// TurnInitiator is who started a turn: a person (ID/Name), a role (a bot's
// mention or message, a workspace handoff, a wake) or a timer/cron/heartbeat.
type TurnInitiator struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	// Via: mention / message / handoff / wake for a role; cron / timer /
	// heartbeat for a timer; resume when carried over from the turn it resumes.
	Via string `json:"via,omitempty"`
}

// initiatorInput is what inferTurnInitiator reads (from a Message or a queuedMessage).
type initiatorInput struct {
	userID, userName string
	trigger          string
	fromBot          bool
	mentioned        bool
	wakeID           string
	cronJobID        string
	timerJobID       string
	resumedFrom      *TurnInitiator // the initiator of the entry this turn resumes
}

func inferTurnInitiator(in initiatorInput) *TurnInitiator {
	if in.resumedFrom != nil && in.resumedFrom.Kind != "" {
		out := *in.resumedFrom
		if out.Via == "" {
			out.Via = "resume"
		}
		return &out
	}
	switch {
	case in.userID == "handoff" || in.trigger == TurnTriggerWorkspace:
		return &TurnInitiator{Kind: InitiatorRole, ID: in.timerJobID, Via: "handoff"}
	case in.wakeID != "":
		return &TurnInitiator{Kind: InitiatorRole, ID: in.wakeID, Via: "wake"}
	case in.userID == "cron" || in.cronJobID != "":
		return &TurnInitiator{Kind: InitiatorTimer, ID: in.cronJobID, Via: "cron"}
	case in.userID == "heartbeat" || in.trigger == TurnTriggerHeartbeat:
		return &TurnInitiator{Kind: InitiatorTimer, Via: "heartbeat"}
	case in.userID == "timer" || in.trigger == TurnTriggerTimer || in.trigger == TurnTriggerCron:
		return &TurnInitiator{Kind: InitiatorTimer, ID: in.timerJobID, Via: in.trigger}
	case in.fromBot:
		via := "message"
		if in.mentioned {
			via = "mention"
		}
		return &TurnInitiator{Kind: InitiatorRole, ID: in.userID, Name: in.userName, Via: via}
	case in.userID != "" && in.userID != "system":
		return &TurnInitiator{Kind: InitiatorHuman, ID: in.userID, Name: in.userName}
	}
	return &TurnInitiator{Kind: InitiatorUnknown}
}

func (j *TurnJournal) initiatorOf(turnID string) *TurnInitiator {
	if j == nil || turnID == "" {
		return nil
	}
	if en, ok := j.Get(turnID); ok {
		return en.Initiator
	}
	return nil
}

func messageInitiator(j *TurnJournal, msg *Message) *TurnInitiator {
	return inferTurnInitiator(initiatorInput{
		userID: msg.UserID, userName: msg.UserName, trigger: turnTriggerOf(msg),
		fromBot: msg.FromBot, mentioned: msg.Mentioned, wakeID: msg.wakeID,
		cronJobID: msg.cronJobID, timerJobID: msg.timerJobID,
		resumedFrom: j.initiatorOf(msg.resumedFrom),
	})
}

func queuedInitiator(j *TurnJournal, q *queuedMessage) *TurnInitiator {
	return inferTurnInitiator(initiatorInput{
		userID: q.userID, userName: q.userName, trigger: queuedTurnTrigger(q),
		fromBot: q.fromBot, mentioned: q.mentioned, wakeID: q.wakeID,
		cronJobID: q.cronJobID, timerJobID: q.timerJobID,
		resumedFrom: j.initiatorOf(q.resumedFrom),
	})
}

// NoteOutcome keeps (in memory only) the outcome of the turn now on entry
// turnID; journalTurnEnd of a caller that does not know the outcome reads it.
func (j *TurnJournal) NoteOutcome(turnID string, o TurnOutcome) {
	if j == nil || turnID == "" {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.entries[turnID]; !ok {
		return
	}
	if j.outcomes == nil {
		j.outcomes = map[string]TurnOutcome{}
	}
	j.outcomes[turnID] = o
}

// Outcome returns the outcome noted for turnID.
func (j *TurnJournal) Outcome(turnID string) (TurnOutcome, bool) {
	if j == nil {
		return TurnOutcome{}, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	o, ok := j.outcomes[turnID]
	return o, ok
}

// noteTurnOutcome notes o on the entry this process runs on interactiveKey.
func (e *Engine) noteTurnOutcome(interactiveKey string, o TurnOutcome) {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	j.NoteOutcome(j.Active(interactiveKey), o)
}

// turnOutcomeFor is the outcome noted for turnID, or done/unrecorded when no
// path noted one (the turn returned through a path that treats it as finished).
func (e *Engine) turnOutcomeFor(turnID string) TurnOutcome {
	if o, ok := e.turnJournalStore().Outcome(turnID); ok {
		return o
	}
	return outcomeDone(OutcomeReasonUnrecorded)
}

// logTurnOutcome writes the "turn outcome" line for entry en ending with o.
// A log reader pairs each broken line with the next turn begun on the same
// interactive_key (or session) to see whether anyone picked it up.
func logTurnOutcome(en TurnJournalEntry, o TurnOutcome, now time.Time) {
	attrs := []any{
		"turn", en.TurnID,
		"outcome", string(o.Kind),
		"reason", o.Reason,
		"project", en.Project,
		"session", en.SessionKey,
		"interactive_key", en.InteractiveKey,
		"platform", en.Platform,
		"trigger", en.Trigger,
		"used_tools", en.LastStep != "",
	}
	if o.Class != "" {
		attrs = append(attrs, "class", o.Class)
	}
	if !o.RetryAt.IsZero() {
		attrs = append(attrs, "retry_at", o.RetryAt.UTC().Format(time.RFC3339))
	}
	if o.RetryHint != "" {
		attrs = append(attrs, "retry_hint", o.RetryHint)
	}
	if o.Recovery != "" {
		attrs = append(attrs, "recovery", o.Recovery)
	}
	if o.Detail != "" {
		attrs = append(attrs, "detail", o.Detail)
	}
	if in := en.Initiator; in != nil {
		attrs = append(attrs, "initiator", in.Kind)
		if in.ID != "" {
			attrs = append(attrs, "initiator_id", in.ID)
		}
		if in.Name != "" {
			attrs = append(attrs, "initiator_name", in.Name)
		}
		if in.Via != "" {
			attrs = append(attrs, "initiator_via", in.Via)
		}
	} else {
		attrs = append(attrs, "initiator", InitiatorUnknown)
	}
	if !en.StartedAt.IsZero() {
		attrs = append(attrs, "started_at", en.StartedAt.UTC().Format(time.RFC3339), "duration_ms", now.Sub(en.StartedAt).Milliseconds())
	}
	if en.ResumedFrom != "" {
		attrs = append(attrs, "resumed_from", en.ResumedFrom)
	}
	if en.MessageID != "" {
		attrs = append(attrs, "message_id", en.MessageID)
	}
	slog.Info("turn outcome", attrs...)
}

// finalTurnOutcome is the outcome of the turn running in this loop when the
// loop returns.
func (e *Engine) finalTurnOutcome(turn *interactiveTurn) TurnOutcome {
	turn.state.mu.Lock()
	reason, stopped := turn.state.stopReason, turn.state.stopped
	turn.state.mu.Unlock()
	return resolveTurnOutcome(turn.outcome, e.isStoppingForJournal(), reason, stopped)
}

// noteStopReason says why the turn on interactiveKey is about to be stopped,
// before the stop; the turn's outcome reads it (stopped/<reason>).
func (e *Engine) noteStopReason(interactiveKey, reason string) {
	e.interactiveMu.Lock()
	state := e.interactiveStates[interactiveKey]
	e.interactiveMu.Unlock()
	state.noteStopReason(reason)
}

func (s *interactiveState) noteStopReason(reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopReason == "" { // the first reason given wins (a wrapper adds a generic one)
		s.stopReason = reason
	}
	s.mu.Unlock()
}

// outcomeForStop is the outcome of a turn stopped for reason: stopped, except
// for a time limit, which ends a turn the way max_turn_time does (broken).
func outcomeForStop(reason string) TurnOutcome {
	if reason == OutcomeReasonScheduledLimit {
		return outcomeBroken(reason)
	}
	return outcomeStopped(reason)
}

// capacityDeferredOutcome: the turn was held for a capacity cooldown; it is
// re-delivered when the cooldown ends, except in a cron/timer side session.
func capacityDeferredOutcome(interactiveKey string, wait time.Duration) TurnOutcome {
	o := outcomeBroken(OutcomeReasonCapacityDefer)
	o.Class, o.RetryAt = errClassCapacity.String(), time.Now().Add(wait)
	if !isScheduledSideKey(interactiveKey) {
		o.Recovery = OutcomeRecoveryCapacityRedeliv
	}
	return o
}
