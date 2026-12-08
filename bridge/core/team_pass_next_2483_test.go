package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #2483: after ws-pass the same turn hands out the next step instead of ending with NO_REPLY.
func TestPassNextLine2483(t *testing.T) {
	goal := &teamTaskBoardItem{ID: 90, What: "长程目标：流程加速一直优化下去", Goal: true, GoalSteps: []int{91, 92}}
	got := leadAcceptPrompt(t.TempDir(), "<#1>", "橘", "[report] #92 背景：x", 92, "", "", "", "", 0, false, goal)
	for _, want := range []string{"放行后这一轮接着派下一棒", "长程目标 #90", "--goal 90", "流程加速一直优化下去"} {
		if !strings.Contains(got, want) {
			t.Fatalf("goal step prompt lacks %q:\n%s", want, got)
		}
	}
	t.Log("goal step accept prompt tail:\n" + got[strings.Index(got, "二选一"):])
	if strings.Contains(got, "放行后回 NO_REPLY") {
		t.Fatalf("still ends the pass silently:\n%s", got)
	}
	plain := leadAcceptPrompt(t.TempDir(), "<#1>", "橘", "[report] #93 背景：x", 93, "", "", "", "", 0, false, nil)
	if !strings.Contains(plain, "ws-handoff --follow 93") || !strings.Contains(plain, "没写下一步才回 NO_REPLY") {
		t.Fatalf("plain item prompt lacks next-step dispatch:\n%s", plain)
	}
	items := []teamTaskBoardItem{{ID: 1}, *goal}
	if g := goalOfStepIn(items, 92); g == nil || g.ID != 90 {
		t.Fatalf("goalOfStepIn(92) = %v", g)
	}
	if g := goalOfStepIn(items, 93); g != nil {
		t.Fatalf("goalOfStepIn(93) = %v, want nil", g)
	}
}

// The goal wake arrives after the pass turn: it must not hand the step out twice.
func TestGoalStepPromptDedup2483(t *testing.T) {
	it := teamTaskBoardItem{ID: 90, What: "目标", Goal: true, DependsOn: []int{92}, GoalSteps: []int{91, 92}}
	p := goalStepPrompt(it)
	t.Log("goal wake:\n" + p)
	if !strings.Contains(p, "已不是 #92") || !strings.Contains(p, "NO_REPLY") || !strings.Contains(p, "这一轮就派下一步") {
		t.Fatalf("dedup line missing:\n%s", p)
	}
}

// The goal wake sat queued after the acceptance turn already dispatched the next step: skip it.
func TestGoalWakeSkippedWhenNextStepOut(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{team: &teamState{dir: dir, name: "lead", seen: map[string]*teamSession{}}}
	job := &TimerJob{Description: "长程目标下一步 #90", ReplyBoard: 90}
	write := func(name string, lines ...string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("board-done.jsonl", `{"id":92}`)
	write("board.jsonl", `{"id":90,"goal":true,"depends_on":[92]}`)
	if _, why := goalWakeSuperseded(e, job); why != "" {
		t.Fatal("next step not dispatched: wake must go ahead")
	}
	write("board.jsonl", `{"id":90,"goal":true,"depends_on":[93]}`, `{"id":93}`)
	if step, why := goalWakeSuperseded(e, job); why != "next_step_out" || step != 93 {
		t.Fatalf("next step #93 is out: want skip, got %d %q", step, why)
	}
	// the whole goal is closed: its row is gone from the board
	write("board.jsonl", `{"id":93}`)
	if _, why := goalWakeSuperseded(e, job); why != "goal_closed" {
		t.Fatalf("goal done: want goal_closed, got %q", why)
	}
	// paused goal: the wake is skipped too
	write("board.jsonl", `{"id":90,"goal":true,"depends_on":[92],"paused":"user"}`)
	if _, why := goalWakeSuperseded(e, job); why != "goal_closed" {
		t.Fatalf("goal paused: want goal_closed, got %q", why)
	}
}
