package core

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type syncTestSession struct {
	id          string
	modeAtStart string
	events      chan Event
	closed      atomic.Bool
	liveMode    bool
}

func (s *syncTestSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	s.events <- Event{Type: EventResult, Content: "ok:" + s.modeAtStart, Done: true}
	return nil
}
func (s *syncTestSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *syncTestSession) Events() <-chan Event                             { return s.events }
func (s *syncTestSession) CurrentSessionID() string                         { return s.id }
func (s *syncTestSession) Alive() bool                                      { return !s.closed.Load() }
func (s *syncTestSession) SetLiveMode(string) bool                          { return s.liveMode }
func (s *syncTestSession) Close() error {
	s.closed.Store(true)
	return nil
}

type syncTestAgent struct {
	mu           sync.Mutex
	name         string
	mode         string
	model        string
	providers    []ProviderConfig
	active       string
	strictResume bool
	liveMode     bool
	starts       []string
	startModes   []string
	sessions     []*syncTestSession
}

func (a *syncTestAgent) Name() string {
	if a.name != "" {
		return a.name
	}
	return "claudecode"
}
func (a *syncTestAgent) SupportsStrictResume() bool { return a.strictResume }
func (a *syncTestAgent) StartSessionStrict(ctx context.Context, id string) (AgentSession, error) {
	return a.StartSession(ctx, id)
}
func (a *syncTestAgent) GetMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mode == "" {
		return "default"
	}
	return a.mode
}
func (a *syncTestAgent) SetMode(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mode = mode
}
func (a *syncTestAgent) PermissionModes() []PermissionModeInfo {
	return []PermissionModeInfo{
		{Key: "default", Name: "Default", NameZh: "默认"},
		{Key: "plan", Name: "Plan", NameZh: "只读规划"},
		{Key: "acceptEdits", Name: "Accept Edits", NameZh: "自动编辑"},
		{Key: "bypassPermissions", Name: "Bypass Permissions", NameZh: "完全访问"},
		{Key: "yolo", Name: "YOLO", NameZh: "放手做"},
	}
}
func (a *syncTestAgent) GetModel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.model
}
func (a *syncTestAgent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = model
}
func (a *syncTestAgent) AvailableModels(context.Context) []ModelOption {
	return []ModelOption{{Name: "gpt-4.1"}, {Name: "gpt-5"}}
}
func (a *syncTestAgent) SetProviders(providers []ProviderConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.providers = slices.Clone(providers)
}
func (a *syncTestAgent) ListProviders() []ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.providers)
}
func (a *syncTestAgent) GetActiveProvider() *ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.providers {
		if a.providers[i].Name == a.active {
			p := a.providers[i]
			return &p
		}
	}
	return nil
}
func (a *syncTestAgent) SetActiveProvider(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if name == "" {
		a.active = ""
		return true
	}
	for _, p := range a.providers {
		if p.Name == name {
			a.active = name
			return true
		}
	}
	return false
}
func (a *syncTestAgent) StartSession(ctx context.Context, id string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts = append(a.starts, id)
	effMode := SessionMode(ctx, a.mode)
	a.startModes = append(a.startModes, effMode)
	sid := id
	if sid == "" {
		sid = "conv-" + string(rune('0'+len(a.starts)))
	}
	s := &syncTestSession{
		id:          sid,
		modeAtStart: effMode,
		events:      make(chan Event, 4),
		liveMode:    a.liveMode,
	}
	a.sessions = append(a.sessions, s)
	return s, nil
}
func (a *syncTestAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) { return nil, nil }
func (a *syncTestAgent) Stop() error                                              { return nil }

