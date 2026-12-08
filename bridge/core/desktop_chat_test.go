package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type desktopChatFixture struct {
	t       *testing.T
	api     *APIServer
	project string
	events  <-chan RoleEvent
}

func newDesktopChatFixture(t *testing.T, e *Engine) desktopChatFixture {
	t.Helper()
	api := &APIServer{engines: map[string]*Engine{e.name: e}, desktopChatEvents: newRoleEventBroker()}
	events, unsubscribe := api.desktopChatEvents.subscribe()
	t.Cleanup(unsubscribe)
	return desktopChatFixture{t: t, api: api, project: e.name, events: events}
}

func (f desktopChatFixture) send(text string) {
	f.t.Helper()
	payload, _ := json.Marshal(map[string]string{"project": f.project, "text": text})
	out := httptest.NewRecorder()
	f.api.handleDesktopChat(out, httptest.NewRequest(http.MethodPost, "/desktop-chat", strings.NewReader(string(payload))))
	if out.Code != http.StatusAccepted {
		f.t.Fatalf("desktop send = %d %s", out.Code, out.Body)
	}
}

func (f desktopChatFixture) output(want string) []string {
	f.t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	var got []string
	for {
		select {
		case event := <-f.events:
			if event.RoleKey != "bridge:"+f.project || event.SessionKey != desktopChatKey {
				f.t.Fatalf("desktop event routed to wrong conversation: %+v", event)
			}
			got = append(got, event.Text)
			if strings.Contains(event.Text, want) {
				return got
			}
		case <-deadline.C:
			f.t.Fatalf("waiting for desktop output %q, received %q", want, got)
		}
	}
}

