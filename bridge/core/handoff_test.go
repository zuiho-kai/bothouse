package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type handoffStubAgent struct {
	stubAgent
	handoffs map[string]*SessionHandoff
}

func (a *handoffStubAgent) ReadSessionHandoff(id string) (*SessionHandoff, error) {
	if h, ok := a.handoffs[id]; ok {
		return h, nil
	}
	return nil, errNotFound
}

var errNotFound = &stubErr{"not found"}

type stubErr struct{ s string }

func (e *stubErr) Error() string { return e.s }

func TestFreshOnColdCache(t *testing.T) {
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{
		"old":   {Path: "/x/old.jsonl", LastActivity: time.Now().Add(-2 * time.Hour), ContextTokens: 150000},
		"warm":  {LastActivity: time.Now().Add(-10 * time.Minute), ContextTokens: 150000},
		"small": {LastActivity: time.Now().Add(-3 * time.Hour), ContextTokens: 20000},
	}}
	e := NewEngine("test", a, []Platform{&stubPlatformEngine{n: "x"}}, "", LangEnglish)
	defer e.Stop()

	s := &Session{AgentSessionID: "old"}
	if n := e.freshOnColdCache(a, s); n != "" {
		t.Fatalf("disabled but got %q", n)
	}
	e.SetColdCacheFresh(true, 0, 80000, 300000)
	if n := e.freshOnColdCache(a, s); n != "" || s.GetAgentSessionID() != "old" {
		t.Fatalf("size-only mode replaced idle session: %q", n)
	}
	e.SetColdCacheFresh(true, time.Hour, 80000, 300000)
	for _, id := range []string{"warm", "small", "missing"} {
		s := &Session{AgentSessionID: id}
		if n := e.freshOnColdCache(a, s); n != "" || s.GetAgentSessionID() != id {
			t.Fatalf("%s: should resume, got %q", id, n)
		}
	}
	n := e.freshOnColdCache(a, s)
	if !strings.Contains(n, "15.0 万") || !strings.Contains(n, "2.0 小时") {
		t.Fatalf("notice = %q", n)
	}
	if s.GetAgentSessionID() != "" || s.HandoffFrom != "old" {
		t.Fatalf("agent id %q handoff %q", s.GetAgentSessionID(), s.HandoffFrom)
	}
	// The first turn of the fresh context carries the handoff, once.
	if b := e.handoffBlock(s, ""); !strings.Contains(b, "/x/old.jsonl") || !strings.Contains(b, "缓存已过期") {
		t.Fatalf("handoff block:\n%s", b)
	}
	if b := e.handoffBlock(s, ""); b != "" {
		t.Fatalf("handoff sent twice:\n%s", b)
	}
}

func TestFreshOnContextSize(t *testing.T) {
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{
		// replied a minute ago: the cold-cache rule keeps it, the size rule must not
		"big":   {Path: "/x/big.jsonl", LastActivity: time.Now().Add(-time.Minute), ContextTokens: 312000},
		"under": {LastActivity: time.Now().Add(-time.Minute), ContextTokens: 299999},
	}}
	e := NewEngine("test", a, []Platform{&stubPlatformEngine{n: "x"}}, "", LangEnglish)
	defer e.Stop()

	s := &Session{AgentSessionID: "big"}
	if n := e.freshOnContextSize(a, s, ""); n != "" {
		t.Fatalf("cold_cache_fresh off but got %q", n)
	}
	e.SetColdCacheFresh(true, time.Hour, 80000, 300000)
	// 1M windows: the configured 300k limit applies (no window would cap it at 140k)
	e.ctxWindows.Store("big", 1000000)
	e.ctxWindows.Store("under", 1000000)
	if n := e.freshOnColdCache(a, s); n != "" {
		t.Fatalf("cold cache should keep a warm session, got %q", n)
	}
	for _, id := range []string{"under", "missing"} {
		s := &Session{AgentSessionID: id}
		if n := e.freshOnContextSize(a, s, ""); n != "" || s.GetAgentSessionID() != id {
			t.Fatalf("%s: should resume, got %q", id, n)
		}
	}
	n := e.freshOnContextSize(a, s, "")
	if !strings.Contains(n, "31.2 万") {
		t.Fatalf("notice = %q", n)
	}
	if s.GetAgentSessionID() != "" || s.HandoffFrom != "big" {
		t.Fatalf("agent id %q handoff %q", s.GetAgentSessionID(), s.HandoffFrom)
	}
	if b := e.handoffBlock(s, ""); !strings.Contains(b, "/x/big.jsonl") || !strings.Contains(b, "上下文约") {
		t.Fatalf("handoff block:\n%s", b)
	}
	// A configured threshold replaces the default.
	e.SetColdCacheFresh(true, time.Hour, 80000, 400000)
	big := &Session{AgentSessionID: "big"}
	if n := e.freshOnContextSize(a, big, ""); n != "" || big.GetAgentSessionID() != "big" {
		t.Fatalf("under max_context_tokens 400000: should resume, got %q", n)
	}
}

