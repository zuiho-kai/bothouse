package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewFixSwapBoardFieldsRoundTrip(t *testing.T) {
	// Legacy rows without swap fields decode cleanly and omit empty swap keys on re-encode.
	legacyRaw := `{"id":701,"what":"legacy task","status":"doing","who":"worker","chat":"room:main"}`
	var legacy teamTaskBoardItem
	if err := json.Unmarshal([]byte(legacyRaw), &legacy); err != nil {
		t.Fatalf("unmarshal legacy row: %v", err)
	}
	if legacy.OriginalAuthor != "" || legacy.FixAuthor != "" || legacy.FixCommit != "" ||
		len(legacy.FixCommits) != 0 || legacy.SwapCount != 0 || legacy.SwapLimit != 0 ||
		legacy.SwapState != "" || legacy.SwapNote != "" {
		t.Fatalf("legacy row should have zero swap fields: %+v", legacy)
	}
	reEncoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy row: %v", err)
	}
	for _, omitted := range []string{"original_author", "fix_author", "fix_commit", "fix_commits", "swap_count", "swap_limit", "swap_state", "swap_note"} {
		if strings.Contains(string(reEncoded), omitted) {
			t.Fatalf("empty swap field %q should be omitted from legacy JSON: %s", omitted, reEncoded)
		}
	}

	// Populated swap fields round-trip cleanly and deep-copy FixCommits on clone.
	orig := teamTaskBoardItem{
		ID:             702,
		What:           "review fix swap task",
		Status:         "returned",
		Who:            "worker",
		Chat:           "room:main",
		OriginalAuthor: "worker",
		FixAuthor:      "reviewerA",
		FixCommit:      "a1b2c3d",
		FixCommits:     []string{"a1b2c3d", "e4f5a6b"},
		SwapCount:      1,
		SwapLimit:      2,
		SwapState:      "awaiting_author_verify",
		SwapNote:       "fixed nil check and added unit test",
	}
	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal swap row: %v", err)
	}
	var decoded teamTaskBoardItem
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal swap row: %v", err)
	}
	if decoded.OriginalAuthor != "worker" || decoded.FixAuthor != "reviewerA" ||
		decoded.FixCommit != "a1b2c3d" || len(decoded.FixCommits) != 2 ||
		decoded.FixCommits[0] != "a1b2c3d" || decoded.FixCommits[1] != "e4f5a6b" ||
		decoded.SwapCount != 1 || decoded.SwapLimit != 2 ||
		decoded.SwapState != "awaiting_author_verify" || decoded.SwapNote != "fixed nil check and added unit test" {
		t.Fatalf("decoded swap row mismatch: %+v", decoded)
	}
	cloned := cloneTeamTaskBoardItem(decoded)
	cloned.FixCommits[0] = "mutated"
	if decoded.FixCommits[0] != "a1b2c3d" {
		t.Fatalf("cloneTeamTaskBoardItem aliased FixCommits slice: %+v", decoded.FixCommits)
	}
}

func TestReviewFixSwapParseOutcomeAndPrompts(t *testing.T) {
	t.Run("parseStageReviewOutcome handles verdicts and ignores quoted instructions", func(t *testing.T) {
		cases := []struct {
			name       string
			text       string
			wantKind   string
			wantCommit string
			wantNote   string
		}{
			{
				name:     "standard pass",
				text:     "成果：PASS（无阻塞，可合入）",
				wantKind: "pass",
			},
			{
				name:     "incremental pass",
				text:     "成果：PASS（增量复核通过，可合入）",
				wantKind: "pass",
			},
			{
				name:       "fixed with commit and summary",
				text:       "成果：已修待互换复核（提交：a1b2c3d，摘要：修复边界空指针并补测试）",
				wantKind:   "fixed",
				wantCommit: "a1b2c3d",
				wantNote:   "修复边界空指针并补测试",
			},
			{
				name:       "fixed alias with ascii colon",
				text:       "已追加修复提交 提交: deadbeef 摘要: guard nil map",
				wantKind:   "fixed",
				wantCommit: "deadbeef",
				wantNote:   "guard nil map",
			},
			{
				name:     "requirement drift",
				text:     "成果：需求分歧（目标行为与原始边界冲突，需拍板）",
				wantKind: "drift",
			},
			{
				name:     "blocker not fixed",
				text:     "成果：不放行，阻塞项：缺少关键集成测试",
				wantKind: "other",
			},
			{
				name:     "quoted instructions do not falsely trigger fixed or drift",
				text:     "已按「已修待互换复核」与 `需求分歧` 规范完成核对。\n```text\n成果：需求分歧（示例）\n成果：已修待互换复核（提交：0000000，摘要：示例）\n```\n成果：PASS（无阻塞，可合入）",
				wantKind: "pass",
			},
			{
				name:     "negated drift mention does not trigger drift",
				text:     "未发现需求分歧，无偏离原需求。\n成果：PASS（增量复核通过，可合入）",
				wantKind: "pass",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				kind, commit, note := parseStageReviewOutcome(tc.text)
				if kind != tc.wantKind {
					t.Fatalf("parseStageReviewOutcome(%q) kind = %q, want %q (commit=%q note=%q)", tc.text, kind, tc.wantKind, commit, note)
				}
				if tc.wantCommit != "" && commit != tc.wantCommit {
					t.Fatalf("parseStageReviewOutcome(%q) commit = %q, want %q", tc.text, commit, tc.wantCommit)
				}
				if tc.wantNote != "" && !strings.Contains(note, tc.wantNote) {
					t.Fatalf("parseStageReviewOutcome(%q) note = %q, want substring %q", tc.text, note, tc.wantNote)
				}
			})
		}
	})

	t.Run("stageReviewPrompt switches between full sweep and incremental swap prompt", func(t *testing.T) {
		item := teamTaskBoardItem{ID: 703, What: "模块边界修复", Short: "模块边界修复"}
		rec := &followRecord{Owner: "lead", StageRemaining: "待复审后合入"}

		fullPrompt := rec.stageReviewPrompt(item)
		for _, want := range []string{"非作者", "一轮扫全", "顺手修", "--amend", "已修待互换复核", "需求分歧", "PASS"} {
			if !strings.Contains(fullPrompt, want) {
				t.Fatalf("full stageReviewPrompt missing %q:\n%s", want, fullPrompt)
			}
		}

		rec.StageSwapPending = true
		rec.StageFixAuthor = "reviewerA"
		rec.StageFixCommit = "a1b2c3d"
		rec.StageSwapNote = "修复边界空指针"
		swapPrompt := rec.stageReviewPrompt(item)
		for _, want := range []string{"[阶段身份互换复核]", "reviewerA", "a1b2c3d", "修复边界空指针", "登记的非本次修复人", "增量 diff", "增量复核通过", "需求分歧"} {
			if !strings.Contains(swapPrompt, want) {
				t.Fatalf("swap stageReviewPrompt missing %q:\n%s", want, swapPrompt)
			}
		}
	})
}

