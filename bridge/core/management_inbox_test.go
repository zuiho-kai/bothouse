package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
	"github.com/chenhg5/cc-connect/tests/testutil"
)

type inboxNamedPlatform struct {
	stubPlatformEngine
	names             map[string]string
	answeredQuestions []int
}

func (p *inboxNamedPlatform) ResolveChannelName(id string) (string, error) { return p.names[id], nil }

type inboxAsyncNamedPlatform struct {
	*stubPlatformEngine
	names        map[string]string
	resolveCalls int
}

func (p *inboxAsyncNamedPlatform) SetLifecycleHandler(PlatformLifecycleHandler) {}

func (p *inboxAsyncNamedPlatform) ResolveChannelName(id string) (string, error) {
	p.resolveCalls++
	return p.names[id], nil
}

func (p *inboxNamedPlatform) QuestionAnswered(_ context.Context, _ any, index int) {
	p.answeredQuestions = append(p.answeredQuestions, index)
}

type inboxFixture struct {
	t       *testing.T
	e       *Engine
	p       *inboxNamedPlatform
	session *incidentPermissionSession
	handler http.Handler
}

func newInboxFixture(t *testing.T) *inboxFixture {
	t.Helper()
	testutil.SetHome(t, t.TempDir())
	p := &inboxNamedPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}, names: map[string]string{"chat1": "秘书", "chat2": "后宅"}}
	e := newTestEngine()
	e.name = "maomao"
	e.platforms = []Platform{p}
	e.dataDir = t.TempDir()
	e.SetTeam(t.TempDir(), "橘", false)
	m := NewManagementServer(0, "inbox-test-token", nil)
	m.RegisterEngine("maomao", e)
	return &inboxFixture{t: t, e: e, p: p, session: &incidentPermissionSession{}, handler: m.buildHandler(http.NewServeMux())}
}

// askRow puts board item id on the board, paused on a question the lead passed to the user.
func (f *inboxFixture) askRow(id int, title, text, chat string) {
	f.t.Helper()
	row := map[string]any{"id": id, "what": "做收件箱", "short": "收件箱", "status": "等你看", "who": "龙娘",
		"chat": chat, "paused": "11-30 23:00", "pause_why": "等用户定：" + title, "wait_kind": "user",
		"ask": map[string]string{"title": title, "to": "user", "kind": "方向"}}
	b, _ := json.Marshal(row)
	path := filepath.Join(f.e.team.dir, team.TaskBoardFile)
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	fh.Write(append(b, '\n'))
	fh.Close()
	if err := os.MkdirAll(filepath.Join(f.e.team.dir, "asks"), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.e.team.dir, "asks", jsonInt(id)+".md"), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func jsonInt(n int) string { b, _ := json.Marshal(n); return string(b) }

// permission blocks a turn in key on a Bash permission prompt.
func (f *inboxFixture) permission(key, approval string) *pendingPermission {
	pp := &pendingPermission{ApprovalID: approval, RequestID: "req-" + approval, ToolName: "Bash", InputPreview: "rm -rf build", Resolved: make(chan struct{})}
	f.e.interactiveMu.Lock()
	f.e.interactiveStates[key] = &interactiveState{agentSession: f.session, platform: f.p, replyCtx: key, pending: pp}
	f.e.interactiveMu.Unlock()
	return pp
}

func (f *inboxFixture) do(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer inbox-test-token")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *inboxFixture) list() []inboxItem {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/team/inbox", "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("GET inbox: %d %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct{ Items []inboxItem }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		f.t.Fatal(err)
	}
	return env.Data.Items
}

func TestInboxListsUserAsksAndPermissionPrompts(t *testing.T) {
	f := newInboxFixture(t)
	f.askRow(41, "走 A 还是走 B", "问题：走 A 还是走 B\n选项与推荐：\n- A\n- B\n推荐：B", "discord:chat1")
	// a question still with the lead, and a row in work: neither waits on the user
	lead := map[string]any{"id": 42, "what": "x", "status": "等主角色", "paused": "x", "wait_kind": "user", "ask": map[string]string{"title": "q", "to": "lead"}}
	b, _ := json.Marshal(lead)
	fh, _ := os.OpenFile(filepath.Join(f.e.team.dir, team.TaskBoardFile), os.O_APPEND|os.O_WRONLY, 0o600)
	fh.Write(append(b, '\n'))
	fh.WriteString(`{"id":43,"what":"y","status":"在做","wait_kind":""}` + "\n")
	fh.Close()
	f.permission("discord:chat2:u1", "appr1")

	items := f.list()
	if len(items) != 2 {
		t.Fatalf("items = %+v, want the user ask and the prompt", items)
	}
	ask, perm := items[0], items[1]
	if ask.ID != "ask:41" || ask.Kind != "ask" || ask.ChannelName != "#秘书" || !strings.Contains(ask.Text, "推荐：B") || !strings.Contains(ask.Title, "走 A 还是走 B") {
		t.Errorf("ask row = %+v", ask)
	}
	if perm.ID != "perm:appr1" || perm.Kind != "permission" || perm.ChannelName != "#后宅" || perm.Title != "Bash" || perm.Text != "rm -rf build" {
		t.Errorf("permission row = %+v", perm)
	}
}

