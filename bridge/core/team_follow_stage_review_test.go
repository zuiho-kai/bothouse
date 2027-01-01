package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func seedStageFollowReport(t *testing.T, r *followRig, step teamTaskBoardItem, workerBot, remaining, nextAction string) {
	t.Helper()
	lead := r.roles[r.lead]
	receipt := &goalReceipt{
		Board:    step.ID,
		Version:  step.GoalVersion,
		Bound:    step.Bound,
		Original: step.ClosureOriginal,
		Worker:   "model-author",
		Reviewer: "model-judge",
		Report:   "stage-delivered-" + step.Bound,
		Coverage: "阶段验收通过",
		goalDecision: goalDecision{
			Result:     "stage",
			NextAction: nextAction,
			Required:   []string{"代码修复"},
			Stages:     map[string]string{"代码修复": "隔离测试通过"},
			Remaining:  remaining,
		},
	}
	if swapVerifyActive(&step) {
		receipt.SwapBoard = step.ID
		receipt.SwapFixCommit = strings.TrimSpace(step.FixCommit)
		receipt.SwapCount = step.SwapCount
	}
	rec := &pendingReport{
		Key:       "stage-report-" + step.Bound,
		Platform:  "room",
		Chat:      "main",
		Workspace: "room:ws1",
		Bot:       workerBot,
		Board:     step.ID,
		HeldBound: step.Bound,
		Closure:   receipt,
	}
	if err := applyGoalReport(lead, rec); err != nil {
		t.Fatalf("applyGoalReport: %v", err)
	}
}

func TestStageReleaseUnderGoalDispatchesNonAuthorReviewAndResumesLead(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	goal := teamTaskBoardItem{
		ID: 100, What: "长程目标", Short: "长程目标", Status: "长程目标",
		Chat: "room:main", SK: "room:main", Dispatcher: "lead",
		Goal: true, WholeTask: true, GoalOwner: "lead", GoalVersion: 1,
		DependsOn: []int{101}, GoalSteps: []int{101},
	}
	step := teamTaskBoardItem{
		ID: 101, What: "修复模块逻辑", Short: "修复模块逻辑", Status: "已交回",
		Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
		Bound: "b101", ClosureOriginal: "修复模块逻辑并完成只读复审", GoalVersion: 1,
		ReturnedAt: r.base.Add(-5 * time.Minute),
	}
	r.board(goal, step)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "待非作者只读复审通过后合入", "non_author_review")

	// followPass must process the stage-released step under the parent goal and dispatch to non-author reviewerA.
	r.pass(1)
	jobs := r.reviews()
	if len(jobs) != 1 {
		t.Fatalf("want 1 non-author review job after stage release, got %d: %+v", len(jobs), jobs)
	}
	reviewJob := jobs[0]
	if reviewJob.ReplyBoard != 101 {
		t.Fatalf("review ReplyBoard = %d, want 101", reviewJob.ReplyBoard)
	}
	if reviewJob.Project != "reviewerA" {
		t.Fatalf("review Project = %q, want non-author reviewerA", reviewJob.Project)
	}
	if !strings.Contains(reviewJob.Prompt, "非作者") {
		t.Fatalf("review Prompt missing non-author instructions: %q", reviewJob.Prompt)
	}
	// Guard must accept and claim the step job instead of dropping it as superseded against the parent goal.
	if followSuperseded(r.roles["reviewerA"], reviewJob, true) {
		t.Fatal("stage review job for step under goal must not be treated as superseded")
	}
	// Repeating followPass must not duplicate-dispatch while the review job is pending.
	r.pass(2)
	if len(r.reviews()) != 1 {
		t.Fatalf("duplicate dispatch on second pass: got %d", len(r.reviews()))
	}

	// Non-author reviewer finishes with a review verdict; it must surface and re-arm the owner/lead.
	r.at(3)
	if quiet := r.answer(reviewJob, "成果：#101 非作者只读复审 PASS，无阻塞，可继续合入"); quiet {
		t.Fatal("non-author review conclusion must be visible, not suppressed")
	}
	r.pass(4)
	jobs = r.reviews()
	if len(jobs) != 2 {
		t.Fatalf("want lead continuation wake after non-author verdict, got %d: %+v", len(jobs), jobs)
	}
	if jobs[1].Project != "lead" || jobs[1].ReplyBoard != 101 {
		t.Fatalf("continuation job = project:%q board:%d, want lead / 101", jobs[1].Project, jobs[1].ReplyBoard)
	}
	if followSuperseded(r.roles["lead"], jobs[1], true) {
		t.Fatal("lead continuation job must not be treated as superseded")
	}
}

func TestStageReleaseRespectsQuotaCooldownAndNeverSelfReviews(t *testing.T) {
	t.Run("skips cooling reviewer and picks available non-author", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA", "reviewerB")
		// Put reviewerA on quota cooldown covering r.now.
		revA := r.roles["reviewerA"]
		revA.recordQuotaWindowFor(revA.admissionQuotaScope(revA.agent, "room:main"), r.base.Add(2*time.Hour), "room:main", "cooldown")

		goal := teamTaskBoardItem{
			ID: 200, What: "长程目标", Short: "长程目标", Chat: "room:main", SK: "room:main",
			Dispatcher: "lead", Goal: true, WholeTask: true, GoalOwner: "lead",
			DependsOn: []int{201}, GoalSteps: []int{201},
		}
		step := teamTaskBoardItem{
			ID: 201, What: "补丁实现", Short: "补丁实现", Chat: "room:main", SK: "room:main",
			Who: "工作区2worker", Dispatcher: "lead", Bound: "b201",
			ClosureOriginal: "补丁实现与复审", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(goal, step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "请 reviewerA 或其他非作者复审", "non_author_review")

		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "reviewerB" {
			t.Fatalf("want reviewerB (skipping cooling reviewerA and author worker), got %+v", jobs)
		}
	})

	t.Run("all non-authors cooling never self-reviews and resumes after recovery", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "reviewerA")
		revA := r.roles["reviewerA"]
		revA.recordQuotaWindowFor(revA.admissionQuotaScope(revA.agent, "room:main"), r.base.Add(30*time.Minute), "room:main", "cooldown")

		// lead authored the work itself; reviewerA is cooling.
		step := teamTaskBoardItem{
			ID: 202, What: "核心修复", Short: "核心修复", Chat: "room:main", SK: "room:main",
			Who: "工作区3lead", Dispatcher: "lead", Bound: "b202",
			ClosureOriginal: "核心修复与非作者复审", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "lead", "待非作者只读复审", "non_author_review")

		r.pass(1)
		for _, job := range r.reviews() {
			if job.Project == "reviewerA" {
				t.Fatalf("must not dispatch to cooling reviewerA: %+v", job)
			}
			if job.Project == "lead" && strings.Contains(job.Description, "非作者复审") {
				t.Fatalf("must never assign author lead as non-author reviewer: %+v", job)
			}
		}
		// After reviewerA's cooldown expires and quota recovers, followPass dispatches the non-author review to reviewerA.
		revA.quotaMu.Lock()
		revA.quotaState.Until = time.Time{}
		revA.quotaMu.Unlock()
		revA.recoverQuotaFor(revA.admissionQuotaScope(revA.agent, "room:main"))
		r.pass(40)
		found := false
		for _, job := range r.reviews() {
			if job.Project == "reviewerA" && job.ReplyBoard == 202 {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected non-author review dispatch to reviewerA after cooldown recovery, got %+v", r.reviews())
		}
	})
}

