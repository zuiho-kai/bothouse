package core

import (
	"encoding/json"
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

func (f desktopChatFixture) output(want string) {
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
			if strings.Contains(event.Text, want) {
				return
			}
			got = append(got, event.Text)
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
