package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// swapRoundRig seeds one returned card whose first stage review is queued to reviewerA.
func swapRoundRig(t *testing.T, step teamTaskBoardItem) (*followRig, teamTaskBoardItem, *TimerJob) {
	t.Helper()
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "lead", "lead", "worker", "reviewerA")
	step.What, step.Short, step.ClosureOriginal = "swap round", "swap round", "swap round"
	step.Status, step.Who, step.Dispatcher = "已交回", "工作区1worker", "lead"
	step.Chat, step.SK, step.Bound, step.GoalVersion = "room:main", "room:main", "b-round", 1
	step.ReturnedAt = r.base.Add(-2 * time.Minute)
	r.board(step)
	r.at(0)
	seedStageFollowReport(t, r, step, "worker", "pending review", "non_author_review")
	r.pass(1)
	jobs := r.reviews()
	if len(jobs) != 1 {
		t.Fatalf("want one stage review, got %+v", jobs)
	}
	_ = followSuperseded(r.roles[jobs[0].Project], jobs[0], true)
	return r, step, jobs[0]
}

func registerSwapFix(r *followRig, step teamTaskBoardItem, commit string) teamTaskBoardItem {
	step.OriginalAuthor, step.FixAuthor, step.Reviewer = "worker", "reviewerA", "worker"
	step.FixCommit, step.FixCommits = commit, []string{commit}
	step.SwapCount, step.SwapState = 1, "awaiting_author_verify"
	step.SwapUpdatedAt = r.now.UTC().Format(time.RFC3339Nano)
	r.board(step)
	return step
}

func TestReviewFixSwapRegisteredFixIsCountedOnce(t *testing.T) {
	const full = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	cases := []struct {
		name       string
		registered string
		reported   string
	}{
		{name: "full_to_full", registered: full, reported: full},
		{name: "full_to_9char", registered: full, reported: full[:9]},
		{name: "6char_exact", registered: "deadbe", reported: "deadbe"},
		{name: "full_to_6char", registered: full, reported: "deadbe"},
		{name: "full_to_4char", registered: full, reported: "dead"},
		{name: "6char_case_insensitive", registered: "DEADBE", reported: "deadbe"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 781, SwapLimit: 1})
			r.at(2)
			registerSwapFix(r, step, tc.registered)
			r.at(3)
			r.answer(job, "成果：已修待互换复核（提交："+tc.reported+"，摘要：fix）")

			rec, row := r.record(781), readTeamTaskBoard(r.dir)[0]
			if rec.StageSwapEscalated || !rec.StageSwapPending || rec.StageSwapCount != 1 {
				t.Fatalf("one fix reported twice (%s -> %s) must stay round 1: %+v", tc.registered, tc.reported, rec)
			}
			if row.SwapState != "awaiting_author_verify" || row.SwapCount != 1 || row.Reviewer != "worker" || len(row.FixCommits) != 1 {
				t.Fatalf("registered board row changed: %+v", row)
			}
			r.pass(4)
			jobs := r.reviews()
			if len(jobs) != 2 || jobs[1].Project != "worker" || !strings.HasPrefix(jobs[1].Description, "阶段身份互换复核") {
				t.Fatalf("want incremental verification by worker, got %+v", jobs)
			}
		})
	}

	t.Run("distinct_short_commit_still_counts_as_new_fix", func(t *testing.T) {
		r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 781, SwapLimit: 1})
		r.at(2)
		registerSwapFix(r, step, "deadbe")
		r.at(3)
		r.answer(job, "成果：已修待互换复核（提交：cafebe，摘要：second fix）")

		rec, row := r.record(781), readTeamTaskBoard(r.dir)[0]
		if !rec.StageSwapEscalated || rec.StageSwapPending || row.SwapState != "escalated" {
			t.Fatalf("distinct second fix over swap_limit=1 must escalate: rec=%+v row=%+v", rec, row)
		}
	})
}

