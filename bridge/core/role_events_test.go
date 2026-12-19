package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func roleTestEngine(m *ManagementServer, name string) *Engine {
	e := &Engine{name: name, agent: &stubAgent{}, sessions: NewSessionManager(""), interactiveStates: map[string]*interactiveState{}}
	m.RegisterEngine(name, e)
	return e
}

// 主角色标记 (#3091)：事件流角色里的 lead 让插件页把桌宠成员默认成主角色，而不是硬编码某个项目。
func TestRoleStatesLeadMarksTheTeamLead(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	lead := roleTestEngine(m, "cj")
	roleTestEngine(m, "deep")
	lead.team = &teamState{dir: t.TempDir(), inject: true, seen: map[string]*teamSession{}}
	mark := map[string]bool{}
	for _, r := range m.bridgeRoleStates() {
		mark[r.Name] = r.Lead
	}
	if !mark["cj"] || mark["deep"] {
		t.Fatalf("lead marks: %v", mark)
	}
}

func TestRoleEventsAggregatePriorityAndSourceIsolation(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	e := roleTestEngine(m, "deep")
	a := e.sessions.NewSession("discord:a", "a")
	b := e.sessions.NewSession("discord:b", "b")
	a.TryLock()
	b.TryLock()
	// Idle historical sessions with the same channel must not inflate busy_count.
	e.sessions.NewSession("discord:a", "old")
	e.observeRoleAgentEvent("discord:a", Event{Type: EventThinking}, nil)
	role := m.bridgeRoleStates()[0]
	if role.Status != "working" || role.BusyCount != 2 || len(role.Sessions) != 2 {
		t.Fatalf("two sessions: %+v", role)
	}
	role = roleWithEvent(role, RoleEvent{SessionKey: "discord:b", Status: "error"})
	if role.Status != "error" || role.BusyCount != 1 {
		t.Fatalf("error priority: %+v", role)
	}
	b.Unlock()
	role = m.bridgeRoleStates()[0]
	if role.Status != "thinking" || role.BusyCount != 1 {
		t.Fatalf("thinking: %+v", role)
	}
	a.Unlock()
	if got := m.bridgeRoleStates()[0]; got.Status != "idle" || got.BusyCount != 0 {
		t.Fatalf("idle: %+v", got)
	}

	st := dshStateFromJSON(t, `{"members":[{"id":"deep","name":"deep","kind":"dsh","online":true,"busy":true,"busy_chat":"a"}],"thinking":{"1":["deep"],"2":["deep"]}}`)
	dsh := dshRoleStates(&st)[0]
	if dsh.RoleKey == role.RoleKey || dsh.RoleKey != "dsh:deep" || dsh.BusyCount != 2 || dsh.Status != "working" {
		t.Fatalf("source or DSH aggregation: %+v", dsh)
	}
	if m.bridgeRoleStates()[0].BusyCount != 0 {
		t.Fatal("DSH state leaked into bridge role")
	}
	st.Members[0].Error = "backend failed"
	if got := dshRoleStates(&st)[0]; got.Status != "error" {
		t.Fatalf("DSH error priority: %+v", got)
	}
}

