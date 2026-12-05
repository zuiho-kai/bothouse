package core

import (
	"errors"
	"log/slog"
	"sync"
	"time"
)

// #2399: an acceptance wake first runs on the accept order's model (user 12-05「现在验收优先改成
// claude-mythos-5-2-，没有才fable」). "Unavailable" is not only "the backend does not list it":
// a quota that is used up or a call that fails must also move the acceptance to the next model in
// the order, instead of leaving the report to time out and post unchecked. The failed turn is not
// re-delivered on the same model: a fresh wake is queued for the next model, with the models this
// wake already tried carried on the job so it never goes back to one.

const acceptCallDownDefault = 10 * time.Minute
const acceptQuotaDownDefault = 30 * time.Minute

// acceptFallbackState lives outside Engine so the feature adds no Engine field (engine_shape_test.go
// ratchet); one entry per engine, lifetime of the process like the engines themselves.
type acceptFallbackState struct {
	mu   sync.Mutex
	down map[string]time.Time
}

var acceptFallbackStates sync.Map // *Engine → *acceptFallbackState

func acceptStateFor(e *Engine) *acceptFallbackState {
	if v, ok := acceptFallbackStates.Load(e); ok {
		return v.(*acceptFallbackState)
	}
	actual, _ := acceptFallbackStates.LoadOrStore(e, &acceptFallbackState{})
	return actual.(*acceptFallbackState)
}

// acceptWakeJob reports whether id names an acceptance wake that runs on a chosen model.
func acceptWakeJob(e *Engine, id string) bool {
	if id == "" || e.timerScheduler == nil {
		return false
	}
	store := e.timerScheduler.Store()
	if store == nil {
		return false
	}
	return store.Get(id).isAcceptWake()
}

// acceptFailureFallsBack: the failed turn was a model call that another accept model may serve.
// A capacity/rate-limit/transient failure is left to the turn's own retry and cooldown, which
// runs before this fallback and must not be duplicated.
func acceptFailureFallsBack(ev Event) bool {
	if ev.Error != nil {
		if classifyEventError(ev).retryable() {
			return false
		}
		var backend *BackendUnavailableError
		return errors.As(ev.Error, &backend)
	}
	if _, ok := QuotaExhaustedReset(ev); ok {
		return true
	}
	if failed, _ := ev.Metadata[MetaResultIsError].(bool); failed {
		// An adapter that ends a turn with an error result (Claude Code's API errors) instead of
		// an EventError. A request too large is not model-specific, so it is not retried elsewhere.
		return !isPromptTooLongError(ev.Content)
	}
	return false
}

// acceptModelDownFor: how long a model should be skipped after a failed call. A provider-reported
// quota reset wins; otherwise a quota or a plain call failure holds it for a short while.
func acceptModelDownFor(ev Event) time.Duration {
	var backend *BackendUnavailableError
	if errors.As(ev.Error, &backend) && backend != nil {
		if backend.ResetAfter > 0 {
			return backend.ResetAfter
		}
		if !backend.ResetAt.IsZero() {
			if d := time.Until(backend.ResetAt); d > 0 {
				return d
			}
		}
		if backend.Kind == BackendErrorQuota {
			return acceptQuotaDownDefault
		}
		return acceptCallDownDefault
	}
	if _, ok := QuotaExhaustedReset(ev); ok {
		return acceptQuotaDownDefault
	}
	return acceptCallDownDefault
}

// acceptRetryAfterFailure queues the same acceptance wake on the next accept model after a model
// call failed. turn.toolCount must be zero: once the turn has run tools, re-running it could repeat
// side effects (an early quota or connection failure has none).
func acceptRetryAfterFailure(e *Engine, turn *interactiveTurn, ev Event) bool {
	if turn == nil || turn.toolCount > 0 || !acceptFailureFallsBack(ev) {
		return false
	}
	return queueAcceptRetry(e, turn.state, ev)
}

// acceptRetryAfterCapacity queues the acceptance on the next model when the turn's own capacity
// retries are exhausted, instead of cooling the whole role down for 5+ minutes.
func acceptRetryAfterCapacity(e *Engine, state *interactiveState) bool {
	if state == nil {
		return false
	}
	return queueAcceptRetry(e, state, Event{})
}

// queueAcceptRetry adds a fresh wake for the next accept model and marks the failed one down for
// a while. A session that is still busy makes the new wake wait (errTimerSessionBusy), not run.
func queueAcceptRetry(e *Engine, state *interactiveState, ev Event) bool {
	if state == nil || e.timerScheduler == nil {
		return false
	}
	state.mu.Lock()
	jobID, already := state.currentJobID, state.acceptHandoffID != ""
	state.mu.Unlock()
	if jobID == "" || already {
		return false
	}
	store := e.timerScheduler.Store()
	if store == nil {
		return false
	}
	job := store.Get(jobID)
	if !job.isAcceptWake() {
		return false
	}
	next := nextAcceptModel(e, job)
	if next == "" {
		return false
	}
	markAcceptModelDown(e, job.Model, acceptModelDownFor(ev))
	nextJob := *job
	nextJob.ID = GenerateTimerID()
	nextJob.ScheduledAt = time.Now().Add(acceptBusyRetry)
	nextJob.CreatedAt = time.Now()
	nextJob.Fired = false
	nextJob.Model = next
	nextJob.LastError = ""
	nextJob.acceptTried = append(append([]string{}, job.acceptTried...), job.Model)
	if err := e.timerScheduler.AddJob(&nextJob); err != nil {
		slog.Warn("report accept: cannot queue the next accept model", "job", job.ID, "to", next, "error", err)
		return false
	}
	state.mu.Lock()
	state.acceptHandoffID = nextJob.ID
	state.mu.Unlock()
	reason := ""
	if ev.Error != nil {
		reason = ev.Error.Error()
	} else if ev.Content != "" {
		reason = ev.Content
	}
	slog.Warn("report accept: review model call failed; acceptance moves to the next model",
		"job", job.ID, "board", job.ReplyBoard, "session", job.SessionKey,
		"from", job.Model, "to", next, "reason", reason)
	return true
}