func TestReviewFixSwapStageLifecycle(t *testing.T) {
	t.Run("reviewer fixes appends commit swaps to original author who verifies incremental diff and resumes lead", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 711, What: "核心链路补丁", Short: "核心链路补丁", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b711", ClosureOriginal: "核心链路补丁并通过复审", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

		// Pass 1: non-author reviewerA gets the initial full-sweep review.
		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "reviewerA" {
			t.Fatalf("want initial review dispatched to reviewerA, got %+v", jobs)
		}
		firstJob := jobs[0]
		if !strings.HasPrefix(firstJob.Description, "阶段非作者复审") {
			t.Fatalf("initial desc = %q, want 阶段非作者复审 prefix", firstJob.Description)
		}
		if followSuperseded(r.roles["reviewerA"], firstJob, true) {
			t.Fatal("initial stage review job must be claimable")
		}

		// reviewerA fixes the issue in an appended commit and triggers role swap.
		r.at(3)
		quiet := r.answer(firstJob, "成果：已修待互换复核（提交：a1b2c3d，摘要：修复空指针并补齐测试）")
		if quiet {
			t.Fatal("reviewer fix-and-swap reply must be visible, not quiet")
		}
		rec := r.record(711)
		if !rec.StageSwapPending || rec.StageFixAuthor != "reviewerA" || rec.StageOriginalAuthor != "worker" ||
			rec.StageFixCommit != "a1b2c3d" || rec.StageSwapCount != 1 || !rec.StageReview || rec.StageReviewDone {
			t.Fatalf("unexpected swap state after reviewer fix: %+v", rec)
		}

		// Pass 2: bridge dispatches incremental verification to original author worker (never reviewerA).
		r.pass(4)
		jobs = r.reviews()
		if len(jobs) != 2 {
			t.Fatalf("want swap verification job queued, got %d: %+v", len(jobs), jobs)
		}
		swapJob := jobs[1]
		if swapJob.Project != "worker" {
			t.Fatalf("swap verification Project = %q, want original author worker", swapJob.Project)
		}
		if swapJob.ID == firstJob.ID {
			t.Fatalf("swap verification job ID collided with initial review ID %q", swapJob.ID)
		}
		if !strings.HasPrefix(swapJob.Description, "阶段身份互换复核") {
			t.Fatalf("swap desc = %q, want 阶段身份互换复核 prefix", swapJob.Description)
		}
		if !strings.Contains(swapJob.Prompt, "[阶段身份互换复核]") || !strings.Contains(swapJob.Prompt, "a1b2c3d") {
			t.Fatalf("swap prompt missing expected metadata: %q", swapJob.Prompt)
		}
		if followSuperseded(r.roles["worker"], swapJob, true) {
			t.Fatal("swap verification job must be claimable")
		}

		// Original author approves incremental diff -> closes stage review and wakes lead.
		r.at(6)
		if quiet := r.answer(swapJob, "成果：PASS（增量复核通过，可合入）"); quiet {
			t.Fatal("incremental verification PASS must be visible")
		}
		rec = r.record(711)
		if rec.StageReview || rec.StageSwapPending || !rec.StageReviewDone {
			t.Fatalf("stage review should close after incremental PASS: %+v", rec)
		}
		r.pass(7)
		jobs = r.reviews()
		if len(jobs) != 3 || jobs[2].Project != "lead" || jobs[2].ReplyBoard != 711 {
			t.Fatalf("expected lead continuation wake after incremental PASS, got %+v", jobs)
		}
	})

	t.Run("swap falls back to non-fix-author when original author cooling and never allows fix author self-review", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA", "reviewerB")
		step := teamTaskBoardItem{
			ID: 712, What: "边界加固", Short: "边界加固", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b712", ClosureOriginal: "边界加固", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		rec := &followRecord{
			Owner:               "lead",
			StageReview:         true,
			StageAuthor:         "worker",
			StageOriginalAuthor: "worker",
			StageFixAuthor:      "reviewerA",
			StageFixCommit:      "f00ba41",
			StageSwapCount:      1,
			StageSwapPending:    true,
		}

		// Hard anti-self-review: FixAuthor is blocked; OriginalAuthor is eligible.
		if !isStageReviewAuthor(step, rec, r.roles["reviewerA"]) {
			t.Fatal("StageFixAuthor reviewerA must be blocked from self-reviewing swap")
		}
		if isStageReviewAuthor(step, rec, r.roles["worker"]) {
			t.Fatal("StageOriginalAuthor worker must be eligible to verify incremental diff")
		}

		// Original author cooling -> falls back to non-fix-author reviewerB (never reviewerA).
		w := r.roles["worker"]
		w.recordQuotaWindowFor(w.admissionQuotaScope(w.agent, "room:main"), r.base.Add(2*time.Hour), "room:main", "cooldown")
		picked := pickStageReviewer(r.roles["lead"], step, rec, "room:main", r.now, nil)
		if picked == nil || picked.name == "reviewerA" || picked.name == "worker" {
			t.Fatalf("expected non-fix-author fallback (reviewerB or lead), got %v", picked)
		}

		// If everyone except StageFixAuthor is cooling, pickStageReviewer MUST return nil.
		for _, name := range []string{"lead", "reviewerB"} {
			eng := r.roles[name]
			eng.recordQuotaWindowFor(eng.admissionQuotaScope(eng.agent, "room:main"), r.base.Add(2*time.Hour), "room:main", "cooldown")
		}
		if got := pickStageReviewer(r.roles["lead"], step, rec, "room:main", r.now, nil); got != nil {
			t.Fatalf("must never pick StageFixAuthor when all others are cooling, got %q", got.name)
		}
	})

	t.Run("requirement drift immediately stops swap and wakes lead", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 713, What: "策略调整", Short: "策略调整", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b713", ClosureOriginal: "策略调整", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "reviewerA" {
			t.Fatalf("want initial review on reviewerA, got %+v", jobs)
		}
		_ = followSuperseded(r.roles["reviewerA"], jobs[0], true)

		r.at(3)
		if quiet := r.answer(jobs[0], "成果：需求分歧（当前方案改变了默认开关语义，需拍板）"); quiet {
			t.Fatal("drift verdict must be visible")
		}
		rec := r.record(713)
		if rec.StageReview || rec.StageSwapPending || !rec.StageSwapEscalated || !rec.StageReviewDone {
			t.Fatalf("drift must close stage review and mark escalated: %+v", rec)
		}
		if !strings.Contains(rec.Reason, "需求分歧") {
			t.Fatalf("owner wake reason missing drift notice: %q", rec.Reason)
		}

		r.pass(4)
		all := r.reviews()
		if len(all) != 2 || all[1].Project != "lead" || strings.HasPrefix(all[1].Description, "阶段身份互换复核") {
			t.Fatalf("expected lead escalation wake without swap dispatch, got %+v", all)
		}
	})

	t.Run("swap cap of 2 stops ping-pong and escalates to lead", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 714, What: "互换上限验证", Short: "互换上限验证", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b714", ClosureOriginal: "互换上限验证", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

		// Round 1: reviewerA fixes -> swap #1 -> worker.
		r.pass(1)
		j1 := r.reviews()[0]
		_ = followSuperseded(r.roles[j1.Project], j1, true)
		r.at(2)
		r.answer(j1, "成果：已修待互换复核（提交：1111111，摘要：第一轮顺手修复）")
		if rec := r.record(714); rec.StageSwapCount != 1 || !rec.StageSwapPending {
			t.Fatalf("after swap 1: %+v", rec)
		}

		// Round 2: worker appends another fix -> swap #2 -> non-fix-author (reviewerA, never worker).
		r.pass(3)
		jobs := r.reviews()
		if len(jobs) != 2 || jobs[1].Project != "worker" {
			t.Fatalf("swap 1 should go to worker, got %+v", jobs)
		}
		j2 := jobs[1]
		_ = followSuperseded(r.roles["worker"], j2, true)
		r.at(4)
		r.answer(j2, "成果：已修待互换复核（提交：2222222，摘要：第二轮追加边界修复）")
		if rec := r.record(714); rec.StageSwapCount != 2 || !rec.StageSwapPending || rec.StageFixAuthor != "worker" {
			t.Fatalf("after swap 2: %+v", rec)
		}

		// Round 3: non-fix-author reviewerA gets swap #2; replying fixed again hits cap=2 and escalates to lead.
		r.pass(5)
		jobs = r.reviews()
		if len(jobs) != 3 || jobs[2].Project == "worker" {
			t.Fatalf("swap 2 must go to non-fix-author, got %+v", jobs)
		}
		j3 := jobs[2]
		_ = followSuperseded(r.roles[j3.Project], j3, true)
		r.at(6)
		if quiet := r.answer(j3, "成果：已修待互换复核（提交：3333333，摘要：第三轮仍需修复）"); quiet {
			t.Fatal("cap-exceeded fix reply must be visible")
		}
		rec := r.record(714)
		if rec.StageReview || rec.StageSwapPending || !rec.StageSwapEscalated || !rec.StageReviewDone || rec.StageSwapCount != stageReviewSwapCap {
			t.Fatalf("expected cap=2 escalation state, got %+v", rec)
		}
		if !strings.Contains(rec.Reason, "上限") {
			t.Fatalf("expected cap reason for owner, got %q", rec.Reason)
		}

		r.pass(7)
		jobs = r.reviews()
		if len(jobs) != 4 || jobs[3].Project != "lead" || strings.HasPrefix(jobs[3].Description, "阶段身份互换复核") {
			t.Fatalf("after cap reached, expected lead takeover wake (not another swap), got %+v", jobs)
		}
	})
}

