package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// stallFixture: n tasks (board 901…) handed from discord:chatA to ws1…wsn, progress posts on.
func stallFixture(t *testing.T, n int) (*Engine, *exitTestPlatform, *handoffWatch) {
	t.Helper()
	e, _, p := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "lead", true)
	e.markPlatformReady(p)
	e.handoffWatchOn.Store(true)
	e.SetProactiveProgress(true)
	resetHandoverPeerCache()
	t.Cleanup(resetHandoverPeerCache)
	rows := ""
	for i := 1; i <= n; i++ {
		rows += fmt.Sprintf(`{"id":%d,"what":"task","short":"task%d","status":"在做","who":"工作区%d","ws":"discord:ws%d","chat":"discord:chatA","sk":"discord:chatA"}`+"\n", 900+i, i, i, i)
	}
	if err := os.WriteFile(filepath.Join(e.team.dir, team.TaskBoardFile), []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		if err := e.ClaimTeamWorkspaceTask("discord:chatA", fmt.Sprintf("ws%d", i), fmt.Sprintf("工作区%d", i), "", "task", 900+i); err != nil {
			t.Fatal(err)
		}
	}
	return e, p, newHandoffWatch(e)
}

func stallSetDue(t *testing.T, w *handoffWatch, key string, due time.Time) {
	t.Helper()
	if ok, err := w.updateHandoff(key, handoffsOf(w.e, key)[0], func(x *TeamHandoff) { x.Due = due }); err != nil || !ok {
		t.Fatalf("set due: %v %v", ok, err)
	}
}

// Two tasks of one chat handed out 4 s apart are one round, and both are reported although neither
// workspace said anything.
func TestWatchRoundTakesTasksHandedOutSecondsApart(t *testing.T) {
	e, p, w := stallFixture(t, 2)
	w.progress = func(string, TeamHandoff, time.Time) (watchProgress, error) { return watchProgressReal, nil }
	due := handoffsOf(e, "discord:ws1")[0].Due
	stallSetDue(t, w, "discord:ws2", due.Add(4*time.Second))
	w.tick(due)
	sent := strings.Join(p.sentTo("discord:chatA"), "\n")
	if !strings.Contains(sent, "#901 进度") || !strings.Contains(sent, "#902 进度") {
		t.Fatalf("both tasks reported in the one round, got %q", sent)
	}
	a, b := handoffsOf(e, "discord:ws1")[0], handoffsOf(e, "discord:ws2")[0]
	if a.Renewed != 1 || b.Renewed != 1 || !a.Due.Equal(b.Due) {
		t.Fatalf("both checked, one next round: %+v %+v", a, b)
	}
}

// Minutes apart: the unchecked task keeps its check time; the checked one comes to it.
func TestWatchRoundNeverPostponesAnUncheckedTask(t *testing.T) {
	e, _, w := stallFixture(t, 2)
	w.progress = func(string, TeamHandoff, time.Time) (watchProgress, error) { return watchProgressReal, nil }
	due := handoffsOf(e, "discord:ws1")[0].Due
	later := due.Add(5 * time.Minute)
	stallSetDue(t, w, "discord:ws2", later)
	w.tick(due)
	a, b := handoffsOf(e, "discord:ws1")[0], handoffsOf(e, "discord:ws2")[0]
	if b.Renewed != 0 || !b.Due.Equal(later) || !a.Due.Equal(later) {
		t.Fatalf("want both due %v: %v %v", later, a.Due, b.Due)
	}
	w.tick(later)
	a, b = handoffsOf(e, "discord:ws1")[0], handoffsOf(e, "discord:ws2")[0]
	if a.Renewed != 2 || b.Renewed != 1 || !a.Due.Equal(b.Due) {
		t.Fatalf("in step from here: %+v %+v", a, b)
	}
}

// A workspace busy with tools and no words is reported in plain words, every round.
func TestChatProgressSaysTheToolStepWhenNothingWasSaid(t *testing.T) {
	e, p, w := stallFixture(t, 1)
	autostartEvent(t, e, "discord:ws1", `run_command {"CommandLine":"rsync -az a root@host:/b"}`)
	h, now := handoffsOf(e, "discord:ws1")[0], time.Now()
	for i := 1; i <= 4; i++ {
		w.postChatProgress(p, "discord:ws1", h, watchProgressReal, false, now.Add(-10*time.Minute), now)
	}
	sent := p.sentTo("discord:chatA")
	if len(sent) != 2 { // identical words: held once, never twice running
		t.Fatalf("want posts 1 and 3 of 4, got %q", sent)
	}
	if !strings.Contains(sent[0], "做到哪：在和远端机器传文件") || strings.Contains(sent[0], "rsync") {
		t.Fatalf("plain words, no raw command: %q", sent[0])
	}
}