func bindTestWorkspace(t *testing.T, e *Engine, wsDir, sessionKey string, wsAgent Agent) (*workspaceState, *SessionManager) {
	t.Helper()
	e.interactiveMu.Lock()
	if e.workspacePool == nil {
		e.workspacePool = newWorkspacePool(0)
	}
	pool := e.workspacePool
	e.interactiveMu.Unlock()

	ws := pool.GetOrCreate(wsDir)
	wsSessions := NewSessionManager(filepath.Join(t.TempDir(), "ws_sessions.json"))
	ws.mu.Lock()
	ws.agent = wsAgent
	ws.sessions = wsSessions
	ws.mu.Unlock()
	if sessionKey != "" {
		e.bindSendWorkDir(sessionKey, wsDir)
	}
	return ws, wsSessions
}

func lastSent(p *stubPlatformEngine) string {
	sent := p.getSent()
	if len(sent) == 0 {
		return ""
	}
	return sent[len(sent)-1]
}

func TestCardMode_StrictResumeIdlePreservesSessionAndHistory(t *testing.T) {
	agent := &syncTestAgent{mode: "default", strictResume: true}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", agent, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	key := "test:chat:idle-card-mode"
	sess := e.sessions.GetOrCreateActive(key)
	done1 := runApproveAllTurn(t, e, p, agent, key, "hello turn 1")
	waitTurnDone(t, done1)
	waitForInteractiveStateRemoved(t, e, key)

	if sess.GetAgentSessionID() != "conv-1" {
		t.Fatalf("after turn 1 AgentSessionID = %q, want conv-1", sess.GetAgentSessionID())
	}
	if len(sess.GetHistory(0)) == 0 {
		t.Fatal("expected history after turn 1")
	}
	sess.setApproveAll("default", "")

	// Click card /mode while idle between turns.
	card := e.handleCardNav("act:/mode plan", key)
	if card == nil {
		t.Fatal("expected rendered /mode card")
	}
	if got := agent.GetMode(); got != "plan" {
		t.Fatalf("agent mode = %q, want plan", got)
	}
	if got := sess.GetAgentSessionID(); got != "conv-1" {
		t.Fatalf("card /mode wiped AgentSessionID: got %q, want conv-1", got)
	}
	if len(sess.GetHistory(0)) == 0 {
		t.Fatal("card /mode wiped session history")
	}
	if sess.checkApproveAll("default", "") {
		t.Fatal("card /mode failed to revoke approveAll grant")
	}

	// Next turn must resume conv-1 under the new mode.
	done2 := runApproveAllTurn(t, e, p, agent, key, "hello turn 2")
	waitTurnDone(t, done2)
	waitForInteractiveStateRemoved(t, e, key)

	agent.mu.Lock()
	starts := slices.Clone(agent.starts)
	startModes := slices.Clone(agent.startModes)
	agent.mu.Unlock()
	if len(starts) != 2 || starts[1] != "conv-1" {
		t.Fatalf("agent starts = %v, want second turn to resume conv-1", starts)
	}
	if len(startModes) != 2 || startModes[1] != "plan" {
		t.Fatalf("agent startModes = %v, want second turn mode plan", startModes)
	}
}

