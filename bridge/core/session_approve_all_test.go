package core

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type approveAllTestSession struct {
	id       string
	events   chan Event
	closed   atomic.Bool
	liveMode bool
	onSend   func(s *approveAllTestSession)

	mu            sync.Mutex
	permResponses []PermissionResult
}

func (s *approveAllTestSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	if s.onSend != nil {
		s.onSend(s)
	}
	return nil
}

func (s *approveAllTestSession) RespondPermission(_ string, res PermissionResult) error {
	s.mu.Lock()
	s.permResponses = append(s.permResponses, res)
	s.mu.Unlock()
	return nil
}

func (s *approveAllTestSession) Events() <-chan Event     { return s.events }
func (s *approveAllTestSession) CurrentSessionID() string { return s.id }
func (s *approveAllTestSession) Alive() bool              { return !s.closed.Load() }
func (s *approveAllTestSession) SetLiveMode(string) bool  { return s.liveMode }
func (s *approveAllTestSession) Close() error {
	s.closed.Store(true)
	return nil
}

func (s *approveAllTestSession) responses() []PermissionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]PermissionResult(nil), s.permResponses...)
}

type approveAllTestAgent struct {
	mu        sync.Mutex
	mode      string
	home      string
	forkID    bool
	failRes   bool
	failFresh int
	liveMode  bool
	listed    []AgentSessionInfo
	starts    []string
	sessions  []*approveAllTestSession
	onSend    func(turn int, s *approveAllTestSession)
}

func (a *approveAllTestAgent) Name() string { return "approve-all-test" }
func (a *approveAllTestAgent) GetMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mode
}
func (a *approveAllTestAgent) SetMode(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mode = mode
}
func (a *approveAllTestAgent) PermissionModes() []PermissionModeInfo {
	return []PermissionModeInfo{{Key: "default"}, {Key: "plan"}, {Key: "yolo"}}
}
func (a *approveAllTestAgent) SupportsStrictResume() bool { return true }
func (a *approveAllTestAgent) StartSessionStrict(ctx context.Context, id string) (AgentSession, error) {
	return a.StartSession(ctx, id)
}
func (a *approveAllTestAgent) AccountHome() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.home
}
func (a *approveAllTestAgent) SetAccountHome(dir string) {
	a.mu.Lock()
	a.home = dir
	a.mu.Unlock()
}
func (a *approveAllTestAgent) AccountHomeOption() string { return "account_home" }
func (a *approveAllTestAgent) StartSession(_ context.Context, id string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id != "" && a.failRes {
		return nil, context.DeadlineExceeded
	}
	if id == "" && a.failFresh > 0 {
		a.failFresh--
		return nil, context.DeadlineExceeded
	}
	turn := len(a.starts) + 1
	a.starts = append(a.starts, id)
	sid := id
	if sid == "" || a.forkID {
		sid = "conv-" + string(rune('0'+turn))
	}
	onSend := a.onSend
	s := &approveAllTestSession{id: sid, events: make(chan Event, 8), liveMode: a.liveMode}
	s.onSend = func(sess *approveAllTestSession) {
		if onSend != nil {
			onSend(turn, sess)
		}
	}
	a.sessions = append(a.sessions, s)
	return s, nil
}
func (a *approveAllTestAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	seen := make(map[string]bool, len(a.sessions)+len(a.listed))
	out := make([]AgentSessionInfo, 0, len(a.sessions)+len(a.listed))
	for _, info := range a.listed {
		if info.ID != "" && !seen[info.ID] {
			seen[info.ID] = true
			out = append(out, info)
		}
	}
	for _, s := range a.sessions {
		if s.id != "" && !seen[s.id] {
			seen[s.id] = true
			out = append(out, AgentSessionInfo{ID: s.id, Summary: s.id})
		}
	}
	return out, nil
}
func (a *approveAllTestAgent) Stop() error { return nil }

func newApproveAllTestEngine(t *testing.T, agent *approveAllTestAgent) (*Engine, *stubPlatformEngine) {
	t.Helper()
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	return e, p
}

func waitForPendingPermission(t *testing.T, e *Engine, key string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, pending := e.lookupPending(key); pending != nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for pending permission on %s", key)
}

func runApproveAllTurn(t *testing.T, e *Engine, p Platform, agent Agent, key, content string) <-chan struct{} {
	t.Helper()
	sess := e.sessions.GetOrCreateActive(key)
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.processInteractiveMessageWith(p, &Message{
			Platform: "test", SessionKey: key, UserID: "u1", UserName: "U", Content: content, ReplyCtx: "ctx",
		}, sess, agent, e.sessions, key, "", "")
	}()
	return done
}

func waitTurnDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not finish")
	}
}

func TestSessionApproveAll_PersistsAcrossTurnEndClose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		forkID bool
	}{
		{name: "same_session_id", forkID: false},
		{name: "forked_session_id", forkID: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := &approveAllTestAgent{mode: "default", forkID: tc.forkID}
			agent.onSend = func(turn int, s *approveAllTestSession) {
				s.events <- Event{
					Type:         EventPermissionRequest,
					RequestID:    "req-bash",
					ToolName:     "Bash",
					ToolInput:    "echo hi",
					ToolInputRaw: map[string]any{"command": "echo hi"},
				}
				s.events <- Event{Type: EventResult, Content: "done", Done: true}
			}
			e, p := newApproveAllTestEngine(t, agent)
			key := "test:chat:u1"

			// Turn 1: user approves all for this session.
			done1 := runApproveAllTurn(t, e, p, agent, key, "first")
			waitForPendingPermission(t, e, key)
			if !e.handlePendingPermission(p, &Message{
				SessionKey:           key,
				UserID:               "u1",
				Content:              "allow all",
				ReplyCtx:             "ctx",
				IsPermissionResponse: true,
			}, "allow all", key) {
				t.Fatal("handlePendingPermission returned false")
			}
			waitTurnDone(t, done1)
			waitForInteractiveStateRemoved(t, e, key)

			// Turn 2: resumable agent starts a new process for the same conversation.
			done2 := runApproveAllTurn(t, e, p, agent, key, "second")
			waitTurnDone(t, done2)
			waitForInteractiveStateRemoved(t, e, key)

			agent.mu.Lock()
			s2 := agent.sessions[1]
			agent.mu.Unlock()
			res := s2.responses()
			if len(res) != 1 || res[0].Behavior != "allow" {
				t.Fatalf("turn 2 permission responses = %+v, want 1 auto-allow", res)
			}
		})
	}
}

func grantApproveAllAfterClose(t *testing.T, e *Engine, p Platform, agent *approveAllTestAgent, key string) *Session {
	t.Helper()
	sess := e.sessions.GetOrCreateActive(key)
	state1 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
	state1.mu.Lock()
	state1.pending = &pendingPermission{RequestID: "r1", ToolName: "Bash", Resolved: make(chan struct{})}
	state1.mu.Unlock()
	if !e.handlePendingPermission(p, &Message{SessionKey: key, Content: "allow all", ReplyCtx: "ctx", IsPermissionResponse: true}, "allow all", key) {
		t.Fatal("expected allow all to be handled")
	}
	e.cleanupInteractiveState(key, state1)
	if !sess.checkApproveAll(effectiveApproveAllMode(agent, ""), accountHomeOf(agent)) {
		t.Fatal("expected session approveAll to be stored across close before reset")
	}
	return sess
}

