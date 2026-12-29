package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	older := "早期播报 " + strings.Repeat("记录 ", 500) + " 早期结尾"
	long := "开头摘要 " + strings.Repeat("细节 ", 600) + " 结尾细节"
	recent := "近期讨论 " + strings.Repeat("正文 ", 620) + " 讨论结尾"
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "alice", Content: "已看过", Time: now},
		{ID: "101", Author: "bot-a", AuthorID: "bot-a", IsBot: true, Content: older, Time: now.Add(-2 * time.Minute)},
		{ID: "102", Author: "bot-b", AuthorID: "bot-b", IsBot: true, Content: long, Time: now.Add(-time.Minute)},
		{ID: "103", Author: "alice", Content: recent, Time: now},
	}}
	dir := t.TempDir()
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e.SetDataDir(dir)
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")

	got, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "104", Content: "现在怎么做"}, session)
	if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
		t.Fatalf("ordinary turn failed or exceeded budget (%d):\n%s", utf8.RuneCountInString(got), got)
	}
	if !strings.Contains(got, "原文编号 102") || strings.Contains(got, "结尾细节") {
		t.Fatalf("over-budget ordinary turn should compact indirect bot broadcast:\n%s", got)
	}
	if !strings.Contains(got, ctxCmd()) {
		t.Fatalf("compacted bot broadcast should include ctx command:\n%s", got)
	}
	markSeen(p, session, &Message{MessageID: "103"})

	history, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "105", Content: "之前发生了什么"}, session)
	if !ok || !strings.Contains(history, "结尾细节") || strings.Contains(history, "原文编号 102") {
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
		{ID: "101", Author: "bot", AuthorID: "bot-1", IsBot: true, Content: strings.Repeat("广播", 900), Time: now.Add(-3 * time.Second)},
		{ID: "102", Author: "bot", AuthorID: "bot-1", IsBot: true, Content: strings.Repeat("续段", 150), Time: now.Add(-2 * time.Second)},
		{ID: "103", Author: "alice", Content: strings.Repeat("说明", 950), Time: now.Add(-time.Second)},
		{ID: "104", Author: "bob", Content: strings.Repeat("补充", 600), Time: now},
		{ID: "105", Author: "self", IsBot: true, IsSelf: true, Content: "定稿", Time: now,
			Attachments: []ChannelHistoryAttachment{{FileName: "final.md"}}},
	}}
	got, _, ok := (&Engine{}).channelBackfill(p, &Message{ChannelID: "c1", MessageID: "106"}, &Session{})
	if !ok || !strings.Contains(got, "原文编号 101..102") || !strings.Contains(got, "定稿（你自己发的附件 final.md") {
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

var testCtxIDRe = regexp.MustCompile(`全文 \[#([0-9a-f]{6,16})\]`)

func extractTestCtxID(t *testing.T, text string) string {
	t.Helper()
	m := testCtxIDRe.FindStringSubmatch(text)
	if len(m) != 2 {
		t.Fatalf("missing ctx reference in:\n%s", text)
	}
	return m[1]
}

func TestChannelBackfill_KeepsLongPeerBotRepliesWithinBudget(t *testing.T) {
	now := time.Now()
	botAReply := "BOT_A_START " + strings.Repeat("甲", 1100) + " BOT_A_END"
	botBPart1 := "BOT_B_PART1_START " + strings.Repeat("乙", 1400) + " BOT_B_PART1_END"
	botBPart2 := "BOT_B_PART2_START " + strings.Repeat("丙", 350) + " BOT_B_PART2_END"
	p := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "100", Author: "alice", Content: "seen", Time: now.Add(-2 * time.Minute)},
		{ID: "101", Author: "peer-a", AuthorID: "bot-a", IsBot: true, Content: botAReply, Time: now.Add(-time.Minute)},
		{ID: "102", Author: "peer-b", AuthorID: "bot-b", IsBot: true, Content: botBPart1, Time: now.Add(-10 * time.Second)},
		{ID: "103", Author: "peer-b", AuthorID: "bot-b", IsBot: true, Content: botBPart2, Time: now.Add(-8 * time.Second)},
		{ID: "104", Author: "alice", Content: "please synthesize", Time: now},
	}}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e.SetDataDir(t.TempDir())
	defer e.Stop()
	session := e.sessions.GetOrCreateActive("discord:c1")
	session.SetLastSeenMsgID("100")

	got, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "105", Content: "summarize"}, session)
	if !ok {
		t.Fatal("backfill should succeed")
	}
	if utf8.RuneCountInString(got) > backfillMaxTotalRune {
		t.Fatalf("backfill exceeded budget: %d", utf8.RuneCountInString(got))
	}
	for _, want := range []string{"BOT_A_START", "BOT_A_END", "BOT_B_PART1_START", "BOT_B_PART1_END", "BOT_B_PART2_START", "BOT_B_PART2_END"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected full peer bot reply within budget, missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "原文编号") || strings.Contains(got, "全文 [#") {
		t.Fatalf("within-budget peer bot replies should not be compacted:\n%s", got)
	}
}