func TestCardModeAndProvider_BoundFolderTargetsWorkspace(t *testing.T) {
	provs := []ProviderConfig{
		{Name: "p1", APIKey: "k1", BaseURL: "https://p1.example", Model: "m1"},
		{Name: "p2", APIKey: "k2", BaseURL: "https://p2.example", Model: "m2"},
	}
	mainAgent := &syncTestAgent{mode: "default", providers: slices.Clone(provs), active: "p1"}
	wsAgent := &syncTestAgent{mode: "default", providers: slices.Clone(provs), active: "p1"}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", mainAgent, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	var savedGlobalProvider []string
	e.SetProviderSaveFunc(func(name string) error {
		savedGlobalProvider = append(savedGlobalProvider, name)
		return nil
	})

	wsKey := "test:folder:u1"
	wsDir := channelFolderKey(t.TempDir(), nil)
	_, wsSessions := bindTestWorkspace(t, e, wsDir, wsKey, wsAgent)

	mainSess := e.sessions.GetOrCreateActive(wsKey)
	mainSess.SetAgentSessionID("main-conv", mainAgent.Name())
	mainSess.AddHistory("user", "main-msg")
	mainSess.setApproveAll("default", "")

	wsSess := wsSessions.GetOrCreateActive(wsKey)
	wsSess.SetAgentSessionID("ws-conv", wsAgent.Name())
	wsSess.AddHistory("user", "ws-msg")
	wsSess.setApproveAll("default", "")

	// 1. Card /mode in bound folder must update wsAgent/wsSessions and leave mainAgent/mainSess untouched.
	modeCard := e.handleCardNav("act:/mode plan", wsKey)
	if modeCard == nil {
		t.Fatal("expected /mode card")
	}
	if wsAgent.GetMode() != "plan" {
		t.Fatalf("wsAgent mode = %q, want plan", wsAgent.GetMode())
	}
	if mainAgent.GetMode() != "default" {
		t.Fatalf("mainAgent mode polluted = %q, want default", mainAgent.GetMode())
	}
	if wsSess.GetAgentSessionID() != "ws-conv" || len(wsSess.GetHistory(0)) != 1 {
		t.Fatalf("wsSess context lost: id=%q hist=%d", wsSess.GetAgentSessionID(), len(wsSess.GetHistory(0)))
	}
	if wsSess.checkApproveAll("default", "") {
		t.Fatal("wsSess approveAll survived workspace card /mode")
	}
	if !mainSess.checkApproveAll("default", "") {
		t.Fatal("mainSess approveAll was wrongly cleared by workspace card /mode")
	}
	if !strings.Contains(modeCard.RenderText(), "▶ **Plan**") {
		t.Fatalf("rendered /mode card did not reflect workspace mode: %s", modeCard.RenderText())
	}

	// 2. Card /provider in bound folder must update wsAgent/wsSessions, persist ActiveProvider on wsSess,
	// and leave mainAgent, mainSess, and global config saveFunc untouched.
	provCard := e.handleCardNav("act:/provider p2", wsKey)
	if provCard == nil {
		t.Fatal("expected /provider card")
	}
	if got := wsAgent.GetActiveProvider(); got == nil || got.Name != "p2" {
		t.Fatalf("wsAgent active provider = %+v, want p2", got)
	}
	if got := mainAgent.GetActiveProvider(); got == nil || got.Name != "p1" {
		t.Fatalf("mainAgent active provider polluted = %+v, want p1", got)
	}
	if wsSess.GetActiveProvider() != "p2" {
		t.Fatalf("wsSess active provider = %q, want p2", wsSess.GetActiveProvider())
	}
	if wsSess.GetAgentSessionID() != "" || len(wsSess.GetHistory(0)) != 0 {
		t.Fatalf("wsSess not reset after provider switch: id=%q hist=%d", wsSess.GetAgentSessionID(), len(wsSess.GetHistory(0)))
	}
	if mainSess.GetAgentSessionID() != "main-conv" || len(mainSess.GetHistory(0)) != 1 {
		t.Fatalf("mainSess was wrongly wiped by workspace card /provider: id=%q hist=%d", mainSess.GetAgentSessionID(), len(mainSess.GetHistory(0)))
	}
	if len(savedGlobalProvider) != 0 {
		t.Fatalf("global providerSaveFunc called for workspace card /provider: %v", savedGlobalProvider)
	}
	if !strings.Contains(provCard.RenderText(), "p2") {
		t.Fatalf("rendered /provider card did not reflect workspace provider: %s", provCard.RenderText())
	}
}