func TestStageReviewB1LegacyRecordsNotBackfilledOnRollout(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	goal := teamTaskBoardItem{
		ID: 300, What: "长程目标", Short: "长程目标", Chat: "room:main", SK: "room:main",
		Dispatcher: "lead", Goal: true, WholeTask: true, GoalOwner: "lead",
		DependsOn: []int{301}, GoalSteps: []int{301},
	}
	step := teamTaskBoardItem{
		ID: 301, What: "历史旧步骤", Short: "历史旧步骤", Chat: "room:main", SK: "room:main",
		Who: "工作区1worker", Dispatcher: "lead", Bound: "b301",
		ClosureOriginal: "历史需求", ReturnedAt: r.base.Add(-48 * time.Hour),
	}
	r.board(goal, step)
	// Legacy closure receipt without structured next_action.
	if err := saveGoalReceipt(r.dir, goalReceipt{
		Board: 301, Bound: "b301", Original: "历史需求", Worker: "m1", Reviewer: "m2",
		Report: "legacy-301", Coverage: "历史阶段通过",
		goalDecision: goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "ok"}, Remaining: "待非作者复审"},
	}); err != nil {
		t.Fatal(err)
	}
	// Legacy goal-follow.json entry created before structured stage review existed.
	legacy := followBook{
		301: &followRecord{
			Owner:   "lead",
			Version: followVersionOf(step),
			Reason:  "阶段已通过，仍缺 \"待非作者复审\"。",
			Due:     r.base.Add(-24 * time.Hour),
		},
	}
	raw, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(r.dir, "goal-follow.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	r.pass(1)
	if jobs := r.reviews(); len(jobs) != 0 {
		t.Fatalf("legacy stage records must not be backfilled on rollout, got %+v", jobs)
	}
}

func TestStageReviewB2SlowReviewNotRedispatchedAndLateVerdictRecorded(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA", "reviewerB")
	step := teamTaskBoardItem{
		ID: 311, What: "大补丁修改", Short: "大补丁修改", Chat: "room:main", SK: "room:main",
		Who: "工作区1worker", Dispatcher: "lead", Bound: "b311",
		ClosureOriginal: "大补丁修改", ReturnedAt: r.base.Add(-1 * time.Minute),
	}
	r.board(step)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "待非作者只读复审", "non_author_review")

	r.pass(1)
	jobs := r.reviews()
	if len(jobs) != 1 {
		t.Fatalf("want 1 review job, got %d", len(jobs))
	}
	firstJob := jobs[0]
	if followSuperseded(r.roles[firstJob.Project], firstJob, true) {
		t.Fatal("first review job must be claimable")
	}

	// Still running at +11m, +21m, +35m: must NOT re-dispatch while in progress.
	for _, mins := range []int{11, 21, 35} {
		r.pass(mins)
		if got := len(r.reviews()); got != 1 {
			t.Fatalf("at +%dm: slow review must not re-dispatch, got %d jobs", mins, got)
		}
	}

	// Simulate an extreme timeout (>60m) causing a retry, followed by a late verdict from firstJob.
	r.pass(70)
	if got := len(r.reviews()); got != 2 {
		t.Fatalf("at +70m after review timeout: expected 1 retry job, got %d", got)
	}
	r.at(72)
	if quiet := r.answer(firstJob, "成果：#311 非作者只读复审 PASS，无阻塞"); quiet {
		t.Fatal("late verdict from first review job must still be recorded and visible")
	}
	// After late verdict is recorded, the second job must be superseded and lead must wake to continue.
	if !followSuperseded(r.roles[r.reviews()[1].Project], r.reviews()[1], false) {
		t.Fatal("retry job must be superseded once late verdict completed the review round")
	}
	r.pass(73)
	all := r.reviews()
	if len(all) != 3 || all[2].Project != "lead" || all[2].ReplyBoard != 311 {
		t.Fatalf("expected lead continuation wake after late verdict, got %+v", all)
	}
}

func TestStageReviewB3NoReviewWhenNotRequestedOrReviewCardItself(t *testing.T) {
	t.Run("next_action empty or merge does not trigger stage review despite keywords", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 321, What: "常规修复", Short: "常规修复", Chat: "room:main", SK: "room:main",
			Who: "工作区1worker", Dispatcher: "lead", Bound: "b321",
			ClosureOriginal: "常规修复", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "无需复审，待合入发布", "merge")
		r.pass(1)
		for _, job := range r.reviews() {
			if strings.Contains(job.Description, "非作者复审") || job.Project == "reviewerA" {
				t.Fatalf("must not dispatch stage review when next_action=merge: %+v", job)
			}
		}
	})

	t.Run("review card itself never dispatches another review", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		reviewCard := teamTaskBoardItem{
			ID: 322, What: "非作者只读复审 #101", Short: "复审101", Chat: "room:main", SK: "room:main",
			Who: "工作区2worker", Dispatcher: "lead", Bound: "b322", ReviewTarget: 101,
			ClosureOriginal: "只读复审", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(reviewCard)
		r.at(0)
		seedStageFollowReport(t, r, reviewCard, "worker", "待确认", "non_author_review")
		r.pass(1)
		for _, job := range r.reviews() {
			if strings.Contains(job.Description, "非作者复审") || job.Project == "reviewerA" {
				t.Fatalf("review card itself must never trigger stage review: %+v", job)
			}
		}
	})

	t.Run("goalDecision validates next_action", func(t *testing.T) {
		bad := goalDecision{Result: "stage", NextAction: "bogus", Required: []string{"R1"}, Stages: map[string]string{"R1": "ok"}, Remaining: "rem"}
		if err := bad.validate(nil); err == nil {
			t.Fatal("expected error for invalid next_action")
		}
		badFinal := goalDecision{Result: "final", NextAction: "non_author_review", Required: []string{"R1"}, Stages: map[string]string{"R1": "ok"}, Remaining: ""}
		if err := badFinal.validate(nil); err == nil {
			t.Fatal("expected error for next_action on final decision")
		}
	})
}

func TestStageReviewB4ManualReviewCardSuppressesDuplicateDispatch(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	step := teamTaskBoardItem{
		ID: 331, What: "待审功能", Short: "待审功能", Chat: "room:main", SK: "room:main",
		Who: "工作区1worker", Dispatcher: "lead", Bound: "b331",
		ClosureOriginal: "待审功能", ReturnedAt: r.base.Add(-2 * time.Minute),
	}
	manualReview := teamTaskBoardItem{
		ID: 332, What: "非作者只读复审 #331", Short: "复审331", Chat: "room:main", SK: "room:main",
		Who: "工作区2reviewerA", Dispatcher: "lead", WS: "room:ws2",
	}
	r.board(step, manualReview)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

	r.pass(1)
	r.pass(15)
	if jobs := r.reviews(); len(jobs) != 0 {
		t.Fatalf("existing open manual review card must suppress duplicate auto review, got %+v", jobs)
	}
	if esc := r.escalations(); len(esc) != 0 {
		t.Fatalf("suppressed review must not escalate, got %+v", esc)
	}
}