func TestReviewFixSwapTaskReviewRouting(t *testing.T) {
	t.Run("awaiting_author_verify prioritizes original author blocks fix author uses distinct job ID and swap prompt", func(t *testing.T) {
		SetTeamReviewTiers("reviewerB", "lead")
		t.Cleanup(func() { SetTeamReviewTiers("", "") })

		dir := t.TempDir()
		store, err := NewTimerStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ts := NewTimerScheduler(store)
		defer ts.Stop()

		lead := reviewPickRole(t, "lead", "主角色", dir, ts, true)
		worker := reviewPickRole(t, "worker", "作者甲", dir, ts, false)
		reviewerA := reviewPickRole(t, "reviewerA", "复审乙", dir, ts, false)
		reviewerB := reviewPickRole(t, "reviewerB", "复审丙", dir, ts, false)
		now := time.Now().Add(24 * time.Hour).Truncate(time.Hour)

		baseItem := teamTaskBoardItem{
			ID: 721, What: "任务审改互换", Where: "handoff.md",
			Chat: "room:chat", Who: "工作区1worker", Reviewer: "lead",
			ReturnedAt: now,
		}
		swapItem := baseItem
		swapItem.OriginalAuthor = "worker"
		swapItem.FixAuthor = "reviewerA"
		swapItem.FixCommit = "abc9876"
		swapItem.Reviewer = "worker"
		swapItem.SwapCount = 1
		swapItem.SwapLimit = 2
		swapItem.SwapState = "awaiting_author_verify"
		swapItem.SwapNote = "修复空值处理"

		if !taskReviewAuthor(swapItem, reviewerA) {
			t.Fatal("FixAuthor reviewerA must be treated as author (blocked from self-review)")
		}
		if taskReviewAuthor(swapItem, worker) {
			t.Fatal("OriginalAuthor worker must be allowed to verify swapped incremental diff")
		}
		if taskReviewJobID(dir, baseItem, "worker", "returned") == taskReviewJobID(dir, swapItem, "worker", "returned") {
			t.Fatal("swapped taskReviewJobID must differ from pre-swap job ID")
		}

		writeReviewBoard(t, lead, swapItem)
		w := newHandoffWatch(lead)
		w.engines = func() []*Engine { return []*Engine{lead, worker, reviewerA, reviewerB} }
		w.reconcileTaskReviews(now, false)

		jobs := store.List()
		if len(jobs) != 1 || jobs[0].Project != "worker" {
			t.Fatalf("awaiting_author_verify should prioritize OriginalAuthor worker, got %+v", jobs)
		}
		for _, want := range []string{"reviewerA", "abc9876", "增量 diff", "board done 721", "board review-fix 721"} {
			if !strings.Contains(jobs[0].Prompt, want) {
				t.Fatalf("swap task review prompt missing %q:\n%s", want, jobs[0].Prompt)
			}
		}
	})

	t.Run("awaiting_author_verify falls back to non-fix-author when original author cooling and blocks fix-author single-role self-review", func(t *testing.T) {
		dir := t.TempDir()
		store, err := NewTimerStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ts := NewTimerScheduler(store)
		defer ts.Stop()

		worker := reviewPickRole(t, "worker", "作者甲", dir, ts, false)
		reviewerA := reviewPickRole(t, "reviewerA", "复审乙", dir, ts, true)
		reviewerB := reviewPickRole(t, "reviewerB", "复审丙", dir, ts, false)
		now := time.Now().Add(24 * time.Hour).Truncate(time.Hour)

		swapItem := teamTaskBoardItem{
			ID: 722, What: "原作者冷却回退", Chat: "room:chat",
			Who: "工作区1worker", OriginalAuthor: "worker",
			FixAuthor: "reviewerA", FixCommit: "def1234",
			SwapCount: 1, SwapState: "awaiting_author_verify",
			ReturnedAt: now,
		}
		worker.recordQuota(now.Add(2*time.Hour), "room:chat")
		writeReviewBoard(t, reviewerA, swapItem)

		w := newHandoffWatch(reviewerA)
		w.engines = func() []*Engine { return []*Engine{worker, reviewerA, reviewerB} }
		got, _ := w.pickTaskReviewer(swapItem, map[string]int{}, now)
		if got == nil || got.name != "reviewerB" {
			t.Fatalf("expected non-fix-author fallback reviewerB, got %v", got)
		}

		// When only FixAuthor is available, single-role fallback MUST NOT allow self-review.
		reviewerB.recordQuota(now.Add(2*time.Hour), "room:chat")
		if got, _ := w.pickTaskReviewer(swapItem, map[string]int{}, now); got != nil {
			t.Fatalf("hard anti-self-review violated: FixAuthor %q was selected for swap verification", got.name)
		}
	})

	t.Run("escalated swap item is not auto-dispatched", func(t *testing.T) {
		dir := t.TempDir()
		store, err := NewTimerStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ts := NewTimerScheduler(store)
		defer ts.Stop()

		lead := reviewPickRole(t, "lead", "主角色", dir, ts, true)
		worker := reviewPickRole(t, "worker", "作者甲", dir, ts, false)
		reviewerA := reviewPickRole(t, "reviewerA", "复审乙", dir, ts, false)
		now := time.Now().Add(24 * time.Hour).Truncate(time.Hour)

		escItem := teamTaskBoardItem{
			ID: 723, What: "已升级需求分歧", Chat: "room:chat",
			Who: "工作区1worker", OriginalAuthor: "worker",
			FixAuthor: "reviewerA", SwapCount: 2, SwapState: "escalated",
			ReturnedAt: now,
		}
		writeReviewBoard(t, lead, escItem)
		w := newHandoffWatch(lead)
		w.engines = func() []*Engine { return []*Engine{lead, worker, reviewerA} }
		if got, _ := w.pickTaskReviewer(escItem, map[string]int{}, now); got != nil {
			t.Fatalf("escalated swap item must not auto-pick reviewer, got %q", got.name)
		}
		w.reconcileTaskReviews(now, false)
		if len(store.List()) != 0 {
			t.Fatalf("escalated swap item must not queue timers: %+v", store.List())
		}
		if lead.taskReviewPending(&taskReviewRef{Board: 723, ReturnedAt: now, SwapState: "escalated", SwapCount: 2}) {
			t.Fatal("escalated swap item must not be pending auto-review")
		}
	})
}

func TestReviewFixSwapGoalPromptAndTeamRules(t *testing.T) {
	// goalReviewPrompt keeps non_author_review enum and drops read-only-only wording.
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.dataDir = t.TempDir()
	e.SetTeam(t.TempDir(), "主角色", true)
	rep := &pendingReport{
		Key:   "rep-730",
		Board: 730,
		Body:  "completed module update",
		Closure: &goalReceipt{
			Board:    730,
			Original: "更新模块并验证",
		},
	}
	prompt := goalReviewPrompt(e, rep, "check ok")
	if !strings.Contains(prompt, `"non_author_review"`) {
		t.Fatalf("goalReviewPrompt lost non_author_review enum:\n%s", prompt)
	}
	if !strings.Contains(prompt, "一轮扫全") || !strings.Contains(prompt, "审改一体") {
		t.Fatalf("goalReviewPrompt missing single-pass/review-and-fix wording:\n%s", prompt)
	}

	// team-mode-rules.md reflects single-pass + review-and-fix + swap + anti-self-review.
	rules := teamModeRulesFor(DispatchMixed)
	if strings.Contains(rules, "留一名非作者只读审再合") {
		t.Fatalf("team-mode-rules.md still contains legacy read-only review wording:\n%s", rules)
	}
	for _, want := range []string{"一轮扫全", "顺手修", "身份互换", "禁自审"} {
		if !strings.Contains(rules, want) {
			t.Fatalf("team-mode-rules.md missing %q:\n%s", want, rules)
		}
	}
}