func TestManagementSync_ModeModelProviderToWorkspacePool(t *testing.T) {
	t.Run("patch_mode_syncs_workspace_revokes_approve_all_and_recycles_live", func(t *testing.T) {
		_, ts, e := testManagementServer(t, "tok")
		mainAgent := &syncTestAgent{mode: "default"}
		wsAgent := &syncTestAgent{mode: "default"}
		p := &stubPlatformEngine{n: "test"}
		e.agent = mainAgent
		e.platforms = []Platform{p}

		wsKey := "test:ws:mode"
		wsDir := t.TempDir()
		_, wsSessions := bindTestWorkspace(t, e, wsDir, wsKey, wsAgent)
		wsIKey := wsDir + ":" + wsKey

		wsSess := wsSessions.GetOrCreateActive(wsKey)
		wsSess.SetAgentSessionID("ws-conv-1", wsAgent.Name())
		wsSess.AddHistory("user", "keep me")
		wsSess.setApproveAll("default", "")
		liveState := e.getOrCreateInteractiveStateWith(wsIKey, p, "ctx", wsSess, wsSessions, wsAgent, wsKey)
		liveState.mu.Lock()
		liveState.approveAll = true
		oldSession := liveState.agentSession
		liveState.mu.Unlock()

		if r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]string{"mode": "plan"}); !r.OK {
			t.Fatalf("mgmt patch mode failed: %+v", r)
		}

		if mainAgent.GetMode() != "plan" {
			t.Fatalf("mainAgent mode = %q, want plan", mainAgent.GetMode())
		}
		if wsAgent.GetMode() != "plan" {
			t.Fatalf("wsAgent mode = %q, want plan", wsAgent.GetMode())
		}
		if wsSess.checkApproveAll("default", "") {
			t.Fatal("wsSess approveAll survived management mode patch")
		}
		liveState.mu.Lock()
		liveApprove := liveState.approveAll
		liveState.mu.Unlock()
		if liveApprove {
			t.Fatal("ws live interactiveState approveAll survived management mode patch")
		}
		if oldSession.Alive() {
			t.Fatal("stale workspace agentSession remained alive after management mode patch")
		}
		if wsSess.GetAgentSessionID() != "ws-conv-1" || len(wsSess.GetHistory(0)) != 1 {
			t.Fatalf("management mode patch wiped wsSess context: id=%q hist=%d", wsSess.GetAgentSessionID(), len(wsSess.GetHistory(0)))
		}
	})

	t.Run("post_model_syncs_workspace_and_recycles_live_respecting_overrides", func(t *testing.T) {
		_, ts, e := testManagementServer(t, "tok")
		provs := []ProviderConfig{
			{Name: "p1", APIKey: "k1", BaseURL: "https://p1.example", Model: "gpt-4.1"},
			{Name: "p2", APIKey: "k2", BaseURL: "https://p2.example", Model: "p2-model"},
		}
		mainAgent := &syncTestAgent{model: "gpt-4.1", providers: slices.Clone(provs), active: "p1"}
		wsAgent := &syncTestAgent{model: "gpt-4.1", providers: slices.Clone(provs), active: "p1"}
		wsOverrideAgent := &syncTestAgent{model: "dir-pinned", providers: slices.Clone(provs), active: "p1"}
		wsOtherProvAgent := &syncTestAgent{model: "p2-model", providers: slices.Clone(provs), active: "p2"}
		p := &stubPlatformEngine{n: "test"}
		e.agent = mainAgent
		e.platforms = []Platform{p}
		e.projectState = NewProjectStateStore(filepath.Join(t.TempDir(), "state.json"))

		wsDir := normalizeWorkspacePath(t.TempDir())
		wsKey := "test:ws:model"
		_, wsSessions := bindTestWorkspace(t, e, wsDir, wsKey, wsAgent)
		wsIKey := wsDir + ":" + wsKey

		overrideDir := normalizeWorkspacePath(t.TempDir())
		overrideKey := "test:ws:override"
		e.projectState.SetWorkspaceModelOverride(overrideDir, "dir-pinned")
		_, overrideSessions := bindTestWorkspace(t, e, overrideDir, overrideKey, wsOverrideAgent)
		overrideIKey := overrideDir + ":" + overrideKey

		otherProvDir := normalizeWorkspacePath(t.TempDir())
		otherProvKey := "test:ws:otherprov"
		_, otherProvSessions := bindTestWorkspace(t, e, otherProvDir, otherProvKey, wsOtherProvAgent)
		otherProvIKey := otherProvDir + ":" + otherProvKey

		wsSess := wsSessions.GetOrCreateActive(wsKey)
		wsState := e.getOrCreateInteractiveStateWith(wsIKey, p, "ctx", wsSess, wsSessions, wsAgent, wsKey)
		wsOldSession := wsState.agentSession

		overrideSess := overrideSessions.GetOrCreateActive(overrideKey)
		overrideState := e.getOrCreateInteractiveStateWith(overrideIKey, p, "ctx", overrideSess, overrideSessions, wsOverrideAgent, overrideKey)
		overrideOldSession := overrideState.agentSession

		otherProvSess := otherProvSessions.GetOrCreateActive(otherProvKey)
		otherProvState := e.getOrCreateInteractiveStateWith(otherProvIKey, p, "ctx", otherProvSess, otherProvSessions, wsOtherProvAgent, otherProvKey)
		otherProvOldSession := otherProvState.agentSession

		if r := mgmtPost(t, ts.URL+"/api/v1/projects/test-project/model", "tok", map[string]string{"model": "gpt-5"}); !r.OK {
			t.Fatalf("mgmt post model failed: %+v", r)
		}

		if mainAgent.GetModel() != "gpt-5" {
			t.Fatalf("mainAgent model = %q, want gpt-5", mainAgent.GetModel())
		}
		if wsAgent.GetModel() != "gpt-5" {
			t.Fatalf("wsAgent model = %q, want gpt-5", wsAgent.GetModel())
		}
		if active := wsAgent.GetActiveProvider(); active == nil || active.Model != "gpt-5" {
			t.Fatalf("wsAgent active provider model = %+v, want gpt-5", active)
		}
		if wsOldSession.Alive() {
			t.Fatal("stale workspace agentSession remained alive after management model switch")
		}
		if wsOverrideAgent.GetModel() != "dir-pinned" {
			t.Fatalf("workspace with directory model override was overwritten: got %q", wsOverrideAgent.GetModel())
		}
		if !overrideOldSession.Alive() {
			t.Fatal("workspace with directory model override was unnecessarily recycled")
		}
		if wsOtherProvAgent.GetModel() != "p2-model" {
			t.Fatalf("workspace on different provider had model overwritten: got %q", wsOtherProvAgent.GetModel())
		}
		if active := wsOtherProvAgent.GetActiveProvider(); active == nil || active.Model != "p2-model" {
			t.Fatalf("workspace on different provider had provider model overwritten: %+v", active)
		}
		if !otherProvOldSession.Alive() {
			t.Fatal("workspace on different provider was unnecessarily recycled")
		}
	})

	t.Run("provider_add_and_activate_sync_workspace_reset_sessions_and_recycle_live", func(t *testing.T) {
		_, ts, e := testManagementServer(t, "tok")
		initial := []ProviderConfig{{Name: "p1", APIKey: "k1", BaseURL: "https://p1.example", Model: "m1"}}
		mainAgent := &syncTestAgent{providers: slices.Clone(initial), active: "p1"}
		wsAgent := &syncTestAgent{providers: slices.Clone(initial), active: "p1"}
		p := &stubPlatformEngine{n: "test"}
		e.agent = mainAgent
		e.platforms = []Platform{p}

		wsDir := t.TempDir()
		wsKey := "test:ws:provider"
		_, wsSessions := bindTestWorkspace(t, e, wsDir, wsKey, wsAgent)
		wsIKey := wsDir + ":" + wsKey

		mainSess := e.sessions.GetOrCreateActive("test:main:provider")
		mainSess.SetAgentSessionID("main-conv", mainAgent.Name())
		mainSess.AddHistory("user", "main old")
		mainSess.SetActiveProvider("p1")

		wsSess := wsSessions.GetOrCreateActive(wsKey)
		wsSess.SetAgentSessionID("ws-conv", wsAgent.Name())
		wsSess.AddHistory("user", "ws old")
		wsSess.SetActiveProvider("p1")
		wsState := e.getOrCreateInteractiveStateWith(wsIKey, p, "ctx", wsSess, wsSessions, wsAgent, wsKey)
		wsOldSession := wsState.agentSession

		// Add p2 via management API after wsAgent is already cached.
		if r := mgmtPost(t, ts.URL+"/api/v1/projects/test-project/providers", "tok", map[string]any{
			"name": "p2", "api_key": "k2", "base_url": "https://p2.example", "model": "m2",
		}); !r.OK {
			t.Fatalf("mgmt add provider failed: %+v", r)
		}
		if r := mgmtPost(t, ts.URL+"/api/v1/projects/test-project/providers/p2/activate", "tok", nil); !r.OK {
			t.Fatalf("mgmt activate provider failed: %+v", r)
		}

		if got := wsAgent.GetActiveProvider(); got == nil || got.Name != "p2" {
			t.Fatalf("wsAgent active provider = %+v, want p2", got)
		}
		if wsOldSession.Alive() {
			t.Fatal("stale workspace agentSession remained alive after provider activation")
		}
		if wsSess.GetAgentSessionID() != "" || len(wsSess.GetHistory(0)) != 0 || wsSess.GetActiveProvider() != "" {
			t.Fatalf("wsSess not fully reset: id=%q hist=%d activeProv=%q", wsSess.GetAgentSessionID(), len(wsSess.GetHistory(0)), wsSess.GetActiveProvider())
		}
		if mainSess.GetAgentSessionID() != "" || len(mainSess.GetHistory(0)) != 0 || mainSess.GetActiveProvider() != "" {
			t.Fatalf("mainSess not fully reset: id=%q hist=%d activeProv=%q", mainSess.GetAgentSessionID(), len(mainSess.GetHistory(0)), mainSess.GetActiveProvider())
		}

		// Next turn on workspace must NOT revert wsAgent back to p1 via restoreActiveProviderFromSession.
		_ = e.getOrCreateInteractiveStateWith(wsIKey, p, "ctx", wsSess, wsSessions, wsAgent, wsKey)
		if got := wsAgent.GetActiveProvider(); got == nil || got.Name != "p2" {
			t.Fatalf("wsAgent reverted active provider on next turn: got %+v, want p2", got)
		}
	})
}