func TestSameStageFixCommit(t *testing.T) {
	const full = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{full, full, true},
		{full, "deadbe", true},
		{"deadbe", full, true},
		{"deadbe", "deadbe", true},
		{"DEADBE", "deadbe", true},
		{"dead", "deadbeef", true},
		{"dea", "deadbeef", false},
		{"", "deadbeef", false},
		{"deadbe", "cafebe", false},
		{"not-hex", "not-hex", false},
	} {
		if got := sameStageFixCommit(tc.a, tc.b); got != tc.want {
			t.Fatalf("sameStageFixCommit(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestReviewFixSwapEarlierPassDoesNotCloseNewerFix(t *testing.T) {
	r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 782})
	r.at(2)
	registerSwapFix(r, step, "deadbeef")
	r.at(3)
	r.answer(job, "成果：PASS（无阻塞，可合入）")
	rec := r.record(782)
	if rec.StageReviewDone || !rec.StageReview || !rec.StageSwapPending || rec.StageFixCommit != "deadbeef" {
		t.Fatalf("a pass dispatched before the fix closed its round: %+v", rec)
	}
	r.pass(4)
	jobs := r.reviews()
	if len(jobs) != 2 || jobs[1].Project != "worker" || !strings.Contains(jobs[1].Prompt, "deadbeef") {
		t.Fatalf("want incremental verification by worker, got %+v", jobs)
	}
	_ = followSuperseded(r.roles["worker"], jobs[1], true)
	r.at(5)
	r.answer(jobs[1], "成果：PASS（增量复核通过，可合入）")
	if rec := r.record(782); !rec.StageReviewDone || rec.StageSwapPending {
		t.Fatalf("the current round's pass must close it: %+v", rec)
	}
}

func TestReviewFixSwapNewRoundIgnoresEarlierManualReview(t *testing.T) {
	r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 783})
	manual := teamTaskBoardItem{
		ID: 784, What: "manual review", Status: "已交回", Chat: "room:main", SK: "room:main",
		Who: "工作区2lead", Dispatcher: "lead", TaskKind: "review", ReviewTarget: 783,
		Bound: "b-manual", ReturnedAt: r.base.Add(2 * time.Minute),
	}
	r.board(step, manual)
	r.at(3)
	r.answer(job, "成果：已修待互换复核（提交：deadbeef，摘要：fix）")
	r.pass(4)
	rec := r.record(783)
	if rec.StageReviewDone || !rec.StageReview || rec.ReviewAssignee != "worker" {
		t.Fatalf("a review returned before the fix closed the new round: %+v", rec)
	}
}

