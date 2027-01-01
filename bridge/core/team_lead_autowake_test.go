package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

type autowakeCall struct {
	chat, desc, prompt string
	board              int
}

func captureLeadAutowake(t *testing.T) *[]autowakeCall {
	t.Helper()
	calls := &[]autowakeCall{}
	old := leadAutowakeHook
	leadAutowakeHook = func(_ *Engine, chat, desc, prompt string, board int) bool {
		*calls = append(*calls, autowakeCall{chat, desc, prompt, board})
		return true
	}
	t.Cleanup(func() { leadAutowakeHook = old })
	return calls
}

// #2203: a ② stop is not only posted, it is one turn of the chat's lead (before, only the
// workspace was nudged and carrying on depended on the lead's own cron).
func TestChatStopWakesLeadOnce(t *testing.T) {
	calls := captureLeadAutowake(t)
	e := &Engine{ctx: context.Background()}
	now := time.Date(2026, 11, 25, 15, 0, 0, 0, time.Local)
	st := &teamChatState{Since: now.Add(-time.Hour), Waiting: map[string]*chatWaitNote{}, Stopped: map[string]time.Time{}}
	chat := "discord:c1"
	ext := teamWaitExternal
	stop := teamTaskBoardItem{ID: 42, Short: "整理发布说明", Paused: "11-25 14:30", PausedAt: now.Add(-30 * time.Minute).Format(time.RFC3339Nano),
		PauseWhy: "等外部：下载依赖", WaitKind: &ext, own: chat}
	timed := stop // a pause with a scheduled re-dispatch carries on by itself
	timed.ID, timed.WaitUntil = 1146, now.Add(time.Hour).Unix()
	none := ""
	halted := stop // #1990: ordered pause whose reason only the user can decide (花钱) still does not wake the lead
	halted.ID, halted.PauseWhy, halted.WaitKind, halted.Halted = 1990, "要花钱：先别做，等他看一下", &none, true
	items := []teamTaskBoardItem{stop, timed, halted}
	f := &fakeNotePoster{}
	e.announceChatStops(f, st, chat, items, now)
	e.announceChatStops(f, st, chat, items, now)
	// #2087: the timed wait is 在等 (it carries on by itself), not a ②: two stops, each posted once
	if len(f.sent) != 1 || strings.Contains(strings.Join(f.sent, "\n"), "#1146") {
		t.Fatalf("each stop posted once, got %q", f.sent)
	}
	if len(*calls) != 1 {
		t.Fatalf("want one lead wake (not the scheduled re-dispatch, not the ordered pause), got %+v", *calls)
	}
	c := (*calls)[0]
	if c.chat != chat || c.board != 42 || !strings.Contains(c.prompt, "#42") || !strings.Contains(c.prompt, "整理发布说明") {
		t.Fatalf("wake = %+v", c)
	}
}

// #2203 on #1993: a stuck item is not posted to the user, but its lead is woken once per binding.
func TestStuckItemWakesLeadWithoutPost(t *testing.T) {
	calls := captureLeadAutowake(t)
	e := &Engine{ctx: context.Background()}
	now := time.Date(2026, 11, 25, 15, 0, 0, 0, time.Local)
	chat := "discord:c1"
	stuck := teamTaskBoardItem{ID: 42, Short: "整理发布说明", WS: "discord:ws1", wsName: "工作区1", wsStuckWhy: "看门催促无进展", Bound: "b1", own: chat}
	if s, _, _ := chatStopOf(stuck, now); s != "" {
		t.Fatalf("stuck is still not a ②: %q", s)
	}
	st := &teamChatState{}
	if !wakeLeadRound(e, st, []teamTaskBoardItem{stuck}, now) || wakeLeadRound(e, st, []teamTaskBoardItem{stuck}, now) {
		t.Fatal("stuck wakes the lead once")
	}
	if len(*calls) != 1 || (*calls)[0].chat != chat || (*calls)[0].board != 42 || !strings.Contains((*calls)[0].prompt, "工作区1") {
		t.Fatalf("wake = %+v", *calls)
	}
	rebound := stuck
	rebound.Bound = "b2" // handed out again and stuck again: woken again
	wakeLeadRound(e, st, []teamTaskBoardItem{rebound}, now.Add(watchCheckAfter()))
	if len(*calls) != 2 {
		t.Fatalf("new binding: woken again, got %d", len(*calls))
	}
}

