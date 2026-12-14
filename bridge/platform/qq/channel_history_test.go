package qq

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type stubHistoryAgent struct {
	mu      sync.Mutex
	prompts []string
	images  [][]core.ImageAttachment
}

func (a *stubHistoryAgent) Name() string           { return "stub" }
func (a *stubHistoryAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return &stubHistorySession{agent: a, ev: make(chan core.Event, 8)}, nil
}
func (a *stubHistoryAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (a *stubHistoryAgent) Stop() error { return nil }

func (a *stubHistoryAgent) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prompts)
}

func (a *stubHistoryAgent) last() (string, []core.ImageAttachment) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.prompts) == 0 {
		return "", nil
	}
	return a.prompts[len(a.prompts)-1], a.images[len(a.images)-1]
}

type stubHistorySession struct {
	agent *stubHistoryAgent
	ev    chan core.Event
}

func (s *stubHistorySession) Send(prompt, _ string, images []core.ImageAttachment, _ []core.FileAttachment) error {
	s.agent.mu.Lock()
	s.agent.prompts = append(s.agent.prompts, prompt)
	s.agent.images = append(s.agent.images, append([]core.ImageAttachment(nil), images...))
	s.agent.mu.Unlock()
	s.ev <- core.Event{Type: core.EventResult, Content: "my own turn reply", Done: true}
	return nil
}
func (s *stubHistorySession) RespondPermission(string, core.PermissionResult) error { return nil }
func (s *stubHistorySession) Events() <-chan core.Event                               { return s.ev }
func (s *stubHistorySession) CurrentSessionID() string                              { return "sid-1" }
func (s *stubHistorySession) Alive() bool                                           { return true }
func (s *stubHistorySession) Close() error                                          { return nil }

func TestChannelHistory_GroupPagingAndBeforeID(t *testing.T) {
	f := newFakeOneBot(t)
	base := time.Now().Add(-10 * time.Minute)
	var msgs []map[string]any
	for i := 1; i <= 35; i++ {
		msgs = append(msgs, map[string]any{
			"message_type": "group",
			"group_id":     float64(7001),
			"user_id":      float64(2000 + i%3),
			"message_id":   float64(900000 - i*7), // non-monotonic IDs
			"message_seq":  float64(5000 + i*11),
			"real_seq":     float64(i),
			"time":         float64(base.Add(time.Duration(i) * time.Second).Unix()),
			"sender":       map[string]any{"user_id": float64(2000 + i%3), "nickname": "member"},
			"message":      []any{textSegment("msg-" + string(rune('a'+i%26)))},
		})
	}
	paged := newFakePagedHistory(msgs)
	f.handlers["get_group_msg_history"] = paged.respond

	p, _ := startTestPlatform(t, f)
	got, err := p.ChannelHistory("7001", "", 25)
	if err != nil {
		t.Fatalf("ChannelHistory tip failed: %v", err)
	}
	if len(got) != 25 {
		t.Fatalf("len(got) = %d, want 25", len(got))
	}
	if got[0].ID != historyID(msgs[10]) || got[24].ID != historyID(msgs[34]) {
		t.Fatalf("order mismatch: first=%q want %q, last=%q want %q",
			got[0].ID, historyID(msgs[10]), got[24].ID, historyID(msgs[34]))
	}

	// Verify beforeID using message_seq cached from the previous read.
	targetID := historyID(msgs[29])
	beforeGot, err := p.ChannelHistory("7001", targetID, 5)
	if err != nil {
		t.Fatalf("ChannelHistory beforeID failed: %v", err)
	}
	if len(beforeGot) != 5 {
		t.Fatalf("len(beforeGot) = %d, want 5", len(beforeGot))
	}
	if beforeGot[0].ID != historyID(msgs[24]) || beforeGot[4].ID != historyID(msgs[28]) {
		t.Fatalf("beforeID range mismatch: got [%s..%s], want [%s..%s]",
			beforeGot[0].ID, beforeGot[4].ID, historyID(msgs[24]), historyID(msgs[28]))
	}
}

