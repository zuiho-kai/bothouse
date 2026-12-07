//go:build !windows

package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakePeer is a live process standing in for a retiring bridge (its pid names the state and side files).
func fakePeer(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func writePeerJournal(t *testing.T, dataDir string, pid int, entries ...TurnJournalEntry) {
	t.Helper()
	list := make([]*TurnJournalEntry, 0, len(entries))
	for i := range entries {
		list = append(list, &entries[i])
	}
	data, _ := json.Marshal(list)
	_ = os.MkdirAll(filepath.Dir(TurnJournalPath(dataDir, "test")), 0o700)
	if err := os.WriteFile(TurnJournalPath(dataDir, "test")+retiringSuffix(pid), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// #2481: while a retiring process runs a chat's turn, the new process leaves the turn to it and
// holds new messages; when it lets go, the held messages (its own and the ones the retiring
// process held) run as one turn and the finished turn's entry is gone.
func TestHandoverTakesOverAChatWhenTheRetiringProcessLetsGo(t *testing.T) {
	shortenTurnResume(t)
	dataDir := t.TempDir()
	peer := fakePeer(t)
	running := userEntry("discord:1", "the long one")
	ids := seedJournal(t, dataDir, []TurnJournalEntry{running}, nil)
	running.TurnID = ids[0]
	if err := writeHandoverState(dataDir, HandoverState{PID: peer, Released: true,
		Busy: []HandoverKey{{Project: "test", InteractiveKey: "discord:1", SessionKey: "discord:1"}}}); err != nil {
		t.Fatal(err)
	}
	writePeerJournal(t, dataDir, peer, running)
	resetHandoverPeerCache()

	e := newResumeEngine(t, dataDir, &stubPlatformEngine{n: "discord"})
	rec := &resumeRecorder{}
	e.turnResumeHooks = rec.hooks()
	old := handoverTakeoverEvery
	handoverTakeoverEvery = time.Hour // the test drives the steps
	t.Cleanup(func() { handoverTakeoverEvery = old })

	e.ResumeInterruptedTurns()
	time.Sleep(50 * time.Millisecond)
	if n, _ := rec.counts(); n != 0 {
		t.Fatal("a turn the retiring process still runs must not be resumed here")
	}
	msg := &Message{SessionKey: "discord:1", Platform: "discord", Content: "new while busy", MessageID: "m9"}
	if !holdMessageForPeer(e, msg, "discord:1", "", nil) || !msg.restartHeld {
		t.Fatal("a message for a chat the retiring process is busy on must be held")
	}
	if holdMessageForPeer(e, &Message{SessionKey: "discord:2", Content: "other chat"}, "discord:2", "", nil) {
		t.Fatal("a chat the retiring process is not busy on runs here at once")
	}
	if e.takeoverStep() {
		t.Fatal("still busy: the takeover keeps waiting")
	}
	if n, _ := rec.counts(); n != 0 {
		t.Fatal("nothing runs while the retiring process is busy on the chat")
	}

	// It finished the turn (entry gone from its journal), held one message queued behind it, let go.
	writePeerJournal(t, dataDir, peer, TurnJournalEntry{TurnID: "held-1", Project: "test", SessionKey: "discord:1",
		InteractiveKey: "discord:1", Trigger: TurnTriggerUser, Held: true, HeldMessages: []string{"queued in old"},
		QueuedMessageIDs: []string{"m8"}, StartedAt: time.Now()})
	if err := writeHandoverState(dataDir, HandoverState{PID: peer, Released: true}); err != nil {
		t.Fatal(err)
	}
	e.takeoverStep()
	waitFor(t, "held messages run", func() bool { n, _ := rec.counts(); return n == 1 })
	got := rec.entries[0]
	all := strings.Join(got.HeldMessages, "|")
	if !got.Held || !strings.Contains(all, "new while busy") || !strings.Contains(all, "queued in old") {
		t.Fatalf("want one held turn with both messages, got %+v", got)
	}
	if _, ok := e.turnJournalStore().Get(running.TurnID); ok {
		t.Fatal("the turn the retiring process finished must leave the journal, not be resumed")
	}
	e.takeoverStep()
	time.Sleep(50 * time.Millisecond)
	if n, _ := rec.counts(); n != 1 {
		t.Fatalf("taken over once, delivered %d", n)
	}
}

// A retiring process that stopped before its turn ended (the limit, a crash): the turn resumes here.
func TestHandoverResumesATurnTheRetiringProcessStopped(t *testing.T) {
	shortenTurnResume(t)
	dataDir := t.TempDir()
	peer := fakePeer(t)
	cut := userEntry("discord:3", "cut by the limit")
	cut.TurnID = "cut-1"
	cut.StartedAt = time.Now()
	writePeerJournal(t, dataDir, peer, cut)
	if err := writeHandoverState(dataDir, HandoverState{PID: peer, Released: true, Exited: true}); err != nil {
		t.Fatal(err)
	}
	e := newResumeEngine(t, dataDir, &stubPlatformEngine{n: "discord"})
	rec := &resumeRecorder{}
	e.turnResumeHooks = rec.hooks()
	if !e.takeoverStep() {
		t.Fatal("an exited process leaves nothing to wait for")
	}
	waitFor(t, "cut turn resumed", func() bool { n, _ := rec.counts(); return n == 1 })
	if rec.entries[0].TurnID != "cut-1" || rec.delivered[0].resume == nil {
		t.Fatalf("delivered %+v", rec.entries[0])
	}
	if _, err := os.Stat(handoverStatePath(dataDir, peer)); !os.IsNotExist(err) {
		t.Fatal("state file of a process fully taken over is removed")
	}
}

// A retiring process writes side files, never the journal or snapshot the new process owns; the new
// process takes the chat's session state (agent session id) from the side snapshot.
func TestRetiringProcessWritesSideFilesAndSessionIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "sessions", "p.json")
	newSM := NewSessionManager(store)
	s := newSM.GetOrCreateActive("discord:1")
	s.SetAgentSessionID("sid-old", "claudecode")
	newSM.Save()

	oldSM := NewSessionManager(store) // the retiring process's copy
	jpath := filepath.Join(dir, "journal.json")
	j, _ := OpenTurnJournal(jpath)
	processRetiring.Store(true)
	func() {
		defer processRetiring.Store(false)
		oldSM.FindByID(s.ID).SetAgentSessionID("sid-new", "claudecode")
		oldSM.Save()
		if err := j.Hold(TurnJournalEntry{InteractiveKey: "discord:1"}, []string{"x"}, nil); err != nil {
			t.Fatal(err)
		}
	}()
	side := retiringSuffix(os.Getpid())
	if _, err := os.Stat(jpath); !os.IsNotExist(err) {
		t.Fatal("a retiring process must not write the shared journal")
	}
	if _, err := os.Stat(jpath + side); err != nil {
		t.Fatalf("journal side file: %v", err)
	}
	if again := NewSessionManager(store); again.FindByID(s.ID).GetAgentSessionID() != "sid-old" {
		t.Fatal("a retiring process must not write the shared snapshot")
	}
	if n := newSM.mergeUserFrom(store+side, "discord:1"); n != 1 {
		t.Fatalf("merged %d sessions", n)
	}
	if got := newSM.FindByID(s.ID).GetAgentSessionID(); got != "sid-new" {
		t.Fatalf("agent session id after takeover: %q", got)
	}
}