func TestChannelBackfill_SplitBotReplyInheritsDirectAndCompactsAsGroup(t *testing.T) {
	t.Run("direct_mention_inherited_by_continuation", func(t *testing.T) {
		now := time.Now()
		p := &historyMentionPlatform{
			self: "<@1001>",
			historyPlatform: historyPlatform{
				stubPlatformEngine: stubPlatformEngine{n: "discord"},
				history: []ChannelHistoryMessage{
					{ID: "100", Author: "alice", Content: "seen", Time: now.Add(-2 * time.Minute)},
					{ID: "101", Author: "peer-a", AuthorID: "bot-a", IsBot: true, MentionIDs: []string{"1001"},
						Content: "DIRECT_1_HEAD " + strings.Repeat("甲", 1200) + " DIRECT_1_TAIL", Time: now.Add(-20 * time.Second)},
					{ID: "102", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
						Content: "DIRECT_2_HEAD " + strings.Repeat("乙", 900) + " DIRECT_2_TAIL", Time: now.Add(-18 * time.Second)},
					{ID: "103", Author: "peer-b", AuthorID: "bot-b", IsBot: true,
						Content: "INDIRECT_HEAD " + strings.Repeat("丙", 1700) + " INDIRECT_TAIL", Time: now.Add(-10 * time.Second)},
					{ID: "104", Author: "alice", Content: "short follow-up", Time: now},
				},
			},
		}
		dir := t.TempDir()
		e := NewEngine("self-bot", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetDataDir(dir)
		defer e.Stop()
		session := e.sessions.GetOrCreateActive("discord:c1")
		session.SetLastSeenMsgID("100")

		got, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "105", Content: "review"}, session)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		for _, want := range []string{"DIRECT_1_TAIL", "DIRECT_2_TAIL"} {
			if !strings.Contains(got, want) {
				t.Fatalf("direct split reply and continuation must stay intact, missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "INDIRECT_TAIL") || !strings.Contains(got, "原文编号 103") {
			t.Fatalf("indirect bot reply should be compacted instead of direct continuation:\n%s", got)
		}
		cid := extractTestCtxID(t, got)
		stored, err := ReadCtxForCaller(dir, cid, "self-bot")
		if err != nil || !strings.Contains(stored, "INDIRECT_TAIL") {
			t.Fatalf("ctx recovery failed: err=%v stored=%q", err, stored)
		}
	})

	t.Run("reply_to_self_inherited_by_continuation", func(t *testing.T) {
		now := time.Now()
		p := &historyPlatform{history: []ChannelHistoryMessage{
			{ID: "100", Author: "alice", Content: "seen", Time: now.Add(-2 * time.Minute)},
			{ID: "101", Author: "peer-a", AuthorID: "bot-a", IsBot: true, ReplyToSelf: true,
				Content: "REPLY_1_HEAD " + strings.Repeat("甲", 1200) + " REPLY_1_TAIL", Time: now.Add(-20 * time.Second)},
			{ID: "102", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
				Content: "REPLY_2_HEAD " + strings.Repeat("乙", 900) + " REPLY_2_TAIL", Time: now.Add(-15 * time.Second)},
			{ID: "103", Author: "peer-b", AuthorID: "bot-b", IsBot: true,
				Content: "OTHER_HEAD " + strings.Repeat("丙", 1700) + " OTHER_TAIL", Time: now.Add(-5 * time.Second)},
		}}
		e := NewEngine("self-bot", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetDataDir(t.TempDir())
		defer e.Stop()
		session := e.sessions.GetOrCreateActive("discord:c1")
		session.SetLastSeenMsgID("100")

		got, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "104", Content: "ok"}, session)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		if !strings.Contains(got, "REPLY_1_TAIL") || !strings.Contains(got, "REPLY_2_TAIL") || strings.Contains(got, "OTHER_TAIL") {
			t.Fatalf("ReplyToSelf continuation should stay intact while indirect bot compacts:\n%s", got)
		}
	})

	t.Run("indirect_split_reply_compacts_whole_group_without_dangling_tail", func(t *testing.T) {
		now := time.Now()
		p := &historyPlatform{history: []ChannelHistoryMessage{
			{ID: "200", Author: "alice", Content: "seen", Time: now.Add(-2 * time.Minute)},
			{ID: "201", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
				Content: "SPLIT_START " + strings.Repeat("段一", 850) + " SPLIT_PART1_END", Time: now.Add(-25 * time.Second)},
			{ID: "202", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
				Content: "SPLIT_PART2_TAIL_ONLY " + strings.Repeat("尾", 80), Time: now.Add(-22 * time.Second)},
			{ID: "203", Author: "peer-b", AuthorID: "bot-b", IsBot: true,
				Content: "NEWER_BOT " + strings.Repeat("新", 1400) + " NEWER_BOT_END", Time: now.Add(-10 * time.Second)},
			{ID: "204", Author: "alice",
				Content: "HUMAN_MSG " + strings.Repeat("问", 1000) + " HUMAN_END", Time: now},
		}}
		dir := t.TempDir()
		e := NewEngine("self-bot", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetDataDir(dir)
		defer e.Stop()
		session := e.sessions.GetOrCreateActive("discord:c1")
		session.SetLastSeenMsgID("200")

		got, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "205", Content: "check"}, session)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		if !strings.Contains(got, "SPLIT_START") || !strings.Contains(got, "共 2 条") || !strings.Contains(got, "原文编号 201..202") {
			t.Fatalf("expected split bot group to compact as one unit:\n%s", got)
		}
		if strings.Contains(got, "SPLIT_PART1_END") || strings.Contains(got, "SPLIT_PART2_TAIL_ONLY") {
			t.Fatalf("compacted split group must not leak dangling part 2 tail:\n%s", got)
		}
		if !strings.Contains(got, "NEWER_BOT_END") || !strings.Contains(got, "HUMAN_END") {
			t.Fatalf("newer bot reply and human message should stay verbatim:\n%s", got)
		}
		cid := extractTestCtxID(t, got)
		stored, err := ReadCtxForCaller(dir, cid, "self-bot")
		if err != nil {
			t.Fatalf("ReadCtxForCaller failed: %v", err)
		}
		for _, want := range []string{"SPLIT_START", "SPLIT_PART1_END", "SPLIT_PART2_TAIL_ONLY"} {
			if !strings.Contains(stored, want) {
				t.Fatalf("stashed split group missing %q:\n%s", want, stored)
			}
		}
	})

	t.Run("gap_over_window_or_intervening_speaker_breaks_group", func(t *testing.T) {
		now := time.Now()
		p := &historyMentionPlatform{
			self: "<@1001>",
			historyPlatform: historyPlatform{
				stubPlatformEngine: stubPlatformEngine{n: "discord"},
				history: []ChannelHistoryMessage{
					{ID: "300", Author: "alice", Content: "seen", Time: now.Add(-5 * time.Minute)},
					{ID: "301", Author: "peer-a", AuthorID: "bot-a", IsBot: true, MentionIDs: []string{"1001"},
						Content: "EARLY_DIRECT " + strings.Repeat("甲", 1100) + " EARLY_DIRECT_END", Time: now.Add(-2 * time.Minute)},
					{ID: "302", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
						Content: "LATE_INDIRECT " + strings.Repeat("乙", 1500) + " LATE_INDIRECT_END", Time: now.Add(-1 * time.Minute)},
					{ID: "303", Author: "alice",
						Content: "HUMAN_FILL " + strings.Repeat("丙", 1500) + " HUMAN_FILL_END", Time: now},
				},
			},
		}
		e := NewEngine("self-bot", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetDataDir(t.TempDir())
		defer e.Stop()
		session := e.sessions.GetOrCreateActive("discord:c1")
		session.SetLastSeenMsgID("300")

		got, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:c1", ChannelID: "c1", MessageID: "304", Content: "check"}, session)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		if !strings.Contains(got, "EARLY_DIRECT_END") || strings.Contains(got, "LATE_INDIRECT_END") || !strings.Contains(got, "原文编号 302") {
			t.Fatalf("post >30s later must not inherit direct mention:\n%s", got)
		}

		// Intervening speaker within 30s also breaks grouping.
		p2 := &historyMentionPlatform{
			self: "<@1001>",
			historyPlatform: historyPlatform{
				stubPlatformEngine: stubPlatformEngine{n: "discord"},
				history: []ChannelHistoryMessage{
					{ID: "400", Author: "alice", Content: "seen", Time: now.Add(-2 * time.Minute)},
					{ID: "401", Author: "peer-a", AuthorID: "bot-a", IsBot: true, MentionIDs: []string{"1001"},
						Content: "FIRST_DIRECT " + strings.Repeat("甲", 1100) + " FIRST_DIRECT_END", Time: now.Add(-10 * time.Second)},
					{ID: "402", Author: "bob", Content: "interject", Time: now.Add(-8 * time.Second)},
					{ID: "403", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
						Content: "AFTER_INTERJECT " + strings.Repeat("乙", 1500) + " AFTER_INTERJECT_END", Time: now.Add(-6 * time.Second)},
					{ID: "404", Author: "alice",
						Content: "HUMAN_FILL " + strings.Repeat("丙", 1500) + " HUMAN_FILL_END", Time: now},
				},
			},
		}
		session2 := e.sessions.GetOrCreateActive("discord:c2")
		session2.SetLastSeenMsgID("400")
		got2, _, ok := e.channelBackfill(p2, &Message{SessionKey: "discord:c2", ChannelID: "c2", MessageID: "405", Content: "check"}, session2)
		if !ok || utf8.RuneCountInString(got2) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got2), got2)
		}
		if !strings.Contains(got2, "FIRST_DIRECT_END") || strings.Contains(got2, "AFTER_INTERJECT_END") || !strings.Contains(got2, "原文编号 403") {
			t.Fatalf("intervening speaker must break split-bot grouping:\n%s", got2)
		}
	})
}