func TestIdleWakeEscalatesOnlyToLead(t *testing.T) {
	calls := captureLeadAutowake(t)
	engine, platform, _, handoff := watchFixtureBoard(t, "", "读书会邀请", 42)
	forgetTurnFact("discord:ws1")
	writeReleaseBoard(t, engine, map[string]any{"id": 42, "chat": "discord:chatA", "ws": "discord:ws1"})
	handoff.Idle = watchIdleState{Ended: time.Now().Add(-time.Minute), Wakes: 2, Reported: true, ToLead: true}
	idleWatchSeed(t, engine, "discord:ws1", false, handoff)
	wakeLeadRound(engine, &teamChatState{}, nil, time.Now())
	if len(*calls) != 1 || (*calls)[0].board != 42 || len(platform.sentTo("discord:chatA")) != 0 {
		t.Fatalf("idle escalation calls=%v posts=%v", *calls, platform.sentTo("discord:chatA"))
	}
}

// #2203: keep-running (default on) wakes a chat's lead once after its work has run out for
// keepRunningAfter, not during a short gap, and not again until there is new work that runs out.
func TestKeepRunningWakesLeadOnceWhenWorkRunsOut(t *testing.T) {
	calls := captureLeadAutowake(t)
	dir := t.TempDir()
	e := &Engine{ctx: context.Background(), team: &teamState{dir: dir, name: "lead", seen: map[string]*teamSession{}}}
	e.SetKeepRunning(true)
	chat := "discord:c1"
	now := time.Date(2026, 11, 25, 15, 0, 0, 0, time.Local)
	st := &teamChatState{}
	running := []teamTaskBoardItem{{ID: 9, Short: "在做的", own: chat}}
	paused := []teamTaskBoardItem{{ID: 9, Short: "在做的", Paused: "11-25 15:00", own: chat}}
	step := func(items []teamTaskBoardItem, at time.Time) { e.wakeKeepRunning(st, items, at) }

	step(running, now)
	step(nil, now.Add(time.Minute)) // work ran out: the clock starts
	step(running, now.Add(5*time.Minute))
	step(nil, now.Add(6*time.Minute)) // a handover gap shorter than keepRunningAfter: no wake
	step(nil, now.Add(6*time.Minute+keepRunningAfter-time.Second))
	if len(*calls) != 0 {
		t.Fatalf("no wake before %v idle, got %+v", keepRunningAfter, *calls)
	}
	step(paused, now.Add(6*time.Minute+keepRunningAfter))
	if len(*calls) != 1 || (*calls)[0].chat != chat || !strings.Contains((*calls)[0].prompt, "持续推进") {
		t.Fatalf("one wake once the work ran out, got %+v", *calls)
	}
	for i := 1; i <= 5; i++ {
		step(paused, now.Add(time.Duration(i)*time.Hour))
	}
	if len(*calls) != 1 {
		t.Fatalf("idle chat is not woken again, got %d", len(*calls))
	}
	// new work that runs out again: one more wake
	step(running, now.Add(6*time.Hour))
	step(nil, now.Add(7*time.Hour))
	step(nil, now.Add(8*time.Hour))
	if len(*calls) != 2 {
		t.Fatalf("new run of work: woken once more, got %d", len(*calls))
	}

	// per-chat off beats the default; a chat switched on is armed even with nothing on its board
	off, on := "discord:off", "discord:on"
	if err := os.WriteFile(filepath.Join(dir, teamKeepRunningFile), []byte(`{"discord:off":{"on":false},"discord:on":{"on":true,"since":"2026-11-25T15:00:00+09:00"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st = &teamChatState{}
	*calls = nil
	offItems := []teamTaskBoardItem{{ID: 20, Short: "关掉的", own: off}}
	step(offItems, now)
	step(nil, now.Add(time.Minute))
	step(nil, now.Add(time.Minute+keepRunningAfter))
	step(nil, now.Add(2*time.Minute+keepRunningAfter))
	if len(*calls) != 1 || (*calls)[0].chat != on {
		t.Fatalf("only the switched-on chat is woken, once: %+v", *calls)
	}
	// default off: nothing without a per-chat on
	e.SetKeepRunning(false)
	_ = os.Remove(filepath.Join(dir, teamKeepRunningFile))
	st = &teamChatState{}
	*calls = nil
	step(running, now)
	step(nil, now.Add(time.Minute))
	step(nil, now.Add(time.Hour))
	if len(*calls) != 0 {
		t.Fatalf("keep_running = false: no wake, got %+v", *calls)
	}
}

// #2510: a chat is followed as a whole: its stuck items are one lead turn, what turns up within
// the same window waits for the next round, and another chat has its own round.
func TestLeadRoundOneTurnPerChat(t *testing.T) {
	calls := captureLeadAutowake(t)
	e, st := &Engine{ctx: context.Background()}, &teamChatState{}
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.Local)
	mk := func(id int, chat string) teamTaskBoardItem {
		return teamTaskBoardItem{ID: id, Short: "活", WS: "discord:ws", wsName: "工作区1", wsStuckWhy: "看门催促无进展", Bound: "b", own: chat}
	}
	items := []teamTaskBoardItem{mk(1, "discord:c1"), mk(2, "discord:c1"), mk(3, "discord:c1"), mk(9, "discord:c2")}
	wakeLeadRound(e, st, items, now)
	if len(*calls) != 2 {
		t.Fatalf("one turn per chat, got %+v", *calls)
	}
	for _, c := range *calls {
		if c.chat == "discord:c1" && (!strings.Contains(c.prompt, "#1【") || !strings.Contains(c.prompt, "#2【") || !strings.Contains(c.prompt, "#3【") || strings.Contains(c.prompt, "#9")) {
			t.Fatalf("c1 prompt = %q", c.prompt)
		}
	}
	items = append(items, mk(4, "discord:c1"))
	wakeLeadRound(e, st, items, now.Add(time.Minute))
	if len(*calls) != 2 {
		t.Fatal("within the window: no second turn")
	}
	wakeLeadRound(e, st, items, now.Add(watchCheckAfter()))
	if len(*calls) != 3 || (*calls)[2].board != 4 {
		t.Fatalf("next round names the new one: %+v", *calls)
	}
}

// A pause that does not need the user wakes the dispatcher once, even when board pause marked
// it halted. A pause waiting on the user is only posted. The test hook records the engine the
// wake was aimed at; production queues that engine's own timer (wakeNamed).
func TestNonUserPauseWakesDispatcherOnce(t *testing.T) {
	calls := captureLeadAutowake(t)
	e := &Engine{ctx: context.Background()}
	now := time.Date(2026, 11, 25, 15, 0, 0, 0, time.Local)
	st := &teamChatState{Since: now.Add(-time.Hour), Waiting: map[string]*chatWaitNote{}, Stopped: map[string]time.Time{}}
	chat := "discord:c1"
	none := ""
	it := teamTaskBoardItem{ID: 2753, Short: "双卡架构", Paused: "11-25 14:30",
		PausedAt:   now.Add(-30 * time.Minute).Format(time.RFC3339Nano),
		PauseWhy:   "能定：只读分析已经够用；还缺：没有；下一棒：鲸鱼娘",
		Dispatcher: "jingyu", WaitKind: &none, Halted: true, own: chat}
	user := teamWaitUser
	ask := it
	ask.ID, ask.Halted, ask.WaitKind = 8, false, &user
	ask.PauseWhy = "等待用户答复：要不要发到外面"
	ask.Ask = &teamTaskAsk{Title: "要不要发", To: "user"}
	f := &fakeNotePoster{}
	e.announceChatStops(f, st, chat, []teamTaskBoardItem{it, ask}, now)
	e.announceChatStops(f, st, chat, []teamTaskBoardItem{it, ask}, now)
	if len(f.sent) != 1 {
		t.Fatalf("cards = %q", f.sent)
	}
	if !strings.Contains(f.sent[0], "你说接着做就接着派") {
		t.Fatalf("user card = %q", f.sent[0])
	}
	if len(*calls) != 1 || (*calls)[0].board != 2753 || (*calls)[0].chat != chat {
		t.Fatalf("wakes = %+v", *calls)
	}
	p := (*calls)[0].prompt
	if !strings.Contains(p, "阶段结论") || !strings.Contains(p, "原事项 #2753") || !strings.Contains(p, "NO_REPLY") {
		t.Fatalf("prompt = %q", p)
	}
}

func TestKeepRunningIgnoresStaleReturnedAndIdleContainerCards(t *testing.T) {
	calls := captureLeadAutowake(t)
	dir := t.TempDir()
	e := &Engine{
		ctx:     context.Background(),
		dataDir: t.TempDir(),
		name:    "lead",
		team:    &teamState{dir: dir, name: "lead", seen: map[string]*teamSession{}},
	}
	e.SetKeepRunning(true)
	chat := "discord:c1"
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local)
	st := &teamChatState{}

	// Stage receipt on a returned step should not keep keep-running blocked after acceptance.
	stageStep := teamTaskBoardItem{
		ID: 101, Short: "阶段已放行项", own: chat, Chat: chat, Bound: "b1",
		ClosureOriginal: "完成核心修复", ReturnedAt: now.Add(-10 * time.Minute),
	}
	if err := saveGoalReceipt(dir, goalReceipt{
		Board: 101, Bound: "b1", Original: "完成核心修复",
		Worker: "model-a", Reviewer: "model-b",
		Report: "阶段完成", Coverage: "已核验",
		goalDecision: goalDecision{Result: "stage", Remaining: "待非作者复审"},
	}); err != nil {
		t.Fatal(err)
	}
	waitUser := teamWaitUser
	waitRel := teamWaitRelease
	idleNoise := []teamTaskBoardItem{
		stageStep,
		{ID: 102, Short: "陈旧交回项", own: chat, Chat: chat, ReturnedAt: now.Add(-48 * time.Hour)},
		{ID: 103, Short: "长程目标", own: chat, Chat: chat, Goal: true},
		{ID: 104, Short: "等发版项", own: chat, Chat: chat, AwaitDeploy: map[string]string{"pr": "12"}},
		{ID: 105, Short: "发布暂停项", own: chat, Chat: chat, ReleaseHold: &teamReleaseHold{}},
		{ID: 106, Short: "等前置项", own: chat, Chat: chat, DependsOn: []int{101}},
		{ID: 107, Short: "排队步骤", own: chat, Chat: chat, StepPending: true},
		{ID: 108, Short: "等用户项", own: chat, Chat: chat, WaitKind: &waitUser},
		{ID: 109, Short: "等上线项", own: chat, Chat: chat, WaitKind: &waitRel},
	}
	activeWS := teamTaskBoardItem{ID: 110, Short: "正在执行项", own: chat, Chat: chat, WS: "discord:ws1"}

	// Active workspace arms keep-running.
	e.wakeKeepRunning(st, append([]teamTaskBoardItem{activeWS}, idleNoise...), now)
	// Active workspace finishes; only stale returned and non-executing cards remain.
	e.wakeKeepRunning(st, idleNoise, now.Add(time.Minute))
	e.wakeKeepRunning(st, idleNoise, now.Add(time.Minute+keepRunningAfter-time.Second))
	if len(*calls) != 0 {
		t.Fatalf("no wake before %v idle, got %+v", keepRunningAfter, *calls)
	}
	e.wakeKeepRunning(st, idleNoise, now.Add(time.Minute+keepRunningAfter))
	if len(*calls) != 1 || (*calls)[0].chat != chat || !strings.Contains((*calls)[0].prompt, "持续推进") {
		t.Fatalf("want one keep-running wake despite stale returned/container cards, got %+v", *calls)
	}
	// Must not loop on subsequent ticks while still idle.
	e.wakeKeepRunning(st, idleNoise, now.Add(2*time.Hour))
	e.wakeKeepRunning(st, idleNoise, now.Add(3*time.Hour))
	if len(*calls) != 1 {
		t.Fatalf("idle chat must not wake repeatedly, got %d", len(*calls))
	}

	// A returned card with a live held report keeps keep-running armed until accepted.
	heldItem := teamTaskBoardItem{ID: 111, Short: "待验收交回", own: chat, Chat: chat, Bound: "b111", ReturnedAt: now.Add(4 * time.Hour)}
	rec := &pendingReport{
		Key: "held-111", Platform: "discord", Chat: "c1", Board: 111,
		Held: true, HeldBound: "b111", CreatedAt: now.Add(4 * time.Hour),
	}
	if ok, err := e.rememberReportErr(rec); err != nil || !ok {
		t.Fatalf("rememberReportErr: ok=%v err=%v", ok, err)
	}
	t0 := now.Add(4 * time.Hour)
	e.wakeKeepRunning(st, []teamTaskBoardItem{heldItem}, t0)
	e.wakeKeepRunning(st, []teamTaskBoardItem{heldItem}, t0.Add(keepRunningAfter+time.Minute))
	if len(*calls) != 1 {
		t.Fatalf("held report in flight must defer keep-running, got %+v", *calls)
	}
	// Deliver/clear held report; with automatic review off, keep-running starts idle clock and wakes once.
	oldDisabled := teamReviewDisabled.Swap(true)
	t.Cleanup(func() { teamReviewDisabled.Store(oldDisabled) })
	e.teamExit.mu.Lock()
	if cur := e.loadReportsLocked()[rec.Key]; cur != nil {
		cur.DeliveredAt = t0.Add(keepRunningAfter + 2*time.Minute)
		_ = e.saveReportsLocked()
	}
	e.teamExit.mu.Unlock()
	tClear := t0.Add(keepRunningAfter + 2*time.Minute)
	e.wakeKeepRunning(st, []teamTaskBoardItem{heldItem}, tClear)
	e.wakeKeepRunning(st, []teamTaskBoardItem{heldItem}, tClear.Add(keepRunningAfter))
	if len(*calls) != 2 {
		t.Fatalf("want one wake after held report clears, got %+v", *calls)
	}
}

func TestClosedBoardIDsAndWakeDepsReadyHonorsSupersededAndVerifiedAutoPrune(t *testing.T) {
	calls := captureLeadAutowake(t)
	dir := t.TempDir()
	e := &Engine{
		ctx:     context.Background(),
		dataDir: t.TempDir(),
		name:    "lead",
		team:    &teamState{dir: dir, name: "lead", seen: map[string]*teamSession{}},
	}
	chat := "discord:c1"
	now := time.Date(2026, 12, 27, 14, 0, 0, 0, time.Local)
	doneLines := strings.Join([]string{
		`{"id":20,"what":"已完成后续单","done_at":"12-26 18:00"}`,
		`{"id":10,"what":"被替代前置单","done_at":"12-27 10:00","auto_pruned":"已由已完成的 #20 替代","superseded_by":20}`,
		`{"id":12,"what":"已验收漏结单","done_at":"12-27 10:00","auto_pruned":"已通过验收（漏结单补收）","review_accepted_at":"2026-12-26T18:00:00+08:00"}`,
		`{"id":13,"what":"闲置自动收起暂停卡","done_at":"12-27 10:00","auto_pruned":"暂停后 24 小时没汇报没更新"}`,
		`{"id":14,"what":"指向闲置收起卡","done_at":"12-27 10:00","auto_pruned":"已替代","superseded_by":13}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "board-done.jsonl"), []byte(doneLines), 0600); err != nil {
		t.Fatal(err)
	}
	closed := closedBoardIDs(dir)
	if !closed[20] || !closed[10] || !closed[12] {
		t.Fatalf("expected completed, superseded-by-completed, and accepted auto-pruned IDs to be closed: %+v", closed)
	}
	if closed[13] || closed[14] {
		t.Fatalf("abandoned idle-pruned rows must not be treated as closed: %+v", closed)
	}

	st := &teamChatState{}
	items := []teamTaskBoardItem{
		{ID: 11, Short: "等替代前置的后续单", own: chat, Chat: chat, DependsOn: []int{10}},
		{ID: 15, Short: "等闲置暂停卡的后续单", own: chat, Chat: chat, DependsOn: []int{13}},
	}
	wakeDepsReady(e, st, items, now)
	if len(*calls) != 1 || (*calls)[0].board != 11 {
		t.Fatalf("expected dependent #11 to wake once and #15 to stay waiting, got %+v", *calls)
	}
}

