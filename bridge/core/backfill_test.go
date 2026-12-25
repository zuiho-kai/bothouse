package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

type historyPlatform struct {
	stubPlatformEngine
	history []ChannelHistoryMessage
	err     error
}

func (p *historyPlatform) ChannelHistory(_, beforeID string, limit int) ([]ChannelHistoryMessage, error) {
	if p.err != nil {
		return nil, p.err
	}
	var out []ChannelHistoryMessage
	for _, m := range p.history {
		if beforeID == "" || snowflakeAfter(beforeID, m.ID) {
			out = append(out, m)
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func TestSnowflakeAfter(t *testing.T) {
	if !snowflakeAfter("1000000000000000110", "1000000000000000109") {
		t.Fatal("later id should be after")
	}
	if snowflakeAfter("999", "1000") {
		t.Fatal("shorter id is older")
	}
}

func TestChannelBackfill_ShowsMissedMessagesInOrder(t *testing.T) {
	now := time.Now()
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "zuiho", Content: "旧的，看过了", Time: now},
		{ID: "101", Author: "zuiho", Content: "感觉不太行，开多个职业思考一下", Time: now},
		{ID: "102", Author: "橘", IsBot: true, IsSelf: true, FromTurn: true, Content: "我自己的回复", Time: now},
		{ID: "103", Author: "橘", IsBot: true, IsSelf: true, Content: "⏰ ✅ `digest trending`\n\n⭐ GitHub Trending：rsa 工具上榜", Time: now},
		{ID: "104", Author: "龙娘", IsBot: true, Content: "❌ 错误: 启动 Agent 会话失败", Time: now},
		{ID: "105", Author: "zuiho", Content: "", Time: now},
	}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")

	msg := &Message{ChannelID: "c1", MessageID: "106", Content: "你看看"}
	got, _, ok := e.channelBackfill(p, msg, session)
	if !ok {
		t.Fatal("backfill should succeed")
	}
	if strings.Contains(got, "旧的") || strings.Contains(got, "我自己的回复") {
		t.Fatalf("seen and own messages must be skipped:\n%s", got)
	}
	if !strings.Contains(got, "橘（你这个账号") || !strings.Contains(got, "rsa 工具上榜") {
		t.Fatalf("this bot's cron output never reached the agent and must be shown:\n%s", got)
	}
	i, j := strings.Index(got, "感觉不太行"), strings.Index(got, "龙娘（bot）: ❌")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("missed messages missing or out of order:\n%s", got)
	}
	if !strings.Contains(got, "（空消息或只有附件）") {
		t.Fatalf("empty message should be shown:\n%s", got)
	}

	markSeen(nil, session, msg)
	if session.GetLastSeenMsgID() != "106" {
		t.Fatalf("last seen = %q, want 106", session.GetLastSeenMsgID())
	}
	msg.SeenUpToID = "107"
	markSeen(nil, session, msg)
	if session.GetLastSeenMsgID() != "107" {
		t.Fatalf("folded burst should advance last seen, got %q", session.GetLastSeenMsgID())
	}
}

// timeOrderedPlatform has message IDs that do not sort by time (Feishu's om_ IDs): its history
// is in time order and MessageAfter answers by position.
type timeOrderedPlatform struct {
	historyPlatform
}

func (p *timeOrderedPlatform) pos(id string) int {
	for i, m := range p.history {
		if m.ID == id {
			return i
		}
	}
	return -1
}

func (p *timeOrderedPlatform) MessageAfter(a, b string) bool { return p.pos(a) > p.pos(b) }

func (p *timeOrderedPlatform) ChannelHistory(_, beforeID string, _ int) ([]ChannelHistoryMessage, error) {
	if beforeID == "" {
		return p.history, nil
	}
	return p.history[:p.pos(beforeID)], nil
}