func TestReviewFixSwapIgnoresActivePreRoundManualReviewAndLateReturn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		boundFn   func(base time.Time) string
		archiveIt bool
	}{
		{
			name:    "rfc3339_bound_returns_on_board",
			boundFn: func(base time.Time) string { return base.Add(1 * time.Minute).Format(time.RFC3339Nano) },
		},
		{
			name:      "rfc3339_bound_closes_to_done",
			boundFn:   func(base time.Time) string { return base.Add(1 * time.Minute).Format(time.RFC3339Nano) },
			archiveIt: true,
		},
		{
			name:    "opaque_bound_active_before_open_returns_after",
			boundFn: func(time.Time) string { return "b-pre-round" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 789})
			// Cool worker & lead only in the sub-check after checking non-adoption, or check directly.
			manual := teamTaskBoardItem{
				ID: 790, What: "manual review", Status: "在做", Chat: "room:main", SK: "room:main",
				Who: "工作区2lead", Dispatcher: "lead", TaskKind: "review", ReviewTarget: 789,
				WS: "room:ws2", Bound: tc.boundFn(r.base),
			}
			r.board(step, manual)
			r.at(3)
			r.answer(job, "成果：已修待互换复核（提交：deadbeef，摘要：fix）")

			// While the pre-round manual review is still active, it must not be adopted or block incremental verification.
			r.pass(4)
			rec := r.record(789)
			if rec.ManualReviewID != 0 || rec.StageReviewDone || !rec.StageReview || rec.ReviewAssignee != "worker" {
				t.Fatalf("pre-round active manual review was adopted or blocked swap verification: %+v", rec)
			}
			jobs := r.reviews()
			if len(jobs) != 2 || jobs[1].Project != "worker" || !strings.HasPrefix(jobs[1].Description, "阶段身份互换复核") {
				t.Fatalf("want incremental verification dispatched to worker, got %+v", jobs)
			}

			// Even when the pre-round manual review later returns after StageRequestedAt, it must not conclude the swap round.
			manual.WS = ""
			manual.Status = "已交回"
			manual.ReturnedAt = r.base.Add(5 * time.Minute)
			items := readTeamTaskBoard(r.dir)
			var curStep teamTaskBoardItem
			for _, it := range items {
				if it.ID == 789 {
					curStep = it
					break
				}
			}
			if tc.archiveIt {
				doneLine := `{"id":790,"what":"manual review","chat":"room:main","sk":"room:main","task_kind":"review","review_target":789,"bound":"` + manual.Bound + `","returned_at":"` + manual.ReturnedAt.Format(time.RFC3339Nano) + `","review_accepted_at":"` + manual.ReturnedAt.Format(time.RFC3339Nano) + `","done_at":"01-02 12:05","status":"已完成"}` + "\n"
				if err := os.WriteFile(filepath.Join(r.dir, "board-done.jsonl"), []byte(doneLine), 0600); err != nil {
					t.Fatal(err)
				}
				r.board(curStep)
				items = readTeamTaskBoard(r.dir)
			} else {
				r.board(curStep, manual)
				items = readTeamTaskBoard(r.dir)
			}
			if st, id, _ := manualReviewStatus(r.roles["lead"], items, curStep, &rec, r.base.Add(6*time.Minute)); st != manualReviewNone || id != 0 {
				t.Fatalf("pre-round manual review returning after StageRequestedAt must be ignored, got state=%v id=%d", st, id)
			}

			// Direct probe without openSwapRound snapshot (e.g. restored record with StageSwapPending + StageRequestedAt).
			if tc.boundFn(r.base) != "b-pre-round" {
				bareRec := &followRecord{
					StageReview:      true,
					StageSwapPending: true,
					StageRequestedAt: r.base.Add(3 * time.Minute),
				}
				if st, id, _ := manualReviewStatus(r.roles["lead"], items, curStep, bareRec, r.base.Add(6*time.Minute)); st != manualReviewNone || id != 0 {
					t.Fatalf("bare swap record must ignore manual review bound before StageRequestedAt, got state=%v id=%d", st, id)
				}
			}
		})
	}

	t.Run("post_round_manual_review_is_adopted_and_concludes_round", func(t *testing.T) {
		r, _, job := swapRoundRig(t, teamTaskBoardItem{ID: 791})
		r.at(3)
		r.answer(job, "成果：已修待互换复核（提交：deadbeef，摘要：fix）")

		items := readTeamTaskBoard(r.dir)
		curStep := items[0]
		postManual := teamTaskBoardItem{
			ID: 792, What: "incremental manual review", Status: "在做", Chat: "room:main", SK: "room:main",
			Who: "工作区2worker", Dispatcher: "lead", TaskKind: "review", ReviewTarget: 791,
			WS: "room:ws2", Bound: r.base.Add(4 * time.Minute).Format(time.RFC3339Nano),
		}
		r.board(curStep, postManual)
		r.pass(4)
		rec := r.record(791)
		if rec.ManualReviewID != 792 || rec.StageReviewDone || !rec.StageReview {
			t.Fatalf("post-round active manual review should be adopted: %+v", rec)
		}
		if len(r.reviews()) != 1 {
			t.Fatalf("adopted post-round manual review should suppress duplicate auto-dispatch, got %+v", r.reviews())
		}

		postManual.WS = ""
		postManual.Status = "已交回"
		postManual.ReturnedAt = r.base.Add(6 * time.Minute)
		r.board(curStep, postManual)
		r.pass(6)
		rec = r.record(791)
		if !rec.StageReviewDone || rec.StageReview || rec.StageSwapPending {
			t.Fatalf("post-round manual review return should conclude swap round: %+v", rec)
		}
	})

	t.Run("rebound_prior_manual_review_card_after_open_is_accepted", func(t *testing.T) {
		r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 793})
		manual := teamTaskBoardItem{
			ID: 794, What: "manual review", Status: "在做", Chat: "room:main", SK: "room:main",
			Who: "工作区2worker", Dispatcher: "lead", TaskKind: "review", ReviewTarget: 793,
			WS: "room:ws2", Bound: r.base.Add(1 * time.Minute).Format(time.RFC3339Nano),
		}
		r.board(step, manual)
		r.at(3)
		r.answer(job, "成果：已修待互换复核（提交：deadbeef，摘要：fix）")

		items := readTeamTaskBoard(r.dir)
		var curStep teamTaskBoardItem
		for _, it := range items {
			if it.ID == 793 {
				curStep = it
				break
			}
		}
		manual.Bound = r.base.Add(4 * time.Minute).Format(time.RFC3339Nano)
		r.board(curStep, manual)
		r.pass(4)
		rec := r.record(793)
		if rec.ManualReviewID != 794 || rec.ManualReviewBound != manual.Bound {
			t.Fatalf("rebound manual review card after openSwapRound should be accepted: %+v", rec)
		}
	})
}