func TestRoleEventsReasoningAndExplicitWebTools(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	e := roleTestEngine(m, "deep")
	const key = "discord:a"
	session := e.sessions.NewSession(key, "a")
	session.TryLock()
	defer session.Unlock()

	e.emitStreamEvent(StreamEventMessage, key, "private input", nil)
	if role := m.bridgeRoleStates()[0]; role.Status != "thinking" || role.Activity != "" {
		t.Fatalf("initial turn = %+v, want thinking", role)
	}
	for _, tc := range []struct {
		event        Event
		wantState    string
		wantActivity RoleActivity
	}{
		{Event{Type: EventToolUse, ToolName: "MCP", Metadata: map[string]any{MetaToolIdentifier: "web_run"}}, "working", RoleActivityResearch},
		{Event{Type: EventActivity, ToolName: "WebSearch"}, "working", RoleActivityResearch},
		{Event{Type: EventToolUse, ToolName: "mcp__search_service__web_run"}, "working", RoleActivityResearch},
		{Event{Type: EventToolUse, ToolName: "google_web_search"}, "working", RoleActivityResearch},
		{Event{Type: EventToolUse, ToolName: "MCP", ToolInput: "web search in a file"}, "working", ""},
		{Event{Type: EventActivity}, "thinking", ""},
	} {
		e.observeRoleAgentEvent(key, tc.event, nil)
		if role := m.bridgeRoleStates()[0]; role.Status != tc.wantState || role.Activity != tc.wantActivity {
			t.Fatalf("%+v = %s/%s, want %s/%s", tc.event, role.Status, role.Activity, tc.wantState, tc.wantActivity)
		}
	}
}

func TestRoleEventsWorkActivitySurvivesSnapshotAndClears(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	e := roleTestEngine(m, "deep")
	const sessionKey = "discord:a"
	session := e.sessions.NewSession(sessionKey, "a")
	session.TryLock()
	defer session.Unlock()
	events, done := m.roleEvents.subscribe()
	defer done()

	for _, tc := range []struct {
		tool string
		want RoleActivity
	}{
		{"WebSearch", RoleActivityResearch},
		{"WebFetch", RoleActivityResearch},
		{"Patch", RoleActivityEdit},
		{"Bash", RoleActivityCommand},
		{"unknown", ""},
	} {
		e.observeRoleAgentEvent(sessionKey, Event{Type: EventToolUse, ToolName: tc.tool, ToolInput: "private"}, nil)
		ev := <-events
		role := m.bridgeRoleStates()[0]
		if ev.Activity != tc.want || ev.Status != "working" || ev.Text != "" || role.Activity != tc.want {
			t.Fatalf("%s: event = %+v, snapshot = %+v, want activity %q", tc.tool, ev, role, tc.want)
		}
	}

	publishRoleActivity(e, sessionKey, "working", "", RoleActivityWaiting)
	wait := <-events
	role := m.bridgeRoleStates()[0]
	if role.Activity != RoleActivityWaiting || role.BusyCount != 1 || wait.Activity != RoleActivityWaiting {
		t.Fatalf("waiting: event = %+v, snapshot = %+v", wait, role)
	}
	e.publishRoleEvent(sessionKey, "working", "")
	if role := roleWithEvent(role, <-events); role.Activity != "" || role.BusyCount != 1 {
		t.Fatalf("resumed: %+v", role)
	}
	if role := m.bridgeRoleStates()[0]; role.Activity != "" {
		t.Fatalf("resumed snapshot: %+v", role)
	}
}

func nextRoleSSE(t *testing.T, scanner *bufio.Scanner) (string, []byte) {
	t.Helper()
	name := ""
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			name = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			return name, []byte(strings.TrimPrefix(line, "data: "))
		}
	}
	t.Fatalf("SSE ended: %v", scanner.Err())
	return "", nil
}

