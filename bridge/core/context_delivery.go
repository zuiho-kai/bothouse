package core

import (
	"crypto/sha256"
	"strings"
)

type contextScope struct {
	TeamRuntimeScope
	directory, role, backend, audience string
}

type contextDelivery struct {
	scope                contextScope
	member, sender       string
	confirmedID          string
	reuse                bool
	continuous           bool
	previousTasks, tasks map[int]string
	memoryDigest         [sha256.Size]byte
	taskDigest           [sha256.Size]byte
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
	scope := contextScope{engine.TeamRuntimeScope(key), directory, engine.agentIdentityText(), agent.Name(), houseRulesAudience(engine, key)}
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
		next.previousTasks = previous.tasks
		if next.reuse {
			next.taskDigest = previous.taskDigest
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
	if !next.reuse || previous.member != member || previous.sender != sender {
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

func (session *Session) contextTaskState(snapshot string) string {
	if session == nil || snapshot == "" {
		return snapshot
	}
	session.UpdateTurnCtx(func(sent *TurnCtxSent) {
		delivery := sent.delivery
		if delivery == nil {
			return
		}
		digest := sha256.Sum256([]byte(snapshot))
		if delivery.reuse && delivery.taskDigest == digest && !strings.Contains(snapshot, "读取失败") {
			snapshot = taskStateHead + "本轮重新核对无变化。操作前调用 workspace check，交回必须携带本进程 CC_HANDOFF。"
		}
		delivery.taskDigest = digest
	})
	return snapshot
}