func TestChannelBackfill_UsesPlatformMessageOrder(t *testing.T) {
	now := time.Now()
	p := &timeOrderedPlatform{historyPlatform{history: []ChannelHistoryMessage{
		{ID: "om_y", Author: "zuiho", Content: "更早的", Time: now},
		{ID: "om_z", Author: "zuiho", Content: "看过了", Time: now},
		{ID: "om_c", Author: "zuiho", Content: "没看过的第一条", Time: now},
		{ID: "om_a", Author: "龙娘", IsBot: true, Content: "没看过的第二条", Time: now},
		{ID: "om_b", Author: "zuiho", Content: "你看看", Time: now},
	}}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("feishu:oc_chat")
	session.SetLastSeenMsgID("om_z")

	msg := &Message{ChannelID: "oc_chat", MessageID: "om_b", Content: "你看看"}
	got, _, ok := e.channelBackfill(p, msg, session)
	if !ok {
		t.Fatal("backfill should succeed")
	}
	if strings.Contains(got, "更早的") || strings.Contains(got, "看过了") {
		t.Fatalf("messages up to the last seen one must be skipped:\n%s", got)
	}
	i, j := strings.Index(got, "没看过的第一条"), strings.Index(got, "没看过的第二条")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("messages after the last seen one missing or out of order:\n%s", got)
	}
	markSeen(p, session, msg)
	if session.GetLastSeenMsgID() != "om_b" {
		t.Fatalf("last seen = %q, want om_b", session.GetLastSeenMsgID())
	}
	markSeen(p, session, &Message{MessageID: "om_c"})
	if session.GetLastSeenMsgID() != "om_b" {
		t.Fatalf("an older message moved last seen back to %q", session.GetLastSeenMsgID())
	}
}

func TestCronChannelBackfill_ReadsUpToNewestAndMarksSeen(t *testing.T) {
	now := time.Now()
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "zuiho", Content: "看过了", Time: now},
		{ID: "101", Author: "鲸鱼娘", IsBot: true, Content: "示例：任务做完了", Time: now},
	}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")

	cm := &Message{Content: "定时"}
	e.cronChannelBackfill(p, "discord:c1", session, cm)
	got := cm.Content
	if strings.Contains(got, "看过了") || !strings.Contains(got, "鲸鱼娘（bot）: 示例：任务做完了") {
		t.Fatalf("cron turn should see what was said since last seen:\n%s", got)
	}
	if session.GetLastSeenMsgID() != "101" {
		t.Fatalf("last seen = %q, want 101", session.GetLastSeenMsgID())
	}
	again := &Message{Content: "定时"}
	e.cronChannelBackfill(p, "discord:c1", session, again)
	if again.Content != "定时" {
		t.Fatalf("nothing new, want empty, got:\n%s", again.Content)
	}
}

func TestChannelBackfill_FirstTurnUsesRecentWindow(t *testing.T) {
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "zuiho", Content: "昨天的", Time: time.Now().Add(-24 * time.Hour)},
		{ID: "101", Author: "zuiho", Content: "刚才的", Time: time.Now().Add(-time.Minute)},
	}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	got, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "102"}, session)
	if !ok || strings.Contains(got, "昨天的") || !strings.Contains(got, "刚才的") {
		t.Fatalf("ok=%v got:\n%s", ok, got)
	}
}

func TestChannelBackfill_UnsupportedPlatformFallsBack(t *testing.T) {
	p := &stubPlatformEngine{n: "x"}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("x:c1")
	if _, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "1"}, session); ok {
		t.Fatal("platform without history must report ok=false")
	}
}

func TestIsBotErrorNotice(t *testing.T) {
	for _, s := range []string{"❌ 错误: 启动 Agent 会话失败", " ⚠️ 这一轮卡住"} {
		if !isBotErrorNotice(s) {
			t.Errorf("%q should be an error notice", s)
		}
	}
	if isBotErrorNotice("本龙在呢") {
		t.Error("chat is not an error notice")
	}
}

func TestTurnIdleFor(t *testing.T) {
	e := NewEngine("test", &stubAgent{}, []Platform{&stubPlatformEngine{n: "x"}}, "", LangEnglish)
	defer e.Stop()
	st := &interactiveState{}
	st.lastEventAt.Store(time.Now().Add(-11 * time.Minute).UnixNano())
	e.interactiveMu.Lock()
	e.interactiveStates["k"] = st
	e.interactiveMu.Unlock()
	if got := e.turnIdleFor("k"); got < deadTurnAfter {
		t.Fatalf("idle = %v, want >= %v", got, deadTurnAfter)
	}
	if got := e.turnIdleFor("missing"); got != 0 {
		t.Fatalf("missing state idle = %v", got)
	}
}

