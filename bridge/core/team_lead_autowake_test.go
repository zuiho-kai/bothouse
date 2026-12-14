package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