func TestChannelHistory_BeforeIDScanningFallback(t *testing.T) {
	f := newFakeOneBot(t)
	base := time.Now().Add(-5 * time.Minute)
	var msgs []map[string]any
	for i := 1; i <= 5; i++ {
		msgs = append(msgs, map[string]any{
			"message_type": "group",
			"group_id":     float64(7002),
			"user_id":      float64(2001),
			"message_id":   float64(800 + i),
			"time":         float64(base.Add(time.Duration(i) * time.Second).Unix()),
			"sender":       map[string]any{"user_id": float64(2001), "nickname": "alice"},
			"message":      []any{textSegment("line")},
		})
	}
	f.handlers["get_group_msg_history"] = func(map[string]any) map[string]any {
		return map[string]any{"messages": []any{msgs[0], msgs[1], msgs[2], msgs[3], msgs[4]}}
	}
	p, _ := startTestPlatform(t, f)
	got, err := p.ChannelHistory("7002", "804", 10)
	if err != nil {
		t.Fatalf("ChannelHistory scanning beforeID failed: %v", err)
	}
	if len(got) != 3 || got[0].ID != "801" || got[2].ID != "803" {
		t.Fatalf("unexpected scanning result: %+v", got)
	}
	if _, err := p.ChannelHistory("7002", "9999", 10); err == nil {
		t.Fatal("expected error for missing beforeID")
	}
}