func TestReviewFixSwapStagePersistsToBoardAndEnforcesPythonGuard(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available for cross-component board guard check")
	}
	gateDir, err := filepath.Abs("../contrib/gate")
	if err != nil {
		t.Fatal(err)
	}
	checkBoardGuard := func(t *testing.T, boardDir string, item teamTaskBoardItem, viewer string) (string, error) {
		t.Helper()
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		script := "import json,sys; sys.path.insert(0, sys.argv[1]); import board; board._check_review_fix_pass_allowed(json.loads(sys.argv[2]), viewer=sys.argv[3])"
		cmd := exec.Command("python3", "-I", "-c", script, gateDir, string(raw), viewer)
		tmpHome := t.TempDir()
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + tmpHome,
			"TMPDIR=" + tmpHome,
			"BOARD_DIR=" + boardDir,
			"BOTHOUSE_DATA_DIR=" + tmpHome,
			"CC_DATA_DIR=" + tmpHome,
			"GATE_SETUP_DIR=" + tmpHome,
			"BOTHOUSE_TEST=1",
		}
		out, runErr := cmd.CombinedOutput()
		return string(out), runErr
	}

	t.Run("stage swap persists authoritative board row and blocks fix author in python guard", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 741, What: "core state sync", Short: "core state sync", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b741", ClosureOriginal: "core state sync and verify", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

		r.pass(1)
		jobs := r.reviews()
		if len(jobs) != 1 || jobs[0].Project != "reviewerA" {
			t.Fatalf("want initial stage review for reviewerA, got %+v", jobs)
		}
		if followSuperseded(r.roles["reviewerA"], jobs[0], true) {
			t.Fatal("initial stage review job must be claimable")
		}

		r.at(3)
		r.answer(jobs[0], "成果：已修待互换复核（提交：a1b2c3d，摘要：sync board boundary）")

		items := readTeamTaskBoard(r.dir)
		if len(items) != 1 {
			t.Fatalf("expected 1 board item, got %d", len(items))
		}
		got := items[0]
		if got.FixAuthor != "reviewerA" || got.FixCommit != "a1b2c3d" || got.SwapState != "awaiting_author_verify" ||
			got.SwapCount != 1 || got.SwapLimit != stageReviewSwapCap || got.OriginalAuthor != "worker" || got.Reviewer != "worker" {
			t.Fatalf("stage swap did not persist authoritative fields to board.jsonl: %+v", got)
		}
		if len(got.FixCommits) != 1 || got.FixCommits[0] != "a1b2c3d" {
			t.Fatalf("stage swap fix_commits mismatch: %+v", got.FixCommits)
		}

		if out, err := checkBoardGuard(t, r.dir, got, "reviewerA"); err == nil {
			t.Fatalf("python board guard failed to reject stage fix author reviewerA: out=%q", out)
		}
		if out, err := checkBoardGuard(t, r.dir, got, "worker"); err != nil {
			t.Fatalf("python board guard unexpectedly rejected registered verifier worker: %v (%s)", err, out)
		}
		if out, err := checkBoardGuard(t, r.dir, got, "lead"); err == nil {
			t.Fatalf("python board guard failed to reject third-party lead during awaiting_author_verify: out=%q", out)
		}
	})

	t.Run("stage drift escalation persists escalated state and preserves fix author guard on board", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 742, What: "core drift sync", Short: "core drift sync", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b742", ClosureOriginal: "core drift sync", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

		r.pass(1)
		j1 := r.reviews()[0]
		if followSuperseded(r.roles["reviewerA"], j1, true) {
			t.Fatal("j1 must be claimable")
		}
		r.at(2)
		r.answer(j1, "成果：已修待互换复核（提交：111aaaa，摘要：round 1 fix）")

		r.pass(3)
		j2 := r.reviews()[1]
		if followSuperseded(r.roles["worker"], j2, true) {
			t.Fatal("j2 must be claimable")
		}
		r.at(4)
		r.answer(j2, "成果：需求分歧（行为边界与原约定冲突，需拍板）")

		items := readTeamTaskBoard(r.dir)
		got := items[0]
		if got.SwapState != "escalated" || got.FixAuthor != "reviewerA" || got.OriginalAuthor != "worker" {
			t.Fatalf("drift escalation must persist escalated state while keeping fix_author: %+v", got)
		}
		if out, err := checkBoardGuard(t, r.dir, got, "reviewerA"); err == nil {
			t.Fatalf("escalated board row must still block fix_author self-approval: out=%q", out)
		}
	})
}

func TestReviewFixSwapI18nAllFiveLanguages(t *testing.T) {
	langs := []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish}
	for _, key := range []MsgKey{MsgTaskReviewPrompt, MsgTaskReviewSwapPrompt} {
		tbl, ok := messages[key]
		if !ok {
			t.Fatalf("missing i18n table for %q", key)
		}
		for _, lang := range langs {
			tmpl := strings.TrimSpace(tbl[lang])
			if tmpl == "" {
				t.Fatalf("i18n key %q missing translation for %q", key, lang)
			}
			if !strings.Contains(tmpl, "board review-fix") || !strings.Contains(tmpl, "board done") {
				t.Fatalf("i18n key %q lang %q missing review-fix / done commands: %q", key, lang, tmpl)
			}
			i18n := NewI18n(lang)
			var rendered string
			if key == MsgTaskReviewPrompt {
				rendered = i18n.Tf(key, "#901 returned", "demo task", "handoff.md", 901)
			} else {
				rendered = i18n.Tf(key, "#901 returned", "demo task", "reviewerA", "a1b2c3d", "fix nil", 901)
			}
			if strings.Contains(rendered, "%!(") || !strings.Contains(rendered, "901") {
				t.Fatalf("i18n key %q lang %q format mismatch: %q", key, lang, rendered)
			}
		}
	}

	for _, key := range []MsgKey{
		MsgStageSwapStatusDrift,
		MsgStageSwapStatusCap,
		MsgStageSwapStatusPending,
		MsgStageSwapStatusPendingCommit,
	} {
		tbl, ok := messages[key]
		if !ok {
			t.Fatalf("missing i18n table for %q", key)
		}
		for _, lang := range langs {
			tmpl := strings.TrimSpace(tbl[lang])
			if tmpl == "" {
				t.Fatalf("i18n key %q missing translation for %q", key, lang)
			}
			i18n := NewI18n(lang)
			var rendered string
			if key == MsgStageSwapStatusPendingCommit {
				rendered = i18n.Tf(key, "a1b2c3d")
				if strings.Contains(rendered, "%!(") || !strings.Contains(rendered, "a1b2c3d") {
					t.Fatalf("i18n key %q lang %q format mismatch: %q", key, lang, rendered)
				}
			} else {
				rendered = i18n.T(key)
				if strings.TrimSpace(rendered) == "" {
					t.Fatalf("i18n key %q lang %q rendered empty", key, lang)
				}
			}
		}
	}

	// Board display status strings from stage swap/drift/cap must localize for non-Chinese engines.
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	for _, eng := range r.roles {
		eng.i18n = NewI18n(LangEnglish)
	}
	step := teamTaskBoardItem{
		ID: 750, What: "localized status check", Short: "localized status check", Status: "returned",
		Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
		Bound: "b750", ClosureOriginal: "localized status check", GoalVersion: 1,
		ReturnedAt: r.base.Add(-2 * time.Minute),
	}
	r.board(step)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "pending review", "non_author_review")
	r.pass(1)
	j1 := r.reviews()[0]
	_ = followSuperseded(r.roles[j1.Project], j1, true)
	r.at(2)
	r.answer(j1, "成果：已修待互换复核（提交：a1b2c3d，摘要：localize status）")

	got := readTeamTaskBoard(r.dir)[0]
	if strings.Contains(got.Status, "待核增量") || !strings.Contains(got.Status, "a1b2c3d") {
		t.Fatalf("English engine wrote non-localized Chinese swap status: %q", got.Status)
	}
}

