package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestChatDoneTextKeepsResultDropsBackground(t *testing.T) {
	full := spaceExitLines(exitHeadlineText("report", "事件触发", "背景：你要交回叫醒派活的人。\n第一步上线了，交回会叫醒派活的人。\n要你做的：没有。\n我加的：无", ""))
	got := chatDoneText("事件触发", full, false, false)
	if got != "③做完【事件触发】第一步上线了，交回会叫醒派活的人。" {
		t.Fatalf("done = %q", got)
	}
	full = spaceExitLines(exitHeadlineText("report", "飞书", "背景：搬功能。\n能写的写完了。\n要你做的：给一个飞书测试号。\n我加的：顺手修了一个测试", "")) + "\n（附件 2 个等验收）"
	got = chatDoneText("飞书", full, false, true)
	want := "③做了一半【飞书】能写的写完了。\n要你做的：给一个飞书测试号。\n我加的：顺手修了一个测试\n（附件 2 个等验收）"
	if got != want {
		t.Fatalf("half = %q", got)
	}
	full = spaceExitLines(exitHeadlineText("report", "预览", "背景：更新页面。\n新页面已部署。\n要你做的：打开确认。\n给你的：\n- https://example.com/a\n- https://example.com/b\n我加的：无", ""))
	got = chatDoneText("预览", full, false, false)
	want = "③做完【预览】新页面已部署。\n要你做的：打开确认。\n给你的：\n- https://example.com/a\n- https://example.com/b"
	if got != want {
		t.Fatalf("multiline give = %q", got)
	}
	full = spaceExitLines(exitHeadlineText("report", "空交付", "背景：修好问题。\n已经改完。\n要你做的：没有。\n给你的：\n无\n我加的：无", ""))
	got = chatDoneText("空交付", full, false, false)
	if got != "③做完【空交付】已经改完。" {
		t.Fatalf("multiline none = %q", got)
	}
	full = spaceExitLines(exitHeadlineText("report", "止行边界", "背景：修好边界。\n已经改完。\n要你做的：没有。\n我加的：无\n给你的：/tmp/a.mp4\n普通说明行", ""))
	if strings.Contains(full, "【给你的】/tmp/a.mp4\n普通说明行") {
		t.Fatalf("spaceExitLines absorbed non-item line into give block: %q", full)
	}
	got = chatDoneText("止行边界", full, false, false)
	want = "③做完【止行边界】已经改完。\n给你的：/tmp/a.mp4\n普通说明行"
	if got != want {
		t.Fatalf("non-item after give = %q", got)
	}
	full = spaceExitLines(exitHeadlineText("report", "无后路径", "背景：修好边界。\n已经改完。\n要你做的：没有。\n给你的：无\n/tmp/a.mp4\n我加的：无", ""))
	if strings.Contains(full, "【给你的】无\n/tmp/a.mp4") {
		t.Fatalf("spaceExitLines absorbed path after none: %q", full)
	}
	got = chatDoneText("无后路径", full, false, false)
	want = "③做完【无后路径】已经改完。\n/tmp/a.mp4"
	if got != want {
		t.Fatalf("path after none = %q", got)
	}
}

type fakeNotePoster struct {
	n    int
	sent []string // "post|edit|move id content"
}

func (f *fakeNotePoster) PostChatNote(_ context.Context, _, id, content string, move bool) (string, error) {
	switch {
	case id == "" || move:
		f.n++
		f.sent = append(f.sent, "post "+content)
		return "m" + string(rune('0'+f.n)), nil
	}
	f.sent = append(f.sent, "edit "+content)
	return id, nil
}

func waitItem(id int, short, title, chat string) teamTaskBoardItem {
	user := teamWaitUser
	return teamTaskBoardItem{ID: id, Short: short, Paused: "11-24 10:0" + string(rune('0'+id)), PauseWhy: "等待用户答复",
		WaitKind: &user, Ask: &teamTaskAsk{Title: title, To: "user"}, own: chat,
		askText: "问题：" + title + "\n选项与推荐：A 或 B；推荐 A，便宜"}
}