func TestRoleEventsTaskBoardAsk(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	dir := t.TempDir()
	lead := roleTestEngine(m, "lead")
	lead.team = &teamState{dir: dir, inject: true}
	worker := roleTestEngine(m, "worker")
	worker.team = &teamState{dir: dir}

	leadWait, userWait := teamWaitLead, teamWaitUser
	row := teamTaskBoardItem{ID: 42, Dispatcher: "worker", Paused: "first pause", WaitKind: &leadWait,
		Ask: &teamTaskAsk{To: teamWaitLead, Title: "private question"}}
	writeForumReplyItem(t, dir, team.TaskBoardFile, row)
	server := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	connect := func() *bufio.Scanner {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/roles/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer test")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return bufio.NewScanner(res.Body)
	}
	reader := connect()
	if kind, raw := nextRoleSSE(t, reader); kind != "snapshot" || strings.Contains(string(raw), "waiting_on_task_board") {
		t.Fatalf("lead-only question: %s %s", kind, raw)
	}

	row.WaitKind, row.Ask.To = &userWait, teamWaitUser
	writeForumReplyItem(t, dir, team.TaskBoardFile, row)
	if kind, raw := nextRoleSSE(t, reader); kind != "idle" || !strings.Contains(string(raw), `"role_key":"bridge:worker"`) ||
		!strings.Contains(string(raw), `"waiting_on_task_board":true`) || !strings.Contains(string(raw), `"busy_count":0`) ||
		strings.Contains(string(raw), row.Ask.Title) {
		t.Fatalf("forwarded question: %s %s", kind, raw)
	}

	reconnected := connect()
	if kind, raw := nextRoleSSE(t, reconnected); kind != "snapshot" || strings.Count(string(raw), `"waiting_on_task_board":true`) != 1 {
		t.Fatalf("reconnected question: %s %s", kind, raw)
	}
	markInboxAnswered(lead, row.ID, row.Paused)
	if kind, raw := nextRoleSSE(t, reader); kind != "idle" || strings.Contains(string(raw), "waiting_on_task_board") {
		t.Fatalf("answered question: %s %s", kind, raw)
	}
	row.Paused = "second pause"
	writeForumReplyItem(t, dir, team.TaskBoardFile, row)
	if kind, raw := nextRoleSSE(t, reader); kind != "idle" || !strings.Contains(string(raw), `"waiting_on_task_board":true`) {
		t.Fatalf("new question on the same task: %s %s", kind, raw)
	}
}

func TestRoleEventsHTTPReconnectSnapshotAndLiveEvents(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	e := roleTestEngine(m, "deep")
	session := e.sessions.NewSession("discord:a", "a")
	server := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	connect := func() (*http.Response, *bufio.Scanner) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/roles/events", nil)
		req.Header.Set("Authorization", "Bearer test")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("SSE response: %s, %v", res.Status, res.Header)
		}
		return res, bufio.NewScanner(res.Body)
	}
	first, reader := connect()
	name, raw := nextRoleSSE(t, reader)
	var snap roleSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if name != "snapshot" || len(snap.Roles) != 1 || snap.Roles[0].Status != "idle" {
		t.Fatalf("first event %s: %s", name, raw)
	}
	session.TryLock()
	e.observeRoleAgentEvent("discord:a", Event{Type: EventThinking}, nil)
	name, raw = nextRoleSSE(t, reader)
	var ev RoleEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatal(err)
	}
	if name != "thinking" || ev.RoleKey != "bridge:deep" || ev.SessionKey != "discord:a" || ev.Role.BusyCount != 1 {
		t.Fatalf("thinking %s: %s", name, raw)
	}
	e.observeRoleAgentEvent("discord:a", Event{Type: EventResult, Done: true, Content: "hello"}, nil)
	name, raw = nextRoleSSE(t, reader)
	if name != "speech" {
		t.Fatalf("speech %s: %s", name, raw)
	}
	if err := json.Unmarshal(raw, &ev); err != nil || ev.Text != "hello" {
		t.Fatalf("speech text: %s (%v)", raw, err)
	}
	name, raw = nextRoleSSE(t, reader)
	if name != "celebrate" {
		t.Fatalf("completion %s: %s", name, raw)
	}
	session.Unlock()
	name, raw = nextRoleSSE(t, reader)
	if name != "idle" {
		t.Fatalf("completion must settle to idle: %s %s", name, raw)
	}
	first.Body.Close()
	session.TryLock()
	second, reader := connect()
	defer second.Body.Close()
	name, raw = nextRoleSSE(t, reader)
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if name != "snapshot" || snap.Roles[0].Status != "working" || snap.Roles[0].BusyCount != 1 {
		t.Fatalf("reconnect %s: %s", name, raw)
	}
	session.Unlock()
}