func TestReviewFixSwapParseBacktickCommitAndVerdictSummarySeparation(t *testing.T) {
	t.Run("only a complete commit field supplies the fix", func(t *testing.T) {
		for _, detail := range []string{"摘要：旧提交：deadbeef", "提交：deadbeef?", "提交：`deadbeef`oops", "示例：`提交：deadbeef`", "引用「提交：deadbeef」", "提交：TBD，摘要：提交：deadbeef"} {
			if kind, commit, _ := parseStageReviewOutcome("成果：已修待互换复核（" + detail + "）"); kind != "invalid_fix" || commit != "" {
				t.Errorf("%q supplied an invalid fix: %s %s", detail, kind, commit)
			}
		}
	})

	t.Run("inline backtick SHA in structured commit field is preserved", func(t *testing.T) {
		kind, commit, note := parseStageReviewOutcome("成果：已修待互换复核（提交：`deadbeef`，摘要：修复默认值）")
		if kind != "fixed" || commit != "deadbeef" || note != "修复默认值" {
			t.Fatalf("got (%q, %q, %q), want (fixed, deadbeef, 修复默认值)", kind, commit, note)
		}
	})

	t.Run("missing or invalid commit in fixed reply is rejected instead of publishing empty commit", func(t *testing.T) {
		for _, text := range []string{
			"成果：已修待互换复核（摘要：漏写提交）",
			"成果：已修待互换复核（提交：TBD，摘要：占位）",
			"成果：已修待互换复核（提交：--amend，摘要：非法参数）",
		} {
			kind, commit, _ := parseStageReviewOutcome(text)
			if kind == "fixed" || commit != "" {
				t.Fatalf("parseStageReviewOutcome(%q) = (%q, %q), want non-fixed with empty commit", text, kind, commit)
			}
		}
	})

	t.Run("drift wording inside fixed or pass summary does not misclassify verdict as drift", func(t *testing.T) {
		kind, commit, note := parseStageReviewOutcome("成果：已修待互换复核（提交：deadbeef，摘要：修复导致偏离原需求的默认值）")
		if kind != "fixed" || commit != "deadbeef" || !strings.Contains(note, "偏离原需求") {
			t.Fatalf("got (%q, %q, %q), want fixed/deadbeef", kind, commit, note)
		}

		pKind, _, _ := parseStageReviewOutcome("成果：PASS（修复了原本偏离原需求的边界，可合入）")
		if pKind != "pass" {
			t.Fatalf("pass verdict with drift word in summary misclassified as %q", pKind)
		}

		dKind, _, _ := parseStageReviewOutcome("成果：需求分歧（目标行为与原始边界冲突，需拍板）")
		if dKind != "drift" {
			t.Fatalf("explicit drift verdict misclassified as %q", dKind)
		}
	})
}

func TestReviewFixSwapCustomLimitAndCapLatestFixer(t *testing.T) {
	t.Run("custom swap_limit=1 escalates on second fix and retains latest fixer and commit", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 751, What: "custom limit 1", Short: "custom limit 1", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b751", ClosureOriginal: "custom limit 1", GoalVersion: 1,
			SwapLimit:  1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "pending review", "non_author_review")

		// Fix 1 by reviewerA succeeds (swap_count=1, limit=1).
		r.pass(1)
		j1 := r.reviews()[0]
		_ = followSuperseded(r.roles[j1.Project], j1, true)
		r.at(2)
		r.answer(j1, "成果：已修待互换复核（提交：1111111，摘要：first fix）")
		got1 := readTeamTaskBoard(r.dir)[0]
		if got1.SwapState != "awaiting_author_verify" || got1.SwapCount != 1 || got1.SwapLimit != 1 {
			t.Fatalf("after fix 1 with limit=1: %+v", got1)
		}

		// Fix 2 by worker exceeds limit=1 -> escalates while retaining worker + 2222222.
		r.pass(3)
		j2 := r.reviews()[1]
		_ = followSuperseded(r.roles[j2.Project], j2, true)
		r.at(4)
		r.answer(j2, "成果：已修待互换复核（提交：2222222，摘要：second fix exceeds limit 1）")

		rec := r.record(751)
		got2 := readTeamTaskBoard(r.dir)[0]
		if !rec.StageSwapEscalated || rec.StageFixAuthor != "worker" || rec.StageFixCommit != "2222222" || rec.StageSwapCount != 1 {
			t.Fatalf("follow record cap=1 mismatch: %+v", rec)
		}
		if got2.SwapState != "escalated" || got2.FixAuthor != "worker" || got2.FixCommit != "2222222" ||
			got2.SwapCount != 1 || got2.SwapLimit != 1 || len(got2.FixCommits) != 2 || got2.FixCommits[1] != "2222222" {
			t.Fatalf("board cap=1 escalation did not retain latest fixer/commit: %+v", got2)
		}
	})

	t.Run("custom swap_limit=3 allows third fix before escalating on fourth", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 752, What: "custom limit 3", Short: "custom limit 3", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b752", ClosureOriginal: "custom limit 3", GoalVersion: 1,
			SwapLimit:  3,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "pending review", "non_author_review")

		commits := []string{"1111111", "2222222", "3333333"}
		for idx, sha := range commits {
			r.pass(idx*2 + 1)
			jobs := r.reviews()
			j := jobs[len(jobs)-1]
			_ = followSuperseded(r.roles[j.Project], j, true)
			r.at(idx*2 + 2)
			r.answer(j, "成果：已修待互换复核（提交："+sha+"，摘要：round fix）")
		}
		got3 := readTeamTaskBoard(r.dir)[0]
		if got3.SwapState != "awaiting_author_verify" || got3.SwapCount != 3 || got3.SwapLimit != 3 || got3.FixCommit != "3333333" {
			t.Fatalf("3rd fix under swap_limit=3 should still swap, got %+v", got3)
		}

		// 4th fix hits limit=3 and escalates with latest fixer and commit.
		r.pass(7)
		jobs := r.reviews()
		j4 := jobs[len(jobs)-1]
		_ = followSuperseded(r.roles[j4.Project], j4, true)
		r.at(8)
		r.answer(j4, "成果：已修待互换复核（提交：4444444，摘要：fourth fix hits cap）")
		got4 := readTeamTaskBoard(r.dir)[0]
		if got4.SwapState != "escalated" || got4.SwapCount != 3 || got4.FixAuthor != j4.Project || got4.FixCommit != "4444444" {
			t.Fatalf("4th fix under swap_limit=3 must escalate with latest fixer/commit: %+v", got4)
		}
	})
}

func TestReviewFixSwapPersistedCountSurvivesNewStageAndRebind(t *testing.T) {
	t.Run("a persisted resolution replaces stale attribution as a pair", func(t *testing.T) {
		rec := &followRecord{StageFixAuthor: "old", StageFixCommit: "111aaaa", StageSwapCount: 1}
		reconcileFollowSwapState(teamTaskBoardItem{SwapState: "resolved", SwapCount: 2, FixAuthor: "new", FixCommit: "222bbbb"}, rec)
		if rec.StageFixAuthor != "new" || rec.StageFixCommit != "222bbbb" || rec.StageSwapCount != 2 {
			t.Fatalf("inconsistent resolved attribution: %+v", rec)
		}
	})

	t.Run("persisted swap_count=2 without reset-count is enforced after new stage clears local counter", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 753, What: "persisted count across stage", Short: "persisted count across stage", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b753-v2", ClosureOriginal: "persisted count across stage", GoalVersion: 2,
			OriginalAuthor: "worker", FixAuthor: "worker", FixCommit: "2222222",
			FixCommits: []string{"1111111", "2222222"},
			SwapCount:  2, SwapLimit: 2, SwapState: "resolved",
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "new stage review", "non_author_review")

		r.pass(1)
		j1 := r.reviews()[0]
		_ = followSuperseded(r.roles[j1.Project], j1, true)
		r.at(2)
		r.answer(j1, "成果：已修待互换复核（提交：3333333，摘要：should hit persisted cap 2）")

		got := readTeamTaskBoard(r.dir)[0]
		if got.SwapState != "escalated" || got.SwapCount != 2 || got.FixAuthor != j1.Project || got.FixCommit != "3333333" {
			t.Fatalf("persisted swap_count=2 regressed after new stage: %+v", got)
		}
	})

	t.Run("resolved card after explicit reset-count allows swap_count=1", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 754, What: "reset count card", Short: "reset count card", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b754-v2", ClosureOriginal: "reset count card", GoalVersion: 2,
			OriginalAuthor: "worker", FixAuthor: "worker", FixCommit: "2222222",
			SwapCount: 0, SwapLimit: 2, SwapState: "resolved",
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "new stage review", "non_author_review")

		r.pass(1)
		j1 := r.reviews()[0]
		_ = followSuperseded(r.roles[j1.Project], j1, true)
		r.at(2)
		r.answer(j1, "成果：已修待互换复核（提交：4444444，摘要：fresh round after reset）")

		got := readTeamTaskBoard(r.dir)[0]
		if got.SwapState != "awaiting_author_verify" || got.SwapCount != 1 || got.FixAuthor != j1.Project || got.FixCommit != "4444444" {
			t.Fatalf("reset-count card should accept swap 1, got %+v", got)
		}
	})
}