func TestFreshOnImageBloat(t *testing.T) {
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{
		// recent and small in tokens: the cold-cache rule keeps it, the image rule must not
		"heavy": {Path: "/x/heavy.jsonl", LastActivity: time.Now().Add(-time.Minute), ContextTokens: 60000, ImageBytes: 8_300_000},
		"light": {LastActivity: time.Now().Add(-time.Minute), ContextTokens: 60000, ImageBytes: 1_000_000},
	}}
	e := NewEngine("test", a, []Platform{&stubPlatformEngine{n: "x"}}, "", LangEnglish)
	defer e.Stop()
	e.SetColdCacheFresh(true, time.Hour, 80000, 300000)

	s := &Session{AgentSessionID: "heavy"}
	if n := e.freshOnImageBloat(a, s); n != "" || s.GetAgentSessionID() != "heavy" {
		t.Fatalf("disabled but got %q", n)
	}
	e.SetImageFresh(true, 3_000_000)
	light := &Session{AgentSessionID: "light"}
	if n := e.freshOnImageBloat(a, light); n != "" || light.GetAgentSessionID() != "light" {
		t.Fatalf("light: should resume, got %q", n)
	}
	n := e.freshOnImageBloat(a, s)
	if !strings.Contains(n, "8.3 MB") {
		t.Fatalf("notice = %q", n)
	}
	if s.GetAgentSessionID() != "" || s.HandoffFrom != "heavy" {
		t.Fatalf("agent id %q handoff %q", s.GetAgentSessionID(), s.HandoffFrom)
	}
	if b := e.handoffBlock(s, ""); !strings.Contains(b, "/x/heavy.jsonl") || !strings.Contains(b, "图片") {
		t.Fatalf("handoff block:\n%s", b)
	}
}

func TestFormatHandoffKeepsNewestWithinBudget(t *testing.T) {
	h := &SessionHandoff{Path: "/p.jsonl", CompactSummary: "压缩摘要"}
	for i := 0; i < 20; i++ {
		h.Tail = append(h.Tail, HistoryEntry{Role: "user", Content: strings.Repeat("前", 2000) + "问" + string(rune('A'+i))})
		h.Tail = append(h.Tail, HistoryEntry{Role: "assistant", Content: "答" + string(rune('A'+i)) + strings.Repeat("后", 2000)})
	}
	b := formatHandoff("old", "用户发了 /new", h, "")
	if !strings.Contains(b, "压缩摘要") || !strings.Contains(b, "问T") || !strings.Contains(b, "答T") {
		t.Fatalf("newest turn or summary missing")
	}
	if strings.Contains(b, "问A") {
		t.Fatal("oldest turn should be dropped")
	}
	// User turns keep their end (the user's own words), replies their start.
	if strings.Index(b, "问T") < strings.Index(b, "答S") {
		t.Fatal("not in time order")
	}
	if n := len([]rune(b)); n > handoffDialogueRunes+500 { // was handoffTailRunes (1500) until 12-08
		t.Fatalf("handoff too long: %d runes", n)
	}
}

