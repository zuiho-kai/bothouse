package core

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// SubTaskResultsNeedWake is implemented by agent sessions whose sub-agents' results reach the parent
// conversation without starting a turn of it (Codex). Claude Code starts that turn itself.
type SubTaskResultsNeedWake interface {
	SubTaskResultsNeedWake() bool
}

const subTaskWakePrompt = "（桥）上一轮结束时，你派出去的子任务还在跑；现在都结束了，结果已经在你的会话里。读完它们，接着把手上的活收口：写出结论，没做完的写清卡在哪。不要重新派同样的子任务；已经处理过就只回 NO_REPLY。"

// armSubTaskWake runs when a turn ended, or was stopped by a limit, with sub-agents still running
// (#2786). Once they are done it wakes the same session to read their results. 12-11 11:05 the three
// sub-agents of a stopped Codex turn finished at 11:07, 11:14 and 11:17; their results were in the
// thread and no turn ever read them. Nothing is woken when a person stopped the turn, when the session
// was closed or replaced (a /new, a handback), or when a turn is already running.
func armSubTaskWake(e *Engine, iKey string, state *interactiveState, every time.Duration) {
	if strings.Contains(iKey, "#") { // a one-off scheduled run: its session is not the chat's
		return
	}
	state.mu.Lock()
	as := state.agentSession
	r, ok := as.(SubTaskResultsNeedWake)
	if !ok || !r.SubTaskResultsNeedWake() || !agentHasBackgroundWork(as) || state.stoppedByPerson || state.subTaskWakeFor == as {
		state.mu.Unlock()
		return
	}
	state.subTaskWakeFor = as
	state.mu.Unlock()

	key := iKey
	if j := e.turnJournalStore(); j != nil {
		for _, en := range j.List() {
			if en.InteractiveKey == iKey && en.BackgroundWork != "" && en.SessionKey != "" {
				key = en.SessionKey
			}
		}
	}
	go waitSubTaskWake(e, key, state, as, every)
}

func waitSubTaskWake(e *Engine, key string, state *interactiveState, as AgentSession, every time.Duration) {
	for agentHasBackgroundWork(as) {
		if !e.sleepCtx(every) {
			return
		}
	}
	state.mu.Lock()
	state.subTaskWakeFor = nil
	skip := state.agentSession != as || state.stopped || state.stoppedByPerson || state.unsolicitedTurn || !as.Alive()
	state.mu.Unlock()
	if skip || e.sessionTurnRunning(key) {
		slog.Info("sub-agents done; session not woken", "project", e.name, "session", key)
		return
	}
	err := fmt.Errorf("no timer scheduler")
	if e.timerScheduler != nil {
		now := time.Now()
		err = e.timerScheduler.AddJob(&TimerJob{ID: GenerateTimerID(), Project: e.name, SessionKey: key, ScheduledAt: now, CreatedAt: now,
			Description: "子任务都结束了，回来收结果", Prompt: subTaskWakePrompt, InjectIfBusy: true, Forward: true})
	}
	if err != nil { // a retiring process's scheduler is stopped; the turn is run, or held for the next process, from here
		err = e.executeWake(key, subTaskWakePrompt, "")
	}
	slog.Info("sub-agents done; waking the session to read their results", "project", e.name, "session", key, "error", err)
}
