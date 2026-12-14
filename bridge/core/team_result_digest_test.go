package core

import (
	"strings"
	"testing"
	"time"
)

func TestResultDigestSharedOutcome(t *testing.T) {
	engine, platform := reportFixture(t)
	dest := resultDestination{engine: engine, chat: "discord:chat1"}
	for _, fail := range []bool{true, false} {
		first := resultNotice{46, "first", make(chan error, 1)}
		second := resultNotice{47, "second", make(chan error, 1)}
		window := resultWindow{pending: map[resultDestination][]resultNotice{dest: {first, second}}, interval: time.Second}
		if fail {
			platform.failSends = 1
		}
		window.flush(engine.ctx, platform, dest.chat, dest)
		for _, entry := range []resultNotice{first, second} {
			if err := <-entry.finished; (err != nil) != fail {
				t.Fatalf("board %d received %v, fail=%v", entry.board, err, fail)
			}
		}
	}
	if got := platform.sentTo(dest.chat); len(got) != 1 || !strings.Contains(got[0], "first\n\nsecond") {
		t.Fatalf("unexpected results: %v", got)
	}
}

func TestScheduledRecapPreservesNewContent(t *testing.T) {
	engine, _ := reportFixture(t)
	job := &TimerJob{ReportID: "finished"}
	recap := "【结论】修好并上线了。\n【要紧吗】不急。\n【接下来】继续观察。\n【要你做的】不用。"
	if holdScheduledRecap(engine, job, recap) {
		t.Fatal("held before delivery")
	}
	engine.loadReportsLocked()[job.ReportID] = &pendingReport{Held: true, DeliveredAt: time.Now(), Verdict: "ok"}
	footer := "\n\n*agent · out 10 · in 20 · ctx 14%*"
	if !holdScheduledRecap(engine, job, recap+footer) {
		t.Fatal("repeated delivery with footer")
	}
	for _, extra := range []string{"新的结果已经出来了。", "\n\n另附完整清单。", "\n请确认？"} {
		if holdScheduledRecap(engine, job, "我验过。"+recap+extra+footer) {
			t.Fatalf("held additional content %q", extra)
		}
	}
}

func TestOnlyInternalRecoveryIsMuted(t *testing.T) {
	job := &TimerJob{Prompt: "[整体跟踪] 本频道这一轮有两件活"}
	for _, text := range []string{"没有新结论。", "已退回返工。", "【要紧吗】不急。\n【接下来】继续处理。\n【要你做的】不用。"} {
		if !holdScheduledRecap(nil, job, text) {
			t.Fatalf("unnecessary update: %s", text)
		}
	}
	for _, text := range []string{"【要紧吗】不急。\n【接下来】发生故障。\n【要你做的】不用。", "请确认是否发布？", "这是约好的清单。第一项。第二项。第三项。"} {
		if holdScheduledRecap(nil, job, text) {
			t.Fatalf("important update held: %s", text)
		}
	}
	if holdScheduledRecap(nil, &TimerJob{Prompt: "提醒我说一切正常"}, "一切正常。") {
		t.Fatal("explicit reminder suppressed")
	}
}