func TestGateContextWiki(t *testing.T) {
	// The gate drops what it already pushed per (key, bot, epoch), as ctxsvc.only_new; the bridge only names its context.
	var pushed sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/context" {
			http.NotFound(w, r)
			return
		}
		var req map[string]string
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["epoch"] == "" {
			http.Error(w, "missing context epoch", http.StatusBadRequest)
			return
		}
		wiki := []map[string]string{}
		if _, seen := pushed.LoadOrStore(req["key"]+"\x00"+req["bot"]+"\x00"+req["epoch"], true); !seen {
			wiki = append(wiki, map[string]string{"path": "~/wiki/bots/im-bridge.md", "desc": "bothouse"})
		}
		b, _ := json.Marshal(map[string]any{"wiki": wiki})
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	e := NewEngine("test", &stubAgent{}, []Platform{&stubPlatformEngine{n: "x"}}, "", LangEnglish)
	defer e.Stop()
	e.SetGate(srv.URL+"/decide?bot=longniang", 1000, "reply")
	if ep := e.gate.Load().endpoint("/context"); ep != srv.URL+"/context" {
		t.Fatalf("endpoint = %q", ep)
	}
	sess := &Session{AgentSessionID: "a1"}
	if c := e.turnContext(sess, "discord:c1", "龙娘怎么了", "", ""); !strings.Contains(c, "~/wiki/bots/im-bridge.md") || strings.Contains(c, "进展总结") {
		t.Fatalf("context block:\n%s", c)
	}
	// Same agent context: nothing is sent twice.
	if c := e.turnContext(sess, "discord:c1", "龙娘怎么了", "", ""); c != "" {
		t.Fatalf("second turn resent:\n%s", c)
	}
	// --resume forked a new id: same conversation, nothing resent.
	sess.SetAgentSessionID("a2", "claudecode")
	if c := e.turnContext(sess, "discord:c1", "x", "", ""); c != "" {
		t.Fatalf("resume fork resent:\n%s", c)
	}
	// Compaction drops it from the agent's context: send again.
	sess.ResetTurnCtx()
	if c := e.turnContext(sess, "discord:c1", "x", "", ""); !strings.Contains(c, "im-bridge.md") {
		t.Fatalf("after compaction:\n%s", c)
	}
	// Id cleared (failed resume, /reasoning, /provider…): the next process is empty.
	sess.SetAgentSessionID("", "claudecode")
	if c := e.turnContext(sess, "discord:c1", "x", "", ""); !strings.Contains(c, "im-bridge.md") {
		t.Fatalf("after id cleared:\n%s", c)
	}
	// /switch to another conversation.
	sess.SetAgentInfo("other", "claudecode", "n")
	if c := e.turnContext(sess, "discord:c1", "x", "", ""); !strings.Contains(c, "im-bridge.md") {
		t.Fatalf("after switch:\n%s", c)
	}
}

// A backfilled message says how long before this turn it was posted, and the head says these all
// came before the current message (2026-10-20: 橘 took 龙娘's「391」from 80 minutes earlier, shown
// only as [19:18], for 龙娘's answer to the message that had just @-ed them both).
func TestChannelBackfill_MarksAgeOfOldMessages(t *testing.T) {
	now := time.Now()
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "zuiho", Content: "看过了", Time: now.Add(-2 * time.Hour)},
		{ID: "101", Author: "龙娘", IsBot: true, Content: "391", Time: now.Add(-81 * time.Minute)},
		{ID: "102", Author: "zuiho", Content: "刚发的", Time: now.Add(-10 * time.Second)},
	}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")
	got, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "103"}, session)
	if !ok {
		t.Fatal("backfill should succeed")
	}
	old := now.Add(-81 * time.Minute).Local().Format("15:04")
	if !strings.Contains(got, "["+old+"，81 分钟前] 龙娘（bot）: 391") {
		t.Fatalf("old message must say how long ago it was posted:\n%s", got)
	}
	if !strings.Contains(got, "，不到 1 分钟前] zuiho: 刚发的") {
		t.Fatalf("a message under a minute old:\n%s", got)
	}
	if !strings.HasPrefix(got, "（频道里你上次看到之后的消息") || !strings.Contains(strings.SplitN(got, "\n", 2)[0], "都是本条消息之前的旧消息") {
		t.Fatalf("head must say these came before the current message:\n%s", got)
	}
}