func (f desktopChatFixture) history() (string, []HistoryEntry) {
	f.t.Helper()
	out := httptest.NewRecorder()
	f.api.handleDesktopChat(out, httptest.NewRequest(http.MethodGet, "/desktop-chat?project="+f.project, nil))
	var history struct {
		ID      string         `json:"conversation_id"`
		History []HistoryEntry `json:"history"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &history); err != nil || out.Code != http.StatusOK {
		f.t.Fatalf("desktop history = %d %s (%v)", out.Code, out.Body, err)
	}
	return history.ID, history.History
}

func TestDesktopChatLocalizesIngressErrors(t *testing.T) {
	for _, test := range []struct{ language, want string }{
		{"en", "project not found"},
		{"zh", "找不到这个项目"},
	} {
		t.Run(test.language, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/desktop-chat?project=missing", nil)
			req.Header.Set("Accept-Language", test.language)
			out := httptest.NewRecorder()
			(&APIServer{}).handleDesktopChat(out, req)
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(out.Body.Bytes(), &body); err != nil || out.Code != http.StatusNotFound || body.Error != test.want {
				t.Fatalf("desktop history = %d %s (%v), want HTTP 404 with %q", out.Code, out.Body, err, test.want)
			}
		})
	}
}

func TestDesktopChatWikiLookupBypassesAgent(t *testing.T) {
	useRepoHooks(t)
	wiki := t.TempDir()
	t.Setenv("WIKI_DIR", wiki)
	for rel, body := range map[string]string{
		"bin/ingest.py":      "",
		"release/README.md":  "# Releases",
		"release/windows.md": "# Windows\n- Verify the release checklist in OBS before broadcasting.\n",
	} {
		path := filepath.Join(wiki, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	agent := &outboundAgent{}
	e := NewEngine("fish", agent, nil, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	f := newDesktopChatFixture(t, e)

	f.send("/wiki")
	f.output("Search the shared wiki with /wiki <keywords>.")
	f.send("/wiki\trelease checklist")
	f.output("release/windows.md:2\n- Verify the release checklist in OBS before broadcasting.")
	f.send("/wiki xyzzyunmatched")
	f.output("No matching pages in the shared wiki.")
	if id, history := f.history(); id != "" || len(history) != 0 || agent.sends() != 0 {
		t.Fatalf("wiki lookup started a conversation: %q %v, agent sends %d", id, history, agent.sends())
	}
}

func TestDesktopChatUsesNormalIngressAndSession(t *testing.T) {
	channelPlatform := &stubPlatformEngine{n: "qq"}
	agent := &outboundAgent{}
	e := NewEngine("fish", agent, []Platform{channelPlatform}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	f := newDesktopChatFixture(t, e)
	b := newRoleEventBroker()
	e.roleEvents.Store(b)
	roleEvents, unsubscribe := b.subscribe()
	defer unsubscribe()

	const channelKey = "qq:p:616"
	channel := e.sessions.GetOrCreateActive(channelKey)
	channel.AddHistory("user", "channel-only context")
	if !channel.TryLock() {
		t.Fatal("fixture channel is busy")
	}
	defer channel.UnlockWithoutUpdate()
	if id, history := f.history(); id != "" || len(history) != 0 {
		t.Fatal("history query created a conversation")
	}

	f.send("/new Desktop")
	f.output("Desktop")
	firstID, _ := f.history()
	if firstID == "" || agent.sends() != 0 {
		t.Fatal("named /new did not use the chat command")
	}

	for _, text := range []string{"hello from the desktop", "desktop follow-up"} {
		f.send(text)
		f.output("reply:ok")
	}
	if id, history := f.history(); id != firstID || len(history) != 4 {
		t.Fatalf("desktop follow-up used a different conversation: %s, %v", id, history)
	}
	prompts := agent.sentPrompts()
	if guidance := "This request came from the desktop pet."; len(prompts) != 2 ||
		!strings.Contains(prompts[0], guidance) || strings.Contains(prompts[1], guidance) {
		t.Fatalf("desktop guidance must be sent once per agent context: %q", prompts)
	}
	f.send("/current")
	f.output("Desktop")
	if agent.sends() != 2 {
		t.Fatal("/current was sent to the model")
	}

	first := e.sessions.GetOrCreateActive(desktopChatKey)
	waitFor(t, "initial desktop turn unlocked", func() bool { return !first.Busy() })
	e.SetResetOnIdle(time.Hour)
	first.mu.Lock()
	first.LastUserActivity = time.Now().Add(-2 * time.Hour)
	first.mu.Unlock()
	f.send("message after idle reset")
	f.output("reply:ok")
	if id, history := f.history(); id == firstID || len(history) != 2 {
		t.Fatalf("desktop did not follow the configured idle rotation: %s, %v", id, history)
	}

	if !channel.Busy() || channel.HistoryLen() != 1 || len(channelPlatform.getSent()) != 0 {
		t.Fatal("desktop chat modified or sent output to the channel")
	}
	for len(roleEvents) != 0 {
		ev := <-roleEvents
		if ev.SessionKey == desktopChatKey && ev.Text != "" {
			t.Fatal("desktop text escaped on the role status stream")
		}
	}
}

func TestDesktopChatKeepsToolDiagnosticsOutOfReplies(t *testing.T) {
	for _, tt := range []struct {
		name   string
		result Event
		want   string
	}{
		{"recovered", Event{Type: EventResult, Content: "The file was found.", Done: true}, "The file was found."},
		{"failed", Event{Type: EventError, Error: errors.New("PRIVATE_BACKEND_DIAGNOSTIC"), Content: "PRIVATE_PARTIAL_OUTPUT"}, "Desktop chat could not finish."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env := newCUJEnv(t)
			env.engine.SetDisplayConfig(DisplayCfg{Mode: "full", ThinkingMessages: true, ToolMessages: true})
			env.agent.nextSessionEvents = []Event{
				{Type: EventThinking, Content: "PRIVATE_THOUGHT"},
				{Type: EventToolUse, ToolName: "Bash", ToolInput: "PRIVATE_TOOL_INPUT"},
				{Type: EventToolResult, ToolName: "Bash", ToolResult: "PRIVATE_TOOL_ERROR", ToolStatus: "failed"},
				tt.result,
			}
			f := newDesktopChatFixture(t, env.engine)
			f.send("Where is the file?")
			output := f.output(tt.want)
			if len(output) != 1 || strings.Contains(output[0], "PRIVATE_") {
				t.Fatalf("desktop chat forwarded tool or error details: %q", output)
			}
		})
	}
}

func TestDesktopChatDispatchesToAnEligibleWorkspace(t *testing.T) {
	if _, err := FindPython(); err != nil {
		t.Skip(err)
	}
	env := newCUJEnv(t)
	guild := newWorkspaceGuild()
	guild.channels[2].ActiveKnown, guild.channels[2].Active = true, 1
	guild.channels = append(guild.channels, TeamChannel{
		ID: "208", Name: "工作区2", ParentID: "catB", OwnerKnown: true, Owner: "200",
	})
	lead := newWorkspaceLead(t, guild, t.TempDir())
	lead.teamWS = newTeamWorkspaces()
	lead.sessions.GetOrCreateActive("discord:100:test")

	path := filepath.Join(lead.dataDir, "collaboration", "runtime", "lead", "ws-handoff")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
assert sys.argv[1:] == ["--desktop"]
request = json.load(sys.stdin)
assert request["eligible"] == ["205"], request
assert os.environ["CC_SESSION_KEY"] == "discord:100"
with Path("desktop-dispatch.jsonl").open("a", encoding="utf-8") as journal:
    journal.write(json.dumps(request) + "\n")
print('DESKTOP_HANDOFF_RECEIPT {"board":46,"workspace":"Workspace 5"}')
`), 0o700); err != nil {
		t.Fatal(err)
	}
	f := newDesktopChatFixture(t, env.engine)
	f.api.RegisterEngine(lead.name, lead)
	env.agent.nextSessionEvents = []Event{{Type: EventResult, Content: desktopHandoffMarker, Done: true}}
	f.send("Investigate the Windows build failure")
	want := "Task #46 is queued in Workspace 5."
	f.output(want)
	_, history := f.history()
	if len(history) != 2 || !strings.Contains(history[1].Content, want) {
		t.Fatalf("desktop history contains an unresolved routing signal: %+v", history)
	}
	lead.sessions.GetOrCreateActive("discord:200:test")
	session := env.engine.sessions.FindByID(env.engine.sessions.ActiveSessionID(desktopChatKey))
	request := desktopHandoffRequest{ID: "pending-id", Text: "Check the other fixture"}
	if got := f.api.desktopHandoffReply(context.Background(), env.engine, session, request, desktopHandoffMarker); !strings.Contains(got, "Which team channel") {
		t.Fatalf("multiple team channels = %q", got)
	}
	choice := desktopHandoffRequest{ID: "choice-id", Text: "discord:100"}
	if got := f.api.desktopHandoffReply(context.Background(), env.engine, session, choice, "Okay"); !strings.Contains(got, want) {
		t.Fatalf("dispatch after choosing the channel = %q", got)
	}
	if got := f.api.desktopHandoffReply(context.Background(), env.engine, session, choice, desktopHandoffMarker); !strings.Contains(got, "No desktop task") {
		t.Fatalf("repeated choice = %q", got)
	}
	data, err := os.ReadFile(filepath.Join(lead.dataDir, "desktop-dispatch.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two dispatches, got %d", len(lines))
	}
	for i, expected := range []string{"Investigate the Windows build failure", request.Text} {
		var dispatch struct {
			Origin desktopHandoffOrigin `json:"origin"`
			Text   string               `json:"text"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &dispatch); err != nil {
			t.Fatal(err)
		}
		if dispatch.Text != expected || dispatch.Origin.Project != env.engine.name || dispatch.Origin.Session != session.ID {
			t.Fatalf("wrong desktop task origin or text: %+v", dispatch)
		}
	}
	guild.mu.Lock()
	guild.channels[3].ActiveKnown, guild.channels[3].Active = true, 1
	guild.mu.Unlock()
	if got := f.api.dispatchDesktopHandoff(context.Background(), env.engine, session, request, "discord:100"); !strings.Contains(got, "No workspace") {
		t.Fatalf("full pool = %q", got)
	}
}

func TestDesktopChatReceivesWorkspaceExit(t *testing.T) {
	worker, _, _, item := heldFixture(t)
	env := newCUJEnv(t)
	f := newDesktopChatFixture(t, env.engine)
	f.api.RegisterEngine(worker.name, worker)
	session := env.engine.sessions.GetOrCreateActive(desktopChatKey)
	item.Desktop = &desktopHandoffOrigin{Project: env.engine.name, Session: session.ID, CreatedAt: session.CreatedAt.UnixNano()}
	writeReviewBoard(t, worker, *item)
	if err := worker.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "Test report", item.ID); err != nil {
		t.Fatal(err)
	}
	report := "[report] #46 背景：你让我查测试。\n测试通过。\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：\n```\nok\n```"
	exit := func(kind string) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"project": worker.name, "session_key": exitWSKey, "kind": kind, "text": report})
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		f.api.handleTeamWorkspaceExit(out, httptest.NewRequest(http.MethodPost, "/team/workspace/exit", strings.NewReader(string(payload))))
		return out
	}
	for range 2 {
		if out := exit("batch"); out.Code != http.StatusOK {
			t.Fatalf("batch workspace exit = %d %s", out.Code, out.Body)
		}
	}
	batch := f.output("Task #46 · Progress\n测试通过。")[0]
	_, history := f.history()
	if len(history) != 1 || history[0].Content != batch || history[0].WorkspaceReport == nil || history[0].WorkspaceReport.Body != report {
		t.Fatalf("expected one concise batch with its full report: %+v", history)
	}
	if out := exit("report"); out.Code != http.StatusOK {
		t.Fatalf("workspace exit = %d %s", out.Code, out.Body)
	}
	reply := f.output("Task #46 · Awaiting review\n测试通过。")[0]
	_, history = f.history()
	if len(history) != 2 || history[1].Content != reply || history[1].WorkspaceReport == nil || history[1].WorkspaceReport.Body != report {
		t.Fatalf("expected the same concise reply and the original report in desktop history: %+v", history)
	}
	if out := exit("report"); out.Code != http.StatusConflict {
		t.Fatalf("duplicate workspace exit = %d %s", out.Code, out.Body)
	}
	_, history = f.history()
	if len(history) != 2 {
		t.Fatalf("duplicate report in desktop history: %+v", history)
	}
}

func TestDesktopChatProjectsLegacyWorkspaceReports(t *testing.T) {
	env := newCUJEnv(t)
	f := newDesktopChatFixture(t, env.engine)
	session := env.engine.sessions.GetOrCreateActive(desktopChatKey)
	report := desktopWorkspaceReport{Task: 12, Kind: exitKindFailed, Body: "[report] #12 背景：检查构建。\n签名证书已过期。"}
	legacy := report.legacyTitle(true) + "\n\n" + report.Body
	session.AddHistory("assistant", legacy)
	session.AddHistory("assistant", "An ordinary message about task #12.\n\nExtra context.")
	_, history := f.history()
	if len(history) != 2 || history[0].Content != "任务 #12 · 失败\n签名证书已过期。" ||
		history[0].WorkspaceReport == nil || *history[0].WorkspaceReport != report || history[1].WorkspaceReport != nil {
		t.Fatalf("unexpected legacy workspace history: %+v", history)
	}
	if session.GetHistory(2)[0].Content != legacy {
		t.Fatal("the history projection mutated the saved transcript")
	}
}

func TestDesktopChatQueuesAndHandlesPermissionThroughNormalChat(t *testing.T) {
	env := newCUJEnv(t)
	// The first turn waits for a real user response. Subsequent chat input can
	// go through the same ingress concurrently with the permission prompt.
	env.agent.nextSessionEvents = []Event{
		{Type: EventPermissionRequest, RequestID: "fixture", ToolName: "Write", ToolInput: "test file"},
		{Type: EventResult, Content: "approved result", Done: true},
	}
	f := newDesktopChatFixture(t, env.engine)
	f.send("write a file")
	f.output("Write")
	f.send("allow")
	f.output("approved result")

	// Keep another model turn running while a follow-up enters the usual queue.
	_, e, agent, _, _ := inputFixture(t)
	q := newDesktopChatFixture(t, e)
	q.send("first message")
	inputPrompt(t, agent)
	q.send("queued message")
	q.output(e.i18n.T(MsgMessageQueued))
	inputDone(agent, "first reply")
	q.output("first reply")
	if prompt := inputPrompt(t, agent); !strings.Contains(prompt, "queued message") {
		t.Fatalf("wrong prompt drained from normal queue: %q", prompt)
	}
	inputDone(agent, "queued reply")
	q.output("queued reply")
}