func TestKeepRunningActiveChannelTaskWithClosedDeps(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{
		ctx:     context.Background(),
		dataDir: t.TempDir(),
		name:    "lead",
		team:    &teamState{dir: dir, name: "lead", seen: map[string]*teamSession{}},
	}
	chat := "discord:c1"
	now := time.Date(2026, 12, 27, 14, 0, 0, 0, time.Local)
	if err := os.WriteFile(filepath.Join(dir, "board-done.jsonl"), []byte(`{"id":20,"what":"已完成前置","done_at":"12-27 12:00"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	item := teamTaskBoardItem{
		ID: 21, Short: "频道内推进任务", own: chat, Chat: chat,
		At: now.Add(-5 * time.Minute).Format("01-02 15:04"), DependsOn: []int{20},
	}
	if !keepRunningWorkActive(e, []teamTaskBoardItem{item}, chat, now) {
		t.Fatal("channel task whose depends_on are already closed must still count as active")
	}

	// Once untouched for >= 24h after all dependencies closed, it must no longer block keep-running.
	staleNow := now.Add(25 * time.Hour)
	if keepRunningWorkActive(e, []teamTaskBoardItem{item}, chat, staleNow) {
		t.Fatal("channel task with closed depends_on untouched for >=24h must not block keep-running")
	}
}

func TestKeepRunningWakesOnceOver48HoursWithStaleClosedDeps(t *testing.T) {
	calls := captureLeadAutowake(t)
	dir := t.TempDir()
	e := &Engine{
		ctx:     context.Background(),
		dataDir: t.TempDir(),
		name:    "lead",
		team:    &teamState{dir: dir, name: "lead", seen: map[string]*teamSession{}},
	}
	e.keepRunningOn.Store(true)
	chat := "discord:c1"
	base := time.Date(2026, 12, 27, 14, 0, 0, 0, time.Local)
	if err := os.WriteFile(filepath.Join(dir, "board-done.jsonl"), []byte(`{"id":20,"what":"已完成前置","done_at":"12-27 12:00"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	items := []teamTaskBoardItem{
		{
			ID: 21, Short: "前置已收口但久未推进", own: chat, Chat: chat,
			At: base.Add(-5 * time.Minute).Format("01-02 15:04"), DependsOn: []int{20},
		},
	}
	st := &teamChatState{}
	for mins := 0; mins <= 48*60; mins += 10 {
		e.wakeKeepRunning(st, items, base.Add(time.Duration(mins)*time.Minute))
	}
	if len(*calls) != 1 {
		t.Fatalf("want exactly 1 keep-running wake over 48h without spam, got %d: %+v", len(*calls), *calls)
	}
}

func TestClosedBoardIDsSnapshotCacheWithAllThreeRules(t *testing.T) {
	dir := t.TempDir()
	donePath := filepath.Join(dir, "board-done.jsonl")
	writeDone := func(lines ...string) {
		t.Helper()
		content := strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(donePath, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Covers latest-row-wins via snap.byID alongside all three closure rules:
	// 1. normal completed (101)
	// 2. auto-pruned with review_accepted_at (102)
	// 3. auto-pruned with closure_final (103)
	// 4. superseded chains pointing to closure_final in both ascending and descending ID/file orders:
	//    - short chain: 104 -> 105 -> 103
	//    - ascending 5-hop chain: 110 -> 111 -> 112 -> 113 -> 114 -> 103
	//    - descending 5-hop chain: 124 -> 123 -> 122 -> 121 -> 120 -> 103
	//    Having both orders guarantees a single-pass propagation bug fails deterministically.
	// 5. earlier completed row overwritten by later idle auto-prune (106 -> NOT closed)
	// 6. idle auto-prune and multi-hop chain referencing overwritten row (107 -> 106, 130 -> 131 -> 106 -> NOT closed)
	// 7. superseded string "#102" format referencing accepted auto-prune (108 -> "#102")
	writeDone(
		`{"id":101,"what":"completed","done_at":"12-27 10:00"}`,
		`{"id":102,"what":"accepted-pruned","done_at":"12-27 10:00","auto_pruned":"accepted","review_accepted_at":"2026-12-27T10:00:00+08:00"}`,
		`{"id":103,"what":"final-pruned","done_at":"12-27 10:00","auto_pruned":"final","closure_final":true}`,
		`{"id":104,"what":"chain-head","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":105}`,
		`{"id":105,"what":"chain-mid","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":103}`,
		`{"id":106,"what":"completed-then-reopened","done_at":"12-27 09:00"}`,
		`{"id":106,"what":"reopened-then-idle","done_at":"12-27 10:00","auto_pruned":"idle"}`,
		`{"id":107,"what":"superseded-by-idle","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":106}`,
		`{"id":108,"what":"superseded-str-ref","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":"#102"}`,
		`{"id":110,"what":"asc-chain-1","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":111}`,
		`{"id":111,"what":"asc-chain-2","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":112}`,
		`{"id":112,"what":"asc-chain-3","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":113}`,
		`{"id":113,"what":"asc-chain-4","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":114}`,
		`{"id":114,"what":"asc-chain-5","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":103}`,
		`{"id":120,"what":"desc-chain-5","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":103}`,
		`{"id":121,"what":"desc-chain-4","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":120}`,
		`{"id":122,"what":"desc-chain-3","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":121}`,
		`{"id":123,"what":"desc-chain-2","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":122}`,
		`{"id":124,"what":"desc-chain-1","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":123}`,
		`{"id":130,"what":"open-chain-1","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":131}`,
		`{"id":131,"what":"open-chain-2","done_at":"12-27 10:00","auto_pruned":"superseded","superseded_by":106}`,
	)

	closed := closedBoardIDs(dir)
	for _, want := range []int{101, 102, 103, 104, 105, 108, 110, 111, 112, 113, 114, 120, 121, 122, 123, 124} {
		if !closed[want] {
			t.Fatalf("expected id %d to be closed via cached snapshot, got %+v", want, closed)
		}
	}
	for _, unwant := range []int{106, 107, 130, 131} {
		if closed[unwant] {
			t.Fatalf("expected id %d to remain not closed via cached snapshot, got %+v", unwant, closed)
		}
	}

	// Verify snapshot cache is populated and tracks the appended latest row after invalidation.
	snap1, err := loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile)
	if err != nil || snap1 == nil {
		t.Fatalf("expected cached snapshot, got snap=%v err=%v", snap1, err)
	}
	if got := snap1.byID[106]; got != 6 {
		t.Fatalf("expected snap.byID[106] to point to latest row index 6, got %d", got)
	}

	// Append a newer closure_final row for 106 (grow file so stamp changes).
	f, err := os.OpenFile(donePath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":106,"what":"reclosed-final","done_at":"12-27 11:00","auto_pruned":"final","closure_final":true}` + "\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	closedAfter := closedBoardIDs(dir)
	for _, want := range []int{106, 107, 130, 131} {
		if !closedAfter[want] {
			t.Fatalf("expected appended closure_final row to refresh snapshot and close %d, got %+v", want, closedAfter)
		}
	}
}