func TestInboxApproveGoesThroughThePermissionPath(t *testing.T) {
	f := newInboxFixture(t)
	pp := f.permission("discord:chat2:u1", "appr1")
	if rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"perm:appr1","decision":"allow"}`); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-pp.Resolved:
	case <-time.After(time.Second):
		t.Fatal("the blocked turn was not released")
	}
	if n := f.session.calls.Load(); n != 1 {
		t.Errorf("RespondPermission calls = %d, want 1", n)
	}
	if len(f.p.getSent()) == 0 {
		t.Error("the channel got no acknowledgement")
	}
	if items := f.list(); len(items) != 0 {
		t.Errorf("approved prompt still listed: %+v", items)
	}
	// a second click answers nothing
	if rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"perm:appr1","decision":"allow"}`); rec.Code != http.StatusConflict {
		t.Errorf("second approve: %d, want 409", rec.Code)
	}
	if n := f.session.calls.Load(); n != 1 {
		t.Errorf("RespondPermission calls after the second click = %d, want 1", n)
	}
}

func TestInboxRejectsBadDecision(t *testing.T) {
	f := newInboxFixture(t)
	f.permission("discord:chat2:u1", "appr1")
	if rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"perm:appr1","decision":"maybe"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad decision: %d, want 400", rec.Code)
	}
	if rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"ask:41","answer":"  "}`); rec.Code != http.StatusBadRequest {
		t.Errorf("empty answer: %d, want 400", rec.Code)
	}
}

func TestInboxQuestionChoiceResolvesTheChannelCard(t *testing.T) {
	f := newInboxFixture(t)
	pp := f.permission("discord:chat2:u1", "question1")
	pp.Questions = []UserQuestion{{Question: "Which style?", Options: []UserQuestionOption{{Label: "Casual", Description: "Friendly tone"}}}}
	items := f.list()
	if len(items) != 1 || items[0].Question == nil || items[0].Question.Options[0].Label != "Casual" {
		t.Fatalf("inbox must expose structured choices: %+v", items)
	}
	rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"perm:question1","answer":"askq:0:1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body.String())
	}
	if len(f.p.answeredQuestions) != 1 || f.p.answeredQuestions[0] != 0 {
		t.Fatalf("channel card updates = %v, want [0]", f.p.answeredQuestions)
	}
	if remaining := f.list(); len(remaining) != 0 {
		t.Fatalf("answered question still pending: %+v", remaining)
	}
}

// The answer goes the way a reply in the chat channel goes: the forwarded ask is taken and the
// task handed to a workspace again with th again --user <id> <answer>.
func TestInboxAnswerResumesTheAskedTask(t *testing.T) {
	f := newInboxFixture(t)
	f.askRow(41, "走 A 还是走 B", "问题：走 A 还是走 B", "discord:chat1")
	f.e.putAsk(&teamAsk{ID: "ask-0000abcd", Platform: "discord", Workspace: "ws1", Parent: "chat1", SessionKey: "discord:ws1:u1", Board: 41, Bot: "龙娘", At: time.Now()})
	argsFile := filepath.Join(f.e.dataDir, "th.args")
	bin := filepath.Join(f.e.dataDir, "collaboration", "runtime", "lead", "th")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+argsFile+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"ask:41","answer":"走 B"}`); rec.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("th not run: %v", err)
	}
	if string(got) != "again\n--user\n41\n走 B\n" {
		t.Errorf("th args = %q", got)
	}
	if askForBoard(f.e, 41) != nil {
		t.Error("the forwarded ask is still open after the answer")
	}
	// the board row still says paused until the workspace's turn updates it: the inbox drops it anyway
	if items := f.list(); len(items) != 0 {
		t.Errorf("answered row still listed: %+v", items)
	}
	if rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"ask:41","answer":"走 B"}`); rec.Code != http.StatusConflict {
		t.Errorf("second answer: %d, want 409", rec.Code)
	}
}

func TestInboxAnswerToAnAnsweredAskConflicts(t *testing.T) {
	f := newInboxFixture(t)
	if rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", `{"id":"ask:99","answer":"好"}`); rec.Code != http.StatusConflict {
		t.Errorf("answer to a missing row: %d, want 409", rec.Code)
	}
}

func TestInboxAnswerMatchesCurrentQuestion(t *testing.T) {
	for _, answer := range []string{"Casual", "askq:0:1"} {
		t.Run(answer, func(t *testing.T) {
			f := newInboxFixture(t)
			pp := f.permission("discord:chat2:u1", "q")
			pp.Questions = []UserQuestion{{Question: "Style?", Options: []UserQuestionOption{{Label: "Casual"}}}, {Question: "Size?"}}
			post := func(item inboxItem, answer string, want int) {
				t.Helper()
				body, _ := json.Marshal(map[string]any{"id": item.ID, "question_index": item.QuestionIndex, "answer": answer})
				rec := f.do(http.MethodPost, "/api/v1/team/inbox/answer", string(body))
				if rec.Code != want {
					t.Errorf("question %d: got %d, want %d; answers: %v", item.QuestionIndex, rec.Code, want, pp.Answers)
				}
			}
			first := f.list()[0]
			post(first, answer, http.StatusOK)
			post(first, answer, http.StatusConflict)
			items := f.list()
			if len(items) != 1 || items[0].QuestionIndex != 1 || f.session.calls.Load() != 0 {
				t.Fatal("second question must remain pending")
			}
			post(items[0], "Large", http.StatusOK)
			if pp.Answers[1] != "Large" || f.session.calls.Load() != 1 || len(f.list()) != 0 {
				t.Fatalf("unexpected final answers: %v", pp.Answers)
			}
		})
	}
}

func TestInboxChannelNameWaitsForAsyncPlatformReady(t *testing.T) {
	f := newInboxFixture(t)
	p := &inboxAsyncNamedPlatform{
		stubPlatformEngine: &stubPlatformEngine{n: "discord"},
		names:              map[string]string{"chat1": "inbox"},
	}
	f.e.platforms = []Platform{p}

	if got := inboxChannelName(f.e, "discord:chat1"); got != "chat1" {
		t.Fatalf("channel name before ready = %q, want channel id", got)
	}
	if p.resolveCalls != 0 {
		t.Fatalf("resolver calls before ready = %d, want 0", p.resolveCalls)
	}

	f.e.markPlatformReady(p)
	if got := inboxChannelName(f.e, "discord:chat1"); got != "#inbox" {
		t.Fatalf("channel name after ready = %q, want resolved name", got)
	}
	if p.resolveCalls != 1 {
		t.Fatalf("resolver calls after ready = %d, want 1", p.resolveCalls)
	}
}

func TestInboxBadgeCountsOnlyActionableAndSeenPersists(t *testing.T) {
	f := newInboxFixture(t)
	f.askRow(81, "等用户", "问题：等用户", "discord:chat1")
	f.permission("discord:chat2:u1", "appr81")
	now := time.Now()
	for _, rec := range []*pendingReport{
		{Key: "result81", Held: true, Board: 81, Platform: "discord", Chat: "chat1", Body: "成果", Verdict: "通过", CreatedAt: now, DeliveredAt: now},
		{Key: "exc81", Held: true, Board: 81, Platform: "discord", Chat: "chat1", Exception: "acceptance_timeout", CreatedAt: now},
	} {
		if retained, err := f.e.rememberReportErr(rec); err != nil || !retained {
			t.Fatalf("report %s not saved: %v", rec.Key, err)
		}
	}
	type inboxEnvelope struct {
		Data struct {
			Items          []inboxItem `json:"items"`
			PendingCount   int         `json:"pending_count"`
			ExceptionCount int         `json:"exception_count"`
			BadgeCount     int         `json:"badge_count"`
		}
	}
	read := func(h http.Handler) inboxEnvelope {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/team/inbox", nil)
		req.Header.Set("Authorization", "Bearer inbox-test-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET inbox: %d %s", rec.Code, rec.Body.String())
		}
		var env inboxEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env
	}
	env := read(f.handler)
	if len(env.Data.Items) != 4 || env.Data.PendingCount != 2 || env.Data.ExceptionCount != 1 || env.Data.BadgeCount != 3 {
		t.Fatalf("initial inbox counts = items %d, pending %d, exceptions %d, badge %d; want 4/2/1/3",
			len(env.Data.Items), env.Data.PendingCount, env.Data.ExceptionCount, env.Data.BadgeCount)
	}
	if seen := f.do(http.MethodPost, "/api/v1/team/inbox/seen", `{}`); seen.Code != http.StatusOK {
		t.Fatalf("mark seen: %d %s", seen.Code, seen.Body.String())
	}
	env = read(f.handler)
	if env.Data.BadgeCount != 0 || env.Data.PendingCount != 2 || env.Data.ExceptionCount != 1 {
		t.Fatalf("after seeing: pending %d, exceptions %d, badge %d; want 2/1/0",
			env.Data.PendingCount, env.Data.ExceptionCount, env.Data.BadgeCount)
	}
	// A restarted management server still reads the saved marks from the team directory.
	restarted := NewManagementServer(0, "inbox-test-token", nil)
	restarted.RegisterEngine("maomao", f.e)
	restartedHandler := restarted.buildHandler(http.NewServeMux())
	if env = read(restartedHandler); env.Data.BadgeCount != 0 {
		t.Fatalf("badge came back after restart: %d", env.Data.BadgeCount)
	}
	f.askRow(82, "又来一个", "问题：再来", "discord:chat1")
	if env = read(restartedHandler); env.Data.BadgeCount != 1 || env.Data.PendingCount != 3 {
		t.Fatalf("new ask did not raise badge: pending %d, badge %d", env.Data.PendingCount, env.Data.BadgeCount)
	}
}
