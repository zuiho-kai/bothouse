package core

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// A report is free text: it is held for the lead as written, the lead's wake names
// the task file and the two th commands and nothing of the old path, and th ok posts it.
func TestThinExitHeldOnceAndPassed(t *testing.T) {
	e, p, store, item := heldFixture(t)
	body := "#46 接口改好了，三条验收都过\n1 列表接口返回分页：curl 输出见 /tmp/out.txt\n2 单测过\n偏离：无"
	if got := forwardThinExit(e, e.ctx, p, exitWSKey, body, item); got != "" {
		t.Fatalf("thin exit posted directly: %q", got)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("thin report reached the user before acceptance: %q", got)
	}
	rec := e.heldReportFor(46)
	if rec == nil || !rec.Held || rec.Body != body {
		t.Fatalf("no held record of the report as written: %+v", rec)
	}
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("lead wakes = %d, want one acceptance", len(jobs))
	}
	for _, want := range []string{leadAcceptMark, "/tmp/notes-46.md", "验收标准", "接口改好了", "th ok 46", "th no 46"} {
		if !strings.Contains(jobs[0].Prompt, want) {
			t.Fatalf("thin lead prompt misses %q:\n%s", want, jobs[0].Prompt)
		}
	}
	for _, old := range []string{"对题检查", "判官"} {
		if strings.Contains(jobs[0].Prompt, old) {
			t.Fatalf("thin lead prompt carries the old path's %q:\n%s", old, jobs[0].Prompt)
		}
	}
	// a second copy of the same handback does not wake the lead again
	forwardThinExit(e, e.ctx, p, exitWSKey, body, item)
	if n := len(store.List()); n != 1 {
		t.Fatalf("second copy woke the lead again: %d jobs", n)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：分页做到了，curl 输出在 /tmp/out.txt；单测过"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	got := p.sentTo("discord:chat1")
	if len(got) == 0 || !strings.Contains(strings.Join(got, "\n"), "接口改好了") {
		t.Fatalf("passed thin report not posted: %q", got)
	}
}

// A step of a long-running goal: the acceptance wake carries the goal's words and the next-step command.
func TestThinAcceptPromptCarriesGoal(t *testing.T) {
	item := &teamTaskBoardItem{ID: 7, Where: "/tmp/t.md"}
	goal := &teamTaskBoardItem{ID: 3, What: "长程目标：把召回做到九成", Goal: true}
	got := thinAcceptPrompt(t.TempDir(), "工作区1", "橘", "#7 做完了", "", item, goal, false, false)
	for _, want := range []string{"把召回做到九成", "th give --goal 3", "board done 3 0"} {
		if !strings.Contains(got, want) {
			t.Fatalf("goal step prompt misses %q:\n%s", want, got)
		}
	}
	if next := goalStepPrompt(teamTaskBoardItem{ID: 3, What: goal.What, Goal: true, DependsOn: []int{7}}); !strings.Contains(next, "th give 交活时带 --goal 3") {
		t.Fatalf("thin goal's next-step wake points at the old path:\n%s", next)
	}
}

func TestThinAcceptPromptChecksOnlyFinalProducts(t *testing.T) {
	item := &teamTaskBoardItem{ID: 7, Where: "/tmp/t.md"}
	for _, sample := range []struct {
		body    string
		waiting bool
		check   bool
	}{
		{"成品：`/tmp/result.html`", false, true},
		{"成品：`/tmp/result.html`", true, false},
		{"证据：`/tmp/result.html`", false, false},
	} {
		prompt := thinAcceptPrompt(t.TempDir(), "工作区1", "橘", sample.body, "", item, nil, sample.waiting, false)
		if strings.Contains(prompt, "核对事实出处") != sample.check {
			t.Fatalf("unexpected product check for %+v: %s", sample, prompt)
		}
	}
}

func TestThinExitAttachesPRSkippedNoteWithoutBlocking(t *testing.T) {
	orig := reportPRChecks
	reportPRChecks = func(_ context.Context, _ string) ([]prCheck, error) {
		return []prCheck{
			{Name: "changes", Bucket: "pass"},
			{Name: "bridge-go", Bucket: "skipping"},
			{Name: "bridge-checks", Bucket: "skipping"},
		}, nil
	}
	t.Cleanup(func() { reportPRChecks = orig })

	e, p, store, item := heldFixture(t)
	body := "#46 已提交 https://github.com/zuiho-kai/bothouse/pull/3172"
	if probs := prCheckProblems(e.ctx, body); len(probs) != 0 {
		t.Fatalf("skipped checks should not block precheck: %v", probs)
	}
	forwardThinExit(e, e.ctx, p, exitWSKey, body, item)
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("lead wakes = %d, want 1", len(jobs))
	}
	if !strings.Contains(jobs[0].Prompt, "有跳过检查（bridge-go、bridge-checks）") {
		t.Fatalf("lead wake missing skipped checks note:\n%s", jobs[0].Prompt)
	}
}