func TestPlainStep(t *testing.T) {
	for step, want := range map[string]string{
		`run_command {"CommandLine":"ssh -S /tmp/x root@h 'tail log`: "在远端机器上跑命令",
		"Bash cd /x && go test ./core":                               "在跑测试",
		"bash # Check gate status\nssh host":                         "在做：Check gate status",
		`run_command {"CommandLine":"# Read log\ncat x"}`:            "在做：Read log",
		"Edit /x/y.go": "在改文件",
		"Read /x/y.go": "在看代码和资料",
		"Bash ls":      "在跑命令",
	} {
		if got := plainStep(step); got != want {
			t.Errorf("%q: %q, want %q", step, got, want)
		}
	}
}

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

// A park in a chat without the ② line wakes that chat's lead.
func TestWatchParkWakesTheLead(t *testing.T) {
	e, _, w := stallFixture(t, 1)
	var chat, prompt string
	leadAutowakeHook = func(_ *Engine, c, _, pr string, _ int) bool { chat, prompt = c, pr; return true }
	t.Cleanup(func() { leadAutowakeHook = nil })
	watchAfterWarning(t, w, handoffsOf(e, "discord:ws1")[0].Due)
	if handoffsOf(e, "discord:ws1")[0].Parked.IsZero() {
		t.Fatal("not parked")
	}
	if chat != "discord:chatA" || !strings.Contains(prompt, "th again 901") {
		t.Fatalf("lead wake: %q %q", chat, prompt)
	}
}

func TestLateHandbackOfATaskTheWatchParked(t *testing.T) {
	report := "#7 已经完成。\n\n1. 做到"
	setup := func(t *testing.T, why string) *Engine {
		e, _, p := exitFixture(t, mapParent{"ws1": "chat1", "ws2": "chat1"})
		e.SetTeam(t.TempDir(), "lead", true)
		e.markPlatformReady(p)
		exitBoardItem(t, e, 7, "任务")
		if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "任务", 7); err != nil {
			t.Fatal(err)
		}
		if _, err := e.ParkTeamWorkspaceWhy("discord:ws1", "discord:chat1", time.Time{}, why, true); err != nil {
			t.Fatal(err)
		}
		return e
	}
	state := func(t *testing.T, e *Engine) TeamTaskState {
		got, _, err := e.TeamTask(7)
		if err != nil {
			t.Fatal(err)
		}
		return got.State
	}
	t.Run("taken", func(t *testing.T) {
		e := setup(t, watchParkWhy)
		if res := exitByCommand(t, e, exitWSKey, report); res.State != string(TeamTaskReturned) || state(t, e) != TeamTaskReturned {
			t.Fatalf("%+v", res)
		}
		if _, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, report); !errors.Is(err, ErrTeamTaskTransition) {
			t.Fatalf("a second handback is refused: %v", err)
		}
	})
	t.Run("a pause someone ordered", func(t *testing.T) {
		e := setup(t, "workspace park")
		if _, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, report); !errors.Is(err, ErrTeamTaskTransition) || state(t, e) != TeamTaskPaused {
			t.Fatalf("%v", err)
		}
	})
	t.Run("handed to another workspace since", func(t *testing.T) {
		e := setup(t, watchParkWhy)
		if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws2", "工作区2", "", "任务", 7); err != nil {
			t.Fatal(err)
		}
		if _, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, report); err == nil || state(t, e) != TeamTaskDispatched {
			t.Fatalf("%v", err)
		}
	})
	t.Run("the workspace has another task now", func(t *testing.T) {
		e := setup(t, watchParkWhy)
		if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "新任务", 8); err != nil {
			t.Fatal(err)
		}
		exitByCommand(t, e, exitWSKey, report)
		if other, _, _ := e.TeamTask(8); state(t, e) != TeamTaskReturned || other.State != TeamTaskDispatched {
			t.Fatalf("the newer task must stay in work: %+v", other)
		}
	})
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