func TestReviewFixSwapPendingBoardSyncBlocksApprovalAndPreventsStaleOverwrite(t *testing.T) {
	t.Run("failed board sync records durable pending update blocks auto-review and reconciles later", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 755, What: "pending sync recovery", Short: "pending sync recovery", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b755", ClosureOriginal: "pending sync recovery", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "pending review", "non_author_review")

		r.pass(1)
		j1 := r.reviews()[0]
		_ = followSuperseded(r.roles[j1.Project], j1, true)

		// Induce deterministic UpdateBoardRow failure by blocking board.jsonl.tmp with a directory.
		blockerDir := filepath.Join(r.dir, "board.jsonl.tmp")
		if err := os.Mkdir(blockerDir, 0o700); err != nil {
			t.Fatal(err)
		}
		r.at(2)
		r.answer(j1, "成果：已修待互换复核（提交：a1b2c3d，摘要：durable pending sync）")

		// Board still has stale state; followPass and taskReviewPending must stay blocked.
		if got := readTeamTaskBoard(r.dir)[0]; got.SwapState != "" {
			t.Fatalf("expected board write to fail while blocker dir exists, got %+v", got)
		}
		if r.roles["lead"].taskReviewPending(&taskReviewRef{Board: 755, ReturnedAt: step.ReturnedAt}) {
			t.Fatal("taskReviewPending must block approval/review while stage swap sync is pending")
		}
		r.pass(3)
		if len(r.reviews()) != 1 {
			t.Fatalf("followPass must not dispatch swap verification while board sync is pending, got %+v", r.reviews())
		}

		// Clear write blocker -> next followPass reconciles board state cleanly.
		if err := os.Remove(blockerDir); err != nil {
			t.Fatal(err)
		}
		r.pass(4)
		got := readTeamTaskBoard(r.dir)[0]
		if got.SwapState != "awaiting_author_verify" || got.FixAuthor != "reviewerA" || got.FixCommit != "a1b2c3d" || got.SwapCount != 1 {
			t.Fatalf("pending board sync did not reconcile after write recovered: %+v", got)
		}
	})

	t.Run("stale pending sync does not overwrite newer board transition", func(t *testing.T) {
		r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
		step := teamTaskBoardItem{
			ID: 756, What: "stale sync guard", Short: "stale sync guard", Status: "已交回",
			Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
			Bound: "b756", ClosureOriginal: "stale sync guard", GoalVersion: 1,
			ReturnedAt: r.base.Add(-2 * time.Minute),
		}
		r.board(step)
		r.at(0)
		seedStageFollowReport(t, r, step, "worker", "pending review", "non_author_review")

		r.pass(1)
		j1 := r.reviews()[0]
		_ = followSuperseded(r.roles[j1.Project], j1, true)

		blockerDir := filepath.Join(r.dir, "board.jsonl.tmp")
		if err := os.Mkdir(blockerDir, 0o700); err != nil {
			t.Fatal(err)
		}
		r.at(2)
		r.answer(j1, "成果：已修待互换复核（提交：a1b2c3d，摘要：older pending update）")
		if err := os.Remove(blockerDir); err != nil {
			t.Fatal(err)
		}

		// A newer authoritative board transition lands before retry runs.
		newer := step
		newer.SwapState = "resolved"
		newer.SwapCount = 1
		newer.FixAuthor = "reviewerB"
		newer.FixCommit = "9999999"
		newer.SwapNote = "newer board decision"
		r.board(newer)

		r.pass(3)
		got := readTeamTaskBoard(r.dir)[0]
		if got.SwapState != "resolved" || got.FixAuthor != "reviewerB" || got.FixCommit != "9999999" {
			t.Fatalf("stale pending sync overwrote newer board transition: %+v", got)
		}
	})
}

func TestReviewFixSwapResolvedExcludesFixAuthorAndCachedJob(t *testing.T) {
	dir := t.TempDir()
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	defer ts.Stop()

	worker := reviewPickRole(t, "worker", "作者甲", dir, ts, false)
	reviewerA := reviewPickRole(t, "reviewerA", "复审乙", dir, ts, true)
	now := time.Now().Add(24 * time.Hour).Truncate(time.Hour)

	resolvedItem := teamTaskBoardItem{
		ID: 757, What: "resolved self-review block", Chat: "room:chat",
		Who: "工作区1worker", OriginalAuthor: "worker",
		FixAuthor: "reviewerA", FixCommit: "def1234",
		SwapCount: 1, SwapState: "resolved",
		ReturnedAt: now,
	}
	writeReviewBoard(t, reviewerA, resolvedItem)

	// 1. Original author cooling -> single-role fallback must NOT pick FixAuthor reviewerA in resolved state.
	worker.recordQuota(now.Add(2*time.Hour), "room:chat")
	w := newHandoffWatch(reviewerA)
	w.engines = func() []*Engine { return []*Engine{worker, reviewerA} }
	if got, _ := w.pickTaskReviewer(resolvedItem, map[string]int{}, now); got != nil {
		t.Fatalf("resolved swap item allowed single-role fallback to FixAuthor %q", got.name)
	}

	// 2. Seed a cached fired job on ineligible FixAuthor reviewerA; even after worker recovers,
	// pickTaskReviewer must reject the cached job and select worker.
	cachedID := taskReviewJobID(dir, resolvedItem, reviewerA.name, "returned")
	silent := true
	cachedJob := &TimerJob{
		ID: cachedID, Project: reviewerA.name, SessionKey: "room:chat",
		ScheduledAt: now, CreatedAt: now, Fired: true, Silent: &silent,
		TaskReview: &taskReviewRef{
			Board: resolvedItem.ID, ReturnedAt: now, Stage: "returned",
			SwapState: resolvedItem.SwapState, SwapCount: resolvedItem.SwapCount,
		},
	}
	if err := store.Add(cachedJob); err != nil {
		t.Fatal(err)
	}
	// Pre-run guard in prepareTaskReview must also reject ineligible FixAuthor.
	if prepared, err := reviewerA.prepareTaskReview(cachedJob, now); err != nil || prepared != nil {
		t.Fatalf("prepareTaskReview must skip ineligible FixAuthor, got prepared=%+v err=%v", prepared, err)
	}
	// While worker is still cooling, cached job on reviewerA must still yield nil.
	if got, _ := w.pickTaskReviewer(resolvedItem, map[string]int{}, now); got != nil {
		t.Fatalf("cached job on ineligible FixAuthor was returned while others cooling: %q", got.name)
	}
	// Once worker recovers, cached job on reviewerA must be ignored and worker selected.
	worker.quotaMu.Lock()
	worker.quotaState.Until = time.Time{}
	worker.quotaMu.Unlock()
	worker.recoverQuotaFor(worker.admissionQuotaScope(worker.agent, "room:chat"))
	if got, _ := w.pickTaskReviewer(resolvedItem, map[string]int{}, now); got == nil || got.name != "worker" {
		t.Fatalf("after worker recovered, expected worker instead of cached FixAuthor, got %v", got)
	}
}

func TestReviewFixSwapRebindPreservesPendingBoardSync(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	step := teamTaskBoardItem{
		ID: 758, What: "rebind preserves pending sync", Short: "rebind sync", Status: "已交回",
		Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
		Bound: "b758-v1", ClosureOriginal: "rebind test", GoalVersion: 1,
		ReturnedAt: r.base.Add(-2 * time.Minute),
	}
	r.board(step)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

	r.pass(1)
	jobs := r.reviews()
	if len(jobs) != 1 || jobs[0].Project != "reviewerA" {
		t.Fatalf("expected reviewerA job, got %+v", jobs)
	}
	blocker := filepath.Join(r.dir, "board.jsonl.tmp")
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	r.at(2)
	r.answer(jobs[0], "成果：已修待互换复核（提交：d4e5f6a，摘要：fix before rebind）")
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}

	// Rebind only (no newer swap decision): pending sync must apply cleanly on retry, not get discarded.
	rebound := step
	rebound.Bound = "b758-v2"
	r.board(rebound)

	r.pass(3)
	got := readTeamTaskBoard(r.dir)[0]
	if got.SwapState != "awaiting_author_verify" || got.FixAuthor != "reviewerA" || got.FixCommit != "d4e5f6a" || got.SwapCount != 1 {
		t.Fatalf("rebind without swap decision lost pending swap sync: %+v", got)
	}
}

