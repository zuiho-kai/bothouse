package core

import (
	"crypto/sha256"
	"strings"
)

type contextGeneration struct{ live bool }

type contextScope struct {
	TeamRuntimeScope
	member, sender, directory, role string
	generation                      *contextGeneration
}

type contextDelivery struct {
	scope       contextScope
	confirmedID string
	reuse       bool
	taskDigest  [sha256.Size]byte
}

func (engine *Engine) beginContextDelivery(session *Session, state *interactiveState, agent Agent, key, member, sender, directory string) {
	state.mu.Lock()
	if state.contextGeneration == nil {
		state.contextGeneration = &contextGeneration{live: true}
	}
	generation, process := state.contextGeneration, state.agentSession
	state.mu.Unlock()
	scope := contextScope{engine.TeamRuntimeScope(key), member, sender, directory, engine.agentIdentityText(), generation}
	currentID := ""
	if reporter, ok := agent.(ContextCompactionReporter); ok && reporter.ReportsContextCompaction() && process != nil && process.Alive() {
		currentID = process.CurrentSessionID()
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.TurnCtx == nil {
		session.TurnCtx = &TurnCtxSent{}
	}
	sent := session.TurnCtx
	previous := sent.delivery
	next := &contextDelivery{scope: scope}
	if previous != nil && previous.scope == scope && currentID != "" && currentID != ContinueSession &&
		currentID == previous.confirmedID && currentID == session.AgentSessionID {
		next.reuse = true
		next.taskDigest = previous.taskDigest
	} else {
		sent.Once = nil
		sent.Epoch = ""
		session.memCtx = true
	}
	sent.delivery = next
}

func (session *Session) confirmContextDelivery(state *interactiveState, process AgentSession) {
	if session == nil || process == nil || state == nil {
		return
	}
	state.mu.Lock()
	generation := state.contextGeneration
	state.mu.Unlock()
	currentID := process.CurrentSessionID()
	session.mu.Lock()
	defer session.mu.Unlock()
	if sent := session.TurnCtx; sent != nil && sent.delivery != nil && sent.delivery.scope.generation == generation {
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
		if delivery.reuse && delivery.taskDigest == digest && !strings.HasPrefix(snapshot, taskStateHead+"unknown") {
			snapshot = taskStateHead + "本轮重新核对无变化。操作前调用 workspace check，交回必须携带本进程 CC_HANDOFF。"
		}
		delivery.taskDigest = digest
	})
	return snapshot
}