func TestReviewFixSwapTrackedManualReviewDoesNotCloseNewerBoardFix(t *testing.T) {
	r, _, job := swapRoundRig(t, teamTaskBoardItem{ID: 801, SwapLimit: 2})
	r.at(3)
	r.answer(job, "成果：已修待互换复核（提交：deadbeef，摘要：fix）")

	items := readTeamTaskBoard(r.dir)
	var curStep teamTaskBoardItem
	for _, it := range items {
		if it.ID == 801 {
			curStep = it
			break
		}
	}
	manual := teamTaskBoardItem{
		ID: 802, What: "incremental manual review", Status: "在做", Chat: "room:main", SK: "room:main",
		Who: "工作区2worker", Dispatcher: "lead", TaskKind: "review", ReviewTarget: 801,
		WS: "room:ws2", Bound: r.base.Add(4 * time.Minute).Format(time.RFC3339Nano),
	}
	r.board(curStep, manual)
	r.pass(4)
	rec := r.record(801)
	if rec.ManualReviewID != 802 || rec.StageReviewDone || !rec.StageSwapPending {
		t.Fatalf("post-round manual review should be adopted: %+v", rec)
	}

	items = readTeamTaskBoard(r.dir)
	for _, it := range items {
		if it.ID == 801 {
			curStep = it
			break
		}
	}
	r.at(5)
	curStep.OriginalAuthor, curStep.FixAuthor, curStep.Reviewer = "worker", "worker", "reviewerA"
	curStep.FixCommit, curStep.FixCommits = "cafebabe", []string{"deadbeef", "cafebabe"}
	curStep.SwapCount, curStep.SwapState = 2, "awaiting_author_verify"
	curStep.SwapUpdatedAt = r.now.UTC().Format(time.RFC3339Nano)
	r.board(curStep, manual)
	r.pass(5)
	rec = r.record(801)
	if rec.StageReviewDone || !rec.StageReview || !rec.StageSwapPending {
		t.Fatalf("newer board fix must keep verification pending while the old manual review is still active: %+v", rec)
	}

	manual.WS = ""
	manual.Status = "已交回"
	manual.ReturnedAt = r.base.Add(6 * time.Minute)
	r.board(curStep, manual)
	r.pass(6)
	rec = r.record(801)
	if rec.StageReviewDone || !rec.StageSwapPending || rec.StageFixCommit != "cafebabe" {
		t.Fatalf("tracked manual review of the previous fix closed the newer board fix: %+v", rec)
	}
}

func TestReviewFixSwapKeepsManualReviewStartedAfterRegisteredFix(t *testing.T) {
	r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 803})
	r.at(2)
	step = registerSwapFix(r, step, "deadbeef")

	manual := teamTaskBoardItem{
		ID: 804, What: "incremental manual review", Status: "在做", Chat: "room:main", SK: "room:main",
		Who: "工作区2worker", Dispatcher: "lead", TaskKind: "review", ReviewTarget: 803,
		WS: "room:ws2", Bound: r.base.Add(4 * time.Minute).Format(time.RFC3339Nano),
	}
	r.board(step, manual)
	r.at(5)
	r.answer(job, "成果：已修待互换复核（提交：deadbeef，摘要：fix）")
	rec := r.record(803)
	if ignored, ok := rec.IgnoredManualReviews[804]; ok && ignored == manual.Bound {
		t.Fatalf("manual review started after the registered fix was ignored: %+v", rec)
	}
	r.pass(6)
	rec = r.record(803)
	if rec.ManualReviewID != 804 || rec.StageReviewDone || !rec.StageReview || !rec.StageSwapPending {
		t.Fatalf("manual review started after the registered fix must stay valid: %+v", rec)
	}

	manual.WS = ""
	manual.Status = "已交回"
	manual.ReturnedAt = r.base.Add(7 * time.Minute)
	r.board(step, manual)
	r.pass(7)
	rec = r.record(803)
	if !rec.StageReviewDone || rec.StageSwapPending {
		t.Fatalf("manual review started after the registered fix must be able to conclude: %+v", rec)
	}
}