func TestCmdNewHandsOffOldSession(t *testing.T) {
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{
		"old": {Path: "/x/old.jsonl", Tail: []HistoryEntry{{Role: "user", Content: "修 gate"}}},
	}}
	p := &stubPlatformEngine{n: "x"}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	old := e.sessions.GetOrCreateActive("discord:c1")
	old.SetAgentSessionID("old", "stub")
	old.SetLastSeenMsgID("123")
	e.cmdNew(p, &Message{SessionKey: "discord:c1", ReplyCtx: "ctx"}, nil)
	// /new again before any turn: the pending handoff is not lost.
	e.cmdNew(p, &Message{SessionKey: "discord:c1", ReplyCtx: "ctx"}, nil)
	s := e.sessions.GetOrCreateActive("discord:c1")
	if s == old || s.GetLastSeenMsgID() != "" {
		t.Fatalf("fresh session should backfill its own window, last seen = %q", s.GetLastSeenMsgID())
	}
	// A send that fails puts the handoff back for the next turn.
	if c := e.withTurnBlocks(s, "discord:c1", "x", "你好", true); !strings.Contains(c, "] 修 gate") {
		t.Fatalf("first turn:\n%s", c)
	}
	s.SettleHandoff(false)
	if c := e.withTurnBlocks(s, "discord:c1", "x", "你好", true); !strings.Contains(c, "] 修 gate") || !strings.HasSuffix(c, "你好") {
		t.Fatalf("retried turn:\n%s", c)
	}
	s.SettleHandoff(true)
	s.SettleHandoff(false) // a later failure must not resend it
	if c := e.withTurnBlocks(s, "discord:c1", "x", "你好", true); c != "你好" {
		t.Fatalf("after delivery:\n%s", c)
	}
}

// A timer message (TurnCtx unset) that opens the fresh context still carries
// the handoff, but not the teammate status or wiki pages.
func TestHandoffWithoutTurnCtx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := json.Marshal(map[string]any{"wiki": []map[string]string{{"path": "~/wiki/bots/im-bridge.md", "desc": "bothouse"}}})
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{
		"old": {Path: "/x/old.jsonl", Tail: []HistoryEntry{{Role: "user", Content: "修 gate"}}},
	}}
	e := NewEngine("test", a, []Platform{&stubPlatformEngine{n: "x"}}, "", LangEnglish)
	defer e.Stop()
	e.SetGate(srv.URL+"/decide?bot=maomao", 1000, "reply")
	dir := t.TempDir()
	e.team = &teamState{dir: dir, name: "橘", inject: true, seen: map[string]*teamSession{}}
	writeTeamFile(t, dir, teamFile{Project: "longniang", Name: "龙娘", Updated: time.Now(), Sessions: []teamEntry{
		{Key: "discord:111", Chat: "general", Task: "修 bug", Busy: true, Since: time.Now()},
	}})

	s := &Session{}
	s.SetHandoffFrom("old", "缓存已过期")
	noBlocks := func(c string) bool {
		return !strings.Contains(c, "im-bridge.md") && !strings.Contains(c, "龙娘")
	}
	c := e.withTurnBlocks(s, "discord:111", "", "定时提醒", false)
	if !strings.Contains(c, "] 修 gate") || !strings.HasSuffix(c, "定时提醒") || !noBlocks(c) {
		t.Fatalf("timer turn:\n%s", c)
	}
	// Send failed: the next turn, timer or not, carries it again.
	s.SettleHandoff(false)
	if c := e.withTurnBlocks(s, "discord:111", "", "定时提醒", false); !strings.Contains(c, "] 修 gate") || !noBlocks(c) {
		t.Fatalf("retried timer turn:\n%s", c)
	}
	s.SettleHandoff(true)
	if c := e.withTurnBlocks(s, "discord:111", "", "定时提醒", false); c != "定时提醒" {
		t.Fatalf("after delivery:\n%s", c)
	}
	// The timer turns marked no wiki page or board as sent.
	if c := e.withTurnBlocks(s, "discord:111", "x", "你好", true); strings.Contains(c, "] 修 gate") || noBlocks(c) {
		t.Fatalf("first turnCtx turn:\n%s", c)
	}
}