func TestChatWaitingOneMessageMovesOnNewAndStrikesAnswered(t *testing.T) {
	e := &Engine{ctx: context.Background()}
	st := &teamChatState{Waiting: map[string]*chatWaitNote{}, Stopped: map[string]time.Time{}}
	f := &fakeNotePoster{}
	now := time.Now()
	chat := "discord:c1"
	other := waitItem(9, "别的频道", "不该出现", "discord:c2")
	a := waitItem(1, "key 分发", "走 yibu 还是蓝区？", chat)
	e.syncChatWaiting(f, st, chat, []teamTaskBoardItem{a, other}, now)
	if len(f.sent) != 1 || !strings.HasPrefix(f.sent[0], "post ①等你定 1 件") || !strings.Contains(f.sent[0], "1. 【key 分发】问题：走 yibu 还是蓝区？ 选项与推荐：A 或 B；推荐 A，便宜") || strings.Contains(f.sent[0], "别的频道") {
		t.Fatalf("first = %q", f.sent)
	}
	b := waitItem(2, "trending", "做哪条？", chat)
	e.syncChatWaiting(f, st, chat, []teamTaskBoardItem{a, b}, now)
	if len(f.sent) != 2 || !strings.HasPrefix(f.sent[1], "post ①等你定 2 件") {
		t.Fatalf("new question must move the message to the bottom: %q", f.sent)
	}
	if e.syncChatWaiting(f, st, chat, []teamTaskBoardItem{a, b}, now) {
		t.Fatal("unchanged list posted again")
	}
	e.syncChatWaiting(f, st, chat, []teamTaskBoardItem{b}, now)
	if len(f.sent) != 3 || !strings.HasPrefix(f.sent[2], "edit ①等你定 1 件") || !strings.Contains(f.sent[2], "~~1. 【key 分发】") || !strings.Contains(f.sent[2], "\n2. 【trending】") {
		t.Fatalf("answered row must be struck in place, numbers kept: %q", f.sent)
	}
	e.syncChatWaiting(f, st, chat, nil, now)
	if len(f.sent) != 4 || f.sent[3] != "edit ①等你定：都定了，没有等你的" {
		t.Fatalf("cleared = %q", f.sent)
	}
	e.syncChatWaiting(f, st, chat, []teamTaskBoardItem{a}, now)
	if len(f.sent) != 5 || !strings.HasPrefix(f.sent[4], "post ①等你定 1 件") {
		t.Fatalf("a question after clearing posts anew at the bottom: %q", f.sent)
	}
}

func TestChatStopSaidOnceOnlyForNewStops(t *testing.T) {
	calls := captureLeadAutowake(t)
	e := &Engine{ctx: context.Background()}
	now := time.Date(2026, 11, 24, 15, 0, 0, 0, time.Local)
	st := &teamChatState{Since: now.Add(-time.Hour), Waiting: map[string]*chatWaitNote{}, Stopped: map[string]time.Time{}}
	f := &fakeNotePoster{}
	chat := "discord:c1"
	ext, none := teamWaitExternal, ""
	stop := teamTaskBoardItem{ID: 5, Short: "记忆推送劣化", Paused: "11-24 14:30", PausedAt: now.Add(-30 * time.Minute).Format(time.RFC3339Nano),
		PauseWhy: "缺显卡，做不下去", WaitKind: &none, own: chat}
	// #2087: waiting on a set time carries on by itself — 在等, not a ②
	held := teamTaskBoardItem{ID: 10, Short: "等夜里数据", Paused: "11-24 14:30", PausedAt: stop.PausedAt,
		PauseWhy: "等外部：等夜里那批数据", WaitKind: &ext, WaitUntil: now.Add(2 * time.Hour).Unix(), own: chat}
	old := stop
	old.ID, old.Short, old.Paused, old.PausedAt = 6, "老的", "11-23 10:00", now.Add(-29*time.Hour).Format(time.RFC3339Nano)
	user := stop
	user.ID, user.Short, user.PauseWhy = 7, "用户叫停的", "用户 22:2x「不要并行太多」：收窄"
	elsewhere := stop
	elsewhere.ID, elsewhere.own = 8, "discord:c2"
	// #1993: a watchdog's 「卡住」 (nudged without progress) is not a stop the user hears of
	stuck := teamTaskBoardItem{ID: 9, Short: "期权采集恢复+报警", WS: "discord:ws9", wsName: "工作区9", wsStuckWhy: "看门催促无进展", own: chat}
	items := []teamTaskBoardItem{stop, old, user, elsewhere, stuck, held}
	if s, _, _ := chatStopOf(stuck, now); s != "" {
		t.Fatalf("stuck item gave a ② stamp %q", s)
	}
	if s, _, txt := chatStopOf(held, now); s != "" {
		t.Fatalf("a wait with a set time gave a ② %q", txt)
	}
	e.announceChatStops(f, st, chat, items, now)
	e.announceChatStops(f, st, chat, items, now)
	if len(f.sent) != 0 {
		t.Fatalf("internal stops reached chat: %q", f.sent)
	}
	if len(*calls) != 1 || (*calls)[0].board != 5 {
		t.Fatalf("new internal stop must wake its owner once: %+v", *calls)
	}
	// #1976: the secretary channel reads the same line from the state, for every chat, said once
	st.Stops = map[string]chatStopSaid{}
	if !recordChatStops(st, items, now) || recordChatStops(st, items, now) {
		t.Fatal("stops must be recorded once")
	}
	// a stop posted before stops were kept keeps its old time; clock shown in local time even from UTC stamps
	st2 := &teamChatState{Since: st.Since, Stopped: map[string]time.Time{"5@p" + stop.PausedAt + stop.Paused: now.Add(-time.Hour)}, Stops: map[string]chatStopSaid{}}
	utc := stop
	utc.PausedAt = now.Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano)
	st2.Stopped = map[string]time.Time{"5@p" + utc.PausedAt + utc.Paused: now.Add(-time.Hour)}
	recordChatStops(st2, []teamTaskBoardItem{utc}, now)
	if s := st2.Stops["5@p"+utc.PausedAt+utc.Paused]; !s.At.Equal(now.Add(-time.Hour)) || !strings.Contains(s.Text, "14:30 起停着") {
		t.Fatalf("old stop = %+v", s)
	}
	if len(st.Stops) != 2 || st.Stops["5@p"+stop.PausedAt+stop.Paused].Text != strings.TrimPrefix(want0, "post ") {
		t.Fatalf("stops = %+v", st.Stops)
	}
}

