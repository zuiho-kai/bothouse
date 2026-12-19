package core

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestContextSafetyTaskReceipt(t *testing.T) {
	const key = "discord:200"
	engine := newWorkspaceLead(t, newWorkspaceGuild(), t.TempDir())
	rows := make([]map[string]any, 0, 9)
	tasks := map[int]TeamTask{}
	for id := 12; id <= 20; id++ {
		rows = append(rows, map[string]any{"id": id, "chat": key, "status": strings.Repeat("原停点", 40)})
		tasks[id] = TeamTask{ID: id, Chat: key, State: TeamTaskWorking}
	}
	writeReleaseBoard(t, engine, rows...)
	raw, err := json.Marshal(teamWorkspaceState{Version: teamWorkspaceStateVersion, Tasks: tasks})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(teamWorkspacePath(engine.dataDir), raw, 0600); err != nil {
		t.Fatal(err)
	}
	process := &inputTestSession{id: "confirmed"}
	state := &interactiveState{agentSession: process}
	agent := compactingTestAgent{&inputTestAgent{session: process}}
	session := &Session{AgentSessionID: process.id}
	snapshot := func(label, sender, directory string, count int) {
		t.Helper()
		beginContextDelivery(engine, session, state, agent, key, sender, sender, directory)
		got := (workspaceStateChecker{engine}).taskSnapshot(session, key)
		actual := strings.Count(got, `"board":`)
		t.Logf("%s chars=%d rows=%d", label, utf8.RuneCountInString(got), actual)
		if actual != count || count == 0 && got != taskStateHead+"无变化" || count == 1 && !strings.Contains(got, "新停点") {
			t.Errorf("%s: expected %d task rows, got %d", label, count, actual)
		}
		session.confirmContextDelivery(state, process)
	}
	snapshot("first", "alice", "work", 9)
	saved, err := json.Marshal(session.TurnCtx.clone())
	if err != nil || strings.Contains(string(saved), "原停点") || strings.Contains(string(saved), "alice") {
		t.Fatal("receipt must not contain task text or sender", err)
	}
	restore := func() {
		session = &Session{AgentSessionID: process.id}
		if err := json.Unmarshal(saved, &session.TurnCtx); err != nil {
			t.Fatal(err)
		}
	}
	restore()
	snapshot("restart_same", "alice", "work", 0)
	if session.TurnCtx.delivery.privateReuse {
		t.Fatal("restored tasks authorized private reuse")
	}
	restore()
	snapshot("restart_switch", "bob", "work", 0)
	snapshot("switch", "alice", "work", 0)
	restore()
	snapshot("new_scope", "bob", "other", 9)
	restore()
	rows[0]["status"] = "新停点"
	writeReleaseBoard(t, engine, rows...)
	snapshot("restart_change", "bob", "work", 1)
	process.id = "other"
	restore()
	snapshot("new_conversation", "bob", "work", 9)
}

func TestContextSafetyReplyOverlap(t *testing.T) {
	const url = "https://discord.com/channels/100/200/301"
	const body = "本轮正文"
	text := "自引开头 #12\n第二行\n" + strings.Repeat("长文", 260)
	ref := &MessageReference{ID: "301", Author: "bot", Text: text, Full: "[replying to bot: " + text + "]\n", ChannelID: "200", OwnMessageURL: url}
	platform := &historyPlatform{history: []ChannelHistoryMessage{
		{ID: "301", Content: text, Time: time.Now(), IsSelf: true},
		{ID: "302", Content: "其他发言", Time: time.Now()},
	}}
	engine := NewEngine("fixture", &stubAgent{}, []Platform{platform}, "", LangEnglish)
	defer engine.Stop()
	engine.SetDataDir(t.TempDir())
	session := engine.sessions.GetOrCreateActive("discord:200")
	msg := &Message{ChannelID: "200", MessageID: "303", Reference: ref, Content: ref.Full + body}
	content := engine.withCallContext(platform, msg, session, msg.Content, nil)
	got := session.renderReference(content, ref)
	t.Logf("overlap chars=%d starts=%d tails=%d links=%d", utf8.RuneCountInString(got), strings.Count(got, "自引开头"), strings.Count(got, text), strings.Count(got, url))
	if strings.Count(got, "自引开头") != 1 || !strings.Contains(got, "第二行") || strings.Contains(got, "长文") || !strings.Contains(got, url) || !strings.Contains(got, "其他发言") || !strings.HasSuffix(got, body) {
		t.Error("wrong quote, history or current message")
	}
	queued := queuedToMessage(queuedMessage{content: msg.Content, reference: ref})
	quote := session.renderReference(queued.Content, queued.Reference)
	t.Logf("self chars=%d full=%d", utf8.RuneCountInString(quote), strings.Count(quote, text))
	if strings.Contains(quote, "长文") || !strings.Contains(quote, url) || !strings.HasSuffix(quote, body) {
		t.Error("queue lost self reference")
	}
	ref.OwnMessageURL = ""
	if session.renderReference(msg.Content, ref) != msg.Content {
		t.Error("other author shortened")
	}
	session.SetLastSeenMsgID("300")
	ref.ChannelID = "different"
	back, _, ok := engine.channelBackfill(platform, msg, session)
	if !ok || !strings.Contains(back, "自引开头") {
		t.Error("different channel suppressed")
	}
}