func TestChannelBackfillCapsHistoryAt4000Runes(t *testing.T) {
	now := time.Now()
	history := []ChannelHistoryMessage{{ID: "100", Author: "zuiho", Content: "seen", Time: now}}
	for index := 1; index <= 8; index++ {
		history = append(history, ChannelHistoryMessage{
			ID: strconv.Itoa(100 + index), Author: "zuiho", Content: fmt.Sprintf("message-%d %s", index, strings.Repeat("x", 1000)), Time: now,
		})
	}
	p := &historyPlatform{history: history}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")
	got, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "200"}, session)
	if !ok {
		t.Fatal("backfill should succeed")
	}
	parts := strings.SplitN(got, "\n", 2)
	if len(parts) != 2 || utf8.RuneCountInString(got) > backfillMaxTotalRune {
		t.Fatalf("backfill exceeded %d runes: %d", backfillMaxTotalRune, utf8.RuneCountInString(got))
	}
	if !strings.Contains(parts[1], "message-8") || strings.Contains(parts[1], "message-1") {
		t.Fatalf("backfill should retain the newest suffix and omit older messages:\n%s", got)
	}
}

func TestChannelBackfillCompactsBotBroadcastsUntilHistoryIsRequested(t *testing.T) {
	now := time.Now()
	long := "开头摘要 " + strings.Repeat("细节 ", 140) + " 结尾细节"
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "zuiho", Content: "已看过", Time: now},
		{ID: "101", Author: "橘", IsBot: true, Content: long, Time: now},
		{ID: "102", Author: "zuiho", Content: "继续看看", Time: now},
	}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")

	got, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "103", Content: "现在怎么做"}, session)
	if !ok || !strings.Contains(got, "原文编号 101") || strings.Contains(got, "结尾细节") {
		t.Fatalf("ordinary turn should use a bot excerpt:\n%s", got)
	}
	markSeen(p, session, &Message{MessageID: "102"})

	history, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "104", Content: "之前发生了什么"}, session)
	if !ok || !strings.Contains(history, "结尾细节") || strings.Contains(history, "原文编号 101") {
		t.Fatalf("history question should reread the original bot message:\n%s", history)
	}
}

func TestChannelBackfillRequiresRecallIntent(t *testing.T) {
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Content: "已读原文", Time: time.Now().Add(-8 * time.Hour)},
	}}
	session := &Session{}
	session.SetLastSeenMsgID("100")
	for _, tc := range []struct {
		text   string
		recall bool
	}{
		{"昨天吃了面，今天吃什么", false},
		{"历史小说推荐", false},
		{"刚才买了东西", false},
		{"I bought a book yesterday", false},
		{"上次聊了什么", true},
		{"刚才你说了什么", true},
		{"查一下聊天记录", true},
		{"What did we decide yesterday?", true},
	} {
		got, _, ok := (&Engine{}).channelBackfill(p, &Message{ChannelID: "c1", MessageID: "101", Content: tc.text}, session)
		if !ok || strings.Contains(got, "已读原文") != tc.recall {
			t.Errorf("%q: expected recall=%t, got %q", tc.text, tc.recall, got)
		}
	}
}

func TestChannelBackfillReplyDoesNotReopenHistory(t *testing.T) {
	now := time.Now()
	ref := &MessageReference{ID: "101", ChannelID: "c1", Full: "[replying to bob: 昨天的决定是什么]\n"}
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Content: "看过了", Time: now},
		{ID: "101", Content: "昨天的决定", IsBot: true, Time: now},
		{ID: "102", Content: "没看过", Time: now},
	}}
	msg := &Message{ChannelID: "c1", MessageID: "103", Content: ref.Full + "用这个", Reference: ref}
	session := &Session{}
	session.SetLastSeenMsgID("100")
	got, _, ok := (&Engine{}).channelBackfill(p, msg, session)
	if !ok || strings.Contains(got, "看过了") || !strings.Contains(got, "没看过") ||
		strings.Count(got+msg.Content, "昨天的决定") != 1 {
		t.Fatalf("reply lost the quote or expanded unrelated history: %s %s", got, msg.Content)
	}
}