func TestInternalChatStopWakeFailureStaysVisible(t *testing.T) {
	old := leadAutowakeHook
	leadAutowakeHook = func(*Engine, string, string, string, int) bool { return false }
	t.Cleanup(func() { leadAutowakeHook = old })
	e := &Engine{ctx: context.Background()}
	now := time.Now()
	chat := "discord:c1"
	none := ""
	it := teamTaskBoardItem{ID: 3004, Short: "通知收敛", Paused: "12-14 00:00", PausedAt: now.Add(-2 * time.Minute).Format(time.RFC3339Nano), PauseWhy: "等待内部接续", WaitKind: &none, own: chat}
	st := &teamChatState{Since: now.Add(-time.Hour), Stopped: map[string]time.Time{}}
	f := &fakeNotePoster{}
	e.announceChatStops(f, st, chat, []teamTaskBoardItem{it}, now)
	e.announceChatStops(f, st, chat, []teamTaskBoardItem{it}, now)
	if len(f.sent) != 1 || !strings.Contains(f.sent[0], "无法唤醒内部负责人") {
		t.Fatalf("wake failure must remain visible once: %q", f.sent)
	}
}

func TestInternalChatStopDeduplicatesChangedTimestamp(t *testing.T) {
	calls := captureLeadAutowake(t)
	engine := &Engine{ctx: context.Background()}
	now := time.Now()
	chat, none := "discord:c1", ""
	item := teamTaskBoardItem{ID: 3004, Short: "通知收敛", Paused: "12-14 00:00", PausedAt: now.Add(-3 * time.Minute).Format(time.RFC3339Nano), PauseWhy: "等待内部接续", WaitKind: &none, own: chat}
	state := &teamChatState{Since: now.Add(-time.Hour), Stopped: map[string]time.Time{}}
	poster := &fakeNotePoster{}
	engine.announceChatStops(poster, state, chat, []teamTaskBoardItem{item}, now)
	item.PausedAt = now.Add(-2 * time.Minute).Format(time.RFC3339Nano)
	engine.announceChatStops(poster, state, chat, []teamTaskBoardItem{item}, now)
	if len(*calls) != 1 || len(poster.sent) != 0 {
		t.Fatalf("unchanged pause repeated: wakes=%+v, messages=%q", *calls, poster.sent)
	}
	item.PauseWhy = "等待另一位负责人接续"
	engine.announceChatStops(poster, state, chat, []teamTaskBoardItem{item}, now)
	if len(*calls) != 2 || len(poster.sent) != 0 {
		t.Fatalf("changed pause was lost: wakes=%+v, messages=%q", *calls, poster.sent)
	}
}

