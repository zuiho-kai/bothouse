package core

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #2486: an open row in no workspace, untouched for a day, is stuck and does not keep its chat live.
func TestUnownedItemIsStuckNotLive(t *testing.T) {
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.Local)
	it := teamTaskBoardItem{ID: 1187, Short: "论坛标题楼数", Status: "在做", At: "11-07 23:34", own: "discord:c1"}
	if st, why := teamTaskBoardStateOf(it, now); st != teamTaskStuck || !strings.Contains(why, "没人在做") {
		t.Fatalf("state %v %q", st, why)
	}
	if teamTaskBoardLive([]teamTaskBoardItem{it}, "discord:c1", now) {
		t.Fatal("an unowned row keeps the chat live")
	}
	goal := it
	goal.Goal = true
	if goal.unowned(now) {
		t.Fatal("a goal has its own wake")
	}
}

// #2486: items waiting on the lead reach that chat's lead in one turn, each once a day.
func TestLeadWaitsWakeOncePerDay(t *testing.T) {
	calls := captureLeadAutowake(t)
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.Local)
	lead := teamWaitLead
	a := teamTaskBoardItem{ID: 2167, Short: "甲", Paused: "11-30 02:29", PausedAt: now.Add(-170 * time.Hour).Format(time.RFC3339Nano), PauseWhy: "两轮未过，等用户：x", WaitKind: &lead, own: "discord:c1"}
	b := a
	b.ID, b.PauseWhy = 2373, "等用户开测试机"
	ordered := a
	ordered.ID, ordered.PauseWhy = 2467, "用户 14:44：先别做，等用户"
	e, st := &Engine{}, &teamChatState{}
	items := []teamTaskBoardItem{a, b, ordered}
	wakeLeadRound(e, st, items, now)
	wakeLeadRound(e, st, items, now.Add(time.Hour))
	if len(*calls) != 1 || !strings.Contains((*calls)[0].prompt, "#2167") || !strings.Contains((*calls)[0].prompt, "#2373") || strings.Contains((*calls)[0].prompt, "#2467") {
		t.Fatalf("calls %+v", *calls)
	}
	fresh := a
	fresh.ID = 2500
	items = append(items, fresh) // a second one the same day is named at once, not tomorrow
	wakeLeadRound(e, st, items, now.Add(2*time.Hour))
	wakeLeadRound(e, st, items, now.Add(3*time.Hour))
	if len(*calls) != 2 || !strings.Contains((*calls)[1].prompt, "#2500") {
		t.Fatalf("new the same day: %+v", *calls)
	}
	wakeLeadRound(e, st, items, now.Add(27*time.Hour))
	if len(*calls) != 3 {
		t.Fatalf("next day: %d calls", len(*calls))
	}
}

// #2486: 「等桥重启」 is over once this process started after the hand-out.
func TestWaitOnRestartThatCame(t *testing.T) {
	bound := time.Date(2026, 12, 7, 15, 31, 0, 0, time.Local)
	it := teamTaskBoardItem{Bound: bound.Format(time.RFC3339Nano), PauseWhy: "等外部：桥重启（safe-restart 排队）"}
	if !it.restartCame(bound.Add(25*time.Minute)) || it.restartCame(bound.Add(-time.Minute)) {
		t.Fatal("restartCame")
	}
	it.PauseWhy = "等外部：额度恢复"
	if it.restartCame(bound.Add(time.Hour)) {
		t.Fatal("not a restart wait")
	}
}

// #2486: the lead is woken in the chat that dispatched the item, not in a deleted old workspace channel.
func TestLeadChatOfIsTheDispatchChat(t *testing.T) {
	it := teamTaskBoardItem{ID: 1233, Chat: "discord:chat", own: "discord:goneworkspace"}
	if got := (&Engine{}).leadChatOf(it); got != "discord:chat" {
		t.Fatalf("leadChatOf = %q", got)
	}
}

// #2486: an item sent back at acceptance that no workspace took is named to the lead; one stopped by hand is not.
func TestRejectedIdleIsNamedToLead(t *testing.T) {
	calls := captureLeadAutowake(t)
	now := time.Date(2026, 12, 7, 18, 22, 0, 0, time.Local)
	none := ""
	it := teamTaskBoardItem{ID: 2471, Short: "甲", Paused: "12-07 16:02", PausedAt: now.Add(-2 * time.Hour).Format(time.RFC3339Nano),
		PauseWhy: "验收退回：打回：x", ReviewRejected: "打回：x", WaitKind: &none, own: "discord:c1"}
	halted := it
	halted.ID, halted.Halted = 2472, true
	wakeLeadRound(&Engine{}, &teamChatState{}, []teamTaskBoardItem{it, halted}, now)
	if len(*calls) != 1 || !strings.Contains((*calls)[0].prompt, "#2471") || strings.Contains((*calls)[0].prompt, "#2472") {
		t.Fatalf("calls %+v", *calls)
	}
}

// #2486: a failed hand-back is tried again after a minute, three times, then at the usual gap.
func TestWaitExternalFailedRetriesSoon(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetTeam(t.TempDir(), "lead", true)
	start := time.Now()
	writeReviewBoard(t, e, teamTaskBoardItem{ID: 1, What: "due", Chat: "room:main", Paused: "12-07 18:11",
		PauseWhy: team.WaitExternalWhy + "桥重启", WaitUntil: start.Add(-time.Minute).Unix()})
	now, tries := start, 0
	orig := resumeWaitingExternalFn
	resumeWaitingExternalFn = func(e *Engine, it teamTaskBoardItem) { tries++; waitExternalFailed(e, it, now) }
	t.Cleanup(func() { resumeWaitingExternalFn = orig })
	w := newHandoffWatch(e)
	w.engines = func() []*Engine { return []*Engine{e} }
	for m := 0; m <= 12; m++ {
		now = start.Add(time.Duration(m) * time.Minute)
		w.retryWaitingExternal(now)
	}
	if tries != 4 {
		t.Fatalf("tries %d, want 4", tries)
	}
	w.retryWaitingExternal(start.Add(14 * time.Minute))
	if tries != 5 {
		t.Fatalf("tries %d, want 5", tries)
	}
}
