package core

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

var errScheduledCompleted = errors.New("scheduled task already completed")

func (j *TimerJob) occurrenceKey() string {
	if j.resume != nil && j.resume.resumedFrom != "" {
		return "resume:" + j.resume.resumedFrom
	}
	if j.ID == "" {
		return ""
	}
	// Rescheduling a one-shot timer changes its deadline, not its identity.
	return fmt.Sprintf("timer:%s:%d", j.ID, j.CreatedAt.UnixNano())
}

// Keep the origin private. A replay has the same source ID even when its
// prompt changes. Manual invocations and synthetic messages have no such ID.
func nativeEvent(kind, origin string) string {
	if origin == "" {
		origin = rand.Text()
	}
	return fmt.Sprintf("%s:%x", kind, sha256.Sum256([]byte(origin)))
}

func nextTurnRequest(e *Engine, msg *Message, p Platform, agent Agent) NextRequest {
	kind := "chat"
	if backgroundTurnTrigger(turnTriggerOf(msg)) {
		kind = "cron"
	}
	if agent == nil {
		agent = e.agent
	}
	origin := msg.nextEvent
	if origin == "" {
		switch {
		case msg.resumedFrom != "":
			origin = "resume:" + msg.resumedFrom
		case msg.MessageID != "":
			origin = fmt.Sprintf("message:%d:%s:%s", len(msg.SessionKey), msg.SessionKey, msg.MessageID)
		}
	}
	if msg.freshRetried && origin != "" {
		origin = "fresh:" + origin
	}
	req := NextRequest{Op: "open", Project: e.name, Event: nativeEvent(kind, origin), Kind: kind, Platform: p.Name(), Agent: agent.Name()}
	if kind == "cron" && strings.HasPrefix(origin, "timer:") {
		req.Reason = "persistent_timer"
	}
	return req
}

// Only an affirmative receipt permits execution. A lost response could belong
// to a replay of a still-running event, so never complete an unconfirmed open.
func openNativeRun(e *Engine, req NextRequest) (*NextRequest, error) {
	r, err := e.next.Call(req)
	if err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, errNextUnavailable
	}
	if !r.Run {
		if r.Completed {
			return nil, errScheduledCompleted
		}
		return nil, errScheduledDuplicate
	}
	if r.ID == "" || r.Revision < 1 || (req.Op == "start" && (r.ID != req.ID || r.Revision != req.Revision)) {
		return nil, errNextUnavailable
	}
	return &NextRequest{Op: "finish", Project: e.name, ID: r.ID, Revision: r.Revision}, nil
}

func reserveNextTurn(e *Engine, msg *Message, p Platform, agent Agent) (bool, error) {
	req := nextTurnRequest(e, msg, p, agent)
	req.Op = "enqueue"
	run, err := openNativeRun(e, req)
	if errors.Is(err, errScheduledDuplicate) {
		return false, nil
	}
	msg.nextTicket = run
	return run != nil, err
}

func cancelNextReservation(e *Engine, run *NextRequest) {
	if run != nil {
		cancelled := *run
		cancelled.Status = "cancelled"
		finishNativeRun(e, &cancelled)
	}
}

// Retiring a scheduler hands a waiting timer to its successor. This is
// distinct from the user cancelling the timer permanently.
func releaseNextReservation(e *Engine, run *NextRequest) {
	if run != nil {
		release := *run
		release.Op, release.Reason = "release", "persistent_timer"
		if _, err := e.next.Call(release); err != nil {
			slog.Warn("next: timer reservation not released")
		}
	}
}

// A run that exhausted its short retries will be closed as interrupted.
// Its deferred successor must ask for its own receipt exactly once.
func nextRetryMessage(msg Message, run *NextRequest) Message {
	if run != nil {
		msg.nextTicket = nil
		msg.nextStarted = nil
		msg.nextRunning = nil
		msg.nextEvent = "retry:" + run.ID
	}
	return msg
}

func finishNativeRun(e *Engine, run *NextRequest) error {
	reply, err := e.next.Call(*run)
	if err == nil && !reply.OK {
		err = errNextUnavailable
	}
	if err != nil {
		slog.Warn("next: native completion unconfirmed")
		return fmt.Errorf("Next completion unconfirmed, do not repeat this run: %w", err)
	}
	return nil
}

