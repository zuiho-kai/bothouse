package core

import (
	"context"
	"log/slog"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Pass the configured deadline to cooperative shell children. This is runtime
// context, not a second timeout setting; unlimited jobs clear inherited values.
func scheduledShellDeadline(cmd *exec.Cmd, ctx context.Context) {
	value := ""
	if deadline, ok := ctx.Deadline(); ok {
		value = strconv.FormatFloat(float64(deadline.UnixNano())/float64(time.Second), 'f', -1, 64)
	}
	cmd.Env = append(cmd.Environ(), "CC_JOB_DEADLINE="+value)
}

// scheduledTurns maps a running scheduled turn (cron job, timer job, heartbeat) to the
// interactive key its agent turn runs under, so a scheduler that gives up waiting can stop
// that turn. Before, "job timed out after 30m" only recorded the error: the agent kept running
// and held the session busy (11-03: one cron turn ran 09:00–19:49 and filled the queue).
var scheduledTurnsMu sync.Mutex

func (e *Engine) noteScheduledTurn(runID, iKey string) {
	scheduledTurnsMu.Lock()
	if e.scheduledTurns == nil {
		e.scheduledTurns = map[string]string{}
	}
	e.scheduledTurns[runID] = iKey
	scheduledTurnsMu.Unlock()
}

func (e *Engine) forgetScheduledTurn(runID, iKey string) {
	scheduledTurnsMu.Lock()
	if e.scheduledTurns[runID] == iKey {
		delete(e.scheduledTurns, runID)
	}
	scheduledTurnsMu.Unlock()
}

// StopScheduledTurn stops the agent turn a timed-out scheduled run started, the same way
// /stop does. A run that only queued behind another turn registered nothing, so a user's own
// turn is never stopped here. Returns whether a turn was stopped.
func (e *Engine) StopScheduledTurn(runID string) bool {
	scheduledTurnsMu.Lock()
	iKey, ok := e.scheduledTurns[runID]
	delete(e.scheduledTurns, runID)
	scheduledTurnsMu.Unlock()
	if !ok || iKey == "" {
		return false
	}
	noteTurnOutcome(e, iKey, outcomeBroken(outcomeReasonScheduledLimit))
	stopped := e.stopInteractiveSession(iKey, nil, nil)
	slog.Warn("scheduled turn timed out; stopping it", "project", e.name, "run", runID, "session", iKey, "stopped", stopped)
	return stopped
}

// scheduledWarnAfter is how long into its time limit a scheduled turn is told to hand in.
func scheduledWarnAfter(limit time.Duration) time.Duration {
	return time.Duration(float64(limit) * turnWarnAt)
}

// armScheduledTurnWarning is armed by whoever will call StopScheduledTurn(runID) after limit:
// at turnWarnAt of the limit the run's turn is told to hand in what it has (#1744; before, the
// 15 turns stopped on time left nothing). The caller stops the returned timer when the run ends.
func (e *Engine) armScheduledTurnWarning(runID string, limit time.Duration) *time.Timer {
	return time.AfterFunc(scheduledWarnAfter(limit), func() { e.warnScheduledTurn(runID, limit) })
}

// warnScheduledTurn tells the turn the scheduled run started that its time is nearly up. A run
// that only queued registered nothing, so another turn is never told.
func (e *Engine) warnScheduledTurn(runID string, limit time.Duration) bool {
	scheduledTurnsMu.Lock()
	iKey := e.scheduledTurns[runID]
	scheduledTurnsMu.Unlock()
	if iKey == "" {
		return false
	}
	told := e.tellTurnToHandIn(nil, iKey, e.scheduledWarnText(limit))
	slog.Info("scheduled turn near its time limit; told it to hand in", "project", e.name, "run", runID, "session", iKey, "limit", limit, "told", told)
	return told
}

func (e *Engine) scheduledWarnText(limit time.Duration) string {
	return e.i18n.Tf(MsgTurnTimeWarn, shortDuration(limit), shortDuration(limit-scheduledWarnAfter(limit)))
}

// shortDuration prints whole minutes, or seconds under a minute.
func shortDuration(d time.Duration) string {
	if d < time.Minute {
		return strconv.Itoa(int(d.Round(time.Second)/time.Second)) + "s"
	}
	return strconv.Itoa(int(d.Round(time.Minute)/time.Minute)) + "min"
}

func heartbeatRunID(sessionKey string) string { return "heartbeat:" + sessionKey }

// scheduledTurnCovered reports whether a scheduler (or a restart resume) already waits on a turn
// under iKey with its own time limit (noteScheduledTurn).
func (e *Engine) scheduledTurnCovered(iKey string) bool {
	scheduledTurnsMu.Lock()
	defer scheduledTurnsMu.Unlock()
	for _, k := range e.scheduledTurns {
		if k == iKey {
			return true
		}
	}
	return false
}

// scheduledTurnLimit is the time limit of a cron/timer turn: a timer turn its job's (the 30m
// default when the job is gone), a cron turn its cron job's (the default when the job is gone), a workspace wake-up only its job's own; none for anything else.
func (e *Engine) scheduledTurnLimit(trigger, timerJobID, cronJobID string) time.Duration {
	if trigger == TurnTriggerCron && cronJobID != "" && e.cronScheduler != nil && e.cronScheduler.store != nil {
		if job := e.cronScheduler.store.Get(cronJobID); job != nil {
			return job.ExecutionTimeout()
		}
	}
	return e.turnResumeTimeout(TurnJournalEntry{Trigger: trigger, TimerJobID: timerJobID})
}

var scheduledWatchSeq atomic.Uint64

// armScheduledTurnTimeout runs as every turn starts. A cron/timer turn that no scheduler waits
// on (it queued behind another turn and started after the scheduler moved on, or came back
// after a capacity cooldown) gets its job's time limit here and is stopped when it runs out,
// as StopScheduledTurn stops a direct run. 11-03 caihongmao: her queued outing turns had no
// limit at all. The limit is bound to the turn's state (fireScheduledTurnTimeout), so a later turn on the session is never
// stopped by an earlier turn's limit.
// queued: the turn was taken from the queue. A scheduler's registration under iKey belongs to the
// turn it started, and stays until that call returns — which drains the queue first — so it does
// not cover a queued turn (11-04 test: a queued timer turn ran 10 minutes past its 1-minute limit).
func (e *Engine) armScheduledTurnTimeout(state *interactiveState, iKey, trigger, timerJobID, cronJobID, userID string, queued bool) {
	if state == nil {
		return
	}
	// markTurnStartLocked already transferred cancellation ownership and retired
	// the previous token. Arming a timer must not reset a cancel of this new turn.
	if !scheduledTurnUser(userID) || userID == "heartbeat" || (!queued && e.scheduledTurnCovered(iKey)) {
		return
	}
	limit := e.scheduledTurnLimit(trigger, timerJobID, cronJobID)
	if limit <= 0 {
		return
	}
	tok := scheduledWatchSeq.Add(1)
	state.mu.Lock()
	state.scheduledWatch = tok
	state.mu.Unlock()
	time.AfterFunc(scheduledWarnAfter(limit), func() { e.warnQueuedScheduledTurn(state, iKey, tok, limit) })
	time.AfterFunc(limit, func() {
		e.fireScheduledTurnTimeout(state, iKey, tok, trigger, timerJobID, cronJobID, limit)
	})
}

// warnQueuedScheduledTurn tells the turn a limit was armed for (armScheduledTurnTimeout), and
// only that turn, that its time is nearly up; the checks are fireScheduledTurnTimeout's.
func (e *Engine) warnQueuedScheduledTurn(state *interactiveState, iKey string, tok uint64, limit time.Duration) bool {
	state.mu.Lock()
	live := state.scheduledWatch == tok && state.scheduledCancel == nil
	state.mu.Unlock()
	if !live {
		return false
	}
	if j := e.turnJournalStore(); j != nil && j.Active(iKey) == "" {
		return false // the turn already ended
	}
	told := e.tellTurnToHandIn(state, iKey, e.scheduledWarnText(limit))
	slog.Info("queued scheduled turn near its time limit; told it to hand in", "project", e.name, "session", iKey, "limit", limit, "told", told)
	return told
}

// fireScheduledTurnTimeout stops the turn a limit was armed for, and only that turn. The limit
// belongs to the turn's interactiveState and token: a later turn start on that state replaces the
// token, and a turn end that closes the agent process puts a new state under iKey, so the next
// turn there never matches. 11-14 deep: a cron turn queued at 12:01 armed 30m; its state was
// replaced when it ended, the old token stayed, and at 12:31 the stop by iKey cancelled the
// 12:30 cron turn running on the new state (empty response).
// The token check and the claim of the cancel are one step under state.mu: from the claim until
// the cancel is done, the next turn on this state waits at its start (markTurnStartLocked),
// so a turn that starts there after the check is never the one cancelled.
func (e *Engine) fireScheduledTurnTimeout(state *interactiveState, iKey string, tok uint64, trigger, timerJobID, cronJobID string, limit time.Duration) bool {
	state.mu.Lock()
	if state.scheduledWatch != tok || state.scheduledCancel != nil {
		state.mu.Unlock()
		return false
	}
	done := make(chan struct{})
	state.scheduledCancel = done
	state.scheduledWatch = 0 // claimed: this limit fires once
	state.mu.Unlock()
	defer func() {
		state.mu.Lock()
		state.scheduledCancel = nil
		state.mu.Unlock()
		close(done)
	}()
	if j := e.turnJournalStore(); j != nil && j.Active(iKey) == "" {
		return false // the turn already ended
	}
	state.noteOutcome(outcomeBroken(outcomeReasonScheduledLimit))
	stopped := e.stopInteractiveStateWithQueue(iKey, state, true, false)
	slog.Warn("queued scheduled turn timed out; stopping it", "project", e.name, "session", iKey, "trigger", trigger, "timer_job", timerJobID, "cron_job", cronJobID, "limit", limit, "stopped", stopped)
	return stopped
}

// awaitScheduledCancelLocked waits, with state.mu held on entry and on return, until no
// scheduled-limit cancel claimed for the running turn is in flight.
func (s *interactiveState) awaitScheduledCancelLocked() {
	for s.scheduledCancel != nil {
		ch := s.scheduledCancel
		s.mu.Unlock()
		<-ch
		s.mu.Lock()
	}
}
