package core

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGoalDispatchTierReviewRecovery(t *testing.T) {
	engine, platform, store, item := heldFixture(t)
	agent := &acceptRestoreAgent{defaultModel: "worker", models: []ModelOption{{Name: "worker", Alias: "same"}, {Name: "unconfigured"}}}
	engine.agent = agent
	SetDispatchTiers(engine, "worker", "judge", "", "same")
	item.ClosureOriginal, item.GoalVersion, item.Bound = "原始要求", 1, "round-1"
	writeReviewBoard(t, engine, *item)
	holdForTest(t, engine, platform, item, "")
	assertHeldReportException(t, engine, item.ID, "acceptance_unavailable")
	report := engine.heldReportFor(item.ID)
	if report == nil || report.Closure == nil || len(store.List()) != 0 {
		t.Fatal("an alias or an unconfigured model accepted the work")
	}
	agent.models = append(agent.models, ModelOption{Name: "judge"})
	item.UserPaused = true
	writeReviewBoard(t, engine, *item)
	engine.recoverGoalReview(*report, false)
	item.UserPaused, item.Bound = false, "round-2"
	writeReviewBoard(t, engine, *item)
	engine.recoverGoalReview(*report, false)
	if len(store.List()) != 0 {
		t.Fatal("paused or replaced handoff was awakened")
	}
	item.Bound = report.HeldBound
	writeReviewBoard(t, engine, *item)
	var sweeps sync.WaitGroup
	for range 4 {
		sweeps.Add(1)
		go func() { defer sweeps.Done(); engine.recoverPendingReports(false) }()
	}
	sweeps.Wait()
	engine.recoverPendingReports(true)
	jobs := store.List()
	if len(jobs) != 1 || jobs[0].ID != report.JobID || jobs[0].ReportID != report.Key || jobs[0].Model != "judge" || !jobs[0].OwnerOnly || engine.staleGoalReview(jobs[0]) {
		t.Fatalf("expected one bound independent review: %+v", jobs)
	}
	if saved := engine.heldReportFor(item.ID); saved.Exception != "" || saved.ReviewRetryAt.IsZero() || saved.Closure.Reviewer != "" || len(platform.sentTo(item.Chat)) != 0 {
		t.Fatal("recovery published a result, signed a receipt or failed to record the retry")
	}
	item.UserPaused = true
	writeReviewBoard(t, engine, *item)
	if !engine.staleGoalReview(jobs[0]) {
		t.Fatal("queued review survived a user pause")
	}
}

func TestGoalPriorWaitDoesNotBlockNewBinding(t *testing.T) {
	item := teamTaskBoardItem{Bound: "2026-01-03T00:00:01Z", PausedAt: "2026-01-03T00:00:00Z", WaitUntil: 1900000000}
	if goalBlocked(&item) {
		t.Fatal("a previous pause still blocks the new review")
	}
	item.UserPaused = true
	if !goalBlocked(&item) {
		t.Fatal("explicit user pause ignored")
	}
	item.UserPaused = false
	for _, stamp := range []string{"", "unknown", item.Bound, "2026-01-03T00:00:02Z"} {
		item.PausedAt = stamp
		if !goalBlocked(&item) {
			t.Fatalf("current or ambiguous wait ignored: %q", stamp)
		}
	}
}

func TestGoalLostReviewKeepsPendingException(t *testing.T) {
	engine, platform, _, item := heldFixture(t)
	item.ClosureOriginal = "目标需在真实入口验收"
	item.GoalVersion = 1
	writeReviewBoard(t, engine, *item)
	report := &pendingReport{Key: "missing-review", JobID: "lost", Board: item.ID, Held: true, Platform: "discord", Chat: "chat1", CreatedAt: time.Now().Add(-2 * leadAcceptTimeout)}
	report.Closure = newGoalReceipt(engine, item, report)
	if ok, err := engine.rememberReportErr(report); !ok || err != nil {
		t.Fatal(err)
	}
	engine.recoverPendingReports(true)
	engine.recoverPendingReports(true)
	assertHeldReportException(t, engine, item.ID, "acceptance_timeout")
	if len(platform.sentTo("discord:chat1")) != 0 || len(inboxReports([]*Engine{engine})) != 1 {
		t.Fatal("lost review must raise one exception without publishing a result")
	}
}

