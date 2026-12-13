package core

import (
	"log/slog"
	"time"
)

// #2885 step 3: liveness of running turns. A turn whose agent went quiet (a CLI that hung on a
// rate limit or a dropped stream without ever sending its end event) is otherwise only found
// when somebody nudges it. The supervisor's scan (superviseScan) also looks at every running
// turn: no agent event for turnLivenessSilentAfter, no tool call open, and no background run,
// dispatched work or pending self-timer of its chat means the turn looks stalled.
//
// Shadow mode: such a turn is only logged ("turn liveness: would break"); the turn is not
// stopped, the journal is not touched, nothing is resumed and nobody is woken. The log tells how
// many turns the check would break (some CLIs go quiet mid-turn) before turnLivenessAct is
// switched on.

// source: #2885 design (notes/tasks/stall-rootcause-1211-design.md, change four): ten minutes
// without any event; same as deadTurnAfter and stuckHandlerTimeout.
var turnLivenessSilentAfter = 10 * time.Minute

// turnLivenessAct: break a stalled turn instead of only logging it. Off: step 3 ships the check
// in shadow mode. Switching it on also needs the action wired in superviseLiveness (stop the turn
// with an outcome so journalTurnEnd hands it to superviseBroken and the decision table).
const turnLivenessAct = false

// livenessProbe is what the scan saw of one running turn.
type livenessProbe struct {
	now       time.Time
	lastEvent time.Time // the turn's last agent event (interactiveState.lastEventAt); zero: none yet
	toolsOpen int32     // tool calls started and not returned (interactiveState.toolsOpen)
	bgRun     string    // a live bgrun run of the chat (watchBackgroundRun)
	delegated bool      // the chat waits on work it dispatched (watchDelegatedWork)
	timer     bool      // the chat set itself a timer that is due soon (watchPendingTimer)
}

// turnLooksStalled: the turn has been silent long enough and nothing says it is still working.
// An open tool call stays under the two-hour turn limit; it is not judged here.
func turnLooksStalled(p livenessProbe) bool {
	if p.lastEvent.IsZero() || p.now.Sub(p.lastEvent) < turnLivenessSilentAfter {
		return false
	}
	return p.toolsOpen <= 0 && p.bgRun == "" && !p.delegated && !p.timer
}

// livenessReport is one "would break" finding (a test hook sees it too).
type livenessReport struct {
	en     TurnJournalEntry
	probe  livenessProbe
	acting bool
}

// superviseLiveness checks the running turns of e once (superviseScan, every turnSuperviseScan).
// One log line per turn and silence: the turn is logged again only after it produced an event
// and then went silent again (its last event time differs from the logged one).
func superviseLiveness(e *Engine) {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	now := time.Now()
	s := turnSupOf(e)
	running := map[string]bool{}
	for _, en := range j.List() {
		if en.Kind != "" && en.Kind != TurnKindTurn || en.InteractiveKey == "" || j.Active(en.InteractiveKey) != en.TurnID {
			continue
		}
		running[en.TurnID] = true
		e.interactiveMu.Lock()
		state := e.interactiveStates[en.InteractiveKey]
		e.interactiveMu.Unlock()
		if state == nil {
			continue
		}
		p := livenessProbe{now: now, toolsOpen: state.toolsOpen.Load()}
		if at := state.lastEventAt.Load(); at != 0 {
			p.lastEvent = time.Unix(0, at)
		}
		if !turnLooksStalled(p) {
			continue
		}
		s.mu.Lock()
		seen := s.silent[en.TurnID].Equal(p.lastEvent)
		s.mu.Unlock()
		if seen {
			continue
		}
		// the file and peer reads only for a turn that is already silent
		chat := teamChatKey(en.SessionKey)
		p.bgRun = e.watchBackgroundRun(chat)
		p.delegated = e.watchDelegatedWork(chat)
		p.timer = e.watchPendingTimer(chat)
		if !turnLooksStalled(p) {
			continue
		}
		s.mu.Lock()
		if s.silent == nil {
			s.silent = map[string]time.Time{}
		}
		s.silent[en.TurnID] = p.lastEvent
		hook := s.onStall
		s.mu.Unlock()
		r := livenessReport{en: en, probe: p, acting: turnLivenessAct}
		slog.Info("turn liveness: would break", "turn", en.TurnID, "session", en.SessionKey,
			"platform", en.Platform, "agent", en.AgentType, "project", e.name,
			"silent_for", now.Sub(p.lastEvent).Round(time.Second), "last_event", p.lastEvent,
			"started", en.StartedAt, "initiator", en.InitiatorKind, "last_step", en.LastStep,
			"acting", r.acting)
		if hook != nil {
			hook(r)
		}
	}
	s.mu.Lock()
	for id := range s.silent {
		if !running[id] {
			delete(s.silent, id)
		}
	}
	s.mu.Unlock()
}