func TestChannelHistory_RendersSegmentsMentionsRepliesAndImages(t *testing.T) {
	f := newFakeOneBot(t)
	var imageHits atomic.Int32
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		imageHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer imgSrv.Close()

	now := time.Now().Unix()
	f.handlers["get_group_msg_history"] = func(map[string]any) map[string]any {
		return map[string]any{
			"messages": []any{
				map[string]any{
					"message_type": "group",
					"group_id":     float64(7003),
					"user_id":      float64(2001),
					"message_id":   float64(501),
					"time":         float64(now - 20),
					"sender":       map[string]any{"user_id": float64(2001), "card": "Alice"},
					"message": []any{
						textSegment("hello "),
						map[string]any{"type": "at", "data": map[string]any{"qq": "10000", "name": "Bot"}},
						map[string]any{"type": "image", "data": map[string]any{"url": imgSrv.URL + "/a.png", "file": "a.png", "file_size": "2048"}},
					},
				},
				map[string]any{
					"message_type": "group",
					"group_id":     float64(7003),
					"user_id":      float64(10000),
					"message_id":   float64(502),
					"time":         float64(now - 10),
					"sender":       map[string]any{"user_id": float64(10000), "nickname": "Bot"},
					"message": []any{
						replySegment("501"),
						textSegment("noted "),
						map[string]any{"type": "file", "data": map[string]any{"name": "spec.md"}},
					},
				},
			},
		}
	}

	p, _ := startTestPlatform(t, f)
	got, err := p.ChannelHistory("7003", "", 10)
	if err != nil {
		t.Fatalf("ChannelHistory failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if imageHits.Load() != 0 {
		t.Fatalf("ChannelHistory must not download images eagerly; got %d hits", imageHits.Load())
	}
	if got[0].Author != "Alice" || got[0].AuthorID != "2001" || got[0].IsSelf || got[0].IsBot {
		t.Fatalf("unexpected author metadata: %+v", got[0])
	}
	if len(got[0].MentionIDs) != 1 || got[0].MentionIDs[0] != "10000" {
		t.Fatalf("MentionIDs = %v, want [10000]", got[0].MentionIDs)
	}
	if len(got[0].Attachments) != 1 || got[0].Attachments[0].ContentType != "image/png" || got[0].Attachments[0].Size != 2048 {
		t.Fatalf("Attachments = %+v, want 1 png attachment with size 2048", got[0].Attachments)
	}
	if !strings.Contains(got[0].Content, "@Bot") || !strings.Contains(got[0].Content, "[图片]") {
		t.Fatalf("Content = %q, want @Bot and [图片]", got[0].Content)
	}
	if !got[1].IsSelf || !got[1].IsBot {
		t.Fatalf("self message flags wrong: isSelf=%v isBot=%v", got[1].IsSelf, got[1].IsBot)
	}
	if !strings.HasPrefix(got[1].Content, "[回复 Alice：") || !strings.Contains(got[1].Content, "[文件 spec.md]") {
		t.Fatalf("reply/file render mismatch: %q", got[1].Content)
	}
}

func TestTurnSent_PersistenceAndMarkers(t *testing.T) {
	dir := t.TempDir()
	f := newFakeOneBot(t)
	var nextID atomic.Int64
	nextID.Store(100)
	f.on("send_group_msg", func(map[string]any) map[string]any {
		return map[string]any{"message_id": nextID.Add(1)}
	})

	opts := map[string]any{
		"ws_url":      "ws" + strings.TrimPrefix(f.ts.URL, "http"),
		"cc_data_dir": dir,
		"cc_project":  "qqbot",
	}
	pl, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	p := pl.(*Platform)
	if err := p.Start(func(core.Platform, *core.Message) {}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Stop()

	baseRC := &replyContext{messageType: "group", groupID: 7004, sessionKey: "qq:g:7004"}
	var recordedSent, recordedAgent []string
	agentRC := p.MarkAgentReply(p.MarkSessionAgentReply(baseRC, func(id string) {
		recordedAgent = append(recordedAgent, id)
	}))
	if baseRC.agent || baseRC.recordAgentReply != nil {
		t.Fatal("MarkAgentReply/MarkSessionAgentReply mutated caller replyContext")
	}
	if err := p.Send(context.Background(), agentRC, "agent reply"); err != nil {
		t.Fatalf("Send agent reply: %v", err)
	}

	plainRC := p.RecordSentMessages(baseRC, func(id string) {
		recordedSent = append(recordedSent, id)
	})
	if err := p.Send(context.Background(), plainRC, "external send"); err != nil {
		t.Fatalf("Send plain: %v", err)
	}

	if !p.turnSent.has("101") || p.turnSent.has("102") {
		t.Fatalf("turnSent state mismatch: has(101)=%v has(102)=%v", p.turnSent.has("101"), p.turnSent.has("102"))
	}
	if len(recordedAgent) != 1 || recordedAgent[0] != "101" {
		t.Fatalf("recordedAgent = %v, want [101]", recordedAgent)
	}
	if len(recordedSent) != 1 || recordedSent[0] != "102" {
		t.Fatalf("recordedSent = %v, want [102]", recordedSent)
	}

	// Reload from disk in a fresh Platform instance.
	pl2, err := New(opts)
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	p2 := pl2.(*Platform)
	if !p2.turnSent.has("101") || p2.turnSent.has("102") {
		t.Fatalf("reloaded turnSent mismatch: has(101)=%v has(102)=%v", p2.turnSent.has("101"), p2.turnSent.has("102"))
	}
	if _, err := filepath.Abs(filepath.Join(dir, "qq", "qqbot", "turn-sent.json")); err != nil {
		t.Fatal(err)
	}
}

func TestChannelHistory_PrivateAndUnknownFallback(t *testing.T) {
	f := newFakeOneBot(t)
	now := time.Now().Unix()
	f.handlers["get_group_msg_history"] = func(map[string]any) map[string]any {
		return map[string]any{"messages": []any{}}
	}
	f.handlers["get_friend_msg_history"] = func(params map[string]any) map[string]any {
		if params["user_id"] != "30001" {
			return map[string]any{"messages": []any{}}
		}
		return map[string]any{
			"messages": []any{
				map[string]any{
					"message_type": "private",
					"user_id":      float64(30001),
					"message_id":   float64(710),
					"time":         float64(now),
					"sender":       map[string]any{"user_id": float64(30001), "nickname": "Friend"},
					"message":      []any{textSegment("dm history")},
				},
			},
		}
	}

	p, _ := startTestPlatform(t, f)
	got, err := p.ChannelHistory("30001", "", 10)
	if err != nil {
		t.Fatalf("ChannelHistory private fallback failed: %v", err)
	}
	if len(got) != 1 || got[0].Content != "dm history" {
		t.Fatalf("got = %+v, want dm history", got)
	}
}

func TestMessageOrderer_NonMonotonicIDs(t *testing.T) {
	f := newFakeOneBot(t)
	now := time.Now().Unix()
	f.handlers["get_msg"] = func(params map[string]any) map[string]any {
		if jsonInt64(params, "message_id") == 1971068166 {
			return map[string]any{
				"message_id":  float64(1971068166),
				"message_seq": float64(101),
				"real_seq":    float64(10),
				"time":        float64(now - 60),
			}
		}
		return nil
	}
	f.handlers["get_group_msg_history"] = func(map[string]any) map[string]any {
		return map[string]any{
			"messages": []any{
				map[string]any{
					"message_type": "group",
					"group_id":     float64(7005),
					"user_id":      float64(2001),
					"message_id":   float64(1971068166),
					"real_seq":     float64(10),
					"time":         float64(now - 60),
					"sender":       map[string]any{"user_id": float64(2001), "nickname": "A"},
					"message":      []any{textSegment("older")},
				},
				map[string]any{
					"message_type": "group",
					"group_id":     float64(7005),
					"user_id":      float64(2002),
					"message_id":   float64(765282047), // numerically smaller than 1971068166
					"real_seq":     float64(11),
					"time":         float64(now - 60), // same second, newer real_seq
					"sender":       map[string]any{"user_id": float64(2002), "nickname": "B"},
					"message":      []any{textSegment("newer same second")},
				},
			},
		}
	}

	p, _ := startTestPlatform(t, f)
	if _, err := p.ChannelHistory("7005", "", 10); err != nil {
		t.Fatalf("ChannelHistory: %v", err)
	}
	if !p.MessageAfter("765282047", "1971068166") {
		t.Fatal("MessageAfter(765282047, 1971068166) = false, want true via real_seq/time")
	}
	if p.MessageAfter("1971068166", "765282047") {
		t.Fatal("MessageAfter(1971068166, 765282047) = true, want false")
	}
}

func TestChannelHistory_ScanningBeforeIDSameSecondAcrossPages(t *testing.T) {
	f := newFakeOneBot(t)
	sameSec := time.Now().Add(-2 * time.Minute).Unix()
	var msgs []map[string]any
	// 25 messages: 1..15 on older page (short page if sliced), 6..25 on newest page.
	// Put beforeID (index 4, id=9005) on the older page in the same second as page 1's oldest item.
	for i := 1; i <= 25; i++ {
		ts := sameSec
		if i <= 2 {
			ts = sameSec - 10
		} else if i >= 12 {
			ts = sameSec + 10
		}
		msgs = append(msgs, map[string]any{
			"message_type": "group",
			"group_id":     float64(7006),
			"user_id":      float64(2001),
			"message_id":   float64(9000 + i),
			"message_seq":  float64(6000 + i),
			"real_seq":     float64(i),
			"time":         float64(ts),
			"sender":       map[string]any{"user_id": float64(2001), "nickname": "alice"},
			"message":      []any{textSegment("m")},
		})
	}
	paged := newFakePagedHistory(msgs)
	f.handlers["get_group_msg_history"] = paged.respond

	p, _ := startTestPlatform(t, f)
	// Seed msgOrder for beforeID (9005) without message_seq so scanning fallback runs,
	// and with page 1's oldest item (index 5, id=9006) sharing the same second.
	p.msgOrder.put("9005", sameSec, 5, 0, true)
	p.msgOrder.markProbed("9005")

	got, err := p.ChannelHistory("7006", "9005", 10)
	if err != nil {
		t.Fatalf("ChannelHistory scanning same-second across pages: %v", err)
	}
	// Only messages 9001..9004 (indices 0..3) are strictly before 9005.
	if len(got) != 4 || got[0].ID != "9001" || got[3].ID != "9004" {
		t.Fatalf("got %d msgs [%v], want 9001..9004", len(got), got)
	}
	// Short page (6 items on page 2) must stop without a redundant 3rd request.
	if reqs := paged.requests(); len(reqs) != 2 {
		t.Fatalf("history requests = %d, want 2 (no extra call after short page)", len(reqs))
	}
}

func TestMessageOrderer_GetMsgAndMissCache(t *testing.T) {
	f := newFakeOneBot(t)
	now := time.Now().Unix()
	var getMsgCalls atomic.Int32
	f.handlers["get_msg"] = func(params map[string]any) map[string]any {
		getMsgCalls.Add(1)
		switch jsonInt64(params, "message_id") {
		case 8101:
			return map[string]any{
				"message_id":  float64(8101),
				"message_seq": float64(301),
				"real_seq":    float64(1),
				"time":        float64(now - 100),
			}
		case 8102:
			return map[string]any{
				"message_id":  float64(8102),
				"message_seq": float64(302),
				"real_seq":    float64(2),
				"time":        float64(now - 50),
			}
		default:
			return nil
		}
	}

	p, _ := startTestPlatform(t, f)
	if !p.MessageAfter("8102", "8101") {
		t.Fatal("MessageAfter(8102, 8101) via get_msg = false, want true")
	}
	if calls := getMsgCalls.Load(); calls != 2 {
		t.Fatalf("get_msg calls = %d, want 2", calls)
	}
	// Second comparison must hit cache (0 additional get_msg calls).
	if p.MessageAfter("8101", "8102") {
		t.Fatal("MessageAfter(8101, 8102) = true, want false")
	}
	if calls := getMsgCalls.Load(); calls != 2 {
		t.Fatalf("get_msg calls after cache hit = %d, want 2", calls)
	}

	// Missing ID should hit get_msg once and then hit negative cache within msgOrderMissTTL.
	if !p.MessageAfter("8102", "8999") {
		t.Fatal("known message should be after missing message")
	}
	if !p.MessageAfter("8101", "8999") {
		t.Fatal("known message should still be after cached missing message")
	}
	if calls := getMsgCalls.Load(); calls != 3 {
		t.Fatalf("get_msg calls with miss cache = %d, want 3 (1 miss probe)", calls)
	}
}

func TestQQEngineBackfill_AndAPIHistory(t *testing.T) {
	f := newFakeOneBot(t)
	var sentID atomic.Int64
	sentID.Store(5000)
	f.on("send_group_msg", func(map[string]any) map[string]any {
		return map[string]any{"message_id": sentID.Add(1)}
	})

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nfake"))
	}))
	defer imgSrv.Close()

	now := time.Now().Unix()
	const gid = int64(77001)
	const unseenGroup = int64(77002)

	historyByGroup := map[string][]map[string]any{
		"77001": {
			{
				"message_type": "group", "group_id": float64(gid), "user_id": float64(2001),
				"message_id": float64(1900000001), "message_seq": float64(11), "real_seq": float64(1),
				"time": float64(now - 30), "sender": map[string]any{"user_id": float64(2001), "nickname": "Alice"},
				"message": []any{textSegment("seen message")},
			},
			{
				"message_type": "group", "group_id": float64(gid), "user_id": float64(10000),
				"message_id": float64(5001), "message_seq": float64(12), "real_seq": float64(2),
				"time": float64(now - 25), "sender": map[string]any{"user_id": float64(10000), "nickname": "Bot"},
				"message": []any{textSegment("my own turn reply")},
			},
			{
				"message_type": "group", "group_id": float64(gid), "user_id": float64(10000),
				"message_id": float64(5002), "message_seq": float64(13), "real_seq": float64(3),
				"time": float64(now - 20), "sender": map[string]any{"user_id": float64(10000), "nickname": "Bot"},
				"message": []any{textSegment("cron external post")},
			},
			{
				"message_type": "group", "group_id": float64(gid), "user_id": float64(2002),
				"message_id": float64(120000002), "message_seq": float64(14), "real_seq": float64(4),
				"time": float64(now - 10), "sender": map[string]any{"user_id": float64(2002), "nickname": "Bob"},
				"message": []any{
					textSegment("missed while silent "),
					map[string]any{"type": "image", "data": map[string]any{"url": imgSrv.URL + "/pic.png", "file": "pic.png", "file_size": 16}},
				},
			},
			{
				"message_type": "group", "group_id": float64(gid), "user_id": float64(2001),
				"message_id": float64(90000003), "message_seq": float64(15), "real_seq": float64(5),
				"time": float64(now - 2), "sender": map[string]any{"user_id": float64(2001), "nickname": "Alice"},
				"message": []any{atSegment("10000"), textSegment(" what did Bob say?")},
			},
		},
		"77002": {
			{
				"message_type": "group", "group_id": float64(unseenGroup), "user_id": float64(2003),
				"message_id": float64(3001), "message_seq": float64(21), "real_seq": float64(1),
				"time": float64(now - 5), "sender": map[string]any{"user_id": float64(2003), "nickname": "Carol"},
				"message": []any{textSegment("other group chatter")},
			},
		},
	}
	f.handlers["get_group_msg_history"] = func(params map[string]any) map[string]any {
		gidStr, _ := params["group_id"].(string)
		items := historyByGroup[gidStr]
		anchor := jsonInt64(params, "message_seq")
		var out []any
		for _, m := range items {
			if anchor != 0 && historySeq(m) > anchor {
				continue
			}
			out = append(out, m)
		}
		return map[string]any{"messages": out}
	}

	dir := t.TempDir()
	pl, err := New(map[string]any{
		"ws_url":                   "ws" + strings.TrimPrefix(f.ts.URL, "http"),
		"cc_data_dir":              dir,
		"cc_project":               "testbot",
		"share_session_in_channel": true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	p := pl.(*Platform)
	ag := &stubHistoryAgent{}
	e := core.NewEngine("testbot", ag, []core.Platform{p}, filepath.Join(dir, "sessions.json"), core.LangChinese)
	defer e.Stop()

	if err := e.Start(); err != nil {
		t.Fatalf("Engine Start: %v", err)
	}
	// First @ call advances lastSeenMsgID to 1900000001 and sends agent reply 5001.
	firstEv := groupMessage(gid, 2001, 1900000001, atSegment("10000"), textSegment(" seen message"))
	firstEv["message_seq"] = float64(11)
	firstEv["real_seq"] = float64(1)
	firstEv["time"] = float64(now - 30)
	f.push(firstEv)

	deadline := time.Now().Add(5 * time.Second)
	for (ag.count() < 1 || sentID.Load() < 5001) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if ag.count() < 1 || sentID.Load() < 5001 {
		t.Fatal("agent did not complete initial turn")
	}

	// External outbound post (5002) sent outside an agent turn stays unmarked.
	rc := &replyContext{messageType: "group", groupID: gid, sessionKey: "qq:g:77001"}
	if err := p.Send(context.Background(), rc, "cron external post"); err != nil {
		t.Fatal(err)
	}
	p.noteGroupLine(gid, 2002, "Bob", "missed while silent")

	callEv := groupMessage(gid, 2001, 90000003, atSegment("10000"), textSegment(" what did Bob say?"))
	callEv["message_seq"] = float64(15)
	callEv["real_seq"] = float64(5)
	callEv["time"] = float64(now - 2)
	f.push(callEv)

	deadline = time.Now().Add(5 * time.Second)
	for ag.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if ag.count() < 2 {
		t.Fatal("agent did not receive the called message")
	}
	prompt, imgs := ag.last()
	if !strings.Contains(prompt, "missed while silent") {
		t.Fatalf("backfill missed unread group message:\n%s", prompt)
	}
	if !strings.Contains(prompt, "cron external post") {
		t.Fatalf("backfill missed unmarked outbound post:\n%s", prompt)
	}
	if strings.Contains(prompt, "my own turn reply") {
		t.Fatalf("backfill should skip agent's own turn reply:\n%s", prompt)
	}
	if strings.Contains(prompt, "[群里刚才的聊天]") {
		t.Fatalf("redundant AmbientChat should be stripped when backfill succeeded:\n%s", prompt)
	}
	if len(imgs) != 1 {
		t.Fatalf("backfilled images = %d, want 1", len(imgs))
	}

	// Verify GET /channel/history over api.sock for an unseen group ID (DM reading another group).
	sockDir, err := os.MkdirTemp("", "qqh-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	api, err := core.NewAPIServer(sockDir)
	if err != nil {
		t.Fatalf("NewAPIServer: %v", err)
	}
	api.RegisterEngine("testbot", e)
	go api.Start()
	defer api.Stop()

	sockClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(sockDir, "run", "api.sock"))
			},
		},
	}
	resp, err := sockClient.Get("http://unix/channel/history?project=testbot&session_key=qq:g:77002&limit=50")
	if err != nil {
		t.Fatalf("GET /channel/history: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /channel/history status = %d", resp.StatusCode)
	}
	var res core.ChannelHistoryResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode history response: %v", err)
	}
	if len(res.Messages) != 1 || res.Messages[0].Content != "other group chatter" {
		t.Fatalf("unexpected /channel/history response: %+v", res)
	}
}