func TestSessionApproveAll_ClearsOnResetModeAndAccountChange(t *testing.T) {
	t.Run("cleared_session_id", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:clear"
		sess := grantApproveAllAfterClose(t, e, p, agent, key)

		sess.SetAgentSessionID("", agent.Name())
		state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		state2.mu.Lock()
		got := state2.approveAll
		state2.mu.Unlock()
		if got {
			t.Fatal("approveAll survived SetAgentSessionID(\"\")")
		}
	})

	t.Run("cmd_mode_idle_clear", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:cmdmode"
		sess := grantApproveAllAfterClose(t, e, p, agent, key)

		// Switching away and back while idle via /mode must clear the grant.
		e.cmdMode(p, &Message{SessionKey: key, ReplyCtx: "ctx"}, []string{"plan"})
		e.cmdMode(p, &Message{SessionKey: key, ReplyCtx: "ctx"}, []string{"default"})
		state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		state2.mu.Lock()
		got := state2.approveAll
		state2.mu.Unlock()
		if got {
			t.Fatal("approveAll survived idle /mode switch away and back")
		}
	})

	t.Run("always_ask_still_prompts_after_turn_end_close", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		agent.onSend = func(turn int, s *approveAllTestSession) {
			if turn == 1 {
				s.events <- Event{Type: EventPermissionRequest, RequestID: "req-bash", ToolName: "Bash", ToolInput: "echo hi"}
			} else {
				s.events <- Event{
					Type:      EventPermissionRequest,
					RequestID: "req-always",
					ToolName:  "bothouse_computer_click",
					ToolInput: "click",
					Metadata:  map[string]any{MetaAlwaysAskPermission: true},
				}
			}
			s.events <- Event{Type: EventResult, Content: "done", Done: true}
		}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:alwaysask"

		done1 := runApproveAllTurn(t, e, p, agent, key, "first")
		waitForPendingPermission(t, e, key)
		if !e.handlePendingPermission(p, &Message{SessionKey: key, UserID: "u1", Content: "allow all", ReplyCtx: "ctx", IsPermissionResponse: true}, "allow all", key) {
			t.Fatal("handlePendingPermission returned false")
		}
		waitTurnDone(t, done1)
		waitForInteractiveStateRemoved(t, e, key)

		done2 := runApproveAllTurn(t, e, p, agent, key, "second")
		waitForPendingPermission(t, e, key)
		if !e.handlePendingPermission(p, &Message{SessionKey: key, UserID: "u1", Content: "allow", ReplyCtx: "ctx", IsPermissionResponse: true}, "allow", key) {
			t.Fatal("expected always-ask permission to prompt")
		}
		waitTurnDone(t, done2)
		waitForInteractiveStateRemoved(t, e, key)
	})

	t.Run("mode_change", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:mode"
		sess := grantApproveAllAfterClose(t, e, p, agent, key)

		agent.SetMode("plan")
		state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		state2.mu.Lock()
		got := state2.approveAll
		state2.mu.Unlock()
		if got {
			t.Fatal("approveAll survived agent mode change")
		}
		// Switching back to default must not resurrect the cleared grant.
		e.cleanupInteractiveState(key, state2)
		agent.SetMode("default")
		state3 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		state3.mu.Lock()
		got = state3.approveAll
		state3.mu.Unlock()
		if got {
			t.Fatal("approveAll resurrected after switching mode back")
		}
	})

	t.Run("account_change", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default", home: "/acct-1"}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:acct"
		sess := grantApproveAllAfterClose(t, e, p, agent, key)

		agent.SetAccountHome("/acct-2")
		state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		state2.mu.Lock()
		got := state2.approveAll
		state2.mu.Unlock()
		if got {
			t.Fatal("approveAll survived account home change")
		}
	})

	t.Run("resume_fallback_fresh", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:fallback"
		sess := grantApproveAllAfterClose(t, e, p, agent, key)

		agent.mu.Lock()
		agent.failRes = true
		agent.mu.Unlock()
		state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		state2.mu.Lock()
		got := state2.approveAll
		state2.mu.Unlock()
		if got {
			t.Fatal("approveAll survived resume failure fallback to fresh session")
		}
	})

	t.Run("resume_fallback_failed_fresh_start_retry", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:fallback-retry"
		sess := grantApproveAllAfterClose(t, e, p, agent, key)

		agent.mu.Lock()
		agent.failRes = true
		agent.failFresh = 1
		agent.mu.Unlock()

		// Resume fails, clears the session grant, and the fresh fallback start also fails.
		failed := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		if failed.startErr == "" {
			t.Fatal("expected start failure on fallback fresh start")
		}
		if sess.GetAgentSessionID() != "" {
			t.Fatalf("expected cleared session ID after resume fallback, got %q", sess.GetAgentSessionID())
		}

		// Subsequent retry starts a brand-new session and must not inherit stale approveAll.
		state2 := e.getOrCreateInteractiveStateWith(key, p, "ctx", sess, e.sessions, nil, "")
		if state2.startErr != "" {
			t.Fatalf("retry start failed: %s", state2.startErr)
		}
		state2.mu.Lock()
		got := state2.approveAll
		state2.mu.Unlock()
		if got {
			t.Fatal("approveAll leaked from failed fresh start into subsequent session")
		}
	})

	t.Run("cmd_mode_revokes_inactive_session_after_switch", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, agent)
		key := "test:chat:switch-mode"
		sessA := grantApproveAllAfterClose(t, e, p, agent, key)

		// Switch to session B, toggle mode away and back, then return to session A.
		e.sessions.NewSession(key, "b")
		e.cmdMode(p, &Message{SessionKey: key, ReplyCtx: "ctx"}, []string{"plan"})
		e.cmdMode(p, &Message{SessionKey: key, ReplyCtx: "ctx"}, []string{"default"})
		if _, err := e.sessions.SwitchSession(key, sessA.ID); err != nil {
			t.Fatalf("SwitchSession(A): %v", err)
		}

		stateA := e.getOrCreateInteractiveStateWith(key, p, "ctx", sessA, e.sessions, nil, "")
		stateA.mu.Lock()
		got := stateA.approveAll
		stateA.mu.Unlock()
		if got {
			t.Fatal("session A approveAll survived mode change performed in session B")
		}
	})

	t.Run("cmd_mode_revokes_other_live_session_sharing_agent", func(t *testing.T) {
		agent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, agent)
		key1, key2 := "test:chat:live1", "test:chat:live2"

		sess1 := e.sessions.GetOrCreateActive(key1)
		state1 := e.getOrCreateInteractiveStateWith(key1, p, "ctx1", sess1, e.sessions, nil, "")
		state1.mu.Lock()
		state1.pending = &pendingPermission{RequestID: "r1", ToolName: "Bash", Resolved: make(chan struct{})}
		state1.mu.Unlock()
		if !e.handlePendingPermission(p, &Message{SessionKey: key1, Content: "allow all", ReplyCtx: "ctx1", IsPermissionResponse: true}, "allow all", key1) {
			t.Fatal("expected allow all to be handled")
		}

		e.cmdMode(p, &Message{SessionKey: key2, ReplyCtx: "ctx2"}, []string{"plan"})
		state1.mu.Lock()
		liveGot := state1.approveAll
		state1.mu.Unlock()
		if liveGot {
			t.Fatal("live session approveAll survived mode change on shared agent")
		}
		if sess1.checkApproveAll("default", "") {
			t.Fatal("saved session approveAll survived mode change on shared agent")
		}
	})

	t.Run("card_mode_revokes_other_sessions_live_and_idle", func(t *testing.T) {
		for _, liveMode := range []bool{false, true} {
			name := "idle"
			if liveMode {
				name = "live"
			}
			t.Run(name, func(t *testing.T) {
				agent := &approveAllTestAgent{mode: "default", liveMode: liveMode}
				e, p := newApproveAllTestEngine(t, agent)
				key := "test:chat:card-mode-" + name
				sessA := grantApproveAllAfterClose(t, e, p, agent, key)

				sessB := e.sessions.NewSession(key, "b")
				if liveMode {
					_ = e.getOrCreateInteractiveStateWith(key, p, "ctx", sessB, e.sessions, nil, "")
				}
				e.executeCardAction("/mode", "plan", key)
				e.executeCardAction("/mode", "default", key)
				if _, err := e.sessions.SwitchSession(key, sessA.ID); err != nil {
					t.Fatalf("SwitchSession(A): %v", err)
				}

				stateA := e.getOrCreateInteractiveStateWith(key, p, "ctx", sessA, e.sessions, nil, "")
				stateA.mu.Lock()
				got := stateA.approveAll
				stateA.mu.Unlock()
				if got {
					t.Fatalf("session A approveAll survived card /mode change (live=%v)", liveMode)
				}
			})
		}
	})

	t.Run("card_mode_revokes_workspace_live_session_grant", func(t *testing.T) {
		mainAgent := &approveAllTestAgent{mode: "default"}
		e, p := newApproveAllTestEngine(t, mainAgent)
		wsAgent := &approveAllTestAgent{mode: "default", liveMode: true}
		wsSessions := NewSessionManager(filepath.Join(t.TempDir(), "ws_sessions.json"))

		wsKey := "test:chat:card-mode-ws"
		wsSess := wsSessions.GetOrCreateActive(wsKey)
		wsSess.SetAgentSessionID("ws-conv-1", wsAgent.Name())
		wsSess.setApproveAll(effectiveApproveAllMode(wsAgent, ""), "")

		_ = e.getOrCreateInteractiveStateWith(wsKey, p, "ctx", wsSess, wsSessions, wsAgent, "")
		e.executeCardAction("/mode", "plan", wsKey)

		if wsSess.checkApproveAll("default", "") {
			t.Fatal("workspace session saved approveAll survived card /mode change")
		}
		resumed := e.getOrCreateInteractiveStateWith(wsKey, p, "ctx", wsSess, wsSessions, wsAgent, "")
		resumed.mu.Lock()
		got := resumed.approveAll
		resumed.mu.Unlock()
		if got {
			t.Fatal("workspace session approveAll restored on resume after card /mode change")
		}
	})

	t.Run("management_patch_mode_revokes_grants", func(t *testing.T) {
		_, ts, e := testManagementServer(t, "tok")
		agent := &approveAllTestAgent{mode: "default"}
		p := &stubPlatformEngine{n: "test"}
		e.agent = agent
		e.platforms = []Platform{p}

		idleKey, liveKey := "test:chat:mgmt-idle", "test:chat:mgmt-live"
		sessIdle := grantApproveAllAfterClose(t, e, p, agent, idleKey)

		sessLive := e.sessions.GetOrCreateActive(liveKey)
		stateLive := e.getOrCreateInteractiveStateWith(liveKey, p, "ctx", sessLive, e.sessions, nil, "")
		stateLive.mu.Lock()
		stateLive.pending = &pendingPermission{RequestID: "r1", ToolName: "Bash", Resolved: make(chan struct{})}
		stateLive.mu.Unlock()
		if !e.handlePendingPermission(p, &Message{SessionKey: liveKey, Content: "allow all", ReplyCtx: "ctx", IsPermissionResponse: true}, "allow all", liveKey) {
			t.Fatal("expected allow all to be handled")
		}

		if r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]string{"mode": "plan"}); !r.OK {
			t.Fatalf("mgmt patch plan failed: %+v", r)
		}
		if r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]string{"mode": "default"}); !r.OK {
			t.Fatalf("mgmt patch default failed: %+v", r)
		}

		stateLive.mu.Lock()
		liveGot := stateLive.approveAll
		stateLive.mu.Unlock()
		if liveGot {
			t.Fatal("live approveAll survived management mode patch")
		}
		stateIdle := e.getOrCreateInteractiveStateWith(idleKey, p, "ctx", sessIdle, e.sessions, nil, "")
		stateIdle.mu.Lock()
		idleGot := stateIdle.approveAll
		stateIdle.mu.Unlock()
		if idleGot {
			t.Fatal("idle session approveAll survived management mode patch away and back")
		}
	})

	t.Run("switch_account_home_revokes_main_and_workspace_grants", func(t *testing.T) {
		mainAgent := &approveAllTestAgent{mode: "default", home: "/acct-1"}
		e, p := newApproveAllTestEngine(t, mainAgent)
		mainKey := "test:chat:acct-main"
		mainSess := grantApproveAllAfterClose(t, e, p, mainAgent, mainKey)

		wsDir := t.TempDir()
		wsAgent := &approveAllTestAgent{mode: "default", home: "/acct-1"}
		wsSessions := NewSessionManager(filepath.Join(t.TempDir(), "ws_sessions.json"))
		e.workspacePool = newWorkspacePool(0)
		ws := e.workspacePool.GetOrCreate(wsDir)
		ws.agent = wsAgent
		ws.sessions = wsSessions

		wsKey := "test:chat:acct-ws"
		wsSess := wsSessions.GetOrCreateActive(wsKey)
		wsSess.SetAgentSessionID("ws-conv-1", wsAgent.Name())
		wsSess.setApproveAll(effectiveApproveAllMode(wsAgent, ""), "/acct-1")

		liveKey := "test:chat:acct-live"
		liveSess := e.sessions.GetOrCreateActive(liveKey)
		liveState := e.getOrCreateInteractiveStateWith(liveKey, p, "ctx", liveSess, e.sessions, nil, "")
		liveState.mu.Lock()
		liveState.pending = &pendingPermission{RequestID: "r1", ToolName: "Bash", Resolved: make(chan struct{})}
		liveState.mu.Unlock()
		if !e.handlePendingPermission(p, &Message{SessionKey: liveKey, Content: "allow all", ReplyCtx: "ctx", IsPermissionResponse: true}, "allow all", liveKey) {
			t.Fatal("expected allow all to be handled")
		}

		// No-op switch to the same home preserves grants.
		changed, err := switchAccountHome(e, "/acct-1", nil)
		if err != nil || changed {
			t.Fatalf("no-op switchAccountHome = (%v, %v), want (false, nil)", changed, err)
		}
		if !mainSess.checkApproveAll("default", "/acct-1") || !wsSess.checkApproveAll("default", "/acct-1") {
			t.Fatal("no-op account switch cleared grants")
		}

		// Switching away and back while idle/live must revoke main, live, and workspace grants.
		changed, err = switchAccountHome(e, "/acct-2", nil)
		if err != nil || !changed {
			t.Fatalf("switchAccountHome(/acct-2) = (%v, %v), want (true, nil)", changed, err)
		}
		changed, err = switchAccountHome(e, "/acct-1", nil)
		if err != nil || !changed {
			t.Fatalf("switchAccountHome(/acct-1) = (%v, %v), want (true, nil)", changed, err)
		}

		liveState.mu.Lock()
		liveGot := liveState.approveAll
		liveState.mu.Unlock()
		if liveGot {
			t.Fatal("live interactiveState approveAll survived account switch away and back")
		}
		mainState := e.getOrCreateInteractiveStateWith(mainKey, p, "ctx", mainSess, e.sessions, nil, "")
		mainState.mu.Lock()
		mainGot := mainState.approveAll
		mainState.mu.Unlock()
		if mainGot {
			t.Fatal("main session approveAll resurrected after account switch away and back")
		}
		if wsSess.checkApproveAll("default", "/acct-1") {
			t.Fatal("workspace session approveAll resurrected after account switch away and back")
		}
	})
}