// What one connection does with the frames of a streamed reply: the first draft is a
// new bubble, every later revision of the same id marks update, an identical repeat is
// dropped, and non-speech frames (no message id) are never filtered.
func TestRoleEventsSpeechIdentityDedupAndUpdate(t *testing.T) {
	sent := roleMessageLog{}
	cases := []struct {
		name   string
		ev     RoleEvent
		want   bool
		update bool
	}{
		{"first draft", RoleEvent{Type: "speech", MessageID: 7, Revision: 100, Text: "半句", Draft: true, Category: "draft"}, true, false},
		{"identical repeat", RoleEvent{Type: "speech", MessageID: 7, Revision: 100, Text: "半句", Draft: true, Category: "draft"}, false, false},
		{"grown draft", RoleEvent{Type: "speech", MessageID: 7, Revision: 101, Text: "半句话", Draft: true, Category: "draft"}, true, true},
		{"commit in the same millisecond", RoleEvent{Type: "speech", MessageID: 7, Revision: 101, Text: "半句话。", Category: "reply"}, true, true},
		{"same text, later revision", RoleEvent{Type: "speech", MessageID: 7, Revision: 102, Text: "半句话。", Category: "reply"}, true, true},
		{"a different message", RoleEvent{Type: "speech", MessageID: 8, Revision: 1, Text: "半句话。", Category: "reply"}, true, false},
		{"status without an id", RoleEvent{Type: "thinking", SessionKey: "1"}, true, false},
	}
	for _, tc := range cases {
		ev := tc.ev
		if got := sent.accept(&ev); got != tc.want || ev.Update != tc.update {
			t.Fatalf("%s: accepted=%v update=%v, want %v/%v", tc.name, got, ev.Update, tc.want, tc.update)
		}
	}
}

// The settle frame that carries no new text: same id, same revision, same text, only
// draft:true/category:draft turning into draft:false/category:reply. Upstream stamps
// both the last edit and the commit from Date.now(), so the revision can be identical,
// and a commit keeps the text as it stands. Dropping this frame leaves the consumer
// showing a bubble that never settles, and no snapshot or reconnect replays it.
func TestRoleEventsSettleFrameWithSameRevisionAndTextIsForwarded(t *testing.T) {
	sent := roleMessageLog{}
	const revision = 1762650000.123 // 秒为单位的浮点时间戳（含毫秒精度），不是毫秒
	draft := RoleEvent{Type: "speech", MessageID: 9, Revision: revision, Text: "整句话。", Draft: true, Category: "draft"}
	if got := sent.accept(&draft); !got || draft.Update {
		t.Fatalf("first draft accepted=%v update=%v, want true/false", got, draft.Update)
	}
	settle := RoleEvent{Type: "speech", MessageID: 9, Revision: revision, Text: "整句话。", Category: "reply"}
	if got := sent.accept(&settle); !got {
		t.Fatal("the commit that keeps the same revision and text was dropped; the consumer would never learn the reply settled")
	}
	if !settle.Update {
		t.Fatal("the settle frame was not marked update")
	}
	if settle.Draft || settle.Category != "reply" {
		t.Fatalf("settle frame still looks like a draft: draft=%v category=%q", settle.Draft, settle.Category)
	}
	// What a consumer does with it: the id matches the streaming bubble, so it replaces
	// that one bubble and marks it settled instead of appending another.
	if settle.MessageID != draft.MessageID || settle.Draft || settle.Category != "reply" || !settle.Update {
		t.Fatalf("consumer cannot confirm the settle from the frame: %+v", settle)
	}
	again := RoleEvent{Type: "speech", MessageID: 9, Revision: revision, Text: "整句话。", Category: "reply"}
	if got := sent.accept(&again); got {
		t.Fatal("a repeated commit frame was forwarded twice")
	}
	// The draft flag is compared too, so a settle frame that only clears draft (category
	// unchanged) is still forwarded rather than swallowed.
	recycle := roleMessageLog{9: {revision: revision, text: "整句话。", draft: true, category: "reply"}}
	flagOnly := RoleEvent{Type: "speech", MessageID: 9, Revision: revision, Text: "整句话。", Category: "reply"}
	if got := recycle.accept(&flagOnly); !got || !flagOnly.Update {
		t.Fatalf("draft flag change accepted=%v update=%v, want true/true", got, flagOnly.Update)
	}
}