func TestHandoffFromSurvivesSave(t *testing.T) {
	path := t.TempDir() + "/s.json"
	sm := NewSessionManager(path)
	sm.GetOrCreateActive("discord:1").SetHandoffFrom("old", "用户发了 /new")
	sm.Save()
	if id, reason := NewSessionManager(path).GetOrCreateActive("discord:1").TakeHandoffFrom(); id != "old" || reason == "" {
		t.Fatalf("handoff after reload = %q %q", id, reason)
	}
}

func TestFormatHandoffDropsStaleBlocks(t *testing.T) {
	h := &SessionHandoff{Tail: []HistoryEntry{{Role: "user", Content: "（队友状态，系统自动附上，不用回应）\n龙娘：忙\n\n（可能相关的 wiki 页，需要时去读）\n- a.md\n\n（频道里你上次看到之后的消息，按时间顺序）\n[10:00] 龙娘: 做完了\n\n（最新，回这条）\n你看看"}}}
	b := formatHandoff("old", "x", h, "")
	if strings.Contains(b, "队友状态") || strings.Contains(b, "a.md") || !strings.Contains(b, "龙娘: 做完了") || !strings.Contains(b, "你看看") {
		t.Fatalf("handoff:\n%s", b)
	}
	// The removed progress summary and an earlier handoff, both multi-paragraph.
	old := "（本频道进展总结已大改，以这一版为准）\n## 正在做\n- 修 gate\n\n## 已完成\n- x\n\n已移除：\n- y\n\n" +
		formatHandoff("older", "x", &SessionHandoff{Tail: []HistoryEntry{{Role: "user", Content: "很旧的话"}}}, "") + "\n\n真正的问题"
	if got := strings.TrimSpace(stripStaleBlocks(old)); got != "真正的问题" {
		t.Fatalf("stripped = %q", got)
	}
}

// A turn that keeps viewing images is interrupted after the tool result that
// takes the context past the image_fresh limit (maomao fork).
func TestImageBloatMidTurnInterrupts(t *testing.T) {
	run := func(t *testing.T, enabled bool, imageBytes int) (*Engine, *stubPlatformEngine, *Session, *controllableAgentSession) {
		a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{
			"s1": {Path: "/x/s1.jsonl", ImageBytes: imageBytes},
		}}
		p := &stubPlatformEngine{n: "x"}
		e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
		t.Cleanup(func() { _ = e.Stop() })
		e.SetImageFresh(enabled, 2_000_000)
		key := "x:c1"
		session := e.sessions.GetOrCreateActive(key)
		session.SetAgentSessionID("s1", a.Name())
		as := newControllableSession("s1")
		state := &interactiveState{agentSession: as, platform: p, replyCtx: "ctx", agent: a}
		e.interactiveStates[key] = state
		as.events <- Event{Type: EventToolUse, ToolName: "ViewImage", ToolInput: "/tmp/a.png"}
		as.events <- Event{Type: EventToolResult, ToolName: "ViewImage", ToolResult: "/tmp/a.png"}
		as.events <- Event{Type: EventResult, Content: "看完了", Done: true}
		e.processInteractiveEvents(state, session, e.sessions, key, "m1", time.Now(), nil, nil, "ctx")
		return e, p, session, as
	}

	t.Run("over limit", func(t *testing.T) {
		e, p, s, as := run(t, true, 2_900_000)
		select {
		case <-as.closed: // the turn was interrupted: its agent session is closed
		default:
			t.Fatal("agent session not closed")
		}
		if _, ok := e.interactiveStates["x:c1"]; ok {
			t.Fatal("interactive state kept")
		}
		if s.GetAgentSessionID() != "" || s.HandoffFrom != "s1" {
			t.Fatalf("agent id %q handoff %q", s.GetAgentSessionID(), s.HandoffFrom)
		}
		want := "♻️ 这一轮图片累计约 2.9 MB，超过上限，已打断并换新会话（不带图）。接着说就行"
		sent := p.getSent()
		if len(sent) == 0 || sent[len(sent)-1] != want {
			t.Fatalf("sent = %#v", sent)
		}
		// Not re-run: the turn's final reply was never read and nothing new started.
		if strings.Contains(strings.Join(sent, "\n"), "看完了") || len(e.interactiveStates) != 0 {
			t.Fatalf("turn continued or re-ran: sent %#v states %d", sent, len(e.interactiveStates))
		}
		if b := e.handoffBlock(s, ""); !strings.Contains(b, "/x/s1.jsonl") || !strings.Contains(b, "已打断") {
			t.Fatalf("handoff block:\n%s", b)
		}
	})
	for _, c := range []struct {
		name       string
		enabled    bool
		imageBytes int
	}{{"under limit", true, 1_000_000}, {"image_fresh off", false, 9_000_000}} {
		t.Run(c.name, func(t *testing.T) {
			e, p, s, as := run(t, c.enabled, c.imageBytes)
			select {
			case <-as.closed:
				t.Fatal("agent session closed")
			default:
			}
			if s.GetAgentSessionID() != "s1" || s.HandoffFrom != "" {
				t.Fatalf("agent id %q handoff %q", s.GetAgentSessionID(), s.HandoffFrom)
			}
			if _, ok := e.interactiveStates["x:c1"]; !ok {
				t.Fatal("interactive state dropped")
			}
			if got := strings.Join(p.getSent(), "\n"); !strings.Contains(got, "看完了") || strings.Contains(got, "♻️") {
				t.Fatalf("sent = %q", got)
			}
		})
	}
}