func TestChannelBackfill_OverBudgetCompactsOlderIndirectFirstAndRespectsIsolation(t *testing.T) {
	t.Run("older_indirect_compacted_and_isolated_ctx", func(t *testing.T) {
		dir := setupIsolationFixture(t)
		now := time.Now()
		p := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "100", Author: "alice", Content: "seen", Time: now.Add(-3 * time.Minute)},
				{ID: "101", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
					Content: "OLD_BOT_START " + strings.Repeat("旧", 1500) + " OLD_BOT_SECRET_TAIL", Time: now.Add(-2 * time.Minute)},
				{ID: "102", Author: "peer-b", AuthorID: "bot-b", IsBot: true,
					Content: "NEW_BOT_START " + strings.Repeat("新", 1500) + " NEW_BOT_TAIL", Time: now.Add(-time.Minute)},
				{ID: "103", Author: "alice",
					Content: "HUMAN_START " + strings.Repeat("人", 1100) + " HUMAN_TAIL", Time: now},
			},
		}
		e := NewEngine("lead-b", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetDataDir(dir)
		defer e.Stop()
		session := e.sessions.GetOrCreateActive("discord:9001")
		session.SetLastSeenMsgID("100")

		// Omit msg.SessionKey to also verify fallback to p.Name()+":"+ChannelID preserves isolation.
		got, _, ok := e.channelBackfill(p, &Message{ChannelID: "9001", MessageID: "104", Content: "go"}, session)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		if strings.Contains(got, "OLD_BOT_SECRET_TAIL") || !strings.Contains(got, "原文编号 101") {
			t.Fatalf("older indirect bot message should be compacted:\n%s", got)
		}
		if !strings.Contains(got, "NEW_BOT_TAIL") || !strings.Contains(got, "HUMAN_TAIL") {
			t.Fatalf("newer bot reply and human message should stay verbatim:\n%s", got)
		}
		if !strings.Contains(got, ctxCmd()) {
			t.Fatalf("compacted summary should include ctx command:\n%s", got)
		}
		cid := extractTestCtxID(t, got)
		stored, err := ReadCtxForCaller(dir, cid, "lead-b")
		if err != nil || !strings.Contains(stored, "OLD_BOT_SECRET_TAIL") {
			t.Fatalf("authorized caller failed to read ctx: err=%v stored=%q", err, stored)
		}
		if _, err := ReadCtxForCaller(dir, cid, "sub-a"); err == nil {
			t.Fatal("denied caller must not read isolated backfill ctx")
		}
	})

	t.Run("overlong_single_message_and_dropped_earlier_stash_respect_workspace_isolation", func(t *testing.T) {
		dir := setupIsolationFixture(t)
		now := time.Now()
		// Active isolated workspace discord:9901 is bound to isolated owner discord:9001.
		overlong := "OVERLONG_START " + strings.Repeat("长", 2200) + " OVERLONG_SECRET_TAIL"
		p := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "200", Author: "alice", Content: "seen", Time: now.Add(-2 * time.Minute)},
				{ID: "201", Author: "alice", Content: overlong, Time: now},
			},
		}
		e := NewEngine("lead-b", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetDataDir(dir)
		defer e.Stop()
		session := e.sessions.GetOrCreateActive("discord:9901")
		session.SetLastSeenMsgID("200")

		got, _, ok := e.channelBackfill(p, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "202", Content: "go"}, session)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		if strings.Contains(got, "OVERLONG_SECRET_TAIL") || !strings.Contains(got, "原文编号 201") || !strings.Contains(got, ctxCmd()) {
			t.Fatalf("overlong message should be truncated with recoverable ctx note:\n%s", got)
		}
		cid := extractTestCtxID(t, got)
		stored, err := ReadCtxForCaller(dir, cid, "lead-b")
		if err != nil || !strings.Contains(stored, "OVERLONG_SECRET_TAIL") {
			t.Fatalf("authorized caller failed to read overlong ctx: err=%v", err)
		}
		if _, err := ReadCtxForCaller(dir, cid, "sub-a"); err == nil {
			t.Fatal("denied caller must not read isolated workspace overlong ctx")
		}

		// Overflow with human messages so start > 0 drops earlier entries and stashes the full backlog in shortHead.
		var many []ChannelHistoryMessage
		many = append(many, ChannelHistoryMessage{ID: "300", Author: "alice", Content: "seen", Time: now.Add(-5 * time.Minute)})
		for i := 1; i <= 6; i++ {
			many = append(many, ChannelHistoryMessage{
				ID:      strconv.Itoa(300 + i),
				Author:  "alice",
				Content: fmt.Sprintf("HUMAN_BATCH_%d %s END_%d", i, strings.Repeat("x", 900), i),
				Time:    now.Add(time.Duration(i) * time.Second),
			})
		}
		p2 := &historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}, history: many}
		session2 := e.sessions.GetOrCreateActive("discord:9001")
		session2.SetLastSeenMsgID("300")
		dropped, _, ok := e.channelBackfill(p2, &Message{SessionKey: "discord:9001", ChannelID: "9001", MessageID: "399", Content: "go"}, session2)
		if !ok || utf8.RuneCountInString(dropped) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(dropped), dropped)
		}
		head, body, _ := strings.Cut(dropped, "\n")
		if !strings.Contains(head, ctxCmd()) || strings.Contains(body, "HUMAN_BATCH_1") || !strings.Contains(body, "HUMAN_BATCH_6") {
			t.Fatalf("expected dropped earlier messages with recoverable head:\n%s", dropped)
		}
		headID := extractTestCtxID(t, head)
		fullUnread, err := ReadCtxForCaller(dir, headID, "lead-b")
		if err != nil || !strings.Contains(fullUnread, "HUMAN_BATCH_1") || !strings.Contains(fullUnread, "END_1") || !strings.Contains(fullUnread, "END_6") {
			t.Fatalf("authorized caller failed to recover full unread backlog: err=%v", err)
		}
		if _, err := ReadCtxForCaller(dir, headID, "sub-a"); err == nil {
			t.Fatal("denied caller must not read isolated full-backlog ctx")
		}
	})

	t.Run("no_data_dir_falls_back_to_origin_id_only", func(t *testing.T) {
		now := time.Now()
		p := &historyPlatform{history: []ChannelHistoryMessage{
			{ID: "100", Author: "alice", Content: "seen", Time: now.Add(-2 * time.Minute)},
			{ID: "101", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
				Content: "BOT_A " + strings.Repeat("甲", 1700) + " BOT_A_TAIL", Time: now.Add(-time.Minute)},
			{ID: "102", Author: "alice",
				Content: "HUMAN " + strings.Repeat("乙", 1500), Time: now},
			{ID: "103", Author: "alice",
				Content: "HUMAN2 " + strings.Repeat("丙", 1200), Time: now},
		}}
		e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
		defer e.Stop()
		session := e.sessions.GetOrCreateActive("discord:c1")
		session.SetLastSeenMsgID("100")

		got, _, ok := e.channelBackfill(p, &Message{ChannelID: "c1", MessageID: "104", Content: "go"}, session)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		if !strings.Contains(got, "原文编号 101") || strings.Contains(got, "全文 [#") || strings.Contains(got, "BOT_A_TAIL") {
			t.Fatalf("without dataDir should fall back to origin id only:\n%s", got)
		}
	})
}

func setupReassignedWorkspaceFixture(t *testing.T, rulesJSON, wsJSON string) string {
	t.Helper()
	dir := t.TempDir()
	installTestIsolationLookup(t, func(string) (bool, bool) { return true, true })
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(rulesJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, teamWorkspaceFile), []byte(wsJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	teamWorkspaceStore.mu.Lock()
	delete(teamWorkspaceStore.cache, teamWorkspacePath(dir))
	teamWorkspaceStore.mu.Unlock()
	return dir
}

func assertNoCtxBodyContains(t *testing.T, dir, forbidden string) {
	t.Helper()
	entries, err := os.ReadDir(CtxStoreDir(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("ReadDir ctx: %v", err)
	}
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(CtxStoreDir(dir), ent.Name()))
		if err != nil {
			t.Fatalf("ReadFile %s: %v", ent.Name(), err)
		}
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("ctx file %s leaked forbidden text %q", ent.Name(), forbidden)
		}
	}
}