// A duplicate is only a frame that repeats everything the connection already sent:
// dropping the settle frame would be the bug this guards against.
func TestRoleEventsSettleFrameNotSwallowedBySameTextDedup(t *testing.T) {
	sent := roleMessageLog{}
	first := RoleEvent{Type: "speech", MessageID: 11, Revision: 1762650001, Text: "好了", Draft: true, Category: "draft"}
	sent.accept(&first)
	settle := RoleEvent{Type: "speech", MessageID: 11, Revision: 1762650001, Text: "好了", Category: "reply"}
	if !sent.accept(&settle) || !settle.Update {
		t.Fatalf("same revision and text but draft cleared must be forwarded as update: %+v", settle)
	}
}

func TestRoleEventsTerminalAndSilentRules(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	e := roleTestEngine(m, "deep")
	events, unsubscribe := m.roleEvents.subscribe()
	defer unsubscribe()
	e.observeRoleAgentEvent("discord:a", Event{Type: EventResult, Done: false, Content: "compacting"}, nil)
	select {
	case ev := <-events:
		t.Fatalf("nonterminal result emitted: %+v", ev)
	default:
	}
	e.observeRoleAgentEvent("discord:a", Event{Type: EventResult, Done: true, Content: "NO_REPLY"}, nil)
	if ev := <-events; ev.Text != "" || ev.Status != "celebrate" {
		t.Fatalf("silent result: %+v", ev)
	}
	e.observeRoleAgentEvent("discord:a", Event{Type: EventResult, Done: true}, []string{"one", "two"})
	if ev := <-events; ev.Text != "onetwo" {
		t.Fatalf("streamed result: %+v", ev)
	}
	e.observeRoleAgentEvent("discord:a", Event{Type: EventThinking, Content: "private reasoning"}, nil)
	if ev := <-events; ev.Text != "" {
		t.Fatalf("reasoning exposed: %+v", ev)
	}
}

// #551：鉴权失败被发成 celebrate（桌宠在庆祝）。适配器用 result_is_error 明确报了
// 这一回合失败，桥侧就必须发 error，不能因为「回合正常结束」就当成交活；失败时也
// 不把 CLI 的错误原文放进气泡（它不是回复）。
func TestRoleEventsFailedResultIsNeverCelebrate(t *testing.T) {
	m := NewManagementServer(0, "test", nil)
	e := roleTestEngine(m, "deep")
	events, unsubscribe := m.roleEvents.subscribe()
	defer unsubscribe()

	// 真实文本来自 #467 证据：401 假 API 下 claude 的 result 带 is_error=true。
	e.observeRoleAgentEvent("discord:a", Event{
		Type: EventResult, Done: true,
		Content:  "Invalid API key · Fix external API key",
		Metadata: map[string]any{MetaResultIsError: true},
	}, nil)
	ev := <-events
	if ev.Status != "error" || ev.Text != "" {
		t.Fatalf("auth failure must be error without a bubble: %+v", ev)
	}
	select {
	case extra := <-events:
		t.Fatalf("failure published a second frame: %+v", extra)
	default:
	}

	// 同一回合的文本只由 textParts 带上来时，结论一样。
	e.observeRoleAgentEvent("discord:a", Event{
		Type: EventResult, Done: true,
		Metadata: map[string]any{MetaResultIsError: true},
	}, []string{"Not logged in · Please run /login"})
	if ev := <-events; ev.Status != "error" || ev.Text != "" {
		t.Fatalf("failed result with streamed text: %+v", ev)
	}

	// 正常结束（没有失败标记）仍然是交活庆祝，别把成功路径一起改坏。
	e.observeRoleAgentEvent("discord:a", Event{Type: EventResult, Done: true, Content: "好了"}, nil)
	if ev := <-events; ev.Status != "celebrate" || ev.Text != "好了" {
		t.Fatalf("normal result: %+v", ev)
	}
}