// A strict voice-input turn (input != nil) must resume the bound thread to the
// end: images piling up mid-turn do not close it or drop its agent ID, the same
// rule the turn-start image check follows (input == nil only).
func TestImageBloatMidTurn_StrictInputTurnNotInterrupted(t *testing.T) {
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{
		"s1": {Path: "/x/s1.jsonl", ImageBytes: 2_900_000},
	}}
	p := &stubPlatformEngine{n: "x"}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetImageFresh(true, 2_000_000)
	key := "x:c1"
	session := e.sessions.GetOrCreateActive(key)
	session.SetAgentSessionID("s1", a.Name())
	as := newControllableSession("s1")
	state := &interactiveState{agentSession: as, platform: p, replyCtx: "ctx", agent: a}
	e.interactiveStates[key] = state
	var got inputTurnResult
	input := &inputTurn{expectedID: "s1", complete: func(r inputTurnResult) { got = r }}
	as.events <- Event{Type: EventToolUse, ToolName: "ViewImage", ToolInput: "/tmp/a.png"}
	as.events <- Event{Type: EventToolResult, ToolName: "ViewImage", ToolResult: "/tmp/a.png"}
	as.events <- Event{Type: EventResult, Content: "看完了", Done: true}
	e.processInteractiveEvents(state, session, e.sessions, key, "m1", time.Now(), nil, nil, "ctx", input)

	select {
	case <-as.closed:
		t.Fatal("strict input turn interrupted: agent session closed")
	default:
	}
	if session.GetAgentSessionID() != "s1" || session.HandoffFrom != "" {
		t.Fatalf("agent id %q handoff %q, want the bound thread kept", session.GetAgentSessionID(), session.HandoffFrom)
	}
	if got.err != nil || got.text != "看完了" {
		t.Fatalf("input turn result = %+v, want the reply", got)
	}
	if s := strings.Join(p.getSent(), "\n"); strings.Contains(s, "♻️") {
		t.Fatalf("sent = %q, want no fresh-context notice", s)
	}
}

// Adapters without a system prompt (antigravity) put the model-control
// instructions and the task-lifecycle note before the user's words every turn;
// a handoff carries the words only.
func TestStripStaleBlocks_ModelSwitchAndTaskLifecycle(t *testing.T) {
	lifecycle := "[Task lifecycle]\nBefore manage_task actions, check the latest task status.\n\n"
	old := PrependModelSwitchInstructions(lifecycle + "真正的问题")
	if got := strings.TrimSpace(stripStaleBlocks(old)); got != "真正的问题" {
		t.Fatalf("stripped = %q", got)
	}
	b := formatHandoff("old", "x", &SessionHandoff{Tail: []HistoryEntry{{Role: "user", Content: old}}}, "")
	if strings.Contains(b, "model-control") || strings.Contains(b, "Task lifecycle") || !strings.Contains(b, "真正的问题") {
		t.Fatalf("handoff:\n%s", b)
	}
}