func TestStageReviewB5LeadAsSoleReviewerAndFallbackReplyContinueChain(t *testing.T) {
	t.Run("lead as sole non-author reviewer still wakes lead to continue after PASS", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		revA := r.roles["reviewerA"]
		revA.recordQuotaWindowFor(revA.admissionQuotaScope(revA.agent, "room:main"), r.base.Add(2*time.Hour), "room:main", "cooldown")

		step := teamTaskBoardItem{
			ID: 341, What: "待审变更", Short: "待审变更", Chat: "room:main", SK: "room:main",
			Who: "工作区1worker", Dispatcher: "lead", Bound: "b341",
			ClosureOriginal: "待审变更", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "lead" {
			t.Fatalf("expected lead as sole available non-author reviewer, got %+v", jobs)
		}
		if followSuperseded(r.roles["lead"], jobs[0], true) {
			t.Fatal("lead review job must be claimable")
		}
		r.at(3)
		if quiet := r.answer(jobs[0], "成果：#341 复审 PASS，无阻塞"); quiet {
			t.Fatal("lead review PASS must be visible")
		}
		r.pass(4)
		all := r.reviews()
		if len(all) != 2 || all[1].Project != "lead" || all[1].ReplyBoard != 341 {
			t.Fatalf("expected continuation wake for lead after lead review PASS, got %+v", all)
		}
	})

	t.Run("fallback reply from lead preserves retry until reviewer recovers", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "reviewerA")
		revA := r.roles["reviewerA"]
		revA.recordQuotaWindowFor(revA.admissionQuotaScope(revA.agent, "room:main"), r.base.Add(30*time.Minute), "room:main", "cooldown")

		step := teamTaskBoardItem{
			ID: 342, What: "自写补丁", Short: "自写补丁", Chat: "room:main", SK: "room:main",
			Who: "工作区1lead", Dispatcher: "lead", Bound: "b342",
			ClosureOriginal: "自写补丁", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "lead", "待非作者复审", "non_author_review")

		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "lead" || !strings.Contains(jobs[0].Description, "阶段待审提醒") {
			t.Fatalf("expected fallback notice to lead, got %+v", jobs)
		}
		if followSuperseded(r.roles["lead"], jobs[0], true) {
			t.Fatal("fallback notice must be claimable")
		}
		r.at(2)
		r.answer(jobs[0], "成果：已安排，等队友额度恢复")

		// Recover reviewerA and advance clock: stage review MUST now dispatch to reviewerA.
		revA.quotaMu.Lock()
		revA.quotaState.Until = time.Time{}
		revA.quotaMu.Unlock()
		revA.recoverQuotaFor(revA.admissionQuotaScope(revA.agent, "room:main"))
		r.pass(40)
		dispatched := false
		for _, j := range r.reviews() {
			if j.Project == "reviewerA" && j.ReplyBoard == 342 {
				dispatched = true
			}
		}
		if !dispatched {
			t.Fatalf("stage review must resume to reviewerA after lead replied to fallback notice, got %+v", r.reviews())
		}
	})
}

