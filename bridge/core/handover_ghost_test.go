//go:build !windows

package core

import (
	"os/exec"
	"testing"
	"time"
)

// exitedPID: the pid of a process that has exited.
func exitedPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// #2732: 12-10 a retiring process listed workspace 4 as busy for four hours on background work
// whose agent process was gone; #2730 sat queued behind it. The new process now checks the peer's
// journal: background work with no live agent process does not hold the chat.
func TestNewProcessTakesChatWhosePeerBackgroundAgentIsGone(t *testing.T) {
	dataDir := t.TempDir()
	peer := fakePeer(t)
	gone := exitedPID(t)
	ghost := userEntry("discord:4", "done long ago")
	ghost.TurnID, ghost.BackgroundWork, ghost.AgentPID, ghost.AgentPGID = "bg-ghost", "后台活", gone, gone
	ghost.StartedAt = time.Now().Add(-3 * time.Hour)
	live := userEntry("discord:5", "still working")
	live.TurnID, live.BackgroundWork, live.AgentPID = "bg-live", "1 个后台命令", peer
	live.StartedAt = time.Now()
	writePeerJournal(t, dataDir, peer, ghost, live)
	if err := writeHandoverState(dataDir, HandoverState{PID: peer, Released: true, Busy: []HandoverKey{
		{Project: "test", InteractiveKey: "discord:4", SessionKey: "discord:4"},
		{Project: "test", InteractiveKey: "discord:5", SessionKey: "discord:5"}}}); err != nil {
		t.Fatal(err)
	}
	resetHandoverPeerCache()
	e := newResumeEngine(t, dataDir, &stubPlatformEngine{n: "discord"})
	if peerBusyOn(e, "discord:4") {
		t.Fatal("background work whose agent process is gone must not hold the chat")
	}
	if !peerBusyOn(e, "discord:5") {
		t.Fatal("background work whose agent process lives still holds the chat")
	}
	msg := &Message{SessionKey: "discord:4", Platform: "discord", Content: "new task", MessageID: "m1"}
	if holdMessageForPeer(e, nil, msg, "discord:4", "", nil) {
		t.Fatal("a message for the ghost chat runs here at once, not queued")
	}
	if !readTaken(dataDir, peer)["bg-ghost"] || readTaken(dataDir, peer)["bg-live"] {
		t.Fatal("the dead background entry is marked taken (never resumed), the live one is not")
	}
}

// #2732: the retiring process itself lets a chat go when the agent kept for its background work
// is no longer there (closed by a /new as its turn ended, 12-10 16:56).
func TestRetiringLetsGoOfBackgroundWithoutAgent(t *testing.T) {
	dataDir := t.TempDir()
	e := newResumeEngine(t, dataDir, &stubPlatformEngine{n: "discord"})
	j := e.turnJournalStore()
	run, err := j.Begin(userEntry("discord:4", "x"))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := j.KeepBackground("discord:4", "后台活", time.Now()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	_ = j.Delete(run.TurnID)

	// a live agent with a running background task keeps it
	sess := &bgTaskSession{controllableAgentSession: newControllableSession("s1")}
	sess.set(1, time.Time{})
	state := &interactiveState{agentSession: sess}
	e.interactiveMu.Lock()
	e.interactiveStates["discord:4"] = state
	e.interactiveMu.Unlock()
	if keys := retireBusyKeys(e); len(keys) != 1 {
		t.Fatalf("live background work keeps the chat, got %v", keys)
	}

	// the agent process is gone: let go at once, the record is cleared
	e.interactiveMu.Lock()
	delete(e.interactiveStates, "discord:4")
	e.interactiveMu.Unlock()
	if keys := retireBusyKeys(e); len(keys) != 0 {
		t.Fatalf("no agent process: the chat is let go, got %v", keys)
	}
	for _, en := range j.List() {
		if en.BackgroundWork != "" {
			t.Fatal("the background record of a gone process is cleared")
		}
	}
}

// Alive but idle: kept through the short gap before the agent's own turn on the result, then let go.
func TestRetiringLetsGoOfIdleKeptAgentAfterGrace(t *testing.T) {
	old := backgroundIdleLetGo
	backgroundIdleLetGo = 50 * time.Millisecond
	t.Cleanup(func() { backgroundIdleLetGo = old })
	e := newResumeEngine(t, t.TempDir(), &stubPlatformEngine{n: "discord"})
	j := e.turnJournalStore()
	run, _ := j.Begin(userEntry("discord:6", "x"))
	_, _ = j.KeepBackground("discord:6", "后台活", time.Now())
	_ = j.Delete(run.TurnID)
	sess := &bgTaskSession{controllableAgentSession: newControllableSession("s6")}
	e.interactiveMu.Lock()
	e.interactiveStates["discord:6"] = &interactiveState{agentSession: sess}
	e.interactiveMu.Unlock()
	if keys := retireBusyKeys(e); len(keys) != 1 {
		t.Fatalf("within the grace the chat stays, got %v", keys)
	}
	time.Sleep(80 * time.Millisecond)
	if keys := retireBusyKeys(e); len(keys) != 0 {
		t.Fatalf("after the grace an idle kept agent lets the chat go, got %v", keys)
	}
}

// #2732: the background record is not written for a process a /new already closed.
func TestBackgroundKeepSkipsClosedProcess(t *testing.T) {
	e := newResumeEngine(t, t.TempDir(), &stubPlatformEngine{n: "discord"})
	j := e.turnJournalStore()
	run, _ := j.Begin(userEntry("discord:7", "x"))
	_ = j.Delete(run.TurnID)
	e.journalBackgroundKeep("discord:7", &interactiveState{}) // agentSession nil: closed
	for _, en := range j.List() {
		if en.BackgroundWork != "" {
			t.Fatal("no background record for a closed process")
		}
	}
}

// #2732: the watch names a message held behind a retiring process, not 「后台任务还在跑」.
func TestWatchNamesWorkHeldBehindPeer(t *testing.T) {
	dataDir := t.TempDir()
	peer := fakePeer(t)
	running := userEntry("discord:8", "long")
	running.TurnID, running.StartedAt = "run-8", time.Now()
	writePeerJournal(t, dataDir, peer, running)
	if err := writeHandoverState(dataDir, HandoverState{PID: peer, Released: true,
		Busy: []HandoverKey{{Project: "test", InteractiveKey: "discord:8", SessionKey: "discord:8"}}}); err != nil {
		t.Fatal(err)
	}
	resetHandoverPeerCache()
	e := newResumeEngine(t, dataDir, &stubPlatformEngine{n: "discord"})
	msg := &Message{SessionKey: "discord:8", Platform: "discord", Content: "new", MessageID: "m8"}
	if !holdMessageForPeer(e, nil, msg, "discord:8", "", nil) {
		t.Fatal("held behind the busy peer")
	}
	w := newHandoffWatch(e)
	since, ok := w.heldBehindPeer("discord:8")
	if !ok || time.Since(since) > time.Minute {
		t.Fatalf("held behind peer not seen: %v %v", since, ok)
	}
	if _, ok := w.heldBehindPeer("discord:9"); ok {
		t.Fatal("another workspace has nothing held")
	}
}