func TestReviewFixSwapStageReleaseKeepsPendingVerification(t *testing.T) {
	_, _, job := swapRoundRig(t, teamTaskBoardItem{
		ID: 785, OriginalAuthor: "worker", FixAuthor: "reviewerA", Reviewer: "worker",
		FixCommit: "deadbeef", FixCommits: []string{"deadbeef"}, SwapCount: 1, SwapState: "awaiting_author_verify",
	})
	if job.Project != "worker" || !strings.HasPrefix(job.Description, "阶段身份互换复核") {
		t.Fatalf("an unverified fix must stay in incremental verification, got %s %q", job.Project, job.Description)
	}
}

func TestReviewFixSwapPendingCleanupFailureIsReported(t *testing.T) {
	r, step, _ := swapRoundRig(t, teamTaskBoardItem{ID: 786})
	registerSwapFix(r, step, "deadbeef")
	if err := followTransaction(r.dir, func(book followBook) bool {
		book[786].PendingSwapSync = &stageSwapPendingSync{
			SwapState: "awaiting_author_verify", SwapCount: 1, FixAuthor: "reviewerA", FixCommit: "deadbeef", QueuedAt: r.now,
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	// A no-op write creates the board lock file before the directory becomes read-only.
	applied := stageSwapPendingSync{SwapState: "awaiting_author_verify", SwapCount: 1, FixAuthor: "reviewerA", FixCommit: "deadbeef"}
	if err := persistStageSwapToBoardChecked(r.dir, 786, applied, r.now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(r.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.dir, 0o700) })
	if probe, err := os.CreateTemp(r.dir, "probe"); err == nil {
		_ = probe.Close()
		t.Skip("directory permissions are not enforced for this user")
	}
	if ok, err := flushPendingStageSwapSync(r.dir, 786, r.now); ok || err == nil {
		t.Fatalf("failed cleanup reported as done: ok=%v err=%v", ok, err)
	}
	if rec := r.record(786); rec.PendingSwapSync == nil {
		t.Fatal("pending sync must be kept for retry")
	}
}

func TestReviewFixSwapReminderUsesResolvedReviewer(t *testing.T) {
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
	target := teamTaskBoardItem{
		ID: 787, What: "target", Chat: "room:chat", Who: "工作区1worker", OriginalAuthor: "worker",
		FixAuthor: "reviewerA", FixCommit: "deadbeef", Reviewer: "worker", SwapCount: 1, SwapState: "awaiting_author_verify",
	}
	linked := teamTaskBoardItem{
		ID: 788, What: "linked review", Chat: "room:chat", Who: "工作区2reviewerA", Reviewer: "old-role",
		TaskKind: "review", ReviewTarget: 787, ReturnedAt: now,
	}
	writeReviewBoard(t, lead, target, linked)
	w := newHandoffWatch(lead)
	w.engines = func() []*Engine { return []*Engine{lead, worker, reviewerA} }
	w.reconcileTaskReviews(now, false)
	jobs := store.List()
	if len(jobs) != 1 || jobs[0].Project != "worker" || jobs[0].TaskReview == nil || jobs[0].TaskReview.Stage != "returned" {
		t.Fatalf("want an ordinary reminder for the resolved reviewer, got %+v", jobs)
	}
}

func TestReviewFixSwapResetCountReconcilesNewFixAndConcludesOnPass(t *testing.T) {
	t.Run("post_reset_fix_dispatches_once_and_pass_concludes", func(t *testing.T) {
		r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 811, SwapLimit: 2})

		// Round 1 fix by reviewerA (swap_count=1).
		r.at(2)
		r.answer(job, "成果：已修待互换复核（提交：1111111，摘要：round 1 fix）")
		r.pass(3)
		jobs := r.reviews()
		if len(jobs) != 2 || jobs[1].Project != "worker" {
			t.Fatalf("want round 1 verification by worker, got %+v", jobs)
		}
		_ = followSuperseded(r.roles["worker"], jobs[1], true)

		// Round 2 fix by worker (swap_count=2).
		r.at(4)
		r.answer(jobs[1], "成果：已修待互换复核（提交：2222222，摘要：round 2 fix）")
		rec := r.record(811)
		if rec.StageSwapCount != 2 || !rec.StageSwapPending || rec.StageFixAuthor != "worker" || rec.StageFixCommit != "2222222" {
			t.Fatalf("want round 2 swap state before reset, got %+v", rec)
		}

		// Board executes review-resolve --reset-count and registers a fresh round-1 fix
		// before the next followPass observes "resolved".
		r.at(6)
		step = readTeamTaskBoard(r.dir)[0]
		step.OriginalAuthor, step.FixAuthor, step.Reviewer = "worker", "reviewerA", "worker"
		step.FixCommit, step.FixCommits = "cafebabe", []string{"1111111", "2222222", "cafebabe"}
		step.SwapCount, step.SwapState = 1, "awaiting_author_verify"
		step.SwapUpdatedAt = r.now.UTC().Format(time.RFC3339Nano)
		r.board(step)

		beforeResetJobs := len(r.reviews())
		for m := 7; m < 13; m++ {
			r.pass(m)
			rec = r.record(811)
			if rec.StageSwapCount != 1 || rec.StageFixCommit != "cafebabe" || rec.StageFixAuthor != "reviewerA" {
				t.Fatalf("pass %d did not reconcile post-reset swap state: %+v", m, rec)
			}
			if boardHasNewerSwapFix(step, &rec) {
				t.Fatalf("pass %d still reports boardHasNewerSwapFix=true after reconcile: %+v", m, rec)
			}
			if got := len(r.reviews()) - beforeResetJobs; got != 1 {
				t.Fatalf("pass %d dispatched %d post-reset reviews, want exactly 1: %+v", m, got, r.reviews())
			}
		}

		jobs = r.reviews()
		resetJob := jobs[len(jobs)-1]
		if resetJob.Project != "worker" || !strings.HasPrefix(resetJob.Description, "阶段身份互换复核") {
			t.Fatalf("want single swap verification by worker, got %+v", resetJob)
		}
		_ = followSuperseded(r.roles["worker"], resetJob, true)

		r.at(14)
		r.answer(resetJob, "成果：PASS（增量复核通过，可合入）")
		rec = r.record(811)
		if !rec.StageReviewDone || rec.StageSwapPending || rec.StageReview {
			t.Fatalf("PASS after post-reset fix must conclude stage review: %+v", rec)
		}

		for m := 15; m < 19; m++ {
			r.pass(m)
			rec = r.record(811)
			if !rec.StageReviewDone || rec.StageSwapPending || rec.StageReview {
				t.Fatalf("pass %d reopened concluded post-reset review: %+v", m, rec)
			}
		}
		swapJobsAfterPass := 0
		for _, j := range r.reviews()[len(jobs):] {
			if strings.HasPrefix(j.Description, "阶段身份互换复核") || strings.HasPrefix(j.Description, "阶段非作者复审") {
				swapJobsAfterPass++
			}
		}
		if swapJobsAfterPass != 0 {
			t.Fatalf("expected 0 extra review dispatches after PASS, got %d: %+v", swapJobsAfterPass, r.reviews())
		}
	})

	t.Run("stale_older_board_state_never_downgrades_higher_swap_round", func(t *testing.T) {
		r, _, job := swapRoundRig(t, teamTaskBoardItem{ID: 812, SwapLimit: 2})

		// Advance to round 2 via real swap transitions.
		r.at(2)
		r.answer(job, "成果：已修待互换复核（提交：1111111，摘要：round 1 fix）")
		round1Board := readTeamTaskBoard(r.dir)[0]
		r.pass(3)
		j2 := r.reviews()[1]
		_ = followSuperseded(r.roles["worker"], j2, true)
		r.at(4)
		r.answer(j2, "成果：已修待互换复核（提交：2222222，摘要：round 2 fix）")
		round2Board := readTeamTaskBoard(r.dir)[0]
		r.pass(5)
		jobsAtRound2 := len(r.reviews())
		round2Rec := r.record(812)
		if round2Rec.StageSwapCount != 2 || round2Rec.StageFixAuthor != "worker" || round2Rec.StageFixCommit != "2222222" {
			t.Fatalf("want round 2 record, got %+v", round2Rec)
		}

		staleCases := []struct {
			name string
			item teamTaskBoardItem
		}{
			{
				name: "older_timestamp_lower_count",
				item: round1Board,
			},
			{
				name: "missing_timestamp_lower_count",
				item: func() teamTaskBoardItem {
					it := round1Board
					it.SwapUpdatedAt = ""
					return it
				}(),
			},
			{
				name: "equal_timestamp_lower_count",
				item: func() teamTaskBoardItem {
					it := round1Board
					it.SwapUpdatedAt = round2Board.SwapUpdatedAt
					return it
				}(),
			},
			{
				name: "older_timestamp_same_count_different_commit",
				item: func() teamTaskBoardItem {
					it := round1Board
					it.SwapCount = 2
					return it
				}(),
			},
			{
				name: "missing_timestamp_same_count_different_commit",
				item: func() teamTaskBoardItem {
					it := round1Board
					it.SwapCount = 2
					it.SwapUpdatedAt = ""
					return it
				}(),
			},
			{
				name: "older_timestamp_resolved",
				item: func() teamTaskBoardItem {
					it := round1Board
					it.SwapState = "resolved"
					it.SwapCount = 0
					return it
				}(),
			},
		}

		for _, tc := range staleCases {
			t.Run(tc.name, func(t *testing.T) {
				cp := round2Rec
				if boardHasNewerSwapFix(tc.item, &cp) {
					t.Fatalf("stale board item %s must not report boardHasNewerSwapFix=true", tc.name)
				}
				reconcileFollowSwapState(tc.item, &cp)
				if cp.StageSwapCount != 2 || cp.StageFixAuthor != "worker" || cp.StageFixCommit != "2222222" {
					t.Fatalf("stale board item %s downgraded or overwrote round 2 state: %+v", tc.name, cp)
				}
			})
		}

		// Feeding the stale round-1 board row into followPass must not reopen or dispatch extra reviews.
		r.board(round1Board)
		r.pass(6)
		rec := r.record(812)
		if rec.StageSwapCount != 2 || rec.StageFixAuthor != "worker" || rec.StageFixCommit != "2222222" {
			t.Fatalf("followPass with stale round-1 board row downgraded record: %+v", rec)
		}
		if len(r.reviews()) != jobsAtRound2 {
			t.Fatalf("followPass with stale round-1 board row dispatched duplicate review: got %d want %d", len(r.reviews()), jobsAtRound2)
		}
	})

	t.Run("stale_pass_before_follow_pass_reopens_post_reset_fix_once_then_concludes", func(t *testing.T) {
		r, _, job := swapRoundRig(t, teamTaskBoardItem{ID: 813, SwapLimit: 2})
		r.at(2)
		r.answer(job, "成果：已修待互换复核（提交：1111111，摘要：round 1 fix）")
		r.pass(3)
		j2 := r.reviews()[1]
		_ = followSuperseded(r.roles["worker"], j2, true)
		r.at(4)
		r.answer(j2, "成果：已修待互换复核（提交：2222222，摘要：round 2 fix）")
		r.pass(5)
		j3 := r.reviews()[2]
		_ = followSuperseded(r.roles["reviewerA"], j3, true)

		// Board resets count and registers a fresh fix before j3's PASS arrives.
		r.at(6)
		step := readTeamTaskBoard(r.dir)[0]
		step.OriginalAuthor, step.FixAuthor, step.Reviewer = "worker", "reviewerA", "worker"
		step.FixCommit, step.FixCommits = "cafebabe", []string{"1111111", "2222222", "cafebabe"}
		step.SwapCount, step.SwapState = 1, "awaiting_author_verify"
		step.SwapUpdatedAt = r.now.UTC().Format(time.RFC3339Nano)
		r.board(step)

		// Prior round verifier PASS must reopen for cafebabe instead of concluding.
		r.at(7)
		r.answer(j3, "成果：PASS（ok）")
		rec := r.record(813)
		if rec.StageReviewDone || !rec.StageSwapPending || rec.StageSwapCount != 1 || rec.StageFixCommit != "cafebabe" {
			t.Fatalf("stale PASS must reopen reconciled post-reset fix, got %+v", rec)
		}

		// Next pass dispatches exactly one verification job to worker, and its PASS concludes.
		r.pass(8)
		jobs := r.reviews()
		if len(jobs) != 4 || jobs[3].Project != "worker" || !strings.HasPrefix(jobs[3].Description, "阶段身份互换复核") {
			t.Fatalf("want single post-reset verification by worker, got %+v", jobs)
		}
		_ = followSuperseded(r.roles["worker"], jobs[3], true)
		r.at(9)
		r.answer(jobs[3], "成果：PASS（增量复核通过，可合入）")
		rec = r.record(813)
		if !rec.StageReviewDone || rec.StageSwapPending || rec.StageReview {
			t.Fatalf("post-reset verifier PASS must conclude stage review: %+v", rec)
		}
	})
}