func TestStageReviewReworkLoadBalanceAndHaltedGoalDependsOn(t *testing.T) {
	t.Run("rework under goal clears stale stage state and never escalates", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		goal := teamTaskBoardItem{
			ID: 350, What: "长程目标", Short: "长程目标", Chat: "room:main", SK: "room:main",
			Dispatcher: "lead", Goal: true, WholeTask: true, GoalOwner: "lead",
			DependsOn: []int{351}, GoalSteps: []int{351},
		}
		step := teamTaskBoardItem{
			ID: 351, What: "返工步骤", Short: "返工步骤", Chat: "room:main", SK: "room:main",
			Who: "工作区1worker", Dispatcher: "lead", Bound: "b1",
			ClosureOriginal: "返工步骤", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(goal, step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

		// Step is sent back for rework (new Bound, active WS, ReturnedAt cleared) before review finishes.
		step.Bound = "b2"
		step.WS = "room:ws1"
		step.ReturnedAt = time.Time{}
		r.board(goal, step)
		for _, mins := range []int{1, 12, 24, 36} {
			r.pass(mins)
		}
		if esc := r.escalations(); len(esc) != 0 {
			t.Fatalf("reworked step must not produce fake escalation, got %+v", esc)
		}
	})

	t.Run("two simultaneous stage releases load balance across reviewers", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA", "reviewerB")
		s1 := teamTaskBoardItem{
			ID: 361, What: "并发补丁一", Short: "并发补丁一", Chat: "room:main", SK: "room:main",
			Who: "工作区1worker", Dispatcher: "lead", Bound: "b361",
			ClosureOriginal: "并发补丁一", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		s2 := teamTaskBoardItem{
			ID: 362, What: "并发补丁二", Short: "并发补丁二", Chat: "room:main", SK: "room:main",
			Who: "工作区2worker", Dispatcher: "lead", Bound: "b362",
			ClosureOriginal: "并发补丁二", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(s1, s2)
		r.at(0)
		seedStageFollowReport(t, r, s1, "worker", "待非作者复审", "non_author_review")
		seedStageFollowReport(t, r, s2, "worker", "待非作者复审", "non_author_review")

		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 2 {
			t.Fatalf("want 2 review jobs, got %d", len(jobs))
		}
		if jobs[0].Project == jobs[1].Project {
			t.Fatalf("expected load balancing across reviewerA and reviewerB, both assigned to %q", jobs[0].Project)
		}
	})

	t.Run("halted goal with step only in depends_on blocks review dispatch", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		goal := teamTaskBoardItem{
			ID: 370, What: "暂停目标", Short: "暂停目标", Chat: "room:main", SK: "room:main",
			Dispatcher: "lead", Goal: true, GoalOwner: "lead", UserPaused: true, Paused: "12-27 10:00",
			DependsOn: []int{371},
		}
		step := teamTaskBoardItem{
			ID: 371, What: "仅在依赖里的步骤", Short: "仅在依赖里的步骤", Chat: "room:main", SK: "room:main",
			Who: "工作区1worker", Dispatcher: "lead", Bound: "b371",
			ClosureOriginal: "仅在依赖里的步骤", ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(goal, step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")
		r.pass(1)
		if jobs := r.reviews(); len(jobs) != 0 {
			t.Fatalf("halted goal must block step listed in depends_on, got %+v", jobs)
		}
	})
}

func TestStageDecisionDecodeAndNextActionValidation(t *testing.T) {
	t.Run("rejects unknown JSON keys on goalDecision", func(t *testing.T) {
		for _, raw := range []string{
			`{"result":"stage","nextAction":"non_author_review","required":["R1"],"stages":{"R1":"ok"},"remaining":"待复审"}`,
			`{"result":"stage","next":"non_author_review","required":["R1"],"stages":{"R1":"ok"},"remaining":"待复审"}`,
			`{"result":"stage","next_action":"continue","extra":true,"required":["R1"],"stages":{"R1":"ok"},"remaining":"待继续"}`,
		} {
			var d goalDecision
			if err := json.Unmarshal([]byte(raw), &d); err == nil {
				t.Fatalf("expected unknown key decode error for %s, got nil (%+v)", raw, d)
			}
		}
	})

	t.Run("stage requires valid exact next_action and final forbids next_action", func(t *testing.T) {
		for _, raw := range []string{
			`{"result":"stage","required":["R1"],"stages":{"R1":"ok"},"remaining":"待复审"}`,
			`{"result":"stage","next_action":"","required":["R1"],"stages":{"R1":"ok"},"remaining":"待复审"}`,
			`{"result":"stage","next_action":"review","required":["R1"],"stages":{"R1":"ok"},"remaining":"待复审"}`,
			`{"result":"stage","next_action":"Non_Author_Review","required":["R1"],"stages":{"R1":"ok"},"remaining":"待复审"}`,
			`{"result":"stage","next_action":" non_author_review","required":["R1"],"stages":{"R1":"ok"},"remaining":"待复审"}`,
			`{"result":"final","next_action":"merge","required":["R1"],"stages":{"R1":"ok"},"remaining":""}`,
		} {
			var d goalDecision
			if err := json.Unmarshal([]byte(raw), &d); err != nil {
				t.Fatalf("unexpected decode error for %s: %v", raw, err)
			}
			if err := d.validate(nil); err == nil {
				t.Fatalf("expected validation error for %s, got nil", raw)
			}
		}
	})

	t.Run("accepts all six stage next_action values and goalReceipt roundtrip", func(t *testing.T) {
		for _, next := range []string{"non_author_review", "continue", "merge", "deploy", "rework", "wait_user"} {
			raw := `{"result":"stage","next_action":"` + next + `","required":["R1"],"stages":{"R1":"ok"},"remaining":"待后续"}`
			var d goalDecision
			if err := json.Unmarshal([]byte(raw), &d); err != nil {
				t.Fatalf("decode valid next_action %q failed: %v", next, err)
			}
			if err := d.validate(nil); err != nil {
				t.Fatalf("validate valid next_action %q failed: %v", next, err)
			}
		}
		receipt := goalReceipt{
			Board: 42, StepGoal: 10, Bound: "b42", Version: 1, Original: "原需求",
			Worker: "modelA", Reviewer: "modelB", Report: "rep42", Coverage: "覆盖", Posted: true,
			goalDecision: goalDecision{
				Result: "stage", NextAction: "non_author_review",
				Required: []string{"R1"}, Stages: map[string]string{"R1": "ok"}, Remaining: "待复审",
			},
		}
		blob, err := json.Marshal(receipt)
		if err != nil {
			t.Fatalf("marshal goalReceipt: %v", err)
		}
		var decoded goalReceipt
		if err := json.Unmarshal(blob, &decoded); err != nil {
			t.Fatalf("unmarshal goalReceipt failed: %v", err)
		}
		if decoded.Board != 42 || decoded.NextAction != "non_author_review" || decoded.StepGoal != 10 {
			t.Fatalf("unexpected decoded goalReceipt: %+v", decoded)
		}
	})
}

func TestStageReleaseMatrixAllPositionsAndNextActions(t *testing.T) {
	positions := []string{"standalone", "under_goal_depends_on", "whole_goal_step"}
	actions := []string{"non_author_review", "continue", "merge", "deploy", "rework", "wait_user"}

	for _, pos := range positions {
		for _, next := range actions {
			t.Run(pos+"/"+next, func(t *testing.T) {
				r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
				bound := r.base.Add(-time.Hour).Format(time.RFC3339Nano)
				step := teamTaskBoardItem{
					ID: 401, What: "模块补丁", Short: "模块补丁", Status: "已交回",
					Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
					Bound: bound, WSWas: "room:ws1", ClosureOriginal: "模块补丁", GoalVersion: 1,
					ReturnedAt: r.base.Add(-2 * time.Minute),
				}
				goal := teamTaskBoardItem{
					ID: 400, What: "总目标", Short: "总目标", Status: "长程目标",
					Chat: "room:main", SK: "room:main", Dispatcher: "lead",
					Goal: true, WholeTask: true, GoalOwner: "lead", GoalVersion: 1,
					DependsOn: []int{401}, GoalSteps: []int{401},
				}
				items := []teamTaskBoardItem{step}
				if pos == "whole_goal_step" {
					step.StepGoal = 400
					items = []teamTaskBoardItem{step, goal}
				} else if pos == "under_goal_depends_on" {
					items = []teamTaskBoardItem{step, goal}
				}
				r.board(items...)
				r.at(0)
				rec := &pendingReport{
					Key:       "rep-" + pos + "-" + next,
					Platform:  "room",
					Chat:      "main",
					Workspace: "ws1",
					Bot:       "worker",
					Board:     step.ID,
					HeldBound: step.Bound,
					CreatedAt: step.ReturnedAt,
					Closure: &goalReceipt{
						Board:    step.ID,
						StepGoal: step.StepGoal,
						Version:  step.GoalVersion,
						Bound:    step.Bound,
						Original: step.ClosureOriginal,
						Worker:   "modelA",
						Reviewer: "modelB",
						Report:   "rep-" + pos + "-" + next,
						Coverage: "阶段通过",
						goalDecision: goalDecision{
							Result:     "stage",
							NextAction: next,
							Required:   []string{"R1"},
							Stages:     map[string]string{"R1": "隔离通过"},
							Remaining:  "待下一步收口",
						},
					},
				}
				if err := applyGoalReport(r.roles["lead"], rec); err != nil {
					t.Fatalf("applyGoalReport(%s/%s): %v", pos, next, err)
				}
				r.pass(1)
				jobs := r.reviews()
				if len(jobs) != 1 {
					t.Fatalf("%s/%s: want 1 follow job at +1m, got %d: %+v", pos, next, len(jobs), jobs)
				}
				job := jobs[0]
				if job.ReplyBoard != 401 {
					t.Fatalf("%s/%s: ReplyBoard = %d, want 401", pos, next, job.ReplyBoard)
				}
				if next == "non_author_review" {
					if job.Project != "reviewerA" {
						t.Fatalf("%s/%s: Project = %q, want non-author reviewerA", pos, next, job.Project)
					}
					if !strings.HasPrefix(job.Description, "阶段非作者复审") {
						t.Fatalf("%s/%s: Description = %q, want 阶段非作者复审 prefix", pos, next, job.Description)
					}
				} else {
					if job.Project != "lead" {
						t.Fatalf("%s/%s: Project = %q, want lead", pos, next, job.Project)
					}
					if strings.HasPrefix(job.Description, "阶段非作者复审") {
						t.Fatalf("%s/%s: non-review action must not dispatch stage review: %q", pos, next, job.Description)
					}
				}
				if followSuperseded(r.roles[job.Project], job, true) {
					t.Fatalf("%s/%s: queued job must not be dropped as superseded", pos, next)
				}
				// Re-running pass must not clear or duplicate while active.
				r.pass(2)
				if len(r.reviews()) != 1 {
					t.Fatalf("%s/%s: duplicate dispatch at +2m, got %d", pos, next, len(r.reviews()))
				}
				// For non_author_review, verify whole-goal step completion wakes lead without wiping state.
				if next == "non_author_review" {
					r.at(5)
					if quiet := r.answer(job, "成果：PASS，无阻塞可合入"); quiet {
						t.Fatalf("%s/%s: reviewer verdict must be visible", pos, next)
					}
					r.pass(6)
					after := r.reviews()
					if len(after) != 2 || after[1].Project != "lead" || after[1].ReplyBoard != 401 {
						t.Fatalf("%s/%s: want lead wake after review verdict, got %+v", pos, next, after)
					}
				}
			})
		}
	}
}

func TestStageManualReviewRoundTracking(t *testing.T) {
	t.Run("old round returned review card does not block new round auto-review", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 501, What: "补丁返工第二轮", Short: "补丁返工第二轮", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: r.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
			ClosureOriginal: "补丁返工第二轮", GoalVersion: 2,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		oldReview := teamTaskBoardItem{
			ID: 502, What: "非作者只读复审 #501 改动", Short: "复审 #501", Status: "已交回待验收",
			Chat: "room:main", SK: "room:main", Who: "工作区2reviewerA", Dispatcher: "lead",
			Bound:      r.base.Add(-9 * time.Hour).Format(time.RFC3339Nano),
			ReturnedAt: r.base.Add(-8 * time.Hour),
		}
		r.board(step, oldReview)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "第二轮待非作者复审", "non_author_review")

		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "reviewerA" || jobs[0].ReplyBoard != 501 {
			t.Fatalf("old returned review card blocked new round auto-review: got %+v", jobs)
		}
	})

	t.Run("current round manual review closing wakes lead without duplicate auto-review", func(t *testing.T) {
		for _, pos := range []string{"standalone", "under_goal_depends_on", "whole_goal_step"} {
			t.Run(pos, func(t *testing.T) {
				r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
				step := teamTaskBoardItem{
					ID: 511, What: "核心修复", Short: "核心修复", Status: "已交回",
					Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
					Bound: r.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
					ClosureOriginal: "核心修复", GoalVersion: 1,
					ReturnedAt: r.base.Add(-2 * time.Minute),
				}
				goal := teamTaskBoardItem{
					ID: 510, What: "总目标", Short: "总目标", Status: "长程目标",
					Chat: "room:main", SK: "room:main", Dispatcher: "lead",
					Goal: true, WholeTask: true, GoalOwner: "lead", GoalVersion: 1,
					DependsOn: []int{511}, GoalSteps: []int{511},
				}
				otherActive := teamTaskBoardItem{
					ID: 519, What: "频道内其他活跃任务", Short: "其他任务", Status: "在做",
					Chat: "room:main", SK: "room:ws9", WS: "room:ws9", Who: "工作区9worker", Dispatcher: "lead",
				}
				manualRev := teamTaskBoardItem{
					ID: 512, What: "非作者只读复审 #511 改动", Short: "复审 #511", Status: "在做",
					Chat: "room:main", SK: "room:main", Who: "工作区2reviewerA", Dispatcher: "lead",
					WS: "room:ws2", Bound: r.base.Add(-1 * time.Minute).Format(time.RFC3339Nano),
				}
				baseItems := []teamTaskBoardItem{step, otherActive}
				if pos == "whole_goal_step" {
					step.StepGoal = 510
					baseItems = []teamTaskBoardItem{step, goal, otherActive}
				} else if pos == "under_goal_depends_on" {
					baseItems = []teamTaskBoardItem{step, goal, otherActive}
				}
				r.board(append(append([]teamTaskBoardItem{}, baseItems...), manualRev)...)
				r.at(0)
				rec := &pendingReport{
					Key: "stage-manual-" + pos, Platform: "room", Chat: "main", Workspace: "ws1",
					Bot: "worker", Board: step.ID, HeldBound: step.Bound, CreatedAt: step.ReturnedAt,
					Closure: &goalReceipt{
						Board: step.ID, StepGoal: step.StepGoal, Version: step.GoalVersion, Bound: step.Bound,
						Original: step.ClosureOriginal, Worker: "model-author", Reviewer: "model-judge",
						Report: "stage-manual-" + pos, Coverage: "阶段验收通过",
						goalDecision: goalDecision{
							Result: "stage", NextAction: "non_author_review",
							Required: []string{"代码修复"}, Stages: map[string]string{"代码修复": "隔离测试通过"},
							Remaining: "待非作者复审",
						},
					},
				}
				if err := applyGoalReport(r.roles["lead"], rec); err != nil {
					t.Fatalf("applyGoalReport(%s): %v", pos, err)
				}

				for m := 1; m <= 20; m += 5 {
					r.pass(m)
				}
				if jobs := r.reviews(); len(jobs) != 0 {
					t.Fatalf("%s: active manual review must suppress auto-review, got %+v", pos, jobs)
				}

				// Manual review finishes and closes to board-done.jsonl while other work stays active in the channel.
				doneLine := `{"id":512,"what":"非作者只读复审 #511 改动","short":"复审 #511","chat":"room:main","sk":"room:main","bound":"` + manualRev.Bound + `","returned_at":"` + r.base.Add(22*time.Minute).Format(time.RFC3339) + `","review_accepted_at":"` + r.base.Add(22*time.Minute).Format(time.RFC3339) + `","done_at":"12-27 12:22","status":"已完成"}` + "\n"
				if err := os.WriteFile(filepath.Join(r.dir, "board-done.jsonl"), []byte(doneLine), 0600); err != nil {
					t.Fatal(err)
				}
				r.board(baseItems...)
				r.pass(25)
				jobs := r.reviews()
				if len(jobs) != 1 {
					t.Fatalf("%s: expected 1 lead continuation wake after manual review concluded, got %d: %+v", pos, len(jobs), jobs)
				}
				if jobs[0].Project != "lead" || jobs[0].ReplyBoard != 511 {
					t.Fatalf("%s: continuation job = project:%q board:%d, want lead / 511", pos, jobs[0].Project, jobs[0].ReplyBoard)
				}
				if strings.HasPrefix(jobs[0].Description, "阶段非作者复审") {
					t.Fatalf("%s: must not dispatch duplicate auto-review after manual review concluded: %q", pos, jobs[0].Description)
				}
				if followSuperseded(r.roles["lead"], jobs[0], true) {
					t.Fatalf("%s: lead continuation wake must not be dropped as superseded", pos)
				}
				r.at(26)
				r.answer(jobs[0], "成果：已核实人工复审结论并推进合入")
				for m := 30; m <= 120; m += 10 {
					r.pass(m)
				}
				if len(r.reviews()) != 1 || len(r.escalations()) != 0 {
					t.Fatalf("%s: lead continuation must not spam after answered: reviews=%d escal=%d", pos, len(r.reviews()), len(r.escalations()))
				}
			})
		}
	})

	t.Run("explicit stage review after earlier concluded manual review dispatches new review", func(t *testing.T) {
		for _, onBoard := range []bool{false, true} {
			name := "closed_in_done"
			if onBoard {
				name = "returned_on_board"
			}
			t.Run(name, func(t *testing.T) {
				r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
				// Task returned at -60m (11:00); first manual review concluded at -30m (11:30);
				// lead explicitly stage-releases with non_author_review at 0m (12:00).
				step := teamTaskBoardItem{
					ID: 531, What: "多模块修复", Short: "多模块修复", Status: "已交回",
					Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
					Bound: r.base.Add(-3 * time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
					ClosureOriginal: "多模块修复", GoalVersion: 1,
					ReturnedAt: r.base.Add(-60 * time.Minute),
				}
				earlierRet := r.base.Add(-30 * time.Minute)
				if onBoard {
					earlierRev := teamTaskBoardItem{
						ID: 532, What: "非作者只读复审 #531 文档部分", Short: "复审 #531", Status: "已交回",
						Chat: "room:main", SK: "room:main", Who: "工作区2reviewerA", Dispatcher: "lead",
						Bound: r.base.Add(-50 * time.Minute).Format(time.RFC3339Nano), ReturnedAt: earlierRet,
					}
					r.board(step, earlierRev)
				} else {
					r.board(step)
					doneLine := `{"id":532,"what":"非作者只读复审 #531 文档部分","short":"复审 #531","chat":"room:main","sk":"room:main","bound":"b532","returned_at":"` + earlierRet.Format(time.RFC3339) + `","review_accepted_at":"` + earlierRet.Format(time.RFC3339) + `","done_at":"12-27 11:35","status":"已完成"}` + "\n"
					if err := os.WriteFile(filepath.Join(r.dir, "board-done.jsonl"), []byte(doneLine), 0600); err != nil {
						t.Fatal(err)
					}
				}
				r.at(0)
				seedStageFollowReport(t, r, step, "worker", "首轮仅核对文档，代码部分需再做非作者复审", "non_author_review")

				r.pass(1)
				jobs := r.reviews()
				if len(jobs) != 1 {
					t.Fatalf("%s: earlier concluded review swallowed new explicit non_author_review request; got %d jobs: %+v", name, len(jobs), jobs)
				}
				if jobs[0].Project != "reviewerA" || jobs[0].ReplyBoard != 531 || !strings.HasPrefix(jobs[0].Description, "阶段非作者复审") {
					t.Fatalf("%s: unexpected review dispatch: %+v", name, jobs[0])
				}
			})
		}
	})

	t.Run("real review titles and fix titles behave accurately in followPass", func(t *testing.T) {
		// 1. Active manual review with project name between "复审" and "#id" suppresses duplicate auto-review.
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 541, What: "模块权限加固", Short: "模块权限加固", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: r.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
			ClosureOriginal: "模块权限加固", GoalVersion: 1, ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		realRev := teamTaskBoardItem{
			ID: 542, What: "非作者只读复审 project-alpha #541 权限加固补丁", Short: "项目541复审", Status: "在做",
			Chat: "room:main", SK: "room:main", Who: "工作区2reviewerA", Dispatcher: "lead",
			WS: "room:ws2", Bound: r.base.Add(-1 * time.Minute).Format(time.RFC3339Nano),
		}
		r.board(step, realRev)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者只读复审", "non_author_review")
		r.pass(1)
		if jobs := r.reviews(); len(jobs) != 0 {
			t.Fatalf("real-format active manual review must suppress duplicate auto-review, got %+v", jobs)
		}

		// 2. That real-format review card itself stage-released with non_author_review must NOT dispatch a nested review.
		r2 := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		revSelf := teamTaskBoardItem{
			ID: 543, What: "非作者只读复审 project-alpha #541 权限加固补丁", Short: "项目541复审", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区2worker", Dispatcher: "lead",
			Bound: r2.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws2",
			ClosureOriginal: "只读复审", GoalVersion: 1, ReturnedAt: r2.base.Add(-2 * time.Minute),
		}
		r2.board(revSelf)
		r2.at(0)
		seedStageFollowReport(t, r2, revSelf, "worker", "待核实结论", "non_author_review")
		r2.pass(1)
		jobs2 := r2.reviews()
		if len(jobs2) != 1 || jobs2[0].Project != "lead" || strings.HasPrefix(jobs2[0].Description, "阶段非作者复审") {
			t.Fatalf("review card itself must wake lead instead of dispatching nested review, got %+v", jobs2)
		}

		// 3. Fix tasks referencing a review ("修复复审 #545 的阻塞", "按 reviewerA 复审 #545 意见修...") must NOT block auto-review.
		for _, fixTitle := range []string{"修复复审 #545 的阻塞", "按 reviewerA 复审 #545 意见修兜底并补单测"} {
			r3 := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
			target := teamTaskBoardItem{
				ID: 545, What: "主功能实现", Short: "主功能实现", Status: "已交回",
				Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
				Bound: r3.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
				ClosureOriginal: "主功能实现", GoalVersion: 1, ReturnedAt: r3.base.Add(-2 * time.Minute),
			}
			fixCard := teamTaskBoardItem{
				ID: 546, What: fixTitle, Short: "修阻塞", Status: "在做",
				Chat: "room:main", SK: "room:main", Who: "工作区2worker", Dispatcher: "lead",
				WS: "room:ws2", Bound: r3.base.Add(-1 * time.Minute).Format(time.RFC3339Nano),
			}
			r3.board(target, fixCard)
			r3.at(0)
			seedStageFollowReport(t, r3, target, "worker", "待非作者只读复审", "non_author_review")
			r3.pass(1)
			jobs3 := r3.reviews()
			if len(jobs3) != 1 || jobs3[0].Project != "reviewerA" || jobs3[0].ReplyBoard != 545 {
				t.Fatalf("fix task %q wrongly blocked auto-review: got %+v", fixTitle, jobs3)
			}
		}
	})

	t.Run("archived manual review lets auto-review take over", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 521, What: "核心修复二", Short: "核心修复二", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: r.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
			ClosureOriginal: "核心修复二", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		manualRev := teamTaskBoardItem{
			ID: 522, What: "非作者只读复审 #521", Short: "复审 #521", Status: "在做",
			Chat: "room:main", SK: "room:main", Who: "工作区2reviewerA", Dispatcher: "lead",
			WS: "room:ws2", Bound: r.base.Add(-1 * time.Minute).Format(time.RFC3339Nano),
		}
		r.board(step, manualRev)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")
		r.pass(1)
		if jobs := r.reviews(); len(jobs) != 0 {
			t.Fatalf("active manual review must suppress auto-review, got %+v", jobs)
		}
		// Manual review card was archived/cancelled without completing review.
		doneLine := `{"id":522,"what":"非作者只读复审 #521","chat":"room:main","done_at":"12-27 12:10","archived":true}` + "\n"
		if err := os.WriteFile(filepath.Join(r.dir, "board-done.jsonl"), []byte(doneLine), 0600); err != nil {
			t.Fatal(err)
		}
		r.board(step)
		r.pass(15)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "reviewerA" || jobs[0].ReplyBoard != 521 {
			t.Fatalf("archived manual review must allow auto-review takeover, got %+v", jobs)
		}
	})

	t.Run("review title classification excludes rework/tool titles and matches round/named review cards", func(t *testing.T) {
		nonReviews := []string{
			"复审返工：修复三处阻塞",
			"复审意见修复 #101",
			"审稿工具开发",
			"代码审查机器人上线",
			"独立复核页面改版",
			"复审后合入主线 #101",
			"修复复审 #101 的阻塞",
			"处理复审 #101 意见",
			"合入复审 #101 通过的改动",
			"按复审 #101 返工",
			"按 reviewerA 复审 #101 意见修兜底并补单测",
			"根据复审 #101 整改",
			"#101 复审返工",
			"等复审 #101 出结果后上线",
			"复审 #101 提出的问题修掉",
			"复审单派发改造",
			"复审通过后构建签名并择窗上线",
			"修订版独立复审通过后核对合版测试",
			"把已复审通过的改动合入主线 #101",
			"收口合流并上线 #101：先安排非作者复审再部署",
			"模块只读查询修复与复审",
			"针对复审 #101 的问题修复",
			"示例模块复审加固两项",
			"自动分配模块支持复审",
			"复审按钮",
			"给看板加复审按钮",
			"复审按钮样式与点击反馈优化",
			"PR888 审稿不通过，一处问题要修：示例参数写死",
			"优化审稿完自动通知发起人",
			"reviewerA 已独立终审通过两条示例 PR，请完成合并前联调测试并按序合入",
			"reviewerA 已独立终审两条示例 PR，现在合并发布",
			"将已通过两轮非作者审稿（#201/#202）的示例分支合入",
			"沿 #101 原单续修示例问题，补充用例并交回待非作者复审",
		}
		for _, title := range nonReviews {
			it := teamTaskBoardItem{ID: 9, What: title, Short: title}
			if isReviewCard(it) || reviewTargetOf(it) != 0 {
				t.Fatalf("non-review title %q misclassified: isReview=%v target=%d", title, isReviewCard(it), reviewTargetOf(it))
			}
		}
		nonReviewPairs := [][2]string{
			{"示例模块复审加固两项", "示例模块复审加固两项（来源 #201/#202）：①整理日志 ②补注释"},
			{"自动分配模块支持复审", "自动分配模块支持复审与状态刷新"},
			{"复审按钮", "给看板加复审按钮"},
			{"101返工", "PR888 审稿不通过，一处问题要修：示例参数写死"},
			{"优化审稿完自动通知发起人", "排查审稿完成后未自动通知发起人的问题（示例 #201）"},
			{"双PR联调测试与合入主线", "reviewerA 已独立终审通过两条示例 PR，请完成合并前联调测试并按序合入"},
			{"示例分支合入", "将已通过两轮非作者审稿（#201/#202）的示例分支合入"},
			{"101示例续修", "沿 #101 原单续修示例问题，补充用例并交回待非作者复审"},
		}
		for _, pair := range nonReviewPairs {
			it := teamTaskBoardItem{ID: 9, Short: pair[0], What: pair[1]}
			if isReviewCard(it) || reviewTargetOf(it) != 0 {
				t.Fatalf("non-review pair (%q | %q) misclassified: isReview=%v target=%d", pair[0], pair[1], isReviewCard(it), reviewTargetOf(it))
			}
		}
		reviewsWithTarget := []string{
			"非作者只读复审 #101",
			"第二轮复审 #101",
			"二轮复审 #101",
			"#101 非作者复审",
			"【复审】#101",
			"审稿人复审 #101",
			"增量复审 #101 返工",
			"交叉复审 #101",
			"非作者只读复审 project-alpha #101 改动",
			"非作者增量复审 project-alpha #101 返工",
			"只读复审 project-alpha 示例稿，逐项核 #101 边界",
			"对 #101 返修 PR #888 做非作者只读复审",
			"reviewerA 独立只读复审 #101",
			"reviewerA 作为可用非作者独立只读复审 #101",
			"reviewerA 按审稿单只读复审 #101 的提交",
			"按任务单非作者只读复审 #101 的五项根因修正，裁定能否合入",
			"沿原单 #101，前三轮非作者复审人独立只读复审，复跑用例并交回",
			"非作者只读复审 #101 改动，给出裁定；复审通过后由主角色合入",
			"非作者只读复审 #101：核对上次复审意见修复是否到位",
			"沿原单 #101，reviewerA 作为前两轮非作者复审人独立只读复审 1111aaa，复跑 #102 并核验新边界",
			"沿原单 #101，reviewerA 作为前轮非作者复审人曾在 #102 发现边界问题，独立只读复核 aaaa111 的示例改动",
		}
		for _, title := range reviewsWithTarget {
			it := teamTaskBoardItem{ID: 9, What: title, Short: title}
			if !isReviewCard(it) || reviewTargetOf(it) != 101 {
				t.Fatalf("review title %q got isReview=%v target=%d, want true/101", title, isReviewCard(it), reviewTargetOf(it))
			}
		}
		reviewPairsWithTarget := [][2]string{
			{"示例模块独立复审", "按任务单非作者只读复审 #101 的示例修正，裁定能否合入"},
			{"示例功能四审", "沿原单 #101，前三轮非作者复审人独立只读复审，复跑用例并交回"},
			{"复审101", "非作者只读复审 #101 改动，给出裁定；复审通过后由主角色合入"},
			{"复审101", "非作者只读复审 #101：核对上次复审意见修复是否到位"},
		}
		for _, pair := range reviewPairsWithTarget {
			it := teamTaskBoardItem{ID: 9, Short: pair[0], What: pair[1]}
			if !isReviewCard(it) || reviewTargetOf(it) != 101 {
				t.Fatalf("review pair (%q | %q) got isReview=%v target=%d, want true/101", pair[0], pair[1], isReviewCard(it), reviewTargetOf(it))
			}
		}
		reviewsNoTarget := []string{
			"非作者只读复审 project-alpha 示例模块",
			"非作者增量复审：二轮返工",
			"复审示例方案",
			"独立复审某模块返修 2222bbb",
			"reviewerA 只读复审 3333ccc0 的三项修复",
			"按仓库规范深度只读复审 project-alpha 的分支 fix/demo@bbbb222",
			"按原任务文件独立只读复审 cccc333：核对证据并给出推送判断",
			"按要求全面复审模块 A，由 reviewerA 独立只读终审并核查命名与残留",
			"reviewerA 作为首轮非作者，对 project-alpha PR #888 提交 4444ddd0 做第二轮独立只读复审",
		}
		for _, title := range reviewsNoTarget {
			it := teamTaskBoardItem{ID: 9, What: title, Short: title}
			if !isReviewCard(it) || reviewTargetOf(it) != 0 {
				t.Fatalf("review title without target %q got isReview=%v target=%d, want true/0", title, isReviewCard(it), reviewTargetOf(it))
			}
		}
		// Structured fields always take precedence over title heuristics.
		if !isReviewCard(teamTaskBoardItem{ID: 9, What: "核查补丁", ReviewTarget: 101}) || reviewTargetOf(teamTaskBoardItem{ID: 9, What: "核查补丁", ReviewTarget: 101}) != 101 {
			t.Fatal("structured review_target must identify review card and target")
		}
		if !isReviewCard(teamTaskBoardItem{ID: 9, What: "核查补丁", TaskKind: "review"}) {
			t.Fatal("structured task_kind=review must identify review card")
		}
		if isReviewCard(teamTaskBoardItem{ID: 9, What: "复审 #101", TaskKind: "task"}) {
			t.Fatal("structured task_kind=task must prevent false review classification")
		}
	})

	t.Run("legacy ordinary cards with review nouns are not misclassified", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			what  string
			short string
		}{
			{"role_title_with_target", "评审员排班表 #101", "评审排班"},
			{"role_title_without_target", "审查员账号申请", "审查员"},
			{"automation_setup", "前端代码审查自动化接入", "审查自动化"},
			{"revision_by_review", "按 #101 非作者评审修订示例设计第 4 稿", "设计修订"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				it := teamTaskBoardItem{ID: 640, What: tc.what, Short: tc.short}
				if isReviewCard(it) {
					t.Errorf("ordinary legacy card (%q, %q) misclassified as review; target=%d", tc.what, tc.short, reviewTargetOf(it))
				}
			})
		}
	})

	t.Run("structured task_kind remains authoritative for synonym titles alongside narrowed legacy fallback", func(t *testing.T) {
		for _, tc := range []struct {
			what         string
			short        string
			taskKind     string
			reviewTarget int
			want         bool
			target       int
		}{
			{"非作者只读复核 #101 模块改动", "复核101", "review", 101, true, 101},
			{"只读审查 #101 缓存逻辑", "审查101", "review", 101, true, 101},
			{"独立评审 #101 接口方案", "评审101", "review", 101, true, 101},
			{"reviewerA 评审 #101 改动并给结论", "评审", "review", 101, true, 101},
			{"独立复核 #101 模块改动", "复核任务", "task", 0, false, 0},
			{"#101 独立复核：核对边界用例", "复核", "", 0, true, 101},
			{"独立审查 #101 缓存逻辑", "审查101", "", 0, true, 101},
			{"代码审查 #101 模块改动", "代码审查", "", 0, true, 101},
			{"按评审意见修复 #101 边界问题", "修评审意见", "", 0, false, 0},
			{"给看板加复核按钮", "复核按钮", "", 0, false, 0},
			{"示例模块审查通过后上线检查", "上线检查", "", 0, false, 0},
		} {
			it := teamTaskBoardItem{
				ID:           640,
				What:         tc.what,
				Short:        tc.short,
				TaskKind:     tc.taskKind,
				ReviewTarget: tc.reviewTarget,
			}
			if got := isReviewCard(it); got != tc.want {
				t.Fatalf("isReviewCard(%q, %q, kind=%q) = %v, want %v", tc.what, tc.short, tc.taskKind, got, tc.want)
			}
			if tc.want {
				if gotTarget := reviewTargetOf(it); gotTarget != tc.target {
					t.Fatalf("reviewTargetOf(%q) = %d, want %d", tc.what, gotTarget, tc.target)
				}
			}
		}
	})

	t.Run("e1 dev cards mentioning review dispatch reviewer and do not block referenced card", func(t *testing.T) {
		for _, pair := range [][2]string{
			{"示例模块复审加固两项", "示例模块复审加固两项（来源 #201/#202）：①整理日志 ②补注释"},
			{"自动分配模块支持复审", "自动分配模块支持复审与状态刷新"},
			{"复审按钮", "给看板加复审按钮"},
		} {
			r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
			dev := teamTaskBoardItem{
				ID: 610, Short: pair[0], What: pair[1], Status: "已交回",
				Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
				Bound: r.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
				ClosureOriginal: pair[1], GoalVersion: 1, ReturnedAt: r.base.Add(-2 * time.Minute),
			}
			r.board(dev)
			r.at(0)
			seedStageFollowReport(t, r, dev, "worker", "待非作者复审后合入", "non_author_review")
			r.pass(1)
			jobs := r.reviews()
			if len(jobs) != 1 || jobs[0].Project != "reviewerA" || jobs[0].ReplyBoard != 610 {
				t.Fatalf("dev card (%q) must dispatch non-author reviewer, got %+v", pair[0], jobs)
			}
		}

		// Running dev card mentioning #201 must not block #201's own non-author review.
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		refCard := teamTaskBoardItem{
			ID: 201, Short: "示例模块改造", What: "示例模块核心改造", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: r.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
			ClosureOriginal: "示例模块核心改造", GoalVersion: 1, ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		devCard := teamTaskBoardItem{
			ID: 611, Short: "示例模块复审加固两项", What: "示例模块复审加固两项（来源 #201/#202）：①整理日志",
			Status: "在做", Chat: "room:main", SK: "room:main", Who: "工作区2worker", Dispatcher: "lead",
			WS: "room:ws2", Bound: r.base.Add(-1 * time.Minute).Format(time.RFC3339Nano),
		}
		r.board(refCard, devCard)
		r.at(0)
		seedStageFollowReport(t, r, refCard, "worker", "待非作者复审", "non_author_review")
		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "reviewerA" || jobs[0].ReplyBoard != 201 {
			t.Fatalf("running dev card must not block #201 auto-review, got %+v", jobs)
		}
	})

	t.Run("e2 real review wordings suppress duplicate dispatch and avoid nested self-review", func(t *testing.T) {
		for _, pair := range [][2]string{
			{"示例模块独立复审", "按任务单非作者只读复审 #101 的示例修正，裁定能否合入"},
			{"示例功能四审", "沿原单 #101，前三轮非作者复审人独立只读复审，复跑用例并交回"},
			{"复审101", "非作者只读复审 #101 改动，给出裁定；复审通过后由主角色合入"},
			{"复审101", "非作者只读复审 #101：核对上次复审意见修复是否到位"},
		} {
			r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
			target := teamTaskBoardItem{
				ID: 101, Short: "主功能", What: "主功能实现", Status: "已交回",
				Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
				Bound: r.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
				ClosureOriginal: "主功能实现", GoalVersion: 1, ReturnedAt: r.base.Add(-2 * time.Minute),
			}
			rev := teamTaskBoardItem{
				ID: 620, Short: pair[0], What: pair[1], Status: "在做",
				Chat: "room:main", SK: "room:main", Who: "工作区2reviewerA", Dispatcher: "lead",
				WS: "room:ws2", Bound: r.base.Add(-1 * time.Minute).Format(time.RFC3339Nano),
			}
			r.board(target, rev)
			r.at(0)
			seedStageFollowReport(t, r, target, "worker", "待非作者复审", "non_author_review")
			r.pass(1)
			r.pass(5)
			if jobs := r.reviews(); len(jobs) != 0 {
				t.Fatalf("active real review (%q | %q) must suppress duplicate auto-review, got %+v", pair[0], pair[1], jobs)
			}

			r2 := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA", "reviewerB")
			revSelf := teamTaskBoardItem{
				ID: 621, Short: pair[0], What: pair[1], Status: "已交回",
				Chat: "room:main", SK: "room:main", Who: "工作区2reviewerA", Dispatcher: "lead",
				Bound: r2.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws2",
				ClosureOriginal: pair[1], GoalVersion: 1, ReturnedAt: r2.base.Add(-2 * time.Minute),
			}
			r2.board(revSelf)
			r2.at(0)
			seedStageFollowReport(t, r2, revSelf, "reviewerA", "待返工后增量复审", "non_author_review")
			r2.pass(1)
			for _, job := range r2.reviews() {
				if job.Project != "lead" {
					t.Fatalf("review card (%q | %q) must not trigger nested non-author review, got %+v", pair[0], pair[1], job)
				}
			}
		}
	})

	t.Run("board kind task correction unblocks referenced card and enables own non-author review", func(t *testing.T) {
		// Before correction: legacy card with review-like title mentioning #101 is classified as a review card targeting #101.
		legacy := teamTaskBoardItem{
			ID: 630, Short: "复审101示例方案", What: "复审 #101 对应示例方案落地",
			Status: "在做", Chat: "room:main", SK: "room:main", Who: "工作区2worker", Dispatcher: "lead",
			WS: "room:ws2",
		}
		if !isReviewCard(legacy) || reviewTargetOf(legacy) != 101 {
			t.Fatalf("precondition failed: legacy title should classify as review of #101 before board kind task, got isReview=%v target=%d", isReviewCard(legacy), reviewTargetOf(legacy))
		}

		// After `board kind 630 task` (sets task_kind="task", clears review_target):
		corrected := legacy
		corrected.TaskKind = "task"
		corrected.ReviewTarget = 0

		// 1. #101 is no longer treated as having a manual review in progress.
		r1 := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		ref := teamTaskBoardItem{
			ID: 101, Short: "原功能", What: "原功能实现", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: r1.base.Add(-time.Hour).Format(time.RFC3339Nano), WSWas: "room:ws1",
			ClosureOriginal: "原功能实现", GoalVersion: 1, ReturnedAt: r1.base.Add(-2 * time.Minute),
		}
		corrected.Bound = r1.base.Add(-1 * time.Minute).Format(time.RFC3339Nano)
		r1.board(ref, corrected)
		r1.at(0)
		seedStageFollowReport(t, r1, ref, "worker", "待非作者复审", "non_author_review")
		r1.pass(1)
		jobs1 := r1.reviews()
		if len(jobs1) != 1 || jobs1[0].Project != "reviewerA" || jobs1[0].ReplyBoard != 101 {
			t.Fatalf("after board kind task, #101 must dispatch reviewer instead of being blocked, got %+v", jobs1)
		}

		// 2. Card #630 itself, when stage-released with non_author_review, dispatches a reviewer normally.
		r2 := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		devDone := corrected
		devDone.WS = ""
		devDone.WSWas = "room:ws2"
		devDone.Status = "已交回"
		devDone.ClosureOriginal = devDone.What
		devDone.GoalVersion = 1
		devDone.Bound = r2.base.Add(-time.Hour).Format(time.RFC3339Nano)
		devDone.ReturnedAt = r2.base.Add(-2 * time.Minute)
		r2.board(devDone)
		r2.at(0)
		seedStageFollowReport(t, r2, devDone, "worker", "待非作者复审", "non_author_review")
		r2.pass(1)
		jobs2 := r2.reviews()
		if len(jobs2) != 1 || jobs2[0].Project != "reviewerA" || jobs2[0].ReplyBoard != 630 {
			t.Fatalf("after board kind task, card #630 itself must dispatch reviewer, got %+v", jobs2)
		}
	})
}