func TestChannelBackfill_HistoricalWorkspaceIsolationReassignment(t *testing.T) {
	rulesAB := `{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]},
			"discord:9002": {"deny_bots": ["sub-b"]}
		}
	}`

	t.Run("isolated_to_public_preserves_historical_scope_across_all_ctx_paths", func(t *testing.T) {
		now := time.Now().UTC()
		wsJSON := `{
			"parents": {"discord:9001": [{"name": "ws9", "id": "9901"}]},
			"handoffs": {
				"discord:9901": [
					{"chat": "discord:9001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "closed": "` + now.Add(-1*time.Hour).Format(time.RFC3339) + `", "board": 100},
					{"chat": "discord:8001", "at": "` + now.Add(-30*time.Minute).Format(time.RFC3339) + `", "board": 101}
				]
			}
		}`
		dir := setupReassignedWorkspaceFixture(t, rulesAB, wsJSON)

		// 1) Overlong single message from historical isolated phase.
		pOverlong := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "101", Author: "alice",
					Content: "ISO_OVERLONG_START " + strings.Repeat("密", 2150) + " ISO_OVERLONG_SECRET",
					Time:    now.Add(-90 * time.Minute)},
				{ID: "102", Author: "bob",
					Content: "PUB_MSG_OK",
					Time:    now.Add(-10 * time.Minute)},
			},
		}
		lead := NewEngine("lead-b", &stubAgent{}, []Platform{pOverlong}, "", LangEnglish)
		lead.SetDataDir(dir)
		defer lead.Stop()
		leadSess := lead.sessions.GetOrCreateActive("discord:9901")

		got, _, ok := lead.channelBackfill(pOverlong, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "103", Content: "check"}, leadSess)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		cid := extractTestCtxID(t, got)
		if stored, err := ReadCtxForCaller(dir, cid, "lead-b"); err != nil || !strings.Contains(stored, "ISO_OVERLONG_SECRET") {
			t.Fatalf("lead-b should read historical isolated overlong ctx: err=%v", err)
		}
		if _, err := ReadCtxForCaller(dir, cid, "sub-a"); err == nil {
			t.Fatal("sub-a must be denied for historical isolated overlong ctx after reassignment to public")
		}

		// Public-only overlong message from current public phase remains readable by sub-a.
		pPubOverlong := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "151", Author: "bob",
					Content: "PUB_OVERLONG_START " + strings.Repeat("公", 2150) + " PUB_OVERLONG_END",
					Time:    now.Add(-10 * time.Minute)},
			},
		}
		leadSessPub := lead.sessions.GetOrCreateActive("discord:9901:pub")
		gotPub, _, ok := lead.channelBackfill(pPubOverlong, &Message{SessionKey: "discord:9901:pub", ChannelID: "9901", MessageID: "152", Content: "check"}, leadSessPub)
		if !ok || utf8.RuneCountInString(gotPub) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(gotPub), gotPub)
		}
		pubCID := extractTestCtxID(t, gotPub)
		if stored, err := ReadCtxForCaller(dir, pubCID, "sub-a"); err != nil || !strings.Contains(stored, "PUB_OVERLONG_END") {
			t.Fatalf("sub-a should still read public-phase overlong ctx: err=%v", err)
		}

		// 2) Indirect bot split group from historical isolated phase compacted under budget pressure.
		pGroup := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "201", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
					Content: "ISO_BOT_P1 " + strings.Repeat("甲", 1100) + " ISO_BOT_MID",
					Time:    now.Add(-90 * time.Minute)},
				{ID: "202", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
					Content: "ISO_BOT_P2 " + strings.Repeat("乙", 900) + " ISO_BOT_SECRET_TAIL",
					Time:    now.Add(-90*time.Minute + 8*time.Second)},
				{ID: "203", Author: "bob",
					Content: "PUB_LONG_1 " + strings.Repeat("丙", 1400),
					Time:    now.Add(-10 * time.Minute)},
				{ID: "204", Author: "alice",
					Content: "PUB_LONG_2 " + strings.Repeat("丁", 1400),
					Time:    now.Add(-5 * time.Minute)},
			},
		}
		leadSess2 := lead.sessions.GetOrCreateActive("discord:9901:u2")
		gotGroup, _, ok := lead.channelBackfill(pGroup, &Message{SessionKey: "discord:9901:u2", ChannelID: "9901", MessageID: "205", Content: "check"}, leadSess2)
		if !ok || utf8.RuneCountInString(gotGroup) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(gotGroup), gotGroup)
		}
		if strings.Contains(gotGroup, "ISO_BOT_SECRET_TAIL") || !strings.Contains(gotGroup, "原文编号 201..202") {
			t.Fatalf("expected historical bot group to compact:\n%s", gotGroup)
		}
		groupCID := extractTestCtxID(t, gotGroup)
		if stored, err := ReadCtxForCaller(dir, groupCID, "lead-b"); err != nil || !strings.Contains(stored, "ISO_BOT_SECRET_TAIL") {
			t.Fatalf("lead-b should read historical isolated bot-group ctx: err=%v", err)
		}
		if _, err := ReadCtxForCaller(dir, groupCID, "sub-a"); err == nil {
			t.Fatal("sub-a must be denied for historical isolated bot-group ctx after reassignment to public")
		}

		// 3) Full unread overflow mixing historical isolated + current public messages.
		pOverflow := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "301", Author: "alice",
					Content: "ISO_EARLY " + strings.Repeat("隔", 1500) + " ISO_EARLY_SECRET",
					Time:    now.Add(-90 * time.Minute)},
				{ID: "302", Author: "bob",
					Content: "PUB_BATCH_1 " + strings.Repeat("公", 1500) + " PUB_1_END",
					Time:    now.Add(-15 * time.Minute)},
				{ID: "303", Author: "bob",
					Content: "PUB_BATCH_2 " + strings.Repeat("开", 1500) + " PUB_2_END",
					Time:    now.Add(-10 * time.Minute)},
				{ID: "304", Author: "bob",
					Content: "PUB_BATCH_3 " + strings.Repeat("新", 1500) + " PUB_3_END",
					Time:    now.Add(-5 * time.Minute)},
			},
		}
		leadSess3 := lead.sessions.GetOrCreateActive("discord:9901:u3")
		gotOverflow, _, ok := lead.channelBackfill(pOverflow, &Message{SessionKey: "discord:9901:u3", ChannelID: "9901", MessageID: "305", Content: "check"}, leadSess3)
		if !ok || utf8.RuneCountInString(gotOverflow) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(gotOverflow), gotOverflow)
		}
		head, _, _ := strings.Cut(gotOverflow, "\n")
		headCID := extractTestCtxID(t, head)
		if stored, err := ReadCtxForCaller(dir, headCID, "lead-b"); err != nil || !strings.Contains(stored, "ISO_EARLY_SECRET") || !strings.Contains(stored, "PUB_3_END") {
			t.Fatalf("lead-b should read mixed isolated+public full unread ctx: err=%v", err)
		}
		if _, err := ReadCtxForCaller(dir, headCID, "sub-a"); err == nil {
			t.Fatal("sub-a must be denied for mixed isolated+public full unread ctx")
		}

		// 4) Denied caller sub-a running backfill in the public phase must never receive or stash old isolated messages.
		dirSub := setupReassignedWorkspaceFixture(t, rulesAB, wsJSON)
		subA := NewEngine("sub-a", &stubAgent{}, []Platform{pOverlong}, "", LangEnglish)
		subA.SetDataDir(dirSub)
		defer subA.Stop()
		subSess := subA.sessions.GetOrCreateActive("discord:9901")
		gotSub, _, ok := subA.channelBackfill(pOverlong, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "103", Content: "check"}, subSess)
		if !ok {
			t.Fatal("sub-a backfill failed")
		}
		if strings.Contains(gotSub, "ISO_OVERLONG_START") || strings.Contains(gotSub, "ISO_OVERLONG_SECRET") {
			t.Fatalf("sub-a backfill output leaked historical isolated message:\n%s", gotSub)
		}
		if !strings.Contains(gotSub, "PUB_MSG_OK") {
			t.Fatalf("sub-a should still see current public message:\n%s", gotSub)
		}
		assertNoCtxBodyContains(t, dirSub, "ISO_OVERLONG_START")
		assertNoCtxBodyContains(t, dirSub, "ISO_OVERLONG_SECRET")
	})

	t.Run("isolated_A_to_isolated_B_excludes_A_for_denied_caller", func(t *testing.T) {
		now := time.Now().UTC()
		wsJSON := `{
			"parents": {"discord:9001": [{"name": "ws9", "id": "9901"}]},
			"handoffs": {
				"discord:9901": [
					{"chat": "discord:9001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "closed": "` + now.Add(-1*time.Hour).Format(time.RFC3339) + `", "board": 200},
					{"chat": "discord:9002", "at": "` + now.Add(-30*time.Minute).Format(time.RFC3339) + `", "board": 201}
				]
			}
		}`
		dir := setupReassignedWorkspaceFixture(t, rulesAB, wsJSON)

		p := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "401", Author: "alice",
					Content: "PHASE_A_OVERLONG " + strings.Repeat("甲", 2150) + " PHASE_A_SECRET",
					Time:    now.Add(-90 * time.Minute)},
				{ID: "402", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
					Content: "PHASE_A_BOT " + strings.Repeat("乙", 1500) + " PHASE_A_BOT_SECRET",
					Time:    now.Add(-85 * time.Minute)},
				{ID: "403", Author: "bob",
					Content: "PHASE_B_OVERLONG " + strings.Repeat("丙", 2150) + " PHASE_B_TAIL",
					Time:    now.Add(-10 * time.Minute)},
				{ID: "404", Author: "carol",
					Content: "PHASE_B_BATCH_1 " + strings.Repeat("丁", 1500) + " PHASE_B_1_END",
					Time:    now.Add(-8 * time.Minute)},
				{ID: "405", Author: "carol",
					Content: "PHASE_B_BATCH_2 " + strings.Repeat("戊", 1500) + " PHASE_B_2_END",
					Time:    now.Add(-5 * time.Minute)},
			},
		}

		// sub-a is denied on A (9001) and allowed on B (9002).
		subA := NewEngine("sub-a", &stubAgent{}, []Platform{p}, "", LangEnglish)
		subA.SetDataDir(dir)
		defer subA.Stop()
		sess := subA.sessions.GetOrCreateActive("discord:9901")

		got, _, ok := subA.channelBackfill(p, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "406", Content: "check"}, sess)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		for _, forbidden := range []string{"PHASE_A_OVERLONG", "PHASE_A_SECRET", "PHASE_A_BOT", "PHASE_A_BOT_SECRET"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("sub-a output leaked A-phase token %q:\n%s", forbidden, got)
			}
			assertNoCtxBodyContains(t, dir, forbidden)
		}
		if !strings.Contains(got, "PHASE_B_2_END") {
			t.Fatalf("sub-a should receive B-phase messages:\n%s", got)
		}
		head, _, _ := strings.Cut(got, "\n")
		headCID := extractTestCtxID(t, head)
		stored, err := ReadCtxForCaller(dir, headCID, "sub-a")
		if err != nil || !strings.Contains(stored, "PHASE_B_TAIL") || strings.Contains(stored, "PHASE_A") {
			t.Fatalf("sub-a B-phase ctx should hold only B content: err=%v", err)
		}
		if _, err := ReadCtxForCaller(dir, headCID, "sub-b"); err == nil {
			t.Fatal("sub-b must be denied from B-phase ctx")
		}
		if _, err := ReadCtxForCaller(dir, headCID, "lead-b"); err != nil {
			t.Fatalf("lead-b should be allowed on B-phase ctx: %v", err)
		}

		// History re-read and cron backfill for sub-a must also exclude A-phase messages.
		sess.SetLastSeenMsgID("405")
		gotHist, _, ok := subA.channelBackfill(p, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "407", Content: "回顾一下之前说了什么"}, sess)
		if !ok {
			t.Fatal("sub-a history backfill failed")
		}
		if strings.Contains(gotHist, "PHASE_A") {
			t.Fatalf("sub-a history backfill leaked A-phase content:\n%s", gotHist)
		}
		assertNoCtxBodyContains(t, dir, "PHASE_A")

		cronSess := subA.sessions.GetOrCreateActive("discord:9901:cron")
		cronMsg := &Message{Platform: "discord", Content: "scheduled"}
		subA.cronChannelBackfill(p, "discord:9901", cronSess, cronMsg)
		if strings.Contains(cronMsg.Content, "PHASE_A") {
			t.Fatalf("sub-a cron backfill leaked A-phase content:\n%s", cronMsg.Content)
		}
		assertNoCtxBodyContains(t, dir, "PHASE_A")
	})

	t.Run("mixed_sources_combined_ctx_retains_all_restricted_scopes", func(t *testing.T) {
		now := time.Now().UTC()

		// Case 1: Isolated A + Isolated B in full unread record ctx.
		wsAB := `{
			"parents": {"discord:9001": [{"name": "ws9", "id": "9901"}]},
			"handoffs": {
				"discord:9901": [
					{"chat": "discord:9001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "closed": "` + now.Add(-1*time.Hour).Format(time.RFC3339) + `", "board": 300},
					{"chat": "discord:9002", "at": "` + now.Add(-30*time.Minute).Format(time.RFC3339) + `", "board": 301}
				]
			}
		}`
		dir := setupReassignedWorkspaceFixture(t, rulesAB, wsAB)
		pFull := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "501", Author: "alice",
					Content: "MIX_A_MSG " + strings.Repeat("甲", 1600) + " MIX_A_END",
					Time:    now.Add(-90 * time.Minute)},
				{ID: "502", Author: "bob",
					Content: "MIX_B_MSG_1 " + strings.Repeat("乙", 1600) + " MIX_B_1_END",
					Time:    now.Add(-15 * time.Minute)},
				{ID: "503", Author: "bob",
					Content: "MIX_B_MSG_2 " + strings.Repeat("丙", 1600) + " MIX_B_2_END",
					Time:    now.Add(-5 * time.Minute)},
			},
		}
		lead := NewEngine("lead-b", &stubAgent{}, []Platform{pFull}, "", LangEnglish)
		lead.SetDataDir(dir)
		defer lead.Stop()
		sess := lead.sessions.GetOrCreateActive("discord:9901")

		got, _, ok := lead.channelBackfill(pFull, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "504", Content: "check"}, sess)
		if !ok || utf8.RuneCountInString(got) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(got), got)
		}
		head, _, _ := strings.Cut(got, "\n")
		fullCID := extractTestCtxID(t, head)
		scopes, _ := ReadCtxScopes(dir, fullCID)
		if !slices.Equal(scopes, []string{"discord:9001", "discord:9002"}) {
			t.Fatalf("expected both restricted scopes on mixed A+B full ctx, got %v", scopes)
		}
		if _, err := ReadCtxForCaller(dir, fullCID, "sub-a"); err == nil {
			t.Fatal("sub-a must be denied on mixed A+B full ctx")
		}
		if _, err := ReadCtxForCaller(dir, fullCID, "sub-b"); err == nil {
			t.Fatal("sub-b must be denied on mixed A+B full ctx")
		}
		if stored, err := ReadCtxForCaller(dir, fullCID, "lead-b"); err != nil || !strings.Contains(stored, "MIX_A_END") || !strings.Contains(stored, "MIX_B_2_END") {
			t.Fatalf("lead-b should read mixed A+B full ctx: err=%v", err)
		}

		// Case 2: Isolated A + Isolated B spanning a single compacted bot group ctx.
		wsBoundary := `{
			"parents": {"discord:9001": [{"name": "ws9", "id": "9901"}]},
			"handoffs": {
				"discord:9901": [
					{"chat": "discord:9001", "at": "` + now.Add(-10*time.Minute).Format(time.RFC3339) + `", "closed": "` + now.Add(-30*time.Second).Format(time.RFC3339) + `", "board": 302},
					{"chat": "discord:9002", "at": "` + now.Add(-20*time.Second).Format(time.RFC3339) + `", "board": 303}
				]
			}
		}`
		dirGroup := setupReassignedWorkspaceFixture(t, rulesAB, wsBoundary)
		pGroupMix := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "601", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
					Content: "GRP_A_PART " + strings.Repeat("甲", 1100) + " GRP_A_END",
					Time:    now.Add(-35 * time.Second)},
				{ID: "602", Author: "peer-a", AuthorID: "bot-a", IsBot: true,
					Content: "GRP_B_PART " + strings.Repeat("乙", 900) + " GRP_B_END",
					Time:    now.Add(-15 * time.Second)},
				{ID: "603", Author: "alice",
					Content: "FILL_1 " + strings.Repeat("丙", 1400),
					Time:    now.Add(-10 * time.Second)},
				{ID: "604", Author: "bob",
					Content: "FILL_2 " + strings.Repeat("丁", 1400),
					Time:    now.Add(-5 * time.Second)},
			},
		}
		lead2 := NewEngine("lead-b", &stubAgent{}, []Platform{pGroupMix}, "", LangEnglish)
		lead2.SetDataDir(dirGroup)
		defer lead2.Stop()
		sess2 := lead2.sessions.GetOrCreateActive("discord:9901")

		gotGrp, _, ok := lead2.channelBackfill(pGroupMix, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "605", Content: "check"}, sess2)
		if !ok || utf8.RuneCountInString(gotGrp) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(gotGrp), gotGrp)
		}
		if !strings.Contains(gotGrp, "原文编号 601..602") {
			t.Fatalf("expected cross-boundary bot group to compact as 601..602:\n%s", gotGrp)
		}
		grpCID := extractTestCtxID(t, gotGrp)
		grpScopes, _ := ReadCtxScopes(dirGroup, grpCID)
		if !slices.Equal(grpScopes, []string{"discord:9001", "discord:9002"}) {
			t.Fatalf("expected both restricted scopes on mixed A+B bot-group ctx, got %v", grpScopes)
		}
		if _, err := ReadCtxForCaller(dirGroup, grpCID, "sub-a"); err == nil {
			t.Fatal("sub-a must be denied on mixed A+B bot-group ctx")
		}
		if _, err := ReadCtxForCaller(dirGroup, grpCID, "sub-b"); err == nil {
			t.Fatal("sub-b must be denied on mixed A+B bot-group ctx")
		}
		if stored, err := ReadCtxForCaller(dirGroup, grpCID, "lead-b"); err != nil || !strings.Contains(stored, "GRP_A_END") || !strings.Contains(stored, "GRP_B_END") {
			t.Fatalf("lead-b should read mixed A+B bot-group ctx: err=%v", err)
		}

		// Case 3: Isolated A + Public spanning a single compacted bot group ctx.
		wsIsoPub := `{
			"parents": {"discord:9001": [{"name": "ws9", "id": "9901"}]},
			"handoffs": {
				"discord:9901": [
					{"chat": "discord:9001", "at": "` + now.Add(-10*time.Minute).Format(time.RFC3339) + `", "closed": "` + now.Add(-30*time.Second).Format(time.RFC3339) + `", "board": 304},
					{"chat": "discord:8001", "at": "` + now.Add(-20*time.Second).Format(time.RFC3339) + `", "board": 305}
				]
			}
		}`
		dirIsoPub := setupReassignedWorkspaceFixture(t, rulesAB, wsIsoPub)
		lead3 := NewEngine("lead-b", &stubAgent{}, []Platform{pGroupMix}, "", LangEnglish)
		lead3.SetDataDir(dirIsoPub)
		defer lead3.Stop()
		sess3 := lead3.sessions.GetOrCreateActive("discord:9901")

		gotIsoPub, _, ok := lead3.channelBackfill(pGroupMix, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "605", Content: "check"}, sess3)
		if !ok || utf8.RuneCountInString(gotIsoPub) > backfillMaxTotalRune {
			t.Fatalf("ok=%v runes=%d:\n%s", ok, utf8.RuneCountInString(gotIsoPub), gotIsoPub)
		}
		isoPubCID := extractTestCtxID(t, gotIsoPub)
		isoPubScopes, _ := ReadCtxScopes(dirIsoPub, isoPubCID)
		if !slices.Equal(isoPubScopes, []string{"discord:9001"}) {
			t.Fatalf("expected isolated scope [discord:9001] on mixed isolated+public bot-group ctx, got %v", isoPubScopes)
		}
		if _, err := ReadCtxForCaller(dirIsoPub, isoPubCID, "sub-a"); err == nil {
			t.Fatal("sub-a must be denied on mixed isolated+public bot-group ctx")
		}
		if stored, err := ReadCtxForCaller(dirIsoPub, isoPubCID, "lead-b"); err != nil || !strings.Contains(stored, "GRP_A_END") || !strings.Contains(stored, "GRP_B_END") {
			t.Fatalf("lead-b should read mixed isolated+public bot-group ctx: err=%v", err)
		}
	})
}