// A manual review by the fix's own author cannot verify that fix, even when it started after
// the fix was registered; the same card held by someone else still can.
func TestReviewFixSwapRejectsFixAuthorManualReview(t *testing.T) {
	for _, tc := range []struct {
		name, who       string
		archive, accept bool
	}{
		{name: "fix_author_on_board", who: "工作区2reviewerA"},
		{name: "fix_author_trailing_workspace", who: "reviewerA（工作区2）"},
		{name: "fix_author_display_name", who: "工作区2复审员"},
		{name: "fix_author_archived", who: "工作区2reviewerA", archive: true},
		{name: "other_member_on_board", who: "工作区2worker", accept: true},
		{name: "other_member_archived", who: "工作区2worker", archive: true, accept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 821})
			display := "复审员"
			r.roles["reviewerA"].displayName.Store(&display)
			r.at(2)
			step = registerSwapFix(r, step, "deadbeef")
			manual := teamTaskBoardItem{
				ID: 822, What: "incremental manual review", Status: "在做", Chat: "room:main", SK: "room:main",
				Who: tc.who, Dispatcher: "lead", TaskKind: "review", ReviewTarget: 821,
				WS: "room:ws2", Bound: r.base.Add(4 * time.Minute).Format(time.RFC3339Nano),
				// A linked card mirrors the target's fix, whoever holds it.
				FixAuthor: step.FixAuthor, FixCommit: step.FixCommit, SwapState: step.SwapState, SwapCount: 1,
			}
			r.board(step, manual)
			r.at(5)
			r.answer(job, "成果：已修待互换复核（提交：deadbeef，摘要：fix）")
			if !tc.archive {
				r.pass(6)
				rec := r.record(821)
				if adopted := rec.ManualReviewID == 822; adopted != tc.accept {
					t.Fatalf("active manual review adopted=%v, want %v: %+v", adopted, tc.accept, rec)
				}
			}

			manual.WS, manual.Status, manual.ReturnedAt = "", "已交回", r.base.Add(7*time.Minute)
			if tc.archive {
				line, err := json.Marshal(manual)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(r.dir, "board-done.jsonl"), append(line, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
				r.board(step)
			} else {
				r.board(step, manual)
			}
			r.pass(8)
			rec := r.record(821)
			if rec.StageReviewDone != tc.accept || rec.StageSwapPending == tc.accept {
				t.Fatalf("manual review concluded=%v pending=%v, want concluded=%v: %+v", rec.StageReviewDone, rec.StageSwapPending, tc.accept, rec)
			}
			if !tc.accept && rec.ReviewAssignee != "worker" {
				t.Fatalf("want automatic verification by worker, got %+v", rec)
			}
		})
	}
}