func TestRoleEventsDSHNativeSnapshotThinkingSpeechAndCompletion(t *testing.T) {
	frames := make(chan string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/collab/api/state":
			io.WriteString(w, `{"members":[{"id":"deep","name":"deep","kind":"dsh","online":true}],"thinking":{}}`)
		case "/collab/api/events":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, ": connected\n\n")
			w.(http.Flusher).Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case frame := <-frames:
					fmt.Fprintf(w, "data: %s\n\n", frame)
					w.(http.Flusher).Flush()
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	updates := make(chan dshRoleUpdate)
	done := make(chan error, 1)
	go func() {
		done <- streamDSHRoleEvents(ctx, dshAPI{rt: http.DefaultTransport, target: strings.TrimPrefix(server.URL, "http://")}, func(u dshRoleUpdate) bool {
			select {
			case updates <- u:
				return true
			case <-ctx.Done():
				return false
			}
		})
	}()
	next := func() dshRoleUpdate {
		t.Helper()
		select {
		case u := <-updates:
			return u
		case err := <-done:
			t.Fatalf("watcher ended: %v", err)
		case <-ctx.Done():
			t.Fatal("watcher timed out")
		}
		return dshRoleUpdate{}
	}
	initial := next()
	if initial.status.Status != "running" || dshRoleStates(initial.state)[0].Status != "idle" {
		t.Fatalf("initial: %+v", initial)
	}
	frames <- `{"type":"thinking","room_id":1,"members":["deep"]}`
	busy := next()
	if got := dshRoleStates(busy.state)[0]; got.BusyCount != 1 || got.Status != "thinking" {
		t.Fatalf("thinking: %+v", got)
	}
	// Earlier snapshots remain immutable while the watcher processes later frames.
	if dshRoleStates(initial.state)[0].BusyCount != 0 {
		t.Fatal("initial snapshot mutated")
	}
	// A streamed reply is one upstream message: the draft and the edit that grows it
	// keep the id and only move revision, so a consumer can replace one bubble.
	frames <- `{"type":"message","message":{"id":7,"author":"deep","author_kind":"role","room_id":1,"text":"半句","draft":true,"created_at":1,"revision":100}}`
	draft := next()
	if draft.event == nil || draft.event.Type != "speech" || draft.event.RoleKey != "dsh:deep" || draft.event.SessionKey != "1" || draft.event.Text != "半句" {
		t.Fatalf("draft speech: %+v", draft.event)
	}
	if draft.event.MessageID != 7 || draft.event.Revision != 100 || !draft.event.Draft || draft.event.Category != "draft" {
		t.Fatalf("draft identity: %+v", draft.event)
	}
	frames <- `{"type":"message","message":{"id":7,"author":"deep","author_kind":"role","room_id":1,"text":"半句话","draft":true,"created_at":1,"revision":101}}`
	grown := next()
	if grown.event == nil || grown.event.MessageID != 7 || grown.event.Revision != 101 || grown.event.Text != "半句话" || grown.event.Category != "draft" {
		t.Fatalf("draft edit: %+v", grown.event)
	}
	// The commit lands in the same millisecond as the last edit and keeps the text:
	// only the draft flag clears. The frame still has to carry id, revision, text and
	// the settled category, otherwise the connection-level dedup cannot tell it apart
	// from a repeat of the draft it already forwarded.
	frames <- `{"type":"message","message":{"id":7,"author":"deep","author_kind":"role","room_id":1,"text":"半句话","created_at":1,"revision":101}}`
	committed := next()
	if committed.event == nil || committed.event.MessageID != 7 || committed.event.Revision != 101 || committed.event.Text != "半句话" || committed.event.Draft || committed.event.Category != "reply" {
		t.Fatalf("same-millisecond commit: %+v", committed.event)
	}
	// A progress card is in-room UI (card without `kind`), not the role's prose: it
	// must produce no event at all, so the next update is the thinking frame's.
	frames <- `{"type":"message","message":{"id":8,"author":"deep","author_kind":"role","room_id":1,"text":"第 2 步 · 5秒","card":"{\"title\":\"deep · 进行中\",\"state\":\"running\",\"steps\":2,\"elapsed_sec\":5,\"brief\":\"第 2 步\",\"chips\":[]}","created_at":2}}`
	frames <- `{"type":"thinking","room_id":1,"members":[]}`
	if settled := next(); settled.event != nil {
		t.Fatalf("card forwarded as speech: %+v", settled.event)
	} else if got := dshRoleStates(settled.state)[0]; got.BusyCount != 0 {
		t.Fatalf("done: %+v", got)
	}
	if ev := next().event; ev == nil || ev.Type != "celebrate" {
		t.Fatalf("completion: %+v", ev)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher leaked after disconnect")
	}
}