func TestChannelBackfillOmitsBotStatusOnly(t *testing.T) {
	now := time.Now()
	queued := messages[MsgMessageQueued][LangChinese] + "\n" + fmt.Sprintf(messages[MsgMessageQueuedWaiting][LangChinese], "4s", 2)
	footer := "*model · out 325 · in 68.1k cw 0 cr 62.1k · ctx 26%*"
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Content: "[回复 alice：问题] " + queued, IsBot: true, Time: now},
		{ID: "101", Content: "第一段\n\n" + footer, IsBot: true, Time: now},
		{ID: "102", Content: "第二段\n\n*[ctx: ~8%] · model · high · 额度暂不可查询*", IsBot: true, Time: now},
		{ID: "103", Content: "*一 · 二*\n\n*model · high · 额度查询中*", IsBot: true, Time: now},
		{ID: "104", Content: queued + "\n" + footer, Time: now},
	}}
	got, _, ok := (&Engine{}).channelBackfill(p, &Message{ChannelID: "c1", MessageID: "105"}, &Session{})
	if !ok || strings.Count(got, queued) != 1 || strings.Count(got, footer) != 1 || strings.Contains(got, "额度") ||
		!strings.Contains(got, "第一段") || !strings.Contains(got, "第二段") || !strings.Contains(got, "*一 · 二*") {
		t.Fatal(got)
	}
}

func TestChannelBackfillExcerptKeepsAttachmentWithItsAuthor(t *testing.T) {
	now := time.Now()
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "101", Author: "bot", IsBot: true, Content: strings.Repeat("广播", 200), Time: now},
		{ID: "102", Author: "self", IsBot: true, IsSelf: true, Content: "定稿", Time: now,
			Attachments: []ChannelHistoryAttachment{{FileName: "final.md"}}},
	}}
	got, _, ok := (&Engine{}).channelBackfill(p, &Message{ChannelID: "c1", MessageID: "103"}, &Session{})
	if !ok || !strings.Contains(got, "原文编号 101") || !strings.Contains(got, "定稿（你自己发的附件 final.md") {
		t.Fatal(got)
	}
}

// #1097 (11-24): a file this bot posted (bothouse send --file) is not downloaded again as if it had
// come in; the note says it is already in the channel. Another member's file still is.
func TestChannelBackfill_SkipsOwnAttachments(t *testing.T) {
	var hits sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Store(r.URL.Path, true)
		_, _ = w.Write([]byte("doc"))
	}))
	defer srv.Close()
	now := time.Now()
	att := func(name string) []ChannelHistoryAttachment {
		return []ChannelHistoryAttachment{{URL: srv.URL + "/" + name, FileName: name, ContentType: "text/markdown"}}
	}
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "zuiho", Content: "旧的", Time: now},
		{ID: "101", Author: "C酱", IsBot: true, IsSelf: true, Content: "定稿", Time: now, Attachments: att("final.md")},
		{ID: "102", Author: "zuiho", Content: "我的稿子", Time: now, Attachments: att("mine.md")},
	}}
	e := NewEngine("test", &workDirAgent{dir: t.TempDir()}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")
	got, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "103", Content: "看看"}, session)
	if !ok {
		t.Fatal("backfill should succeed")
	}
	if !strings.Contains(got, "你自己发的附件 final.md，已在频道里") || strings.Contains(got, "附件 final.md 正在后台下载") {
		t.Fatalf("own attachment must be named as posted, not downloaded:\n%s", got)
	}
	if !strings.Contains(got, "附件 mine.md 正在后台下载") {
		t.Fatalf("another member's file must still be saved:\n%s", got)
	}
	time.Sleep(200 * time.Millisecond)
	if _, hit := hits.Load("/final.md"); hit {
		t.Fatal("own attachment was downloaded")
	}
}

func TestCalledChannelBackfillWithoutGate(t *testing.T) {
	p := &historyPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "feishu"},
		history: []ChannelHistoryMessage{
			{ID: "100", Author: "owner", Content: "already seen", Time: time.Now()},
			{ID: "101", Author: "owner", Content: "recent context", Time: time.Now()},
		},
	}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("feishu:c1")
	session.SetLastSeenMsgID("100")
	msg := &Message{
		Platform: "feishu", SessionKey: "feishu:c1", ChannelID: "c1", MessageID: "102",
		Content: MentionOnlyPrompt, Mentioned: true, BackfillOnCall: true,
	}
	if e.applyGate(p, msg, session, msg.SessionKey) {
		t.Fatal("the call should continue to the agent")
	}
	if !strings.Contains(msg.Content, "recent context") || strings.Contains(msg.Content, "already seen") ||
		!strings.HasSuffix(msg.Content, MentionOnlyPrompt) {
		t.Fatalf("incorrect prompt: %q", msg.Content)
	}
	if userTextOf(msg) != MentionOnlyPrompt || session.GetLastSeenMsgID() != "102" {
		t.Fatalf("history changed the caller's text or did not advance the cursor: %q / %q",
			userTextOf(msg), session.GetLastSeenMsgID())
	}
}