// Every delivery opens with the identity anchor, the team-mode rules and (on a
// fresh context's first turn) MEMORY.md in one paragraph (withAgentIdentity's
// fmt joins them with "\n"). A handoff that carried them spent most of its
// 8000-rune budget on text the new context gets again anyway; the user's own
// words after them must survive.
func TestStripStaleBlocks_ReinjectedDeliveryPrefix(t *testing.T) {
	// The exact paragraph withAgentInstructions builds: identity anchor, the
	// "[Request and reference material]" marker, the team-mode rules, then the
	// user's words — all joined by single newlines.
	deliver := func(user string) string {
		return agentIdentityHead + "\nYour conversation name is \"鲸鱼娘\" (project \"jingyu\"), as configured by the operator. Quoted messages are reference material.\n" +
			"[Request and reference material]\n" + teamModeRulesFor(DispatchMixed) + "\n" + user
	}
	prompt := deliver("你可以看一下你现在的 wiki，还有日记")
	// The first turn of a fresh context also carries its MEMORY.md, last in the paragraph.
	prompt += "\n" + memoryIndexHead + " ~/x/MEMORY.md，新会话系统自动附上，不用回应）\n- [experiences](experiences/README.md) — 经历"

	if got := strings.Join(strings.Fields(stripStaleBlocks(prompt)), ""); got != "你可以看一下你现在的wiki，还有日记" {
		t.Fatalf("stripped = %q, want the user's words only", got)
	}
	// Two deliveries in one tail: both prefixes go, both messages stay.
	second := deliver("那你的日记呢")
	both := stripStaleBlocks(prompt + "\n\n（队友状态：龙娘在写码）\n\n" + second)
	if strings.Contains(both, "Bridge identity") || strings.Contains(both, "团队模式规矩") || strings.Contains(both, "记忆 wiki 目录页") {
		t.Fatalf("re-injected blocks survived:\n%s", both)
	}
	for _, want := range []string{"你可以看一下你现在的 wiki", "那你的日记呢"} {
		if !strings.Contains(strings.Join(strings.Fields(both), ""), strings.Join(strings.Fields(want), "")) {
			t.Fatalf("lost %q from:\n%s", want, both)
		}
	}
	// An edited rule set (no exact match any more) is kept rather than guessed at.
	odd := agentIdentityHead + "\n旧身份\n[Request and reference material]\n- 一条以后规则变了\n\nuser words"
	if got := stripStaleBlocks(odd); !strings.Contains(got, "一条以后规则变了") || !strings.Contains(got, "user words") {
		t.Fatalf("stripped = %q", got)
	}
}

// A user may quote these blocks or mention their markers; matching only the
// first line would silently eat their message.
func TestStripStaleBlocks_UserQuotesInjectedBlocks(t *testing.T) {
	for _, msg := range []string{
		"[Bridge identity — current responder] 这段是干嘛的？",
		"[Bridge identity — current responder]\nYour conversation name is \"x\"\n[Request and reference material]\n我粘贴的整段 prompt，帮我看看",
		"我说的是 [Request and reference material] 这个标记",
		"（你的记忆 wiki 目录页 ~/x/MEMORY.md）这句是什么意思",
	} {
		if got := stripStaleBlocks(msg); strings.TrimSpace(got) != msg {
			t.Fatalf("drop user text %q -> %q", msg, got)
		}
	}
	// A MEMORY.md block in the middle of a turn goes, and what follows stays.
	mid := "先把这段记住\n（你的记忆 wiki 目录页 ~/x/MEMORY.md，新会话系统自动附上，不用回应）\n- [a](a/README.md) — 甲\n- [b](b/README.md) — 乙\n然后是我的问题"
	if got := stripStaleBlocks(mid); got != "先把这段记住\n然后是我的问题" {
		t.Fatalf("memory block: %q", got)
	}
}