func startNextTurn(e *Engine, state *interactiveState, msg *Message) bool {
	if msg == nil {
		msg = &Message{}
	}
	// A timer that failed to inject into a live turn keeps its original
	// approval while it waits for the session. A fresh retry needs its own.
	run := msg.nextRunning
	msg.nextRunning = nil
	var req NextRequest
	var err error
	if run == nil || msg.freshRetried {
		if ticket := msg.nextTicket; ticket != nil && !msg.freshRetried {
			req = *ticket
			req.Op = "start"
		} else {
			state.mu.Lock()
			agent, platform := state.agent, state.platform
			state.mu.Unlock()
			req = nextTurnRequest(e, msg, platform, agent)
		}
		run, err = openNativeRun(e, req)
	}
	msg.nextTicket = nil
	msg.nextErr = err
	if err != nil {
		if errors.Is(err, errScheduledDuplicate) || errors.Is(err, errScheduledCompleted) {
			state.noteOutcome(outcomeSuperseded("next_duplicate"))
		} else {
			slog.Warn("next: execution not approved", "operation", req.Op)
			state.noteOutcome(outcomeStopped("next_unavailable"))
		}
		return false
	}
	state.nextRun, state.nextCaller = run, msg
	// /stop can arrive while Next commits the claim. A graceful CancelTurn
	// leaves the agent process alive, so checking the process alone misses it.
	state.mu.Lock()
	cancelled := state.stopped || state.turnCancelled
	state.mu.Unlock()
	if cancelled || e.ctx.Err() != nil {
		if !cancelled {
			state.noteOutcome(outcomeBroken(outcomeReasonBridgeStopping))
		}
		finishNextTurn(e, state, nil)
		return false
	}
	if notify := msg.nextStarted; notify != nil && !msg.freshRetried {
		msg.nextStarted = nil
		notify()
	}
	return true
}

// A successful result closes its own receipt before chainQueuedTurn changes
// the owner. The outer defer handles early exits after the last retry.
func finishNextTurn(e *Engine, state *interactiveState, event *Event) {
	run := state.nextRun
	if run == nil {
		return
	}
	caller := state.nextCaller
	state.nextRun, state.nextCaller = nil, nil
	out := state.endedOutcome()
	run.Reason = out.Reason
	run.Status = "failed"
	switch out.Kind {
	case turnOutcomeStopped, turnOutcomeSuperseded:
		run.Status = "cancelled"
	case turnOutcomeBroken:
		switch out.Reason {
		case outcomeReasonBridgeStopping, outcomeReasonCapacityRetry, outcomeReasonCapacityDeferred:
			run.Status = "interrupted"
		}
	case turnOutcomeDone:
		if event == nil {
			run.Reason = "delivery_failed"
			break
		}
		isError, _ := event.Metadata[MetaResultIsError].(bool)
		if _, exhausted := QuotaExhaustedReset(*event); exhausted {
			run.Reason = outcomeReasonQuotaExhausted
		} else if event.Error != nil || isError {
			run.Reason = outcomeReasonAgentError
		} else {
			run.Status = "done"
		}
	}
	run.Usage = nextUsage(event)
	if err := finishNativeRun(e, run); err != nil && caller != nil {
		caller.nextErr = err
	} else if caller != nil && caller.cronJobID != "" && caller.nextErr == nil && run.Reason == outcomeReasonAgentError {
		// Do not let the history-length fallback label a failed model call
		// as a successful call with empty output. Keep provider payloads private.
		caller.nextErr = fmt.Errorf("cron job %q: agent execution failed (agent_error)", caller.cronJobID)
	}
}

func nextUsage(event *Event) map[string]int {
	if event != nil && event.UsageKnown {
		usage := map[string]int{
			"input":  event.InputTokens + event.CacheReadInputTokens + event.CacheCreationInputTokens,
			"output": event.OutputTokens, "cached": event.CacheReadInputTokens, "written": event.CacheCreationInputTokens,
		}
		if event.ReasoningOutputTokens > 0 {
			usage["reasoning"] = event.ReasoningOutputTokens
		}
		return usage
	}
	return nil
}

func nextShell(e *Engine, platform, event string, execute func() error) error {
	if e.next == nil {
		return execute()
	}
	// Count before open: Next can close between granting the receipt and
	// starting the command. Only Next deduplicates a timer across workers.
	e.nextShells.Add(1)
	defer e.nextShells.Add(-1)
	run, err := openNativeRun(e, NextRequest{
		Op: "open", Project: e.name, Event: nativeEvent("shell", event), Kind: "shell", Platform: platform, Agent: "shell",
	})
	if err != nil {
		return err
	}
	err = execute()
	run.Status = "done"
	if err != nil {
		run.Status = "failed"
		run.Reason = "shell_failed"
	}
	if finishErr := finishNativeRun(e, run); finishErr != nil {
		return errors.Join(err, finishErr)
	}
	return err
}
