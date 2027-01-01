package core

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGoalSplitStepStageRecovery(t *testing.T) {
	engine, platform, store, step := heldFixture(t)
	engine.agent = &acceptRestoreAgent{defaultModel: "worker", models: []ModelOption{{Name: "worker"}, {Name: "judge"}}}
	SetDispatchTiers(engine, "worker", "judge", "", "worker")
	now := time.Now()
	step.StepGoal, step.GoalVersion, step.ClosureOriginal = 2, 1, "## 验收标准\n取证\n未验边界"
	step.WS, step.WSWas, step.Reviewer = "", "discord:ws1", engine.name
	step.Bound, step.ReturnedAt = now.Add(-time.Minute).Format(time.RFC3339Nano), now
	group := teamTaskBoardItem{ID: 2, Goal: true, WholeTask: true, Chat: step.Chat, GoalSteps: []int{46, 47}, DependsOn: []int{46, 47}, ClosureOriginal: "整件核验"}
	root := teamTaskBoardItem{ID: 1, Goal: true, Chat: step.Chat, GoalSteps: []int{2, 46, 47}, DependsOn: []int{2, 46, 47}, ClosureOriginal: "总目标", GoalVersion: 2}
	stage := &pendingReport{Board: step.ID, Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: step.WSWas, Held: true, Batch: true, HeldBound: step.Bound, Kind: "report", Body: acceptBody, WorkModel: "worker", PassedBy: engine.name, Verdict: "已核实阶段", CreatedAt: now.Add(-time.Second), DeliveredAt: now, GoalPending: true}
	stage.Key = reportKey(stage.Platform, stage.Chat, stage.Workspace, stage.Kind+"\x00"+step.Bound, step.ID, stage.Body)
	root.Milestones = &milestonePlan{Version: 5, Reports: []string{stage.Key}, Items: []milestoneItem{{ID: 1, Target: 1, Op: "bool"}}}
	writeReviewBoard(t, engine, root, group, *step)
	stage.Closure = newGoalReceipt(engine, &root, stage)
	stage.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1", "整体"}, Stages: map[string]string{"R1": "已有证据"}, Remaining: "整体"}
	stage.Closure.Reviewer, stage.Closure.Coverage = "judge", stage.Verdict
	if postedStepStage(engine, stage, step) {
		t.Fatal("missing posted archive accepted")
	}
	if err := saveGoalReceipt(engine.team.dir, *stage.Closure); err != nil {
		t.Fatal(err)
	}
	if added, err := engine.rememberReportErr(stage); !added || err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*teamTaskBoardItem){func(item *teamTaskBoardItem) { item.GoalVersion++ }, func(item *teamTaskBoardItem) { item.Bound = "old" }, func(item *teamTaskBoardItem) { item.ReturnedAt = time.Time{} }, func(item *teamTaskBoardItem) { item.UserPaused = true }} {
		stale := *step
		change(&stale)
		if postedStepStage(engine, stage, &stale) {
			t.Fatal("stale stage reused")
		}
	}
	for _, rows := range [][]teamTaskBoardItem{{root, group, *step}, {group, root, *step}} {
		writeReviewBoard(t, engine, rows...)
		own := newGoalReceipt(engine, step, stage)
		if own.Board != step.ID || own.MilestoneGoal != root.ID || own.Original != step.ClosureOriginal || newGoalReceipt(engine, &group, stage).Board != group.ID {
			t.Fatalf("step and whole review scopes conflated: %+v", own)
		}
	}
	engine.recoverPendingReports(false)
	engine.recoverPendingReports(true)
	review := engine.heldReportFor(step.ID)
	if review == nil || review.StageReport != stage.Key || review.Closure.Reviewer != "" || review.Closure.MilestoneGoal != 0 || len(store.List()) != 1 || finalGoalReady(engine.team.dir, step) {
		t.Fatalf("expected exactly one unsigned step review: %+v", review)
	}
	engine.noteScheduledTurn(review.JobID, step.Chat)
	engine.setTurnModel(step.Chat, "judge")
	decision := &goalDecision{Result: "final", Required: []string{"R1", "R2"}, Stages: map[string]string{"R1": "取证完成"}}
	if checkGoalDecision(engine, review, engine.name, step.Chat, "已核实", "", decision) == nil {
		t.Fatal("partial stage counted as final")
	}
	decision.Stages["R2"] = "未验范围已核实"
	if err := checkGoalDecision(engine, review, engine.name, step.Chat, "已核实", "", decision); err != nil {
		t.Fatal(err)
	}
	if err := storeGoalDecision(engine, review); err != nil {
		t.Fatal(err)
	}
	if err := engine.deliverHeldReport(review.Key, "已核实", false); err != nil {
		t.Fatal(err)
	}
	if len(platform.sentTo(step.Chat)) != 0 || len(engine.boardItemByID(root.ID).Milestones.Reports) != 1 || finalGoalReady(engine.team.dir, &root) {
		t.Fatal("supplement replayed the post, counted progress again or closed the parent")
	}
}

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
	recoverGoalReview(engine, *report, false)
	item.UserPaused, item.Bound = false, "round-2"
	writeReviewBoard(t, engine, *item)
	recoverGoalReview(engine, *report, false)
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
	if len(jobs) != 1 || jobs[0].ID != report.JobID || jobs[0].ReportID != report.Key || jobs[0].Model != "judge" || !jobs[0].OwnerOnly || staleGoalReview(engine, jobs[0]) {
		t.Fatalf("expected one bound independent review: %+v", jobs)
	}
	if saved := engine.heldReportFor(item.ID); saved.Exception != "" || saved.ReviewRetryAt.IsZero() || saved.Closure.Reviewer != "" || len(platform.sentTo(item.Chat)) != 0 {
		t.Fatal("recovery published a result, signed a receipt or failed to record the retry")
	}
	item.UserPaused = true
	writeReviewBoard(t, engine, *item)
	if !staleGoalReview(engine, jobs[0]) {
		t.Fatal("queued review survived a user pause")
	}
}

