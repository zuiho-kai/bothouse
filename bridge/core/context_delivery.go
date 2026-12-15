package core

import "crypto/sha256"

type contextScope struct {
	TeamRuntimeScope
	directory, role, backend, audience, account string
}

type contextDelivery struct {
	scope                contextScope
	member, sender       string
	privateReuse         bool
	confirmedID          string
	reuse                bool
	continuous           bool
	previousTasks, tasks map[int]string
	memoryDigest         [sha256.Size]byte
}

// beginContextDelivery decides whether this turn sends the four snapshot contexts (role directory,
// board, task state, memory) as a delta or in full. A full delivery restarts the gate epoch and the
// MEMORY.md block; the once-per-context blocks (identity, rules, delegation policy; inject.go) are
// cleared only when the confirmed conversation was replaced by another id. Otherwise they keep their
// own lifecycle (ResetTurnCtx on compaction or /new; resent when their text changes). Clearing them
// whenever history was unconfirmed sent them on every turn to any agent that cannot confirm it
// (#3088, user 11-23「只发第一遍」).
func beginContextDelivery(engine *Engine, session *Session, state *interactiveState, agent Agent, key, member, sender, directory string) {
	// Reuse follows the confirmed conversation id, not the process: resumable agents close their
	// process after every turn and --resume the same conversation, history intact. Lost history
	// shows as a new id; compaction and /new reset TurnCtx (and with it this delivery).
	state.mu.Lock()
	process := state.agentSession
	state.mu.Unlock()
	scope := contextScope{TeamRuntimeScope: engine.TeamRuntimeScope(key), directory: directory, role: engine.agentIdentityText(), backend: agent.Name(), audience: houseRulesAudience(engine, key), account: accountHomeOf(agent)}
	currentID := ""
	reporter, reports := agent.(ContextCompactionReporter)
	if process != nil && process.Alive() {
		currentID = process.CurrentSessionID()
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.TurnCtx == nil {
		session.TurnCtx = &TurnCtxSent{}
	}
	sent := session.TurnCtx
	previous := sent.delivery
	next := &contextDelivery{scope: scope, member: member, sender: sender}
	if previous != nil && previous.scope == scope && currentID != "" && currentID != ContinueSession &&
		currentID == previous.confirmedID && currentID == session.AgentSessionID {
		next.continuous = true
		next.reuse = reports && reporter.ReportsContextCompaction()
		next.privateReuse = next.reuse && previous.member == member && previous.sender == sender && sender != ""
		next.previousTasks = previous.tasks
		if next.reuse {
			next.memoryDigest = previous.memoryDigest
		}
	} else {
		if previous != nil && (previous.scope != scope || previous.confirmedID != "" && currentID != "" && currentID != ContinueSession &&
			currentID != previous.confirmedID) {
			// The confirmed conversation was replaced by one without its history (a lost or failed
			// resume): nothing sent to the old one is there, so the once-per-context blocks go again.
			sent.Once = nil
		}
	}
	if !next.reuse {
		sent.Epoch = ""
	}
	session.memCtx = true
	sent.delivery = next
}

func (session *Session) confirmContextDelivery(state *interactiveState, process AgentSession) {
	if session == nil || process == nil || state == nil {
		return
	}
	currentID := process.CurrentSessionID()
	session.mu.Lock()
	defer session.mu.Unlock()
	if sent := session.TurnCtx; sent != nil && sent.delivery != nil {
		sent.delivery.confirmedID = currentID
	}
}

func (delivery *contextDelivery) contextTaskState(id int, snapshot string) bool {
	if delivery.tasks == nil {
		delivery.tasks = make(map[int]string)
	}
	digest := sealAheadHash(snapshot)
	delivery.tasks[id] = digest
	return !delivery.reuse || delivery.previousTasks[id] != digest
}
