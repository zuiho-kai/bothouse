//go:build !windows

package core

import (
	"strings"
	"testing"
	"time"
)

// A turn the replaced bridge process still runs is work: not nudged, not parked.
func TestWatchSeesTheTurnOfARetiringProcess(t *testing.T) {
	e, p, w := stallFixture(t, 1)
	peer := fakePeer(t)
	if err := writeHandoverState(e.dataDir, HandoverState{PID: peer, Released: true,
		Busy: []HandoverKey{{Project: "test", InteractiveKey: "discord:ws1", SessionKey: "discord:ws1"}}}); err != nil {
		t.Fatal(err)
	}
	h := handoffsOf(e, "discord:ws1")[0]
	writePeerJournal(t, e.dataDir, peer, TurnJournalEntry{TurnID: "t1", InteractiveKey: "discord:ws1", SessionKey: "discord:ws1",
		StartedAt: h.At, LastStep: "Bash go test ./core", ProgressAt: h.Due.Add(-time.Minute)})
	resetHandoverPeerCache()
	w.tick(h.Due)
	got := handoffsOf(e, "discord:ws1")[0]
	if got.Nudged || got.Renewed != 1 || got.BusyRenewed != 0 {
		t.Fatalf("a working peer turn is real progress: %+v", got)
	}
	if sent := p.sentTo("discord:chatA"); len(sent) != 1 || !strings.Contains(sent[0], "在跑测试") {
		t.Fatalf("its step is reported: %q", sent)
	}
	// it goes quiet: still busy, but only on the capped busy-only budget
	w.tick(got.Due)
	if got = handoffsOf(e, "discord:ws1")[0]; got.Nudged || got.BusyRenewed != 1 {
		t.Fatalf("a quiet peer turn renews as busy only: %+v", got)
	}
	// the process is gone: judged as before
	if err := writeHandoverState(e.dataDir, HandoverState{PID: peer, Released: true, Exited: true}); err != nil {
		t.Fatal(err)
	}
	resetHandoverPeerCache()
	w.tick(got.Due)
	if got = handoffsOf(e, "discord:ws1")[0]; !got.Nudged {
		t.Fatalf("nothing runs any more: nudge, got %+v", got)
	}
}

// The retiring process only waits for a background command, in a task already renewed many times:
// the six background renewals start at the wait.
func TestWatchBackgroundWaitInARetiringProcess(t *testing.T) {
	e, p, w := stallFixture(t, 1)
	peer := fakePeer(t)
	if err := writeHandoverState(e.dataDir, HandoverState{PID: peer, Released: true,
		Busy: []HandoverKey{{Project: "test", InteractiveKey: "discord:ws1", SessionKey: "discord:ws1"}}}); err != nil {
		t.Fatal(err)
	}
	writePeerJournal(t, e.dataDir, peer, TurnJournalEntry{TurnID: "t1", InteractiveKey: "discord:ws1", BackgroundWork: "1 个后台命令"})
	resetHandoverPeerCache()
	if _, err := w.updateHandoff("discord:ws1", handoffsOf(e, "discord:ws1")[0], func(x *TeamHandoff) { x.Renewed = 9 }); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= watchMaxBackgroundRenew; i++ {
		w.tick(handoffsOf(e, "discord:ws1")[0].Due)
		if got := handoffsOf(e, "discord:ws1")[0]; got.Nudged || got.BgRenewed != i || got.BusyRenewed != 0 {
			t.Fatalf("check %d: %+v", i, got)
		}
	}
	if sent := p.sentTo("discord:chatA"); len(sent) == 0 || !strings.Contains(sent[0], "后台任务还在跑") || !strings.Contains(sent[0], "在等后台命令跑完") {
		t.Fatalf("%q", sent)
	}
	w.tick(handoffsOf(e, "discord:ws1")[0].Due)
	if got := handoffsOf(e, "discord:ws1")[0]; !got.Nudged {
		t.Fatalf("budget used up: %+v", got)
	}
}