func TestGoalIndependentAcceptance(t *testing.T) {
	engine := NewEngine("lead", &acceptRestoreAgent{defaultModel: "judge"}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(engine.cancel)
	engine.SetDataDir(t.TempDir())
	engine.SetTeam(t.TempDir(), "lead", true)
	item := teamTaskBoardItem{ID: 47, Bound: "a", GoalVersion: 1, ClosureOriginal: "## 验收标准\n### 交付\n开发日历\n上线可用\n## 停止条件\n待授权暂停"}
	writeReviewBoard(t, engine, item)
	report := &pendingReport{Board: item.ID, Key: "first", JobID: "review", Platform: "room", Chat: "main", HeldBound: item.Bound}
	report.Closure = newGoalReceipt(engine, &item, report)
	engine.noteScheduledTurn(report.JobID, "room:main")
	decision := goalDecision{Result: "final", Required: []string{"R1"}, Stages: map[string]string{"R1": "开发版"}}
	check := func() error {
		return checkGoalDecision(engine, report, "lead", "room:main", "逐条核实", "", &decision)
	}
	if err := check(); err == nil {
		t.Fatal("worker approved own result")
	}
	report.Closure.Worker = "developer"
	if err := check(); err == nil {
		t.Fatal("first review dropped original requirement")
	}
	decision.Required = append(decision.Required, "R2")
	if err := check(); err == nil {
		t.Fatal("missing evidence accepted")
	}
	decision.Result, decision.Remaining = "stage", "上线可用"
	if err := check(); err != nil {
		t.Fatal(err)
	}
	if err := saveGoalReceipt(engine.team.dir, *report.Closure); err != nil {
		t.Fatal(err)
	}
	if finalGoalReady(engine.team.dir, &item) {
		t.Fatal("phase closed the goal")
	}
	decision.Result, decision.Remaining, decision.Stages["R2"] = "final", "", "已从日历入口创建日程"
	if err := check(); err != nil {
		t.Fatal(err)
	}
	if err := saveGoalReceipt(engine.team.dir, *report.Closure); err != nil || !finalGoalReady(engine.team.dir, &item) {
		t.Fatalf("complete evidence rejected: %v", err)
	}
	item.GoalVersion++
	if finalGoalReady(engine.team.dir, &item) || protectedGoal(&teamTaskBoardItem{ID: 48}) {
		t.Fatal("outdated receipt or ordinary task treated as a current goal")
	}
}

func TestGoalRecoverPostedStageOnce(t *testing.T) {
	dir, board := t.TempDir(), t.TempDir()
	restart := func() *Engine {
		engine := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
		t.Cleanup(engine.cancel)
		engine.SetDataDir(dir)
		engine.SetTeam(board, "lead", true)
		return engine
	}
	engine := restart()
	item := teamTaskBoardItem{ID: 47, ClosureOriginal: "实际可用", Bound: "one", UserPaused: true, GoalVersion: 1}
	writeReviewBoard(t, engine, item)
	report := &pendingReport{Key: "one", Board: 47, HeldBound: item.Bound, Held: true, GoalPending: true, DeliveredAt: time.Now()}
	report.Closure = newGoalReceipt(engine, &item, report)
	report.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1", "开发"}, Stages: map[string]string{"开发": "隔离版"}, Remaining: "实际可用"}
	report.Closure.Worker, report.Closure.Reviewer, report.Closure.Coverage = "worker", "judge", "已开发"
	if ok, err := engine.rememberReportErr(report); !ok || err != nil {
		t.Fatal(err)
	}
	restart().recoverPendingReports(false)
	if proof, err := readGoalReceipt(board, item.ID); err != nil || proof != nil {
		t.Fatalf("paused goal advanced: %v %v", proof, err)
	}
	item.UserPaused = false
	writeReviewBoard(t, engine, item)
	restart().recoverPendingReports(false)
	restart().recoverPendingReports(false)
	if err := applyGoalReport(engine, report); err != nil {
		t.Fatal(err)
	}
	if err := followTransaction(board, func(book followBook) bool {
		record := book[item.ID]
		if record == nil || len(record.Seen) != 1 || record.Due.IsZero() || !strings.Contains(record.Reason, "th again 47") {
			t.Fatalf("expected one continuation: %+v", record)
		}
		return false
	}); err != nil {
		t.Fatal(err)
	}
}
