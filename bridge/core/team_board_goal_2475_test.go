package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #2475 long-running goal, isolated instance (real engine + real contrib/gate/board.py on a temp
// board): the goal item waits on its current step; that step accepted wakes the lead at once with
// the goal's words, while unrelated work still runs in the chat (keep-running would not fire);
// the next step re-arms it; board done ends it.
func TestGoalWakesLeadEachStep2475(t *testing.T) {
	calls := captureLeadAutowake(t)
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	gateSrc, err := filepath.Abs(filepath.Join("..", "contrib", "gate"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gateSrc, filepath.Join(e.dataDir, "gate")); err != nil {
		t.Fatal(err)
	}
	e.productPyBin.Store(t.TempDir())
	boardDir := t.TempDir()
	e.SetTeam(boardDir, "lead", true)
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 61, What: "交活提速第一项", Short: "交活提速", Status: "在做", Chat: "room:main", Dispatcher: "lead"},
		teamTaskBoardItem{ID: 64, What: "无关的活", Short: "无关的活", Status: "在做", Chat: "room:main", Dispatcher: "lead"},
	)
	run := func(args ...string) string {
		t.Helper()
		out, err := e.runLeadScript("room:main", "board", args...)
		if err != nil {
			t.Fatalf("board %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	goal := "长程目标：你接着优化一项，goal"
	if got := run("goal", goal, "--short", "流程加速", "--depends-on", "61"); !strings.HasPrefix(got, "#65 长程目标") {
		t.Fatalf("goal printed %q", got)
	}
	if out := run("list"); !strings.Contains(out, "当前一步 #61") {
		t.Fatalf("list does not show the current step:\n%s", out)
	}
	run("accepted", "61")
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 1 || (*calls)[0].board != 65 || !strings.Contains((*calls)[0].prompt, "[长程目标下一步]") ||
		!strings.Contains((*calls)[0].prompt, goal) || !strings.Contains((*calls)[0].prompt, "--goal 65") ||
		!strings.Contains((*calls)[0].prompt, "连着两步量不出进展") || !strings.Contains((*calls)[0].prompt, "board pause 65") {
		t.Fatalf("step #61 accepted, #64 still running: want one goal wake for #65 with the goal words, got %+v", *calls)
	}
	t.Logf("wake: %s → %s", (*calls)[0].desc, (*calls)[0].prompt)
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 1 {
		t.Fatalf("rescan woke again: %+v", *calls)
	}
	// next step handed out: the lead (ws-handoff --goal 65) points the goal at it
	if got := run("add", "交活提速第二项", "-", "在做", "lead", "--short", "交活提速二"); got != "#66" {
		t.Fatalf("add printed %q", got)
	}
	run("depends", "65", "66")
	if it := boardItemOf(t, boardDir, 65); len(it.GoalSteps) != 2 || it.GoalSteps[1] != 66 {
		t.Fatalf("goal steps not kept: %s", readBoardLine(t, boardDir, 65))
	}
	run("accepted", "66")
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 2 || !strings.Contains((*calls)[1].prompt, "#66") {
		t.Fatalf("second step accepted: want a second goal wake, got %+v", *calls)
	}
	run("done", "65", "0")
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 2 {
		t.Fatalf("goal done: no more wakes, got %+v", *calls)
	}
}