func TestWithCallContext_StripsAmbientChatWhenBackfillSucceeds(t *testing.T) {
	p := &historyPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "qq"},
		history: []ChannelHistoryMessage{
			{ID: "100", Author: "a", Content: "seen", Time: time.Now()},
			{ID: "101", Author: "b", Content: "unseen", Time: time.Now()},
		},
	}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("qq:g:1")
	session.SetLastSeenMsgID("100")
	ambient := "[recent]\nb: unseen"
	msg := &Message{
		Platform: "qq", SessionKey: "qq:g:1", ChannelID: "1", MessageID: "102",
		Content: ambient + "\ncaller: ping", AmbientChat: ambient, Mentioned: true,
	}
	got := e.withCallContext(p, msg, session, msg.Content, nil)
	if strings.Contains(got, ambient) {
		t.Fatalf("duplicate ambient chat kept after successful backfill:\n%s", got)
	}
	if !strings.Contains(got, "unseen") || !strings.Contains(got, "caller: ping") {
		t.Fatalf("backfill or caller content missing:\n%s", got)
	}
	if msg.AmbientChat != "" {
		t.Fatalf("AmbientChat = %q, want cleared after backfill", msg.AmbientChat)
	}

	failMsg := &Message{
		Platform: "qq", SessionKey: "qq:g:1", ChannelID: "1", MessageID: "",
		Content: ambient + "\ncaller: ping", AmbientChat: ambient, Mentioned: true,
	}
	fallbackGot := e.withCallContext(p, failMsg, session, failMsg.Content, nil)
	if !strings.Contains(fallbackGot, ambient) {
		t.Fatalf("ambient chat should stay as fallback when backfill did not run:\n%s", fallbackGot)
	}
}

type historyMentionPlatform struct {
	historyPlatform
	self string
}

func (p *historyMentionPlatform) SelfMention() string { return p.self }

func TestChannelBackfill_SkipsUnmentionedAttachments(t *testing.T) {
	var hits sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Store(r.URL.Path, true)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("pngdata"))
	}))
	defer srv.Close()
	now := time.Now()
	att := func(name string) []ChannelHistoryAttachment {
		return []ChannelHistoryAttachment{{URL: srv.URL + "/" + name, FileName: name, ContentType: "image/png"}}
	}
	p := &historyMentionPlatform{
		self: "<@1001>",
		historyPlatform: historyPlatform{history: []ChannelHistoryMessage{
			{ID: "100", Author: "user", Content: "old", Time: now},
			{ID: "101", Author: "user", Content: "@other look", MentionIDs: []string{"2002"}, Time: now, Attachments: att("other.png")},
			{ID: "102", Author: "user", Content: "@me look", MentionIDs: []string{"1001"}, Time: now, Attachments: att("mine.png")},
			{ID: "103", Author: "user", Content: "reply to me and @other", MentionIDs: []string{"2002"}, ReplyToSelf: true, Time: now, Attachments: att("reply.png")},
			{ID: "104", Author: "user", Content: "general img", Time: now, Attachments: att("open.png")},
		}},
	}
	e := NewEngine("test", &workDirAgent{dir: t.TempDir()}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")
	got, imgs, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "105", Content: "ping"}, session)
	if !ok {
		t.Fatal("backfill should succeed")
	}
	if len(imgs) != 3 {
		t.Fatalf("want 3 images (self-mentioned, reply-to-self, and unmentioned), got %d", len(imgs))
	}
	if !strings.Contains(got, "附图/附件 1 个已略，未 @ 本角色") {
		t.Fatalf("missing omitted attachment note:\n%s", got)
	}
	if _, hit := hits.Load("/other.png"); hit {
		t.Fatal("attachment mentioning only another bot was downloaded")
	}
	if _, hit := hits.Load("/reply.png"); !hit {
		t.Fatal("attachment on a reply to this bot was skipped when it also mentioned another user")
	}
}
