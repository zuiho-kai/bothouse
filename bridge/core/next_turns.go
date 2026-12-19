package core

import (
	"crypto/rand"
	"errors"
	"log/slog"
)

// Only execution metadata crosses this boundary. Platform delivery, retry and
// cancellation stay with the native session. IPC failure must not stop a user's
// chat or a scheduled command. An explicit duplicate decision must stop it.
func openNativeRun(e *Engine, kind, platform, agent string) (*NextRequest, bool) {
	if e.next == nil {
		return nil, true
	}
	req := NextRequest{
		Op: "open", Project: e.name, Event: rand.Text(), Kind: kind, Platform: platform, Agent: agent,
	}
	r, err := e.next.Call(req)
	if errors.Is(err, errNextUnavailable) {
		// The child may have committed this fresh event before losing the
		// acknowledgement. Never replay open. Finish only its existing row.
		slog.Warn("next: open unconfirmed, matching completion by event", "kind", kind)
		req.Op, req.Revision = "finish", 1
		return &req, true
	}
	if err != nil {
		slog.Warn("next: degraded, running without a receipt", "kind", kind)
		return nil, true
	}
	if !r.Run {
		return nil, false
	}
	return &NextRequest{Op: "finish", Project: e.name, ID: r.ID, Revision: r.Revision}, true
}

func finishNativeRun(e *Engine, run *NextRequest) {
	if _, err := e.next.Call(*run); err != nil {
		slog.Warn("next: degraded, native completion not recorded")
	}
}

func startNextTurn(e *Engine, state *interactiveState, trigger string) bool {
	kind := "chat"
	if backgroundTurnTrigger(trigger) {
		kind = "cron"
	}
	state.mu.Lock()
	agent, platform := state.agent, state.platform
	state.mu.Unlock()
	if agent == nil {
		agent = e.agent
	}
	run, ok := openNativeRun(e, kind, platform.Name(), agent.Name())
	if !ok {
		state.noteOutcome(outcomeSuperseded("next_duplicate"))
		return false
	}
	state.nextRun = run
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
	return true
}

// A successful result closes its own receipt before chainQueuedTurn changes
// the owner. The outer defer handles early exits after the last retry.
func finishNextTurn(e *Engine, state *interactiveState, event *Event) {
	run := state.nextRun
	if run == nil {
		return
	}
	state.nextRun = nil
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
	finishNativeRun(e, run)
}

func nextUsage(event *Event) map[string]int {
	if event != nil && event.UsageKnown {
		return map[string]int{
			"input":  event.InputTokens + event.CacheReadInputTokens + event.CacheCreationInputTokens,
			"output": event.OutputTokens, "cached": event.CacheReadInputTokens, "written": event.CacheCreationInputTokens,
		}
	}
	return nil
}

func nextShell(e *Engine, platform string, execute func() error) error {
	run, ok := openNativeRun(e, "shell", platform, "shell")
	if !ok {
		return nil
	}
	err := execute()
	if run != nil {
		run.Status = "done"
		if err != nil {
			run.Status = "failed"
			run.Reason = "shell_failed"
		}
		finishNativeRun(e, run)
	}
	return err
}
