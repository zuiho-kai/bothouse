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
		for _, want := range []string{"[阶段身份互换复核]", "reviewerA", "a1b2c3d", "修复边界空指针", "增量 diff", "增量复核通过", "需求分歧"} {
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
			t.Fatalf("python board guard unexpectedly rejected original author worker: %v (%s)", err, out)
		}
		if out, err := checkBoardGuard(t, r.dir, got, "lead"); err != nil {
			t.Fatalf("python board guard unexpectedly rejected non-fix-author lead: %v (%s)", err, out)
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