func TestReviewFixSwapMalformedFixVerdictStaysPendingInFollowEvent(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	step := teamTaskBoardItem{
		ID: 759, What: "malformed fix stays pending", Short: "malformed fix", Status: "已交回",
		Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
		Bound: "b759", ClosureOriginal: "malformed fix test", GoalVersion: 1,
		ReturnedAt: r.base.Add(-2 * time.Minute),
	}
	r.board(step)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

	r.pass(1)
	jobs := r.reviews()
	if len(jobs) != 1 || jobs[0].Project != "reviewerA" {
		t.Fatalf("expected reviewerA job, got %+v", jobs)
	}
	r.at(2)
	r.answer(jobs[0], "成果：已修待互换复核（提交：not-a-sha，摘要：claimed fix without valid hash）")

	rec := r.record(step.ID)
	if rec.StageReviewDone || !rec.StageReview {
		t.Fatalf("malformed fix verdict must keep stage review pending (not completed): %+v", rec)
	}
	if rec.StageFixAuthor != "" || rec.StageSwapCount != 0 {
		t.Fatalf("malformed fix verdict must not record fixer or increment count: %+v", rec)
	}
}

func TestReviewFixSwapStagePrefersRegisteredVerifierBeforeOriginalAuthor(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA", "reviewerB")
	step := teamTaskBoardItem{
		ID: 760, What: "stage registered verifier priority", Short: "stage verifier", Status: "待核增量(222bbbb)",
		Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
		OriginalAuthor: "worker", FixAuthor: "reviewerB", FixCommit: "222bbbb",
		SwapCount: 2, SwapState: "awaiting_author_verify", Reviewer: "reviewerA",
		Bound: "b760", GoalVersion: 1,
	}
	rec := &followRecord{
		Owner: "lead", StageReview: true, StageSwapPending: true,
		StageOriginalAuthor: "worker", StageFixAuthor: "reviewerB", StageFixCommit: "222bbbb", StageSwapCount: 2,
	}
	picked := pickStageReviewer(r.roles["lead"], step, rec, "room:main", r.base, nil)
	if picked == nil || picked.name != "reviewerA" {
		t.Fatalf("expected registered verifier reviewerA before original author worker, got %v", picked)
	}
}

func TestReviewFixSwapTaskReviewLinkedAuthorityAndRegisteredVerifierPriority(t *testing.T) {
	dir := t.TempDir()
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	defer ts.Stop()

	lead := reviewPickRole(t, "lead", "主角色", dir, ts, true)
	worker := reviewPickRole(t, "worker", "作者甲", dir, ts, false)
	reviewerA := reviewPickRole(t, "reviewerA", "复审甲", dir, ts, false)
	reviewerB := reviewPickRole(t, "reviewerB", "复审乙", dir, ts, false)
	now := time.Now().Add(24 * time.Hour).Truncate(time.Hour)

	// 1. Unmirrored review card linked to active target with FixAuthor=reviewerB must exclude reviewerB and respect escalation.
	target := teamTaskBoardItem{
		ID: 761, What: "impl target", Chat: "room:chat", Who: "工作区1worker",
		OriginalAuthor: "worker", FixAuthor: "reviewerB", FixCommit: "111aaaa",
		SwapCount: 1, SwapState: "awaiting_author_verify", Reviewer: "worker",
	}
	reviewCard := teamTaskBoardItem{
		ID: 762, What: "unmirrored review card", Chat: "room:chat", Who: "工作区2reviewerA",
		TaskKind: "review", ReviewTarget: 761, ReturnedAt: now,
	}
	writeReviewBoard(t, lead, target, reviewCard)
	w := newHandoffWatch(lead)
	w.engines = func() []*Engine { return []*Engine{lead, worker, reviewerA, reviewerB} }

	// Cooling worker, lead, reviewerA leaves only reviewerB -> must return nil (never pick linked FixAuthor).
	for _, eng := range []*Engine{lead, worker, reviewerA} {
		eng.recordQuota(now.Add(2*time.Hour), "room:chat")
	}
	if got, _ := w.pickTaskReviewer(reviewCard, map[string]int{}, now); got != nil {
		t.Fatalf("unmirrored linked review card selected linked FixAuthor %q", got.name)
	}
	silent := true
	prepJob := &TimerJob{
		ID:      taskReviewJobID(dir, reviewCard, reviewerB.name, "returned"),
		Project: reviewerB.name, SessionKey: "room:chat", ScheduledAt: now, CreatedAt: now, Silent: &silent,
		TaskReview: &taskReviewRef{Board: reviewCard.ID, ReturnedAt: now, Stage: "returned"},
	}
	if prepared, err := reviewerB.prepareTaskReview(prepJob, now); err != nil || prepared != nil {
		t.Fatalf("prepareTaskReview must reject linked FixAuthor reviewerB, got prepared=%+v err=%v", prepared, err)
	}

	// Recover all roles, then escalate linked target -> dispatch must block completely.
	for _, eng := range []*Engine{lead, worker, reviewerA} {
		eng.quotaMu.Lock()
		eng.quotaState.Until = time.Time{}
		eng.quotaMu.Unlock()
		eng.recoverQuotaFor(eng.admissionQuotaScope(eng.agent, "room:chat"))
	}
	target.SwapState = "escalated"
	writeReviewBoard(t, lead, target, reviewCard)
	if got, _ := w.pickTaskReviewer(reviewCard, map[string]int{}, now); got != nil {
		t.Fatalf("escalated linked target must block review dispatch, got %q", got.name)
	}

	// 2. Round 2 fix by OriginalAuthor worker with Reviewer=reviewerA: registered verifier reviewerA must beat tier role lead.
	SetTeamReviewTiers("lead", "")
	t.Cleanup(func() { SetTeamReviewTiers("", "") })
	round2 := teamTaskBoardItem{
		ID: 763, What: "round2 registered verifier beats tier", Chat: "room:chat",
		Who: "工作区1worker", OriginalAuthor: "worker", FixAuthor: "worker", FixCommit: "222bbbb",
		SwapCount: 2, SwapState: "awaiting_author_verify", Reviewer: "reviewerA",
		ReturnedAt: now,
	}
	writeReviewBoard(t, lead, round2)
	if got, _ := w.pickTaskReviewer(round2, map[string]int{}, now); got == nil || got.name != "reviewerA" {
		t.Fatalf("expected registered swap verifier reviewerA before tier role lead, got %v", got)
	}
}

func TestReviewFixSwapRebindReplayDoesNotFabricateHandback(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	step := teamTaskBoardItem{
		ID: 764, What: "rebind replay preserves active ws", Short: "rebind replay", Status: "已交回",
		Chat: "room:main", SK: "room:main", Who: "工作区1worker", Dispatcher: "lead",
		Bound: "2027-01-01T10:00:00Z", ClosureOriginal: "rebind replay test", GoalVersion: 1,
		ReturnedAt: r.base.Add(-2 * time.Minute),
	}
	r.board(step)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "待非作者复审", "non_author_review")

	r.pass(1)
	jobs := r.reviews()
	if len(jobs) != 1 || jobs[0].Project != "reviewerA" {
		t.Fatalf("expected reviewerA job, got %+v", jobs)
	}
	tmpBlocker := filepath.Join(r.dir, "board.jsonl.tmp")
	if err := os.Mkdir(tmpBlocker, 0o700); err != nil {
		t.Fatal(err)
	}
	r.at(2)
	r.answer(jobs[0], "成果：已修待互换复核（提交：abc1234，摘要：修复并发锁）")
	if err := os.Remove(tmpBlocker); err != nil {
		t.Fatal(err)
	}

	// Simulate board.rebind assigning a new workspace and removing returned_at while paused.
	rebound := step
	rebound.Bound = "2027-01-01T11:00:00Z"
	rebound.WS = "room:ws2"
	rebound.Status = "在做"
	rebound.Paused = "waiting"
	rebound.ReturnedAt = time.Time{}
	r.board(rebound)

	r.pass(3)

	rows := readTeamTaskBoard(r.dir)
	if len(rows) != 1 {
		t.Fatalf("expected 1 board row, got %d", len(rows))
	}
	got := rows[0]
	if got.FixAuthor != "reviewerA" || got.FixCommit != "abc1234" || got.SwapCount != 1 {
		t.Fatalf("expected fix metadata synced across rebind, got %+v", got)
	}
	if !got.ReturnedAt.IsZero() {
		t.Fatalf("rebind replay must not fabricate returned_at for active workspace, got %v", got.ReturnedAt)
	}
	if got.Status != "在做" || got.Paused != "waiting" {
		t.Fatalf("rebind replay must preserve new binding status/paused, got status=%q paused=%q", got.Status, got.Paused)
	}
}