// A relay in flight is counted once, by the team work key the snapshot names. Its
// role events must carry that same key: published under the relay session key they
// would update nothing and add a second busy session to the frame they arrive on.
func TestRoleEventsRelayKeyMatchesTeamSnapshot(t *testing.T) {
	s := newTeamRelaySession()
	agent := &controllableAgent{nextSession: s}
	e, _ := teamRelayEngine(t, agent)
	m := NewManagementServer(0, "test", nil)
	m.RegisterEngine("worker", e)
	events, unsubscribe := m.roleEvents.subscribe()
	defer unsubscribe()

	done := make(chan struct{})
	go func() {
		_, _ = e.handleTrackedRelay(context.Background(), "lead", "discord:room:u", "discord:room:u", "P", agent, e.sessions, "relay:lead:discord:room:u", true, nil, nil)
		close(done)
	}()
	waitTeamRelay(t, s.sent)
	s.events <- Event{Type: EventThinking}
	s.events <- Event{Type: EventToolUse}

	for _, want := range []string{"thinking", "working"} {
		var ev RoleEvent
		select {
		case ev = <-events:
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s role event from the relay", want)
		}
		if ev.Type != want {
			t.Fatalf("relay event %q, want %q: %+v", ev.Type, want, ev)
		}
		role := m.bridgeRoleStates()[0]
		busy := 0
		for _, s := range role.Sessions {
			if s.Busy {
				busy++
				if s.SessionKey != ev.SessionKey {
					t.Fatalf("%s event key %q does not name the snapshot's busy session %q", want, ev.SessionKey, s.SessionKey)
				}
			}
		}
		if busy != 1 {
			t.Fatalf("%s event: %d busy sessions for one relay: %+v", want, busy, role.Sessions)
		}
		if got := roleWithEvent(role, ev); got.BusyCount != 1 {
			t.Fatalf("%s frame counted %d busy sessions for one relay: %+v", want, got.BusyCount, got.Sessions)
		}
	}

	s.events <- Event{Type: EventResult, Content: "ok"}
	waitTeamRelay(t, done)
	if got := m.bridgeRoleStates()[0]; got.BusyCount != 0 {
		t.Fatalf("finished relay still busy: %+v", got)
	}
}

func TestDeliveryPreservesActiveSession(t *testing.T) {
	broker := newRoleEventBroker()
	event := RoleEvent{RoleKey: "bridge:cat", SessionKey: "discord:chat1", Status: "thinking"}
	broker.publish(event)
	role := roleWithEvent(RoleState{}, event)
	event.Type, event.Status, event.Category = "celebrate", "celebrate", "delivery"
	broker.publish(event)
	if state := roleWithEvent(role, event); state.Status != "thinking" || state.BusyCount != 1 || broker.phase(event.RoleKey, event.SessionKey).status != "thinking" {
		t.Fatalf("delivery replaced ongoing work: %+v", state)
	}
}
