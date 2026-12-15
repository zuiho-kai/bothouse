package core

import (
	"sort"
	"strings"
	"testing"
	"time"
)

// #3044: replay of the 12-14 #2496 chain break on an isolated board, store and clock.
// What happened: the goal was woken and paused, handed from caihongmao to jingyu, its workspace made
// real progress, the step was paused and released, the owner was woken and only noted 「等答复」,
// then the user asked again and a teammate promised to report after logging in; from 12:08 to 16:03
// nobody checked the result. Here the same events must lead, without the user asking again, to a
// bounded series of internal reviews that ends in a checked result or a clear escalation.

type followRig struct {
	t     *testing.T
	dir   string
	store *TimerStore
	roles map[string]*Engine
	lead  string
	base  time.Time
	now   time.Time
	sent  int // answers that would be posted to the user's chat
}

func newFollowRig(t *testing.T, dir, storeDir string, base time.Time, lead string, names ...string) *followRig {
	t.Helper()
	store, err := NewTimerStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	t.Cleanup(ts.Stop)
	rm := NewRelayManager(t.TempDir())
	r := &followRig{t: t, dir: dir, store: store, roles: map[string]*Engine{}, lead: lead, base: base, now: base}
	for _, name := range names {
		x := NewEngine(name, &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
		x.recoverQuotaFor(x.quotaScopeFor(x.agent, modelOf(x.agent)))
		t.Cleanup(x.cancel)
		x.dataDir = t.TempDir()
		x.SetTeam(dir, name, name == lead)
		x.SetTimerScheduler(ts)
		x.platformReady = map[Platform]bool{}
		for _, p := range x.platforms {
			x.platformReady[p] = true
		}
		rm.RegisterEngine(name, x)
		x.relayManager = rm
		r.roles[name] = x
	}
	previous := followNow
	followNow = func() time.Time { return r.now }
	t.Cleanup(func() { followNow = previous })
	return r
}

func (r *followRig) at(minutes int) { r.now = r.base.Add(time.Duration(minutes) * time.Minute) }

func (r *followRig) board(items ...teamTaskBoardItem) {
	writeReviewBoard(r.t, r.roles[r.lead], items...)
}

func (r *followRig) pass(minutes int) {
	r.at(minutes)
	followPass(r.roles[r.lead], readTeamTaskBoard(r.dir), r.now)
}

func (r *followRig) reviews() []*TimerJob {
	var out []*TimerJob
	for _, job := range r.store.List() {
		if job.FollowVersion != "" && !strings.HasPrefix(job.Description, goalEscalateDesc) {
			out = append(out, job)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (r *followRig) escalations() []*TimerJob {
	var out []*TimerJob
	for _, job := range r.store.List() {
		if strings.HasPrefix(job.Description, goalEscalateDesc) {
			out = append(out, job)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// answer is the reviewed role's turn result on review job: true when it stays out of the user's chat.
// sent counts the turns that would actually be posted, so metrics come from the event stream.
func (r *followRig) answer(job *TimerJob, text string) bool {
	quiet := followEvent(r.roles[job.Project], job.SessionKey, job.ID, text, 0, false, job)
	if !quiet {
		r.sent++
	}
	return quiet
}

func (r *followRig) record(id int) followRecord {
	var out followRecord
	if err := followTransaction(r.dir, func(book followBook) bool {
		if record := book[id]; record != nil {
			out = *record
		}
		return false
	}); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func followIncidentItems() (goal, step, other teamTaskBoardItem) {
	goal = teamTaskBoardItem{ID: 2496, What: "长期优化昇腾出图速度", Short: "昇腾提速", Status: "长程目标", Chat: "room:main", SK: "room:main",
		Dispatcher: "caihongmao", Goal: true, GoalOwner: "caihongmao", GoalVersion: 1, DependsOn: []int{3013}, GoalSteps: []int{3010, 3013}}
	step = teamTaskBoardItem{ID: 3013, What: "新版净退步定位", Short: "净退步定位", Status: "在做", Chat: "room:main", SK: "room:ws1", WS: "room:ws1", Dispatcher: "caihongmao"}
	other = teamTaskBoardItem{ID: 3050, What: "同频道另一件活", Short: "另一件活", Status: "在做", Chat: "room:main", SK: "room:ws2", WS: "room:ws2", Dispatcher: "jingyu"}
	return
}

func followFlowBase() time.Time { return time.Now().Add(48 * time.Hour).Truncate(time.Hour) }

func TestGoalFollowReplays1214ChainBreak3044(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao", "longniang")
	goal, step, other := followIncidentItems()
	r.board(goal, step, other)
	r.pass(0)
	if got := r.reviews(); len(got) != 0 {
		t.Fatalf("goal with a working step needs no review yet: %+v", got)
	}
	// 5083-5087: the workspace makes real progress on the step.
	r.at(5)
	followWork(r.roles["caihongmao"], TeamHandoff{Chat: "room:main", Board: 3013}, "room:ws1", "推了分支 caihongmao/3013\n成果：拆出新版净退步 22 秒", "", false, r.now)
	// 9593/9595: the goal changes owner. The new owner is asked once to pick up from the latest facts.
	goal.GoalOwner, goal.GoalVersion = "jingyu", 2
	r.board(goal, step, other)
	r.pass(10)
	jobs := r.reviews()
	if len(jobs) != 1 || jobs[0].Project != "jingyu" || !strings.Contains(jobs[0].Prompt, "交接或恢复") || jobs[0].Silent == nil || !*jobs[0].Silent {
		t.Fatalf("handoff: want one silent review for the new owner, got %+v", jobs)
	}
	if owner := r.record(2496).Owner; owner != "jingyu" {
		t.Fatalf("owner after handoff = %q", owner)
	}
	// 5283/5304: the owner only notes that it waits. That is not handled.
	r.at(11)
	if !r.answer(jobs[0], "收到，已登记，等答复") {
		t.Fatal("a review that only waits must stay out of the user's chat")
	}
	// 5237/5251: the step is paused and its workspace released.
	step.WS, step.SK, step.Paused, step.PausedAt, step.PauseWhy = "", "room:main", "12-14 12:08", r.base.Add(15*time.Minute).Format(time.RFC3339Nano), "等外部：等彩虹猫登录后报告"
	r.board(goal, step, other)
	r.pass(15)
	if got := r.reviews(); len(got) != 1 {
		t.Fatalf("a review is in flight: no second one yet, got %d", len(got))
	}
	// The user asks again in a new message (sent twice), a teammate promises a report after login.
	r.at(16)
	for range 2 {
		followEvent(r.roles["jingyu"], "room:main", "user-1", "彩虹猫登录了吗？结果呢", 0, true, nil)
	}
	r.at(17)
	followEvent(r.roles["caihongmao"], "room:main", "caihongmao-1", "我登录后报告结果", 0, false, nil)
	promises := r.record(2496).Promises
	if len(promises) != 1 || promises[0].By != "caihongmao" || !promises[0].Resolved.IsZero() {
		t.Fatalf("teammate promise not tracked once: %+v", promises)
	}
	// No answer with a result or a full plan: the owner is asked again, with the open promise.
	r.pass(20)
	jobs = r.reviews()
	if len(jobs) != 2 || jobs[1].Project != "jingyu" || !strings.Contains(jobs[1].Prompt, "登录后报告结果") {
		t.Fatalf("second review: want the owner again with the open promise, got %+v", jobs)
	}
	firstAfterPause := r.now.Sub(r.base.Add(15 * time.Minute))
	if !r.answer(jobs[1], "等彩虹猫答复") {
		t.Fatal("waiting answer leaked to the user")
	}
	// Still nothing: the third review goes to another available role and says to take over.
	r.pass(30)
	jobs = r.reviews()
	if len(jobs) != 3 || jobs[2].Project == "jingyu" || !strings.Contains(jobs[2].Prompt, "请接管本次核查") {
		t.Fatalf("third review: want a takeover by another role, got %+v", jobs)
	}
	// The takeover checks the result: one report to the user, the promise is closed.
	r.at(33)
	if r.answer(jobs[2], "成果：彩虹猫已登录，报告见 #3013 帖子第 2 楼") {
		t.Fatal("a checked result is worth one message to the user")
	}
	resultAfterPause := r.now.Sub(r.base.Add(15 * time.Minute))
	rec := r.record(2496)
	if !rec.Due.IsZero() || rec.Pending != "" || rec.Promises[0].Resolved.IsZero() {
		t.Fatalf("result did not close the review: %+v", rec)
	}
	for _, minutes := range []int{40, 60, 120, 240} {
		r.pass(minutes)
	}
	if n := len(r.reviews()); n != 3 {
		t.Fatalf("no new facts after the result: want no more reviews, got %d", n)
	}
	// Counts come from the replay itself: one checked result is the only message that would post.
	if r.sent != 1 {
		t.Fatalf("want exactly one message to the user (the checked result), got %d", r.sent)
	}
	for _, job := range r.reviews() {
		if job.Project == "" || r.roles[job.Project] == nil {
			t.Fatalf("review queued with no named recipient: %+v", job)
		}
	}
	if firstAfterPause > followInterval || resultAfterPause > followInterval {
		t.Fatalf("pause left unchecked past the half-hour bound: first=%s result=%s", firstAfterPause, resultAfterPause)
	}
	t.Logf("#3044 replay: reviews=%d (bounded at 3), user messages=%d (counted from answers that would post; asserted 1), every review has a named recipient (asserted), pause→first review and pause→checked result both within the %s bound (asserted from event times; 12-14: 12:08→16:03 unchecked)",
		len(r.reviews()), r.sent, followInterval)
}

// Unanswered reviews stop after three attempts and are escalated, not retried without end.
func TestGoalFollowEscalatesWithoutResult3044(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	step.WS, step.SK, step.Paused, step.PausedAt = "", "room:main", "12-14 12:08", r.base.Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.pass(0)
	r.pass(29)
	if n := len(r.reviews()); n != 0 {
		t.Fatalf("waiting under half an hour: %d reviews", n)
	}
	r.pass(30)
	if n := len(r.reviews()); n != 1 {
		t.Fatalf("waiting half an hour: want one internal review, got %d", n)
	}
	for minutes := 40; minutes <= 300; minutes += 10 {
		r.pass(minutes)
	}
	rec := r.record(2496)
	if n := len(r.reviews()); n != 3 || !rec.Escalated {
		t.Fatalf("unanswered: want 3 reviews then escalation, got %d escalated=%v", n, rec.Escalated)
	}
	// The third unanswered review wakes the lead once, silently, instead of only writing a log line.
	esc := r.escalations()
	if len(esc) != 1 || esc[0].Project != "jingyu" || esc[0].Silent == nil || !*esc[0].Silent || !strings.Contains(esc[0].Prompt, "目标升级") {
		t.Fatalf("unanswered: want one silent escalation to the lead, got %+v", esc)
	}
	if r.sent != 0 {
		t.Fatalf("escalation must not message the user, sent=%d", r.sent)
	}
	runner := r.roles[esc[0].Project]
	if followSuperseded(runner, esc[0], true) {
		t.Fatal("the queued escalation must run once")
	}
	if !followSuperseded(runner, esc[0], true) {
		t.Fatal("the same escalation fired twice (restart replay or race) must not run again")
	}
	// A new related message starts one fresh round.
	r.at(310)
	followEvent(r.roles["jingyu"], "room:main", "user-2", "彩虹猫登录了吗", 0, true, nil)
	r.pass(311)
	if n := len(r.reviews()); n != 4 {
		t.Fatalf("new message after escalation: want one more review, got %d", n)
	}
}

// While a goal stands still, the escalation is not repeated. Checked before the new round starts.
func TestGoalFollowEscalatesOnce3044(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	step.WS, step.SK, step.Paused, step.PausedAt = "", "room:main", "12-14 12:08", r.base.Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.pass(0)
	for minutes := 30; minutes <= 300; minutes += 10 {
		r.pass(minutes)
	}
	esc := r.escalations()
	if len(esc) != 1 {
		t.Fatalf("want one escalation, got %d", len(esc))
	}
	for _, minutes := range []int{310, 360, 480, 720} {
		r.pass(minutes)
	}
	if n := len(r.escalations()); n != 1 {
		t.Fatalf("escalation repeated while the goal stood still: %d", n)
	}
	// The user stops the goal: a queued escalation must not run.
	goal.UserPaused, goal.Halted, goal.Paused, goal.PauseWhy, goal.GoalVersion = true, true, "12-14 12:40", "用户叫停", 2
	goal.PausedAt = r.base.Add(720 * time.Minute).Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.pass(721)
	if !followSuperseded(r.roles["jingyu"], esc[0], true) {
		t.Fatal("a queued escalation must not run after the user stopped the goal")
	}
}

// The incident's 5283/5304 branch: a goal or stall wake answered with only 「等答复」 is not
// handled; it queues a review ten minutes later, posts nothing to the user and does not nag.
func TestGoalFollowWaitingWake3044(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	r.board(goal, step, other)
	r.pass(0)
	wake := &TimerJob{ID: "wake-3013", Project: "caihongmao", SessionKey: "room:main", ReplyBoard: 2496, Description: goalWakeDesc + "2496"}
	r.at(5)
	if !r.answer(wake, "收到，已登记，等答复") {
		t.Fatal("a waiting-only wake answer must stay out of the user's chat")
	}
	rec := r.record(2496)
	if rec.Pending != "" || !rec.Due.Equal(r.base.Add(15*time.Minute)) || !strings.Contains(rec.Reason, "上轮只登记了等待") {
		t.Fatalf("waiting-only wake not judged unhandled: %+v", rec)
	}
	if r.sent != 0 {
		t.Fatalf("waiting-only wake posted to the user: %d", r.sent)
	}
	r.pass(14)
	if n := len(r.reviews()); n != 0 {
		t.Fatalf("rescheduled too early: %d reviews", n)
	}
	r.pass(15)
	jobs := r.reviews()
	if len(jobs) != 1 || jobs[0].Project != "caihongmao" || !strings.Contains(jobs[0].Prompt, "上轮只登记了等待") || jobs[0].Silent == nil || !*jobs[0].Silent {
		t.Fatalf("want one silent review ten minutes after the wake, got %+v", jobs)
	}
	// A second waiting answer while that review is pending does not queue another one.
	if !r.answer(jobs[0], "还在等") {
		t.Fatal("a waiting review answer must stay out of the user's chat")
	}
	r.pass(24)
	if n := len(r.reviews()); n != 1 {
		t.Fatalf("nagged again before the review was checked: %d", n)
	}
	if r.sent != 0 {
		t.Fatalf("waiting answers leaked to the user: %d", r.sent)
	}
}

// A closed goal step is handed back: it queues the owner's review once and closes on a checked result.
func TestGoalFollowStepHandback3044(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	r.board(goal, step, other)
	r.pass(0)
	if !followStep(r.roles["jingyu"], goal, r.now) {
		t.Fatal("a closed step must queue the owner's review")
	}
	jobs := r.reviews()
	if len(jobs) != 1 || jobs[0].Project != "caihongmao" || !strings.Contains(jobs[0].Prompt, "当前步骤已交回") {
		t.Fatalf("step handback: want one review for the owner, got %+v", jobs)
	}
	if rec := r.record(2496); rec.Pending == "" || rec.Attempts != 1 {
		t.Fatalf("step handback not recorded: %+v", rec)
	}
	// The same step event again must not queue a second review.
	if !followStep(r.roles["jingyu"], goal, r.now) {
		t.Fatal("the duplicate step event should reuse the queued review")
	}
	if n := len(r.reviews()); n != 1 {
		t.Fatalf("duplicate step event queued another review: %d", n)
	}
	if r.answer(jobs[0], "成果：新版净退步已定位并复现，报告见 #3013") {
		t.Fatal("a checked step result is worth one message to the user")
	}
	if rec := r.record(2496); rec.Pending != "" || !rec.Due.IsZero() {
		t.Fatalf("step result did not close the review: %+v", rec)
	}
}

// The owner cannot work (cooling): the review goes to the lead, not into the void.
func TestGoalFollowOwnerUnavailable3044(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	step.WS, step.SK, step.Paused, step.PausedAt = "", "room:main", "12-14 12:08", r.base.Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.roles["caihongmao"].recordQuota(r.base.Add(624*time.Hour), "room:main")
	r.pass(0)
	r.pass(30)
	jobs := r.reviews()
	if len(jobs) != 1 || jobs[0].Project != "jingyu" {
		t.Fatalf("owner cooling: want the review on the lead, got %+v", jobs)
	}
}

// A restart keeps the record: no second review for the same due point, and a review runs once.
func TestGoalFollowSurvivesRestart3044(t *testing.T) {
	dir, storeDir, base := t.TempDir(), t.TempDir(), followFlowBase()
	r := newFollowRig(t, dir, storeDir, base, "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	step.WS, step.SK, step.Paused, step.PausedAt = "", "room:main", "12-14 12:08", base.Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.pass(0)
	r.pass(30)
	if n := len(r.reviews()); n != 1 {
		t.Fatalf("before restart: %d reviews", n)
	}
	again := newFollowRig(t, dir, storeDir, base, "jingyu", "jingyu", "caihongmao")
	again.pass(31)
	jobs := again.reviews()
	if len(jobs) != 1 {
		t.Fatalf("after restart: want the same single review, got %d", len(jobs))
	}
	runner := again.roles[jobs[0].Project]
	if followSuperseded(runner, jobs[0], true) {
		t.Fatal("the pending review must run once")
	}
	if !followSuperseded(runner, jobs[0], true) {
		t.Fatal("the same review fired twice (restart replay or race) must not run again")
	}
}

// The user stops the goal: nothing runs and nobody is reminded, late events only leave a record.
// Resumed: exactly one review picks up from the latest facts; reviews queued before are void.
func TestGoalFollowUserStopAndResume3044(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	step.WS, step.SK, step.Paused, step.PausedAt = "", "room:main", "12-14 12:08", r.base.Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.pass(0)
	r.pass(30)
	before := r.reviews()
	if len(before) != 1 {
		t.Fatalf("want one review before the stop, got %d", len(before))
	}
	goal.UserPaused, goal.Halted, goal.Paused, goal.PauseWhy, goal.GoalVersion = true, true, "12-14 12:40", "用户叫停", 2
	goal.PausedAt = r.base.Add(40 * time.Minute).Format(time.RFC3339Nano)
	r.board(goal, step, other)
	for _, minutes := range []int{40, 70, 100, 200} {
		r.pass(minutes)
	}
	r.at(210)
	followEvent(r.roles["jingyu"], "room:main", "user-3", "结果呢", 0, true, nil)
	followEvent(r.roles["caihongmao"], "room:main", "caihongmao-2", "成果：已登录并跑完", 0, false, nil)
	r.pass(220)
	if n := len(r.reviews()); n != 1 {
		t.Fatalf("stopped goal: want no new reviews, got %d", n)
	}
	if !followSuperseded(r.roles["jingyu"], before[0], false) {
		t.Fatal("a review queued before the stop must not run")
	}
	goal.UserPaused, goal.Halted, goal.Paused, goal.PauseWhy, goal.PausedAt, goal.GoalVersion = false, false, "", "", "", 3
	r.board(goal, step, other)
	r.pass(230)
	r.pass(231)
	jobs := r.reviews()
	if len(jobs) != 2 || !strings.Contains(jobs[1].Prompt, "交接或恢复") {
		t.Fatalf("resumed: want exactly one new review from the latest facts, got %+v", jobs)
	}
}

func TestGoalFollowDefersWhileWorkspaceActive(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	r.board(goal, step, other)
	r.pass(0)

	goal.GoalOwner, goal.GoalVersion = "jingyu", 2
	r.board(goal, step, other)
	endTurn := beginTeamTurn(teamTurnFact{Chat: step.WS})
	defer endTurn()
	r.pass(30)
	if n := len(r.reviews()); n != 0 {
		t.Fatalf("want no review queued while workspace turn is active, got %d", n)
	}

	endTurn()
	r.pass(35)
	if n := len(r.reviews()); n != 0 {
		t.Fatalf("want review still deferred until defer window elapses, got %d", n)
	}
	r.pass(40)
	if n := len(r.reviews()); n != 1 {
		t.Fatalf("want review queued once workspace is idle and defer elapses, got %d", n)
	}
}

func TestGoalFollowBusyDeferralHasBoundedFallback(t *testing.T) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	r.board(goal, step, other)
	r.pass(0)
	goal.GoalOwner, goal.GoalVersion = "jingyu", 2
	r.board(goal, step, other)
	endTurn := beginTeamTurn(teamTurnFact{Chat: step.WS})
	defer endTurn()
	for _, minute := range []int{30, 40, 50, 60} {
		r.pass(minute)
	}
	if n := len(r.reviews()); n != 1 {
		t.Fatalf("want bounded fallback to queue one review despite a stale busy signal, got %d", n)
	}
}