func TestGoalReviewHandoverAfterRecovery(t *testing.T) {
	engine, platform, store, item := heldFixture(t)
	engine.agent = &acceptRestoreAgent{defaultModel: "worker", models: []ModelOption{{Name: "worker"}, {Name: "judge"}}}
	SetDispatchTiers(engine, "worker", "judge", "", "worker")
	item.ClosureOriginal, item.GoalVersion, item.Bound = "原始要求", 1, "binding"
	writeReviewBoard(t, engine, *item)
	old := &pendingReport{Key: "handover", JobID: "retired", Board: item.ID, Held: true, HeldBound: item.Bound, Platform: "discord", Chat: "chat1", CreatedAt: time.Now(), ReviewRetryAt: time.Now()}
	old.Closure = newGoalReceipt(engine, item, old)
	if added, err := engine.rememberReportErr(old); err != nil || !added {
		t.Fatal(err)
	}
	prior := &TimerJob{ID: old.JobID, Project: engine.name, ReportID: old.Key, SessionKey: item.Chat, OwnerOnly: true, ReplyBoard: item.ID}
	if err := store.Add(prior); err != nil {
		t.Fatal(err)
	}
	store.MarkFired(prior.ID, nil)
	if !engine.timerWillRerun(prior.ID) {
		t.Fatal("journal would replay the retiring review as an ordinary turn")
	}
	before := engine.heldReportFor(item.ID)
	engine.recoverPendingReports(false)
	current := engine.heldReportFor(item.ID)
	fresh := store.Get(current.JobID)
	if fresh == nil || fresh.ID == prior.ID || fresh.Model != "judge" || !staleGoalReview(engine, prior) || staleGoalReview(engine, fresh) {
		t.Fatalf("missing fresh independent review: %+v", fresh)
	}
	finishGoalReviewTurn(engine, prior)
	if storeGoalDecision(engine, before) == nil || engine.heldReportFor(item.ID).Exception != "" {
		t.Fatal("old turn affected the replacement")
	}
	engine.noteScheduledTurn(prior.ID, item.Chat)
	decision := &goalDecision{Result: "final", Required: []string{"R1"}, Stages: map[string]string{"R1": "实测"}}
	check := func() error {
		return checkGoalDecision(engine, current, engine.name, item.Chat, "实测", "", decision)
	}
	if check() == nil {
		t.Fatal("retired job approved the handback")
	}
	engine.noteScheduledTurn(fresh.ID, item.Chat)
	if check() == nil {
		t.Fatal("worker approved the handback")
	}
	engine.setTurnModel(item.Chat, fresh.Model)
	if err := check(); err != nil {
		t.Fatal(err)
	}
	finishGoalReviewTurn(engine, fresh)
	store.MarkFired(fresh.ID, nil)
	engine.recoverPendingReports(true)
	assertHeldReportException(t, engine, item.ID, "acceptance_no_verdict")
	if len(inboxReports([]*Engine{engine})) != 1 || len(store.List()) != 2 || len(platform.sentTo(item.Chat)) != 0 {
		t.Fatal("missing verdict must be visible, without a retry loop or result post")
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
	report := &pendingReport{Board: item.ID, Key: "first", JobID: "review", Platform: "room", Chat: "main", HeldBound: item.Bound, Headline: "开发版日历已完成，尚未上线。"}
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
	decision.Result, decision.NextAction, decision.Remaining = "stage", "deploy", "上线可用"
	if err := check(); err != nil {
		t.Fatal(err)
	}
	if err := saveGoalReceipt(engine.team.dir, *report.Closure); err != nil {
		t.Fatal(err)
	}
	if finalGoalReady(engine.team.dir, &item) {
		t.Fatal("phase closed the goal")
	}
	decision.Result, decision.NextAction, decision.Remaining, decision.Stages["R2"] = "final", "", "", "已从日历入口创建日程"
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