// #2758: a reason without the three parts (能定 / 还缺 / 下一棒) is wrapped into them by pauseConclusionLine
const want0 = "post ②停了【记忆推送劣化】14:30 起停着，结论：能定：工作区停在这里（缺显卡，做不下去）；还缺：未记录阶段结论；下一棒：派活方\n接下来：已交 派活方 接着处理。"

func TestChatClock(t *testing.T) {
	now := time.Date(2026, 11, 24, 23, 0, 0, 0, time.Local)
	for in, want := range map[time.Time]string{
		now.Add(30 * time.Minute):   "23:30",
		now.Add(11 * time.Hour):     "明天 10:00",
		now.Add(3 * 24 * time.Hour): "11-27 23:00",
	} {
		if got := chatClock(in, now); got != want {
			t.Errorf("chatClock(%v) = %q, want %q", in, got, want)
		}
	}
}

// #2000: rework reopens an item paused for a moment and dispatches it seconds later; that
// moment is not a ② stop. A pause that lasts is.
func TestChatStopSkipsPauseThatIsOverInSeconds(t *testing.T) {
	now := time.Date(2026, 11, 25, 13, 6, 11, 0, time.Local)
	it := teamTaskBoardItem{ID: 1974, Short: "没跟仓口径", Status: "待接续", Paused: "11-25 13:06",
		PausedAt: now.Add(-7 * time.Second).Format(time.RFC3339Nano), own: "discord:c1"}
	if s, _, txt := chatStopOf(it, now); s != "" {
		t.Fatalf("a 7 s old rework pause gave ② %q", txt)
	}
	if s, _, _ := chatStopOf(it, now.Add(chatStopSettle)); s == "" {
		t.Fatal("a pause that lasted chatStopSettle must still be a ②")
	}
	if chatStopSettle != time.Minute {
		t.Fatalf("chatStopSettle = %s", chatStopSettle)
	}
}

// A pause asks the user only when it is waiting on the user, or the reason is one of
// 外发 / 删除 / 换方向 / 花钱. Anything else names the dispatcher. The conclusion line is copied as written.
func TestChatStopNextDependsOnWhoMustDecide(t *testing.T) {
	now := time.Date(2026, 11, 25, 15, 0, 0, 0, time.Local)
	old := now.Add(-30 * time.Minute).Format(time.RFC3339Nano)
	base := func(id int, why string) teamTaskBoardItem {
		return teamTaskBoardItem{ID: id, Short: "双卡", Paused: "11-25 14:30", PausedAt: old, PauseWhy: why, own: "discord:c1"}
	}
	user := teamWaitUser
	waiting := base(1, "等待用户答复：要不要发")
	waiting.WaitKind = &user
	waiting.Ask = &teamTaskAsk{Title: "要不要发", To: "user"}
	if _, _, text := chatStopOf(waiting, now); !strings.Contains(text, "你说接着做就接着派") {
		t.Fatalf("user wait = %q", text)
	}
	for _, why := range []string{"发到外面给客户", "要删除这份数据", "换方向：不做双卡了", "要花钱上卡，先停"} {
		if _, _, text := chatStopOf(base(2, why), now); !strings.Contains(text, "你说接着做就接着派") {
			t.Fatalf("%s = %q", why, text)
		}
	}
	other := base(3, "研究未通过，按费用停手，不追加预算，不重跑")
	other.Dispatcher = "jingyu"
	if _, _, text := chatStopOf(other, now); !strings.Contains(text, "已交 jingyu 接着处理") || strings.Contains(text, "你说接着做") {
		t.Fatalf("not the user's decision = %q", text)
	}
	concluded := base(4, "能定：只读分析已经够用；还缺：没有；下一棒：鲸鱼娘")
	concluded.Dispatcher = "jingyu"
	_, _, text := chatStopOf(concluded, now)
	if !strings.Contains(text, "能定：只读分析已经够用") || !strings.Contains(text, "下一棒：鲸鱼娘") || !strings.Contains(text, "已交 jingyu 接着处理") {
		t.Fatalf("conclusion = %q", text)
	}
	fresh := base(5, "缺材料")
	fresh.PausedAt = now.Add(-7 * time.Second).Format(time.RFC3339Nano)
	if s, _, txt := chatStopOf(fresh, now); s != "" {
		t.Fatalf("under a minute = %q", txt)
	}
}
