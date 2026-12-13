package core

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// dupSessionAgent starts a new process (agent session) on every start and keeps them all, so
// a test can count how many are still alive.
type dupSessionAgent struct {
	stubAgent
	mu      sync.Mutex
	started []*controllableAgentSession
}

func (a *dupSessionAgent) StartSession(context.Context, string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := &controllableAgentSession{sessionID: fmt.Sprintf("new-%d", len(a.started)+1), alive: true,
		events: make(chan Event, 4), closed: make(chan struct{})}
	a.started = append(a.started, s)
	return s, nil
}

func (a *dupSessionAgent) alive() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, s := range a.started {
		if s.alive {
			out = append(out, s.sessionID)
		}
	}
	return out
}

// #2851 (12-11 22:06–22:10): a handback gave the workspace back and its reset closed the old
// process, which took two minutes to close. In that window the next task's turn started a process
// (3ee5be88). When the close ended, the cleanup deleted that new process's state without closing
// it, and the reset cleared the session's agent id and made a new session; the next message then
// started a second process (e48fbe99), and both ran for 1.5 hours. Now the reset leaves a state and
// a session that a new turn took during the close: only one process runs, and the next message
// goes to it.
func TestWorkspaceResetKeepsSessionStartedDuringSlowClose(t *testing.T) {
	resetTeamTurns(t)
	ag := &dupSessionAgent{}
	p := &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
	e := NewEngine("orange", ag, []Platform{p}, "", LangEnglish)
	e.dataDir = t.TempDir()
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })

	const key = exitWSKey // discord:ws1:u1
	sess := e.sessions.GetOrCreateActive(key)
	sess.SetAgentSessionID("old-task", "stub")
	old := newBlockingCloseSession("old-task") // the old task's process, slow to close
	e.interactiveMu.Lock()
	e.interactiveStates[key] = &interactiveState{platform: p, agent: ag, agentSession: old}
	e.interactiveMu.Unlock()

	// 22:06:44 the old task is handed back; the workspace's reset closes its process.
	resetDone := make(chan struct{})
	go func() { e.ResetTeamWorkspaceSessions("discord:ws1"); close(resetDone) }()
	<-old.closeStarted

	// 22:08:15 the next task's turn starts its process while that close still waits.
	first := e.getOrCreateInteractiveStateWith(key, p, nil, sess, e.sessions, nil, "")
	if first.agentSession == nil {
		t.Fatalf("new task's turn did not start a process: %q", first.startErr)
	}
	sess.SetAgentSessionID(first.agentSession.CurrentSessionID(), "stub") // the turn records its agent id

	// 22:08:45 the old process has closed; the reset goes on.
	close(old.releaseClose)
	<-resetDone

	// 22:10:29 the next message in the workspace.
	cur := e.sessions.GetOrCreateActive(key)
	next := e.getOrCreateInteractiveStateWith(key, p, nil, cur, e.sessions, nil, "")
	alive := ag.alive()
	t.Logf("processes alive after the next message: %v; session agent id %q; next message reused the new task's process: %v",
		alive, cur.GetAgentSessionID(), next == first)
	if len(alive) != 1 {
		t.Fatalf("%d processes alive for one workspace session (%v), want 1", len(alive), alive)
	}
	if next != first || cur.GetAgentSessionID() != "new-1" {
		t.Fatalf("next message did not go to the new task's process (session %q, alive %v)", cur.GetAgentSessionID(), alive)
	}
}
