package core

import (
	"testing"
	"time"
)

func TestTeamChatKeyAcceptsScheduledSideSessionSuffixes(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"discord:123", "discord:123"},
		{"discord:123#timer:s1", "discord:123"},
		{"discord:123#cron:s2", "discord:123"},
		{"discord:123:user#timer:s1", "discord:123"},
		{"/workspace/proj:discord:123#timer:s1", "discord:123"},
		{"123", "discord:123"},
	} {
		if got := teamChatKey(tc.in); got != tc.want {
			t.Errorf("teamChatKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// #3148: a goal review runs as a new_per_run timer turn whose interactive/session key is
// "discord:123#timer:s1". followEvent gets that key; the board item stores "discord:123".
// Its reply must still be parsed and saved instead of being dropped as internal silence.
func sideSessionGoalReviewRig(t *testing.T, text string) (*followRig, *TimerJob, string) {
	t.Helper()
	base := time.Date(2026, 12, 15, 22, 32, 0, 0, time.Local)
	r := newFollowRig(t, t.TempDir(), t.TempDir(), base, "jingyu", "jingyu", "longniang")
	item := teamTaskBoardItem{ID: 3148, What: "核对 CI 结果", Short: "核对 CI", Status: "在做",
		Chat: "discord:123", Dispatcher: "jingyu", GoalOwner: "longniang"}
	r.board(item)
	job := &TimerJob{ID: "goal-review-3148-side", Project: "longniang", SessionKey: "discord:123",
		ReplyBoard: 3148, FollowVersion: followVersionOf(item), Description: "目标复查 #3148"}
	if err := followTransaction(r.dir, func(book followBook) bool {
		record := book.bind(item, "longniang", r.now)
		record.Pending, record.Version = job.ID, job.FollowVersion
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return r, job, text
}

func TestGoalReviewFollowEventSavesPlanFromTimerSideSession(t *testing.T) {
	text := "下一步：核对 #3148 的 CI\n执行人：龙娘\n检查时间：22:57"
	r, job, _ := sideSessionGoalReviewRig(t, text)
	quiet := followEvent(r.roles["longniang"], "discord:123#timer:s1", job.ID, text, 0, false, job)
	if !quiet {
		t.Fatal("a plan-only internal goal review should stay out of the user's chat")
	}
	record := r.record(3148)
	if record.Plan != "核对 #3148 的 CI" || record.Actor != "龙娘" {
		t.Fatalf("goal review reply was swallowed: Plan=%q Actor=%q", record.Plan, record.Actor)
	}
	if record.Pending != "" {
		t.Fatalf("plan should clear the pending review, got %q", record.Pending)
	}
}

func TestGoalReviewFollowEventResultFromTimerSideSessionIsNotSilent(t *testing.T) {
	text := "成果：核对完成，CI 全绿\n执行人：龙娘"
	r, job, _ := sideSessionGoalReviewRig(t, text)
	quiet := followEvent(r.roles["longniang"], "discord:123#timer:s1", job.ID, text, 0, false, job)
	if quiet {
		t.Fatal("a goal review reply with a result must not be swallowed as silent")
	}
	record := r.record(3148)
	if record.Result != "核对完成，CI 全绿" {
		t.Fatalf("Result = %q, want the parsed result", record.Result)
	}
}