func TestReviewFixSwapLinkedChainFreshnessPendingSyncAndIsolation(t *testing.T) {
	dir := t.TempDir()
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	defer ts.Stop()

	lead := reviewPickRole(t, "lead", "主角色", dir, ts, true)
	worker := reviewPickRole(t, "worker", "作者甲", dir, ts, false)
	reviewerA := reviewPickRole(t, "reviewerA", "复审甲", dir, ts, false)
	reviewerB := reviewPickRole(t, "reviewerB", "复审乙", dir, ts, false)
	now := time.Now().Add(24 * time.Hour).Truncate(time.Hour)

	// 1. Fractional-second local timestamp vs Z-suffixed archived timestamp (instant comparison, not lexical).
	doneRoot := teamTaskBoardItem{
		ID: 770, What: "archived root", Chat: "room:chat", Who: "工作区1worker",
		OriginalAuthor: "worker", FixAuthor: "reviewerA", FixCommit: "111aaaa",
		SwapCount: 1, SwapState: "awaiting_author_verify", Reviewer: "worker",
		SwapUpdatedAt: "2027-01-01T12:00:00Z",
	}
	doneBytes, err := json.Marshal(doneRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "board-done.jsonl"), append(doneBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	localNewer := teamTaskBoardItem{
		ID: 771, What: "local newer fractional", Chat: "room:chat", Who: "工作区2reviewerB",
		TaskKind: "review", ReviewTarget: 770, ReturnedAt: now,
		OriginalAuthor: "worker", FixAuthor: "reviewerB", FixCommit: "222bbbb",
		SwapCount: 2, SwapState: "awaiting_author_verify", Reviewer: "reviewerA",
		SwapUpdatedAt: "2027-01-01T12:00:00.500001+00:00",
	}
	writeReviewBoard(t, lead, localNewer)
	t.Run("a return is not a newer swap when the commit is an archived predecessor", func(t *testing.T) {
		archived := doneRoot
		archived.FixCommits = []string{"222bbbb", "111aaaa"}
		archived.SwapCount = 2
		d := t.TempDir()
		data, err := json.Marshal(archived)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "board-done.jsonl"), append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		stale := localNewer
		stale.SwapUpdatedAt = ""
		stale.ReturnedAt = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
		stale.SwapCount = 1
		if got := resolveTaskReviewSwapItem(d, stale); got.FixAuthor != archived.FixAuthor {
			t.Fatalf("stale mirror selected: %+v", got)
		}
	})
	resolved := resolveTaskReviewSwapItem(dir, localNewer)
	if resolved.FixAuthor != "reviewerB" || resolved.FixCommit != "222bbbb" {
		t.Fatalf("expected fractional-second local update to beat earlier Z archived timestamp, got %+v", resolved)
	}

	// 2. Three-hop leaf(unmirrored) -> active middle(newer post-archive fix) -> archived root(older fix).
	activeMid := teamTaskBoardItem{
		ID: 772, What: "active middle", Chat: "room:chat", Who: "工作区2reviewerB",
		SwapTarget: 770, OriginalAuthor: "worker", FixAuthor: "reviewerB", FixCommit: "333cccc",
		SwapCount: 2, SwapState: "awaiting_author_verify", Reviewer: "reviewerA",
		SwapUpdatedAt: "2027-01-01T12:05:00+00:00",
	}
	unmirroredLeaf := teamTaskBoardItem{
		ID: 773, What: "unmirrored leaf", Chat: "room:chat", Who: "工作区3lead",
		TaskKind: "review", ReviewTarget: 772, ReturnedAt: now,
	}
	writeReviewBoard(t, lead, activeMid, unmirroredLeaf)
	resolvedLeaf := resolveTaskReviewSwapItem(dir, unmirroredLeaf)
	if resolvedLeaf.FixAuthor != "reviewerB" || resolvedLeaf.FixCommit != "333cccc" {
		t.Fatalf("expected deepest active middle to supersede older archived root, got %+v", resolvedLeaf)
	}

	// 3. Pending stage swap sync on root in leaf -> middle -> root must block leaf pending/pick/prepare.
	rootActive := teamTaskBoardItem{
		ID: 774, What: "active root", Chat: "room:chat", Who: "工作区1worker",
		OriginalAuthor: "worker", FixAuthor: "reviewerA", FixCommit: "444dddd",
		SwapCount: 1, SwapState: "awaiting_author_verify", Reviewer: "worker",
	}
	midActive := teamTaskBoardItem{
		ID: 775, What: "middle", Chat: "room:chat", Who: "工作区2reviewerA",
		ReviewTarget: 774,
	}
	leafActive := teamTaskBoardItem{
		ID: 776, What: "leaf", Chat: "room:chat", Who: "工作区3reviewerB",
		TaskKind: "review", ReviewTarget: 775, ReturnedAt: now,
	}
	writeReviewBoard(t, lead, rootActive, midActive, leafActive)
	book := followBook{
		774: &followRecord{
			Owner: "lead",
			PendingSwapSync: &stageSwapPendingSync{
				FixAuthor: "reviewerB", FixCommit: "555eeee", SwapCount: 2, SwapState: "awaiting_author_verify",
			},
		},
	}
	bookRaw, err := json.Marshal(book)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "goal-follow.json"), bookRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	w := newHandoffWatch(lead)
	w.engines = func() []*Engine { return []*Engine{lead, worker, reviewerA, reviewerB} }
	if got, _ := w.pickTaskReviewer(leafActive, map[string]int{}, now); got != nil {
		t.Fatalf("pending sync on root of 3-hop chain must block pickTaskReviewer on leaf, got %q", got.name)
	}
	ref := &taskReviewRef{Board: leafActive.ID, ReturnedAt: now, Stage: "returned", SwapState: "awaiting_author_verify", SwapCount: 1}
	if lead.taskReviewPending(ref) {
		t.Fatal("pending sync on root of 3-hop chain must block taskReviewPending on leaf")
	}
	silent := true
	leafJob := &TimerJob{
		ID:      taskReviewJobID(dir, leafActive, worker.name, "returned"),
		Project: worker.name, SessionKey: "room:chat", ScheduledAt: now, CreatedAt: now, Silent: &silent,
		TaskReview: ref,
	}
	if prepared, err := worker.prepareTaskReview(leafJob, now); err != nil || prepared != nil {
		t.Fatalf("pending sync on root of 3-hop chain must block prepareTaskReview on leaf, got %+v err=%v", prepared, err)
	}

	// 4. Channel isolation: linked target in isolated channel denies reviewerA from selection and prompt preparation.
	isoDir := t.TempDir()
	installTestIsolationLookup(t, func(string) (bool, bool) { return true, true })
	if err := os.WriteFile(filepath.Join(isoDir, "channel_isolation.json"), []byte(`{
		"channels": {
			"room:secret": {"deny_bots": ["reviewerA"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, eng := range []*Engine{lead, worker, reviewerA, reviewerB} {
		eng.dataDir = isoDir
	}
	secretTarget := teamTaskBoardItem{
		ID: 777, What: "secret target", Chat: "room:secret", Who: "工作区1worker",
		OriginalAuthor: "worker", FixAuthor: "reviewerB", FixCommit: "666ffff",
		SwapCount: 1, SwapState: "awaiting_author_verify", Reviewer: "reviewerA",
		SwapNote: "SECRET-INTERNAL-NOTE",
	}
	publicReview := teamTaskBoardItem{
		ID: 778, What: "public review card", Chat: "room:chat", Who: "工作区2lead",
		TaskKind: "review", ReviewTarget: 777, ReturnedAt: now,
	}
	writeReviewBoard(t, lead, secretTarget, publicReview)
	if got, _ := w.pickTaskReviewer(publicReview, map[string]int{}, now); got == nil || got.name == "reviewerA" {
		t.Fatalf("denied bot reviewerA must not be selected for linked target in isolated channel, got %v", got)
	}
	pubRef := &taskReviewRef{Board: publicReview.ID, ReturnedAt: now, Stage: "returned", SwapState: "awaiting_author_verify", SwapCount: 1}
	deniedJob := &TimerJob{
		ID:      taskReviewJobID(dir, publicReview, reviewerA.name, "returned"),
		Project: reviewerA.name, SessionKey: "room:chat", ScheduledAt: now, CreatedAt: now, Silent: &silent,
		TaskReview: pubRef,
	}
	if prepared, err := reviewerA.prepareTaskReview(deniedJob, now); err != nil || prepared != nil {
		t.Fatalf("prepareTaskReview must suppress linked review for denied bot instead of leaking target note, got %+v err=%v", prepared, err)
	}
}
