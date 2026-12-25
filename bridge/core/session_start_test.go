package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

type writerConflictAgent struct {
	stubAgent
	starts []string
}

type forkedSession struct {
	*cujAgentSession
	id, source string
}

func (s *forkedSession) CurrentSessionID() string { return s.id }
func (s *forkedSession) ForkedFrom() string       { return s.source }

func (a *writerConflictAgent) StartSession(ctx context.Context, id string) (AgentSession, error) {
	a.starts = append(a.starts, id)
	settings, _ := SessionSettingsFromContext(ctx)
	s := &forkedSession{cujAgentSession: newCUJAgentSession(), id: id}
	switch id {
	case "":
		s.id, s.reply = "original", "first answer"
	case "original":
		if !settings.RetryWriterConflict {
			return nil, errors.New("thread already has an active writer")
		}
		s.source, s.id, s.reply = id, "branch", "continued answer"
	case "branch":
		s.reply = "resumed answer"
	}
	return s, nil
}

func TestCUJ_WriterConflict_ResumeBranchAfterRestart(t *testing.T) {
	store := t.TempDir() + "/sessions.json"
	agent := &writerConflictAgent{}
	// Restart between messages so neither the live adapter nor in-memory
	// session state can supply the thread ID for the next turn.
	turn := func(question, answer string) {
		t.Helper()
		p := &stubPlatformEngine{n: "test"}
		e := NewEngine("test", agent, []Platform{p}, store, LangChinese)
		defer e.Stop()
		env := &cujEnv{t: t, engine: e, plat: p}
		key := env.userSends("alice", question)
		env.waitFor(answer, 4*time.Second, func() bool {
			return env.sentContains(answer) && !env.activeSession(key).Busy()
		})
		if env.sentContains("旧会话恢复失败") {
			t.Fatalf("unexpected blank conversation notice: %v", p.getSent())
		}
	}
	turn("first question", "first answer")
	turn("continue please", "continued answer")
	turn("next question", "resumed answer")
	if got := strings.Join(agent.starts, ","); got != ",original,original,branch" {
		t.Fatalf("want one new thread, original attempt and retry, then branch resume, got %q", got)
	}
	history := NewSessionManager(store).GetOrCreateActive("test:alice").GetHistory(0)
	want := []string{"first question", "first answer", "continue please", "continued answer", "next question", "resumed answer"}
	if len(history) != len(want) {
		t.Fatalf("missing or duplicate turns: %+v", history)
	}
	for i, message := range history {
		if !strings.HasSuffix(message.Content, want[i]) {
			t.Fatalf("history[%d] = %q, want %q", i, message.Content, want[i])
		}
	}
}

func TestWriterConflictForkMaintainsHistoryWithoutGrants(t *testing.T) {
	const key = "test:room"
	agent := &writerConflictAgent{}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, "", LangChinese)
	t.Cleanup(func() { e.Stop() })
	session := e.sessions.GetOrCreateActive(key)
	session.SetAgentSessionID("original", agent.Name())
	old := &inputTestSession{id: "original"}
	state := &interactiveState{agentSession: old}
	beginContextDelivery(e, session, state, agent, key, "a", "a", "work")
	session.takeOnce("rules", "already sent")
	session.confirmContextDelivery(state, old)
	session.setApproveAll(effectiveApproveAllMode(agent, ""), "")

	state = e.getOrCreateInteractiveStateWith(key, p, "ctx", session, e.sessions, nil, "")
	if strings.Join(agent.starts, ",") != "original,original" || session.GetAgentSessionID() != "branch" {
		t.Fatalf("starts=%v bound=%s", agent.starts, session.GetAgentSessionID())
	}
	if state.modelSettings.RetryWriterConflict || state.approveAll || session.approveAll || state.resumeStartFailed || session.HandoffFrom != "" {
		t.Fatal("fork retained retry or permission state, or triggered a fresh handoff")
	}
	beginContextDelivery(e, session, state, agent, key, "a", "a", "work")
	if !session.TurnCtx.delivery.continuous || session.takeOnce("rules", "already sent") {
		t.Fatal("native fork replayed standing instructions")
	}
}

func TestSessionStartReportsActualResume(t *testing.T) {
	for _, tc := range []struct {
		name   string
		id     string
		err    error
		resume bool
		notice string
	}{
		{name: "fresh"},
		{name: "resumed", id: "old-session-id", resume: true},
		{name: "failed resume", id: "old-session-id", err: errors.New("saved session unavailable"), notice: "⚠️"},
		{name: "permissions changed", id: "old-session-id", err: fmt.Errorf("preset mismatch: %w", ErrSessionPermissionChanged), notice: "权限设置已更改"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &syncBuf{}
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			agent := &stubStartSessionAgent{}
			if tc.err != nil {
				agent.failIDs = map[string]error{tc.id: tc.err}
			}
			p := &stubPlatformEngine{n: "test"}
			e := NewEngine("test", agent, []Platform{p}, "", LangChinese)
			t.Cleanup(func() { e.Stop() })
			var started HookEvent
			synchronous := false
			hooks := NewHookManager("test", []HookConfig{{Event: string(HookEventSessionStarted), Type: "http", URL: "http://hooks.invalid/session", Async: &synchronous}}, "", "", "")
			hooks.client.Transport = balanceTransport(func(r *http.Request) (*http.Response, error) {
				if err := json.NewDecoder(r.Body).Decode(&started); err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
			})
			e.SetHooks(hooks)
			session := e.sessions.GetOrCreateActive("test:start")
			session.SetAgentSessionID(tc.id, agent.Name())
			state := e.getOrCreateInteractiveStateWith("test:start", p, "ctx", session, e.sessions, nil, "")
			if state.agentSession == nil {
				t.Fatal("session did not start")
			}
			if got, ok := started.Extra["is_resume"].(bool); !ok || got != tc.resume {
				t.Fatalf("incorrect session.started resume flag: %+v", started)
			}
			if tc.notice != "" {
				waitFor(t, "startup notice", func() bool { return strings.Contains(joined(p), tc.notice) })
			}
			if errors.Is(tc.err, ErrSessionPermissionChanged) && strings.Contains(logs.String(), "level=ERROR") {
				t.Fatalf("expected permission change logged as error: %s", logs.String())
			}
			for _, line := range strings.Split(logs.String(), "\n") {
				if strings.Contains(line, `msg="session spawned"`) {
					if !strings.Contains(line, fmt.Sprintf("is_resume=%t", tc.resume)) {
						t.Fatalf("incorrect resume flag: %s", line)
					}
					return
				}
			}
			t.Fatal("missing session spawned log")
		})
	}
}
