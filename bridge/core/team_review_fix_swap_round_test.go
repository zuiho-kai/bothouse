package core

import (
	"os"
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
	for _, reported := range []string{full, full[:9]} {
		r, step, job := swapRoundRig(t, teamTaskBoardItem{ID: 781, SwapLimit: 1})
		r.at(2)
		registerSwapFix(r, step, full)
		r.at(3)
		r.answer(job, "成果：已修待互换复核（提交："+reported+"，摘要：fix）")

		rec, row := r.record(781), readTeamTaskBoard(r.dir)[0]
		if rec.StageSwapEscalated || !rec.StageSwapPending || rec.StageSwapCount != 1 {
			t.Fatalf("one fix reported twice (%s) must stay round 1: %+v", reported, rec)
		}
		if row.SwapState != "awaiting_author_verify" || row.SwapCount != 1 || row.Reviewer != "worker" || len(row.FixCommits) != 1 {
			t.Fatalf("registered board row changed: %+v", row)
		}
		r.pass(4)
		jobs := r.reviews()
		if len(jobs) != 2 || jobs[1].Project != "worker" || !strings.HasPrefix(jobs[1].Description, "阶段身份互换复核") {
			t.Fatalf("want incremental verification by worker, got %+v", jobs)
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
