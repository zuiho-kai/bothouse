package core

import (
	"strings"
	"testing"
)

func TestContextDeliveryRequiresConfirmedHistory(t *testing.T) {
	engine := &Engine{name: "project"}
	process := &inputTestSession{id: "conversation"}
	state := &interactiveState{agentSession: process}
	agent := compactingTestAgent{&inputTestAgent{session: process}}
	session := &Session{AgentSessionID: process.id}
	const first = taskStateHead + "snapshot A"
	const changed = taskStateHead + "snapshot B"
	prepare := func(member, snapshot string, reuse bool) {
		t.Helper()
		beginContextDelivery(engine, session, state, agent, "test:room", member, member, "work")
		got := session.contextTaskState(snapshot)
		if (got != snapshot) != reuse || !strings.HasPrefix(got, taskStateHead) {
			t.Fatalf("member=%s reuse=%v snapshot=%q got=%q", member, reuse, snapshot, got)
		}
	}
	prepare("one", first, false)
	prepare("one", first, false)
	session.confirmContextDelivery(state, process)
	prepare("one", first, true)
	session.confirmContextDelivery(state, process)
	prepare("one", changed, false)
	session.confirmContextDelivery(state, process)
	prepare("two", changed, false)
	session.confirmContextDelivery(state, process)
	session.ResetTurnCtx()
	prepare("two", changed, false)
	session.confirmContextDelivery(state, process)
	// Resumable agents close the process every turn: a new state resuming the confirmed
	// conversation keeps its history, so only the change is sent (#3043 entry check).
	state = &interactiveState{agentSession: process}
	prepare("two", changed, true)
	session.confirmContextDelivery(state, process)
	process.id = "lost-history"
	session.AgentSessionID = process.id
	prepare("two", changed, false)
	session.confirmContextDelivery(state, process)
	beginContextDelivery(engine, session, state, agent.inputTestAgent, "test:room", "two", "two", "work")
	if session.contextTaskState(changed) != changed {
		t.Fatal("unconfirmed backend omitted state")
	}
}

// #3088: an unconfirmed delivery keeps the once-per-context marks; a confirmed conversation replaced
// by a new id (history lost) clears them so identity and rules go again.
func TestContextDeliveryOnceOnlyClearedOnLostHistory(t *testing.T) {
	engine := &Engine{name: "project"}
	process := &inputTestSession{id: "conversation"}
	state := &interactiveState{agentSession: process}
	agent := compactingTestAgent{&inputTestAgent{session: process}}
	session := &Session{AgentSessionID: process.id}
	mark := func() { session.takeOnce("identity", "k") }
	marked := func() bool { _, ok := session.TurnCtx.Once["identity"]; return ok }
	beginContextDelivery(engine, session, state, agent.inputTestAgent, "test:room", "one", "one", "work")
	mark()
	beginContextDelivery(engine, session, state, agent.inputTestAgent, "test:room", "one", "one", "work")
	if !marked() {
		t.Fatal("unconfirmed backend lost the once marks")
	}
	beginContextDelivery(engine, session, state, agent, "test:room", "one", "one", "work")
	session.confirmContextDelivery(state, process)
	beginContextDelivery(engine, session, state, agent, "test:room", "two", "two", "work")
	if !marked() {
		t.Fatal("a new sender in the same conversation lost the once marks")
	}
	session.confirmContextDelivery(state, process)
	process.id = "lost-history"
	session.AgentSessionID = process.id
	beginContextDelivery(engine, session, state, agent, "test:room", "two", "two", "work")
	if marked() {
		t.Fatal("replaced conversation kept the once marks")
	}
}
