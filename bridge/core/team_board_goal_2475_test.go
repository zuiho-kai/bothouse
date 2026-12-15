package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestReadyStepKeepsSnapshotUntilGuardedBind(t *testing.T) {
	engine := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(engine.cancel)
	engine.SetDataDir(t.TempDir())
	engine.SetTeam(t.TempDir(), "lead", true)
	step := teamTaskBoardItem{ID: 3, Chat: "room:main", StepGoal: 2, StepPending: true, Status: "待空位"}
	writeReviewBoard(t, engine, step)
	if err := engine.ClaimTeamWorkspaceTask(step.Chat, "ws1", "工作区1", "", "prepare", step.ID); err != nil {
		t.Fatal(err)
	}
	if got := engine.boardItemByID(step.ID); got == nil || got.WS != "" || got.Bound != "" || got.Status != step.Status || !got.StepPending {
		t.Fatalf("claim consumed pending step before dependency check: %+v", got)
	}
}

func TestReadyStepsOnlyWakeForExplicitLiveGoal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a shell fixture")
	}
	engine := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(engine.cancel)
	engine.SetDataDir(t.TempDir())
	engine.SetTeam(t.TempDir(), "lead", true)
	bin := filepath.Join(engine.dataDir, "collaboration", "runtime", "lead")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "th"), []byte("#!/bin/sh\necho \"$CC_SESSION_KEY $1\" >> calls\n"), 0700); err != nil {
		t.Fatal(err)
	}
	root := teamTaskBoardItem{ID: 2, Goal: true, WholeTask: true, Chat: "room:main", GoalSteps: []int{1, 3, 4}, SplitAnchor: 1}
	wait := teamTaskBoardItem{ID: 1, Paused: "now", Chat: root.Chat, PauseWhy: "待答复"}
	step := teamTaskBoardItem{ID: 3, StepPending: true, StepGoal: 2, Chat: root.Chat}
	check := func(want bool) {
		t.Helper()
		outer := teamTaskBoardItem{ID: 5, Goal: true, Chat: root.Chat, GoalSteps: []int{2, 3}}
		if dispatchReadySteps(engine, []teamTaskBoardItem{outer, root, wait, step}) != want {
			t.Fatalf("root=%+v wait=%+v step=%+v", root, wait, step)
		}
	}
	check(false)
	step.DependsOn = []int{1}
	check(false)
	step.DependsOn = []int{}
	root.UserPaused = true
	check(false)
	root.UserPaused, wait.Halted = false, true
	check(false)
	wait.Halted = false
	check(true)
	step.StepPending = false
	check(false)
	if body, err := os.ReadFile(filepath.Join(engine.dataDir, "calls")); err != nil || string(body) != "room:main ready\n" {
		t.Fatalf("expected one ready pass, got %q (%v)", body, err)
	}
}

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
	// next step handed out: the lead (th give --goal 65) points the goal at it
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
	// #66 reopened under its own number (th again on a closed task): closing it again wakes again.
	done := filepath.Join(boardDir, "board-done.jsonl")
	raw, err := os.ReadFile(done)
	if err != nil {
		t.Fatal(err)
	}
	var kept, reopened []string
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row struct {
			ID int `json:"id"`
		}
		if json.Unmarshal([]byte(l), &row); row.ID == 66 {
			reopened = append(reopened, l)
		} else {
			kept = append(kept, l)
		}
	}
	open, _ := os.ReadFile(filepath.Join(boardDir, "board.jsonl"))
	writeTaskBoard(t, boardDir, "board-done.jsonl", strings.Join(kept, "\n")+"\n")
	writeTaskBoard(t, boardDir, "board.jsonl", string(open)+strings.Join(reopened, "\n")+"\n")
	e.updateTeamChatStates(time.Now())
	run("accepted", "66")
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 3 {
		t.Fatalf("reopened step accepted again: want a third goal wake, got %+v", *calls)
	}
	root := boardItemOf(t, boardDir, 65)
	if err := saveGoalReceipt(boardDir, goalReceipt{Board: 65, Original: goal, Version: root.GoalVersion, Bound: root.Bound, Deps: root.DependsOn,
		Worker: "developer", Reviewer: "judge", Report: "sample", Coverage: "核实完成",
		goalDecision: goalDecision{Result: "final", Required: []string{"目标"}, Stages: map[string]string{"目标": "实测达成"}}}); err != nil {
		t.Fatal(err)
	}
	run("done", "65", "0")
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 3 {
		t.Fatalf("goal done: no more wakes, got %+v", *calls)
	}
}