func TestCmdMode_ChannelAccessControlledDoesNotFakeSuccessOrPolluteGlobal(t *testing.T) {
	ptr := func(s string) *string { return &s }

	for _, tc := range []struct {
		name    string
		ownMode string
		level   string
	}{
		{name: "differs_from_agent_own_mode", ownMode: "default", level: "readonly"},
		{name: "matches_agent_own_mode", ownMode: "default", level: "ask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := &syncTestAgent{name: "claudecode", mode: tc.ownMode}
			p := &stubPlatformEngine{n: "cloud_web"}
			e := NewEngine("test", agent, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			e.projectState = NewProjectStateStore(filepath.Join(t.TempDir(), "state.json"))

			key := "cloud_web:room1:u1"
			e.cmdMode(p, &Message{SessionKey: key, ReplyCtx: "ctx", Access: ptr(tc.level)}, []string{"yolo"})

			if agent.GetMode() != tc.ownMode {
				t.Fatalf("agent global mode polluted: got %q, want %q", agent.GetMode(), tc.ownMode)
			}
			reply := lastSent(p)
			if strings.Contains(reply, "Permission mode switched") {
				t.Fatalf("channel-controlled /mode returned fake success: %q", reply)
			}
			if !strings.Contains(reply, tc.level) {
				t.Fatalf("reply %q does not mention channel access level %q", reply, tc.level)
			}

			// Persisted ChannelAccess must also block card /mode action and hide selector.
			e.projectState.SetChannelAccess(key, tc.level)
			card := e.handleCardNav("act:/mode yolo", key)
			if agent.GetMode() != tc.ownMode {
				t.Fatalf("card /mode polluted global mode under channel access: got %q, want %q", agent.GetMode(), tc.ownMode)
			}
			if card == nil || !strings.Contains(card.RenderText(), tc.level) {
				t.Fatalf("card /mode under channel access did not report level %q: %v", tc.level, card)
			}
			for _, elem := range card.Elements {
				if _, isSelect := elem.(CardSelect); isSelect {
					t.Fatalf("channel-controlled /mode card should not offer a mode selector: %+v", card.Elements)
				}
			}
		})
	}

	t.Run("unsupported_cli_still_allows_mode_switch", func(t *testing.T) {
		agent := &syncTestAgent{name: "cursor", mode: "default"}
		p := &stubPlatformEngine{n: "cloud_web"}
		e := NewEngine("test", agent, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
		t.Cleanup(func() { _ = e.Stop() })
		e.projectState = NewProjectStateStore(filepath.Join(t.TempDir(), "state.json"))

		key := "cloud_web:room2:u1"
		e.cmdMode(p, &Message{SessionKey: key, ReplyCtx: "ctx", Access: ptr("readonly")}, []string{"yolo"})
		if agent.GetMode() != "yolo" {
			t.Fatalf("agent without channel access mapping failed to switch mode: got %q, want yolo", agent.GetMode())
		}
	})
}

func TestCUJ_ModeWorkspaceSync_CardModeAndChannelAccessJourney(t *testing.T) {
	ptr := func(s string) *string { return &s }
	agent := &syncTestAgent{name: "claudecode", mode: "default", strictResume: true}
	p := &stubPlatformEngine{n: "cloud_web"}
	e := NewEngine("test", agent, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.projectState = NewProjectStateStore(filepath.Join(t.TempDir(), "state.json"))

	// Room 1 (no channel access override): turn 1 → idle card /mode plan → turn 2 keeps history & resumes conv-1.
	key1 := "cloud_web:room-free:u1"
	e.ReceiveMessage(p, &Message{Platform: "cloud_web", SessionKey: key1, UserID: "u1", Content: "first question", ReplyCtx: "r1"})
	inputWait(t, func() bool { return strings.Contains(lastSent(p), "ok:default") })
	waitForInteractiveStateRemoved(t, e, key1)

	card := e.handleCardNav("act:/mode plan", key1)
	if card == nil || !strings.Contains(card.RenderText(), "▶ **Plan**") {
		t.Fatalf("card /mode plan render = %v", card)
	}
	e.ReceiveMessage(p, &Message{Platform: "cloud_web", SessionKey: key1, UserID: "u1", Content: "second question", ReplyCtx: "r2"})
	inputWait(t, func() bool { return strings.Contains(lastSent(p), "ok:plan") })
	waitForInteractiveStateRemoved(t, e, key1)

	sess1 := e.sessions.GetOrCreateActive(key1)
	if sess1.GetAgentSessionID() != "conv-1" || len(sess1.GetHistory(0)) < 4 {
		t.Fatalf("room-free lost conversation across card /mode: id=%q hist=%d", sess1.GetAgentSessionID(), len(sess1.GetHistory(0)))
	}

	// Room 2 (channel access = readonly): /mode yolo is refused cleanly without polluting global mode.
	key2 := "cloud_web:room-locked:u1"
	e.ReceiveMessage(p, &Message{Platform: "cloud_web", SessionKey: key2, UserID: "u1", Content: "/mode yolo", Access: ptr("readonly"), ReplyCtx: "r3"})
	inputWait(t, func() bool { return strings.Contains(lastSent(p), "readonly") })
	if agent.GetMode() != "plan" {
		t.Fatalf("locked room /mode yolo polluted global mode: got %q, want plan", agent.GetMode())
	}
	e.ReceiveMessage(p, &Message{Platform: "cloud_web", SessionKey: key2, UserID: "u1", Content: "check mode", Access: ptr("readonly"), ReplyCtx: "r4"})
	inputWait(t, func() bool { return strings.Contains(lastSent(p), "ok:plan") })
}