type workDirStubAgent struct {
	stubAgent
	workDir string
}

func (a *workDirStubAgent) GetWorkDir() string { return a.workDir }

func countCtxBodyFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(CtxStoreDir(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("ReadDir ctx: %v", err)
	}
	n := 0
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".md") {
			n++
		}
	}
	return n
}

func TestChannelBackfill_ZeroTimeHistoricalIsolationFailClosed(t *testing.T) {
	rules := `{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]}
		}
	}`
	now := time.Now().UTC().Truncate(time.Second)
	wsJSON := `{
		"version": 4,
		"parents": {
			"discord:9001": [{"name": "ws-iso", "id": "9901"}],
			"discord:8001": [{"name": "ws-pub", "id": "9902"}]
		},
		"handoffs": {
			"discord:9901": [
				{"chat": "discord:9001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "closed": "` + now.Add(-1*time.Hour).Format(time.RFC3339) + `", "board": 601},
				{"chat": "discord:8001", "at": "` + now.Add(-30*time.Minute).Format(time.RFC3339) + `", "board": 602}
			],
			"discord:9902": [
				{"chat": "discord:8001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "board": 603}
			]
		}
	}`

	var dlMu sync.Mutex
	downloadedCounts := make(map[string]int)
	origDownload := backfillDownload
	backfillDownload = func(u string) ([]byte, error) {
		dlMu.Lock()
		downloadedCounts[u]++
		dlMu.Unlock()
		return []byte("png-bytes"), nil
	}
	t.Cleanup(func() { backfillDownload = origDownload })

	resetDownloads := func() {
		dlMu.Lock()
		downloadedCounts = make(map[string]int)
		dlMu.Unlock()
	}
	downloadCount := func(url string) int {
		dlMu.Lock()
		defer dlMu.Unlock()
		return downloadedCounts[url]
	}
	assertNoDownloadedSubstr := func(t *testing.T, forbiddenSubstr string) {
		t.Helper()
		dlMu.Lock()
		defer dlMu.Unlock()
		for u, n := range downloadedCounts {
			if n > 0 && strings.Contains(u, forbiddenSubstr) {
				t.Fatalf("forbidden attachment downloaded %d time(s): %s", n, u)
			}
		}
	}

	type entrySpec struct {
		p                       Platform
		lastSeen                string
		triggerID               string
		forbiddenTokens         []string
		forbiddenURLSubstr      string
		forbiddenAttachMsgIDs   []string
		allowedImgURL           string
		requiredTokens          []string
		requiredHistoryToken    string
		expectZeroCtx           bool
		expectOverflowCtx       bool
		expectOverflowCtxTokens []string
	}

	runThreeEntries := func(t *testing.T, botName string, spec entrySpec) {
		t.Helper()
		entries := []struct {
			name string
			run  func(e *Engine, sess *Session) (string, []string, []ImageAttachment)
		}{
			{
				name: "normal",
				run: func(e *Engine, sess *Session) (string, []string, []ImageAttachment) {
					got, imgs, ok := e.channelBackfill(spec.p, &Message{
						SessionKey: "discord:9901",
						ChannelID:  "9901",
						MessageID:  spec.triggerID,
						Content:    "check",
					}, sess)
					if !ok {
						t.Fatal("normal backfill failed")
					}
					return got, nil, imgs
				},
			},
			{
				name: "history",
				run: func(e *Engine, sess *Session) (string, []string, []ImageAttachment) {
					got, imgs, ok := e.channelBackfill(spec.p, &Message{
						SessionKey: "discord:9901",
						ChannelID:  "9901",
						MessageID:  spec.triggerID,
						Content:    "回顾一下之前说了什么",
					}, sess)
					if !ok {
						t.Fatal("history backfill failed")
					}
					return got, nil, imgs
				},
			},
			{
				name: "cron",
				run: func(e *Engine, sess *Session) (string, []string, []ImageAttachment) {
					msg := &Message{Platform: "discord", Content: "scheduled"}
					e.cronChannelBackfill(spec.p, "discord:9901", sess, msg)
					return msg.Content, msg.background, msg.Images
				},
			},
		}

		for _, tc := range entries {
			t.Run(botName+"/"+tc.name, func(t *testing.T) {
				resetDownloads()
				dir := setupReassignedWorkspaceFixture(t, rules, wsJSON)
				workDir := t.TempDir()
				e := NewEngine(botName, &workDirStubAgent{workDir: workDir}, []Platform{spec.p}, "", LangEnglish)
				e.SetDataDir(dir)
				defer e.Stop()

				sess := e.sessions.GetOrCreateActive("discord:9901:" + tc.name)
				sess.SetLastSeenMsgID(spec.lastSeen)

				got, bg, imgs := tc.run(e, sess)
				for _, tok := range spec.forbiddenTokens {
					if strings.Contains(got, tok) {
						t.Fatalf("output leaked zero-time token %q:\n%s", tok, got)
					}
					for _, b := range bg {
						if strings.Contains(b, tok) {
							t.Fatalf("cron background leaked zero-time token %q:\n%s", tok, b)
						}
					}
					assertNoCtxBodyContains(t, dir, tok)
				}
				assertNoDownloadedSubstr(t, spec.forbiddenURLSubstr)
				for _, msgID := range spec.forbiddenAttachMsgIDs {
					attDir := filepath.Join(workDir, ".cc-connect", "attachments", msgID)
					if _, err := os.Stat(attDir); !os.IsNotExist(err) {
						t.Fatalf("forbidden attachment dir %s should not exist (err=%v)", attDir, err)
					}
				}
				if spec.allowedImgURL != "" {
					if n := downloadCount(spec.allowedImgURL); n != 1 {
						t.Fatalf("expected allowed control image %s downloaded once, got %d", spec.allowedImgURL, n)
					}
					if len(imgs) != 1 || imgs[0].FileName != "allowed-pub.png" {
						t.Fatalf("expected 1 allowed control image, got %+v", imgs)
					}
				} else if len(imgs) != 0 {
					t.Fatalf("expected no images from skipped zero-time messages, got %d", len(imgs))
				}
				for _, tok := range spec.requiredTokens {
					if !strings.Contains(got, tok) {
						t.Fatalf("expected public token %q in output:\n%s", tok, got)
					}
				}
				if tc.name == "history" && spec.requiredHistoryToken != "" {
					if !strings.Contains(got, "按这次问题重新查到的近期频道历史") {
						t.Fatalf("history entry did not confirm history mode:\n%s", got)
					}
					if !spec.expectOverflowCtx && !strings.Contains(got, spec.requiredHistoryToken) {
						t.Fatalf("history entry did not revisit seen public message %q:\n%s", spec.requiredHistoryToken, got)
					}
				}
				if tc.name == "cron" && len(spec.requiredTokens) > 0 {
					if !strings.Contains(got, scheduledMark) {
						t.Fatalf("cron output missing scheduled mark:\n%s", got)
					}
					if len(bg) == 0 {
						t.Fatal("expected cron background populated for allowed public messages")
					}
				}
				if spec.expectZeroCtx {
					if n := countCtxBodyFiles(t, dir); n != 0 {
						t.Fatalf("expected 0 ctx files created, got %d", n)
					}
				}
				if spec.expectOverflowCtx {
					head, _, _ := strings.Cut(got, "\n")
					cid := extractTestCtxID(t, head)
					stored, err := ReadCtxForCaller(dir, cid, botName)
					if err != nil {
						t.Fatalf("expected public overflow ctx readable by %s: %v", botName, err)
					}
					for _, tok := range spec.forbiddenTokens {
						if strings.Contains(stored, tok) {
							t.Fatalf("overflow ctx leaked zero-time token %q", tok)
						}
					}
					for _, tok := range spec.expectOverflowCtxTokens {
						if !strings.Contains(stored, tok) {
							t.Fatalf("overflow ctx missing allowed public token %q", tok)
						}
					}
					if tc.name == "history" && spec.requiredHistoryToken != "" && !strings.Contains(stored, spec.requiredHistoryToken) {
						t.Fatalf("history overflow ctx missing revisited seen public message %q", spec.requiredHistoryToken)
					}
				}
			})
		}
	}

	t.Run("overlong_single_message_with_attachments_and_control", func(t *testing.T) {
		allowedImg := "https://example.invalid/allowed-pub.png"
		p := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "99", Author: "alice", Content: "READ_ZERO_TIME_SECRET", Time: time.Time{}},
				{ID: "100", Author: "alice", Content: "SEEN_PUBLIC_FOR_HISTORY", Time: now.Add(-20 * time.Minute)},
				{
					ID:      "101",
					Author:  "alice",
					Content: "ZERO_OVERLONG_START " + strings.Repeat("密", 2150) + " ZERO_OVERLONG_SECRET",
					Time:    time.Time{},
					Attachments: []ChannelHistoryAttachment{
						{URL: "https://example.invalid/zero-overlong.png", FileName: "zero-overlong.png", ContentType: "image/png", Size: 128},
						{URL: "https://example.invalid/zero-overlong.pdf", FileName: "zero-overlong.pdf", ContentType: "application/pdf", Size: 256},
					},
				},
				{
					ID:      "102",
					Author:  "bob",
					Content: "PUB_OVERLONG_PEER_OK",
					Time:    now.Add(-10 * time.Minute),
					Attachments: []ChannelHistoryAttachment{
						{URL: allowedImg, FileName: "allowed-pub.png", ContentType: "image/png", Size: 128},
					},
				},
			},
		}
		forbidden := []string{"READ_ZERO_TIME_SECRET", "ZERO_OVERLONG_START", "ZERO_OVERLONG_SECRET", "zero-overlong.png", "zero-overlong.pdf"}
		for _, bot := range []string{"sub-a", "lead-b"} {
			runThreeEntries(t, bot, entrySpec{
				p:                     p,
				lastSeen:              "100",
				triggerID:             "103",
				forbiddenTokens:       forbidden,
				forbiddenURLSubstr:    "zero-overlong",
				forbiddenAttachMsgIDs: []string{"101"},
				allowedImgURL:         allowedImg,
				requiredTokens:        []string{"PUB_OVERLONG_PEER_OK"},
				requiredHistoryToken:  "SEEN_PUBLIC_FOR_HISTORY",
				expectZeroCtx:         true,
			})
		}

		// Candidate-only clean fixture must not create any ctx body file across all three entries.
		pOnly := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{
					ID:      "101",
					Author:  "alice",
					Content: "ZERO_ONLY_START " + strings.Repeat("密", 2150) + " ZERO_ONLY_SECRET",
					Time:    time.Time{},
					Attachments: []ChannelHistoryAttachment{
						{URL: "https://example.invalid/zero-only.png", FileName: "zero-only.png", ContentType: "image/png", Size: 128},
						{URL: "https://example.invalid/zero-only.pdf", FileName: "zero-only.pdf", ContentType: "application/pdf", Size: 256},
					},
				},
			},
		}
		runThreeEntries(t, "sub-a", entrySpec{
			p:                     pOnly,
			lastSeen:              "100",
			triggerID:             "103",
			forbiddenTokens:       []string{"ZERO_ONLY_START", "ZERO_ONLY_SECRET", "zero-only.png", "zero-only.pdf"},
			forbiddenURLSubstr:    "zero-only",
			forbiddenAttachMsgIDs: []string{"101"},
			expectZeroCtx:         true,
		})
	})

	t.Run("bot_split_group_and_grouping_reset_all_entries", func(t *testing.T) {
		p := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "99", Author: "alice", Content: "READ_ZERO_BOT_SECRET", Time: time.Time{}},
				{ID: "100", Author: "alice", Content: "SEEN_PUBLIC_BOT_HISTORY", Time: now.Add(-20 * time.Minute)},
				{
					ID:       "101",
					Author:   "peer-a",
					AuthorID: "bot-a",
					IsBot:    true,
					Content:  "ZERO_BOT_P1 " + strings.Repeat("甲", 1200) + " ZERO_BOT_SECRET_1",
					Time:     time.Time{},
					Attachments: []ChannelHistoryAttachment{
						{URL: "https://example.invalid/zero-bot-1.png", FileName: "zero-bot-1.png", ContentType: "image/png", Size: 128},
					},
				},
				{
					ID:       "102",
					Author:   "peer-a",
					AuthorID: "bot-a",
					IsBot:    true,
					Content:  "ZERO_BOT_P2 " + strings.Repeat("乙", 900) + " ZERO_BOT_SECRET_2",
					Time:     time.Time{},
				},
				{ID: "103", Author: "bob", Content: "PUB_FILL_1 " + strings.Repeat("丙", 1400) + " PUB_FILL_1_END", Time: now.Add(-8 * time.Minute)},
				{ID: "104", Author: "alice", Content: "PUB_FILL_2 " + strings.Repeat("丁", 1400) + " PUB_FILL_2_END", Time: now.Add(-5 * time.Minute)},
			},
		}
		forbidden := []string{"READ_ZERO_BOT_SECRET", "ZERO_BOT_P1", "ZERO_BOT_SECRET_1", "ZERO_BOT_P2", "ZERO_BOT_SECRET_2", "zero-bot-1.png"}
		for _, bot := range []string{"sub-a", "lead-b"} {
			runThreeEntries(t, bot, entrySpec{
				p:                     p,
				lastSeen:              "100",
				triggerID:             "105",
				forbiddenTokens:       forbidden,
				forbiddenURLSubstr:    "zero-bot",
				forbiddenAttachMsgIDs: []string{"101"},
				requiredTokens:        []string{"PUB_FILL_1_END", "PUB_FILL_2_END"},
				requiredHistoryToken:  "SEEN_PUBLIC_BOT_HISTORY",
			})
		}

		// A short zero-timestamp message inserted between two same-bot public posts within the
		// split window must be skipped and reset lastBotGroupIdx across normal, history, and cron.
		pBreak := &historyMentionPlatform{
			self: "<@1001>",
			historyPlatform: historyPlatform{
				stubPlatformEngine: stubPlatformEngine{n: "discord"},
				history: []ChannelHistoryMessage{
					{ID: "99", Author: "alice", Content: "READ_ZERO_BREAK_SECRET", Time: time.Time{}},
					{ID: "100", Author: "alice", Content: "SEEN_PUBLIC_BREAK_HISTORY", Time: now.Add(-20 * time.Minute)},
					{
						ID:         "101",
						Author:     "peer-a",
						AuthorID:   "bot-a",
						IsBot:      true,
						MentionIDs: []string{"1001"},
						Content:    "PUB_DIRECT_START " + strings.Repeat("甲", 1100) + " PUB_DIRECT_END",
						Time:       now.Add(-12 * time.Second),
					},
					{
						ID:       "102",
						Author:   "peer-a",
						AuthorID: "bot-a",
						IsBot:    true,
						Content:  "ZERO_MIDDLE_SHORT_SECRET",
						Time:     time.Time{},
						Attachments: []ChannelHistoryAttachment{
							{URL: "https://example.invalid/zero-middle.png", FileName: "zero-middle.png", ContentType: "image/png", Size: 128},
						},
					},
					{
						ID:       "103",
						Author:   "peer-a",
						AuthorID: "bot-a",
						IsBot:    true,
						Content:  "PUB_AFTER_ZERO_START " + strings.Repeat("乙", 1500) + " PUB_AFTER_ZERO_END",
						Time:     now.Add(-6 * time.Second),
					},
					{ID: "104", Author: "alice", Content: "PUB_HUMAN_FILL " + strings.Repeat("丙", 1500) + " PUB_HUMAN_END", Time: now.Add(-2 * time.Second)},
				},
			},
		}

		for _, entry := range []string{"normal", "history", "cron"} {
			t.Run("break_grouping/"+entry, func(t *testing.T) {
				resetDownloads()
				dir := setupReassignedWorkspaceFixture(t, rules, wsJSON)
				workDir := t.TempDir()
				e := NewEngine("sub-a", &workDirStubAgent{workDir: workDir}, []Platform{pBreak}, "", LangEnglish)
				e.SetDataDir(dir)
				defer e.Stop()

				sess := e.sessions.GetOrCreateActive("discord:9901:break-" + entry)
				sess.SetLastSeenMsgID("100")

				var got string
				var bg []string
				var imgs []ImageAttachment
				switch entry {
				case "normal":
					var ok bool
					got, imgs, ok = e.channelBackfill(pBreak, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "105", Content: "check"}, sess)
					if !ok {
						t.Fatal("normal backfill failed")
					}
				case "history":
					var ok bool
					got, imgs, ok = e.channelBackfill(pBreak, &Message{SessionKey: "discord:9901", ChannelID: "9901", MessageID: "105", Content: "回顾一下之前说了什么"}, sess)
					if !ok {
						t.Fatal("history backfill failed")
					}
				case "cron":
					msg := &Message{Platform: "discord", Content: "scheduled"}
					e.cronChannelBackfill(pBreak, "discord:9901", sess, msg)
					got, bg, imgs = msg.Content, msg.background, msg.Images
				}

				for _, forbiddenTok := range []string{"READ_ZERO_BREAK_SECRET", "ZERO_MIDDLE_SHORT_SECRET", "zero-middle.png"} {
					if strings.Contains(got, forbiddenTok) {
						t.Fatalf("%s output leaked %q:\n%s", entry, forbiddenTok, got)
					}
					for _, b := range bg {
						if strings.Contains(b, forbiddenTok) {
							t.Fatalf("cron background leaked %q:\n%s", forbiddenTok, b)
						}
					}
					assertNoCtxBodyContains(t, dir, forbiddenTok)
				}
				assertNoDownloadedSubstr(t, "zero-middle")
				if len(imgs) != 0 {
					t.Fatalf("expected 0 images, got %d", len(imgs))
				}
				if strings.Contains(got, "原文编号 101..103") {
					t.Fatalf("%s must not merge 101..103 across skipped zero-time message:\n%s", entry, got)
				}
				if entry == "history" {
					head, _, _ := strings.Cut(got, "\n")
					if !strings.Contains(head, "按这次问题重新查到的近期频道历史") {
						t.Fatalf("history entry did not confirm history mode:\n%s", got)
					}
					if !strings.Contains(got, "PUB_AFTER_ZERO_END") {
						t.Fatalf("history entry should keep public bot text:\n%s", got)
					}
					histCID := extractTestCtxID(t, head)
					histStored, err := ReadCtxForCaller(dir, histCID, "sub-a")
					if err != nil {
						t.Fatalf("expected public history overflow ctx readable by sub-a: %v", err)
					}
					if !strings.Contains(histStored, "SEEN_PUBLIC_BREAK_HISTORY") || !strings.Contains(histStored, "PUB_DIRECT_END") || !strings.Contains(histStored, "PUB_AFTER_ZERO_END") {
						t.Fatalf("history overflow ctx missing expected seen/public messages:\n%s", histStored)
					}
					if strings.Contains(histStored, "READ_ZERO_BREAK_SECRET") || strings.Contains(histStored, "ZERO_MIDDLE_SHORT_SECRET") {
						t.Fatalf("history overflow ctx leaked zero-time message:\n%s", histStored)
					}
					return
				}
				if entry == "cron" && !strings.Contains(got, scheduledMark) {
					t.Fatalf("cron output missing scheduled mark:\n%s", got)
				}
				if !strings.Contains(got, "PUB_DIRECT_END") || strings.Contains(got, "PUB_AFTER_ZERO_END") || !strings.Contains(got, "原文编号 103") {
					t.Fatalf("%s must compact 103 independently without inheriting 101 direct mention:\n%s", entry, got)
				}
				cid := extractTestCtxID(t, got)
				stored, err := ReadCtxForCaller(dir, cid, "sub-a")
				if err != nil {
					t.Fatalf("expected public compacted 103 ctx readable by sub-a: %v", err)
				}
				if !strings.Contains(stored, "PUB_AFTER_ZERO_END") || strings.Contains(stored, "PUB_DIRECT_START") || strings.Contains(stored, "ZERO_MIDDLE_SHORT_SECRET") {
					t.Fatalf("compacted ctx for 103 has unexpected boundary content:\n%s", stored)
				}
			})
		}
	})

	t.Run("full_unread_overflow", func(t *testing.T) {
		p := &historyPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			history: []ChannelHistoryMessage{
				{ID: "99", Author: "alice", Content: "READ_ZERO_OVERFLOW_SECRET", Time: time.Time{}},
				{ID: "100", Author: "alice", Content: "SEEN_PUBLIC_OVERFLOW_HISTORY", Time: now.Add(-20 * time.Minute)},
				{
					ID:      "101",
					Author:  "alice",
					Content: "ZERO_OVERFLOW_START " + strings.Repeat("隔", 1500) + " ZERO_OVERFLOW_SECRET",
					Time:    time.Time{},
					Attachments: []ChannelHistoryAttachment{
						{URL: "https://example.invalid/zero-overflow.png", FileName: "zero-overflow.png", ContentType: "image/png", Size: 128},
						{URL: "https://example.invalid/zero-overflow.pdf", FileName: "zero-overflow.pdf", ContentType: "application/pdf", Size: 256},
					},
				},
				{ID: "102", Author: "bob", Content: "PUB_OV_1 " + strings.Repeat("公", 1400) + " PUB_OV_1_END", Time: now.Add(-15 * time.Minute)},
				{ID: "103", Author: "bob", Content: "PUB_OV_2 " + strings.Repeat("开", 1400) + " PUB_OV_2_END", Time: now.Add(-12 * time.Minute)},
				{ID: "104", Author: "bob", Content: "PUB_OV_3 " + strings.Repeat("消", 1400) + " PUB_OV_3_END", Time: now.Add(-8 * time.Minute)},
				{ID: "105", Author: "bob", Content: "PUB_OV_4 " + strings.Repeat("息", 1400) + " PUB_OV_4_END", Time: now.Add(-5 * time.Minute)},
			},
		}
		forbidden := []string{"READ_ZERO_OVERFLOW_SECRET", "ZERO_OVERFLOW_START", "ZERO_OVERFLOW_SECRET", "zero-overflow.png", "zero-overflow.pdf"}
		for _, bot := range []string{"sub-a", "lead-b"} {
			runThreeEntries(t, bot, entrySpec{
				p:                       p,
				lastSeen:                "100",
				triggerID:               "106",
				forbiddenTokens:         forbidden,
				forbiddenURLSubstr:      "zero-overflow",
				forbiddenAttachMsgIDs:   []string{"101"},
				requiredTokens:          []string{"PUB_OV_4_END"},
				requiredHistoryToken:    "SEEN_PUBLIC_OVERFLOW_HISTORY",
				expectOverflowCtx:       true,
				expectOverflowCtxTokens: []string{"PUB_OV_1_END", "PUB_OV_2_END", "PUB_OV_3_END", "PUB_OV_4_END"},
			})
		}
	})

	t.Run("never_isolated_public_channel_and_workspace_keep_zero_time_messages", func(t *testing.T) {
		for _, target := range []struct {
			name       string
			sessionKey string
			channelID  string
		}{
			{name: "public_channel", sessionKey: "discord:8001", channelID: "8001"},
			{name: "public_only_workspace", sessionKey: "discord:9902", channelID: "9902"},
		} {
			t.Run(target.name, func(t *testing.T) {
				p := &historyPlatform{
					stubPlatformEngine: stubPlatformEngine{n: "discord"},
					history: []ChannelHistoryMessage{
						{ID: "100", Author: "alice", Content: "seen", Time: now.Add(-20 * time.Minute)},
						{ID: "101", Author: "alice", Content: "PURE_PUBLIC_ZERO_TIME_MSG", Time: time.Time{}},
						{ID: "102", Author: "bob", Content: "PURE_PUBLIC_TIMED_MSG", Time: now.Add(-2 * time.Minute)},
					},
				}
				dir := setupReassignedWorkspaceFixture(t, rules, wsJSON)
				e := NewEngine("sub-a", &stubAgent{}, []Platform{p}, "", LangEnglish)
				e.SetDataDir(dir)
				defer e.Stop()

				// Normal backfill
				s1 := e.sessions.GetOrCreateActive(target.sessionKey + ":normal")
				s1.SetLastSeenMsgID("100")
				got, _, ok := e.channelBackfill(p, &Message{SessionKey: target.sessionKey, ChannelID: target.channelID, MessageID: "103", Content: "check"}, s1)
				if !ok || !strings.Contains(got, "PURE_PUBLIC_ZERO_TIME_MSG") || !strings.Contains(got, "PURE_PUBLIC_TIMED_MSG") {
					t.Fatalf("normal backfill on %s dropped pure-public zero-time msg: ok=%v\n%s", target.name, ok, got)
				}

				// History backfill
				s2 := e.sessions.GetOrCreateActive(target.sessionKey + ":history")
				s2.SetLastSeenMsgID("100")
				gotHist, _, ok := e.channelBackfill(p, &Message{SessionKey: target.sessionKey, ChannelID: target.channelID, MessageID: "103", Content: "回顾一下之前说了什么"}, s2)
				if !ok || !strings.Contains(gotHist, "PURE_PUBLIC_ZERO_TIME_MSG") || !strings.Contains(gotHist, "PURE_PUBLIC_TIMED_MSG") {
					t.Fatalf("history backfill on %s dropped pure-public zero-time msg: ok=%v\n%s", target.name, ok, gotHist)
				}

				// Cron backfill
				s3 := e.sessions.GetOrCreateActive(target.sessionKey + ":cron")
				s3.SetLastSeenMsgID("100")
				cronMsg := &Message{Platform: "discord", Content: "scheduled"}
				e.cronChannelBackfill(p, target.sessionKey, s3, cronMsg)
				if !strings.Contains(cronMsg.Content, "PURE_PUBLIC_ZERO_TIME_MSG") || !strings.Contains(cronMsg.Content, "PURE_PUBLIC_TIMED_MSG") {
					t.Fatalf("cron backfill on %s dropped pure-public zero-time msg:\n%s", target.name, cronMsg.Content)
				}
			})
		}
	})
}
