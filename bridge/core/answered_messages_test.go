//go:build !windows

package core

import (
	"strings"
	"testing"
	"time"
)

// #2534, replay of 12-07 20:13–20:33: one message, three installs in a row. Each new process finds
// it held again by the retiring one, with the marks of hand-offs that never ran. Answered: not
// answered again by the resume or the catch-up, no "no progress" notice. Not answered: answered.
func TestHeldMessageAcrossInstalls(t *testing.T) {
	shortenTurnResume(t)
	old := handoverTakeoverEvery
	handoverTakeoverEvery = time.Hour
	t.Cleanup(func() { handoverTakeoverEvery = old })
	const key, id = "test:c1:u1", "1579455846793093265"
	const unanswered = "1579455846793093999"

	dataDir := t.TempDir()
	held := TurnJournalEntry{Project: "test", SessionKey: key, InteractiveKey: key, Platform: "test", Trigger: TurnTriggerUser,
		Held: true, HeldMessages: []string{"18089 这个在哪看"}, QueuedMessageIDs: []string{id}}

	// install 1: the held message runs as a turn of a real engine and is answered.
	seedJournal(t, dataDir, []TurnJournalEntry{held}, func(_ int, x *TurnJournalEntry) { x.ResumedAt = time.Now() })
	as := &catchUpSession{events: make(chan Event, 8)}
	p := &missedPlatform{}
	p.n = "test"
	cp := &cronHistoryPlatform{historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	e1 := NewEngine("test", &resultAgent{session: as}, []Platform{cp}, "", LangEnglish)
	e1.SetDataDir(dataDir)
	strayScanned.Store(dataDir, struct{}{})
	e1.ResumeInterruptedTurns()
	waitFor(t, "answered", func() bool { return readAnswered(dataDir, "test")[id] })
	waitFor(t, "turn ended", func() bool { return len(e1.turnJournalStore().List()) == 0 })
	if got := as.got(); len(got) != 1 || !strings.Contains(got[0], "18089") {
		t.Fatalf("install 1 sent %q", got)
	}
	_ = e1.Stop()

	// installs 2-4: held again (as the old processes' side files did), hand-offs counted on it.
	for i := 2; i <= 4; i++ {
		peer := fakePeer(t)
		side := held
		side.TurnID, side.StartedAt = newTurnID(), time.Now()
		side.ResumedAt, side.NoProgressCount = time.Now(), 1
		fresh := side
		fresh.TurnID, fresh.StartedAt = newTurnID(), time.Now()
		fresh.HeldMessages, fresh.QueuedMessageIDs = []string{"没答的那句"}, []string{unanswered}
		if i < 4 {
			writePeerJournal(t, dataDir, peer, side)
		} else {
			writePeerJournal(t, dataDir, peer, side, fresh)
		}
		if err := writeHandoverState(dataDir, HandoverState{PID: peer, Released: true, Exited: true}); err != nil {
			t.Fatal(err)
		}
		resetHandoverPeerCache()
		e := newResumeEngine(t, dataDir)
		rec := &resumeRecorder{}
		e.turnResumeHooks = rec.hooks()
		takeoverStep(e)
		if i == 4 {
			waitFor(t, "unanswered one delivered", func() bool { n, _ := rec.counts(); return n == 1 })
		}
		time.Sleep(100 * time.Millisecond)
		n, notices := rec.counts()
		if notices != 0 || (i < 4 && n != 0) {
			t.Fatalf("install %d: delivered %d, notice %q", i, n, rec.noticeText())
		}
		if i == 4 && (n != 1 || rec.delivered[0].Prompt != "没答的那句" || rec.delivered[0].resume.noProgress != 0) {
			t.Fatalf("install 4 delivered %d: %+v", n, rec.delivered[0])
		}
	}

	// the catch-up, with a last-seen mark gone back before the answered message
	as2 := &catchUpSession{events: make(chan Event, 8)}
	e := NewEngine("test", &resultAgent{session: as2}, []Platform{p}, "", LangEnglish)
	e.SetDataDir(dataDir)
	t.Cleanup(func() { _ = e.Stop() })
	e.sessions.GetOrCreateActive(key).SetLastSeenMsgID("1579455846793000000")
	p.posts = []*Message{{SessionKey: key, Platform: "test", ChannelID: "c1", MessageID: id, UserID: "u1", Content: "18089", ReplyCtx: "rc"}}
	e.catchUpMissed(p, map[string]bool{})
	time.Sleep(200 * time.Millisecond)
	if got := as2.got(); len(got) != 0 {
		t.Fatalf("catch-up answered it again: %q", got)
	}
}
