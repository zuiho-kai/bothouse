package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func installTestIsolationLookup(t *testing.T, fn func(string) (bool, bool)) {
	t.Helper()
	SetChannelIsolationConfigLookup(fn)
	t.Cleanup(func() { SetChannelIsolationConfigLookup(nil) })
}

func setupIsolationFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	installTestIsolationLookup(t, func(string) (bool, bool) { return true, true })
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	wsJSON := `{
		"parents": {"discord:9001": [{"name": "工作区9", "id": "9901"}]},
		"handoffs": {
			"discord:9901": [
				{"chat": "discord:8001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "closed": "` + now.Add(-1*time.Hour).Format(time.RFC3339) + `", "board": 100},
				{"chat": "discord:9001", "at": "` + now.Add(-10*time.Minute).Format(time.RFC3339) + `", "board": 101}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, teamWorkspaceFile), []byte(wsJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestChannelIsolationRulesAndCtxScope(t *testing.T) {
	dir := setupIsolationFixture(t)
	if !IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected direct channel to be denied for sub-a")
	}
	if !IsChatDeniedForBot(dir, "sub-a", "relay:lead-b:discord:9001", nil) {
		t.Fatal("expected relay channel to be denied for sub-a")
	}
	if !IsChatDeniedForBot(dir, "sub-a", "discord:9901", nil) {
		t.Fatal("expected active workspace bound to isolated chat to be denied for sub-a")
	}
	past := time.Now().UTC().Add(-90 * time.Minute)
	if IsChatDeniedForBot(dir, "sub-a", "discord:9901", &past) {
		t.Fatal("expected older closed public workspace window not to be denied")
	}
	if IsChatDeniedForBot(dir, "lead-b", "discord:9001", nil) {
		t.Fatal("expected non-denied bot to retain access")
	}

	id := StashCtx(dir, "isolated content body")
	if id == "" {
		t.Fatal("StashCtx failed")
	}
	WriteCtxScope(dir, id, "discord:9001")
	if _, err := ReadCtxForCaller(dir, id, "sub-a"); err == nil {
		t.Fatal("expected ReadCtxForCaller to reject denied caller")
	}
	got, err := ReadCtxForCaller(dir, id, "lead-b")
	if err != nil || got != "isolated content body" {
		t.Fatalf("expected non-denied caller to read ctx, got %q err=%v", got, err)
	}
}

func TestHistoryAllowedRespectsChannelIsolation(t *testing.T) {
	dir := setupIsolationFixture(t)
	lead := &Engine{name: "lead-b", dataDir: dir}
	srv := &APIServer{engines: map[string]*Engine{"lead-b": lead}}
	if srv.historyAllowed("sub-a", lead, "discord:9001") {
		t.Fatal("expected historyAllowed to deny sub-a on isolated channel")
	}
	if !srv.historyAllowed("lead-b", lead, "discord:9001") {
		t.Fatal("expected historyAllowed to allow lead-b on isolated channel")
	}
}

func TestTurnContextAndTeamSummaryIsolation(t *testing.T) {
	dir := setupIsolationFixture(t)
	teamDir := filepath.Join(dir, "team-status")
	if err := os.MkdirAll(teamDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(teamDir, "lead-b"+teamStatusFileExt), []byte(`{
		"name": "LeadB",
		"updated": "`+time.Now().Format(time.RFC3339)+`",
		"sessions": [
			{"key": "discord:9001", "chat": "9001", "busy": true, "since": "`+time.Now().Format(time.RFC3339)+`", "task": "secret job"},
			{"key": "discord:8001", "chat": "8001", "busy": false, "done_at": "`+time.Now().Format(time.RFC3339)+`", "task": "public job"}
		]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := &Engine{
		name:    "sub-a",
		dataDir: dir,
		team:    &teamState{dir: teamDir, inject: true, seen: map[string]*teamSession{}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("gate /context should not be called for denied channel")
	}))
	defer srv.Close()
	sub.gate.Store(&gateState{url: srv.URL + "/decide?bot=sub-a"})
	if ctxOut := sub.turnContext(&Session{}, "discord:9001", "hello", "user1", "user"); ctxOut != "" {
		t.Fatalf("expected empty turnContext for denied channel, got %q", ctxOut)
	}
	summary, _ := sub.teamSummary("discord:8001")
	if strings.Contains(summary, "secret job") || strings.Contains(summary, "9001") {
		t.Fatalf("teamSummary leaked isolated channel info: %q", summary)
	}
	if !strings.Contains(summary, "public job") {
		t.Fatalf("teamSummary dropped public job: %q", summary)
	}
}

type fakeHistoryReaderPlatform struct {
	Platform
	msgs []ChannelHistoryMessage
}

func (f *fakeHistoryReaderPlatform) Name() string { return "discord" }
func (f *fakeHistoryReaderPlatform) ChannelHistory(channelID, beforeID string, limit int) ([]ChannelHistoryMessage, error) {
	return f.msgs, nil
}

func TestChannelIsolationFixesF1ToF6(t *testing.T) {
	dir := setupIsolationFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]},
			"discord:9002": {"deny_bots": ["sub-b"]},
			"slack:C9001": {"deny_bots": ["sub-a"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// F1: user/thread suffixes & relay forms must match channel rule and workspace key.
	for _, key := range []string{
		"discord:9001:user-1",
		"relay:lead-b:discord:9001:user-1",
		"slack:C9001:U123",
		"slack:C9001:t:1700.1",
		"discord:9901:user-1",
	} {
		if !IsChatDeniedForBot(dir, "sub-a", key, nil) {
			t.Fatalf("F1: expected %q to be denied for sub-a", key)
		}
	}

	// F2: StashCtxForChat & WriteCtxScopes (handoff / lead_handoff).
	hid := StashCtxForChat(dir, "secret handoff from workspace", "discord:9901:user-1")
	if hid == "" {
		t.Fatal("StashCtxForChat failed")
	}
	if _, err := ReadCtxForCaller(dir, hid, "sub-a"); err == nil {
		t.Fatal("F2: expected ReadCtxForCaller to deny sub-a for StashCtxForChat")
	}
	if got, err := ReadCtxForCaller(dir, hid, "lead-b"); err != nil || got == "" {
		t.Fatalf("F2: expected lead-b to read ctx, err=%v", err)
	}

	// F3: multi-channel .scope and legacy "isolated" sentinel.
	mid := StashCtx(dir, "multi-source isolated body")
	WriteCtxScopes(dir, mid, []string{"discord:9001", "discord:9002"})
	if _, err := ReadCtxForCaller(dir, mid, "sub-a"); err == nil {
		t.Fatal("F3: expected multi-source scope to deny sub-a")
	}
	if _, err := ReadCtxForCaller(dir, mid, "sub-b"); err == nil {
		t.Fatal("F3: expected multi-source scope to deny sub-b")
	}
	if _, err := ReadCtxForCaller(dir, mid, "lead-b"); err != nil {
		t.Fatalf("F3: expected multi-source scope to allow lead-b, got %v", err)
	}
	wid := StashCtx(dir, "legacy isolated body")
	_ = os.WriteFile(filepath.Join(dir, "ctx", wid+".scope"), []byte(`{"chat":"isolated"}`), 0o644)
	if _, err := ReadCtxForCaller(dir, wid, "sub-a"); err == nil {
		t.Fatal("F3: expected legacy isolated sentinel to deny sub-a")
	}

	// F4: handleChannelHistory filters historical messages by m.Time when workspace was reassigned.
	now := time.Now().UTC()
	wsReassigned := `{
		"parents": {"discord:9001": [{"name": "工作区9", "id": "9901"}]},
		"handoffs": {
			"discord:9901": [
				{"chat": "discord:9001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "closed": "` + now.Add(-1*time.Hour).Format(time.RFC3339) + `", "board": 100},
				{"chat": "discord:8001", "at": "` + now.Add(-30*time.Minute).Format(time.RFC3339) + `", "board": 101}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, teamWorkspaceFile), []byte(wsReassigned), 0o644); err != nil {
		t.Fatal(err)
	}
	teamWorkspaceStore.mu.Lock()
	delete(teamWorkspaceStore.cache, teamWorkspacePath(dir))
	teamWorkspaceStore.mu.Unlock()
	fp := &fakeHistoryReaderPlatform{
		msgs: []ChannelHistoryMessage{
			{ID: "m1", Content: "old isolated msg", Time: now.Add(-90 * time.Minute)},
			{ID: "m2", Content: "new public msg", Time: now.Add(-10 * time.Minute)},
		},
	}
	leadSess := NewSessionManager("")
	leadSess.UpdateUserMeta("discord:9901", "u", "ws9")
	leadEng := &Engine{name: "lead-b", dataDir: dir, sessions: leadSess, platforms: []Platform{fp}, platformReady: map[Platform]bool{fp: true}}
	subEng := &Engine{name: "sub-a", dataDir: dir, sessions: NewSessionManager("")}
	srv := &APIServer{engines: map[string]*Engine{"lead-b": leadEng, "sub-a": subEng}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/channel/history?project=lead-b&caller=sub-a&session_key=discord:9901", nil)
	rec := httptest.NewRecorder()
	srv.handleChannelHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("F4: expected 200 on reassigned workspace, got %d body=%s", rec.Code, rec.Body.String())
	}
	var histResp ChannelHistoryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &histResp); err != nil {
		t.Fatalf("F4: decode history response: %v", err)
	}
	if len(histResp.Messages) != 1 || histResp.Messages[0].ID != "m2" {
		t.Fatalf("F4: expected only public m2, got %+v", histResp.Messages)
	}

	// F5: handleMessage blocks authorized & normal turns on denied channel, prepareTaskForumReply blocks denied channel.
	subEng.team = &teamState{dir: filepath.Join(dir, "team-status")}
	subEng.ctx = t.Context()
	authMsg := &Message{
		SessionKey:    "discord:9001:user-1",
		Platform:      "discord",
		UserID:        "u1",
		Content:       "hi",
		authorization: &AuthorizationTurn{Project: "sub-a", TaskID: "t1", DecisionID: "d1"},
	}
	subEng.handleMessage(fp, authMsg)
	subEng.handleMessage(fp, &Message{SessionKey: "discord:9001:user-1", Platform: "discord", UserID: "u1", Content: "hi"})
	if len(subEng.sessions.UserKeys()) != 0 {
		t.Fatalf("F5: expected handleMessage to block isolated channel without creating session, got %v", subEng.sessions.UserKeys())
	}
	sLock := NewSessionManager("").GetOrCreateActive("discord:9001:user-1")
	_ = sLock.TryLock()
	subEng.processInteractiveMessageWith(fp, &Message{SessionKey: "discord:9001:user-1", Platform: "discord", UserID: "u1", Content: "hi"}, sLock, nil, subEng.sessions, "discord:9001:user-1", "", "")
	teamDir := filepath.Join(dir, "team-status")
	_ = os.MkdirAll(teamDir, 0o755)
	_ = os.WriteFile(filepath.Join(teamDir, "board.jsonl"), []byte(`{"id":101,"chat":"discord:9001","what":"secret"}`+"\n"), 0o644)
	tfMsg := &Message{
		Platform:  "discord",
		UserID:    "u1",
		Mentioned: true,
		TaskForum: &TaskForumReply{Board: 101, Chat: "discord:9001"},
	}
	if subEng.prepareTaskForumReply(fp, tfMsg) {
		t.Fatal("F5: expected prepareTaskForumReply to refuse isolated channel for denied bot")
	}

	// F6: recordPersonSaid skips isolated channels.
	sessRoot := t.TempDir()
	t.Setenv("AGENT_SESSIONS_DIR", sessRoot)
	leadEng.recordPersonSaid(&Message{SessionKey: "discord:9001:user-1", Platform: "discord", UserID: "u1", UserName: "u1", Content: "secret words"})
	leadEng.recordPersonSaid(&Message{SessionKey: "discord:8001:user-1", Platform: "discord", UserID: "u1", UserName: "u1", Content: "public words"})
	peopleBytes, err := os.ReadFile(filepath.Join(sessRoot, "people", "discord-u1.jsonl"))
	if err != nil {
		t.Fatalf("F6: expected public words file: %v", err)
	}
	if strings.Contains(string(peopleBytes), "secret words") || !strings.Contains(string(peopleBytes), "public words") {
		t.Fatalf("F6: unexpected people log content: %s", string(peopleBytes))
	}
}

func TestChannelIsolationConfigDefaultOffAndRuleCRUD(t *testing.T) {
	dir := setupIsolationFixture(t)

	// Without a registered config lookup, non-Engine isolation stays off by default.
	SetChannelIsolationConfigLookup(nil)
	if IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected isolation to be off when config lookup is nil")
	}

	// Explicit enabled = false keeps isolation off, even when CC_CHANNEL_ISOLATION overrides the rules path.
	var mu sync.Mutex
	enabled := false
	installTestIsolationLookup(t, func(string) (bool, bool) {
		mu.Lock()
		defer mu.Unlock()
		return true, enabled
	})
	if IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected isolation to be off when enabled = false")
	}
	t.Setenv("CC_CHANNEL_ISOLATION", filepath.Join(dir, "channel_isolation.json"))
	if IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected CC_CHANNEL_ISOLATION not to bypass enabled = false")
	}

	// Explicit enabled = true activates rules.
	mu.Lock()
	enabled = true
	mu.Unlock()
	if !IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected isolation to be active when enabled = true")
	}

	// Engine.SetChannelIsolationEnabled controls Engine checks directly without config lookup.
	SetChannelIsolationConfigLookup(nil)
	eng := &Engine{name: "sub-a", dataDir: dir}
	eng.SetChannelIsolationEnabled(false)
	if eng.isChatDenied("discord:9001", nil) {
		t.Fatal("expected engine isolation to be off after SetChannelIsolationEnabled(false)")
	}
	eng.SetChannelIsolationEnabled(true)
	if !eng.isChatDenied("discord:9001", nil) {
		t.Fatal("expected engine isolation to be active after SetChannelIsolationEnabled(true)")
	}
	installTestIsolationLookup(t, func(string) (bool, bool) { return true, true })

	// CRUD operations normalize, deduplicate, and persist rules.
	rules, err := SetChannelIsolationRule(dir, "discord:9002", []string{"dsh:bot-x", "bot-y", "bot-x"})
	if err != nil {
		t.Fatalf("SetChannelIsolationRule: %v", err)
	}
	if len(rules) != 2 || !IsChatDeniedForBot(dir, "bot-x", "discord:9002", nil) {
		t.Fatalf("expected discord:9002 rule to be active, got %+v", rules)
	}
	rules, removed, err := RemoveChannelIsolationRule(dir, "discord:9002")
	if err != nil || !removed || len(rules) != 1 {
		t.Fatalf("RemoveChannelIsolationRule: removed=%v len=%d err=%v", removed, len(rules), err)
	}
	if IsChatDeniedForBot(dir, "bot-x", "discord:9002", nil) {
		t.Fatal("expected removed channel rule not to deny bot-x")
	}
}

func TestLoadChannelIsolatorCacheAndWorkspaceMigration(t *testing.T) {
	dir := setupIsolationFixture(t)
	rulesPath := filepath.Join(dir, "channel_isolation.json")

	// Warm cache, then rewrite same-sized payload while restoring identical mtime: cache hit preserves old rule.
	if !IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected initial rule to deny discord:9001")
	}
	info, err := os.Stat(rulesPath)
	if err != nil {
		t.Fatal(err)
	}
	sameSized := []byte(`{
		"channels": {
			"discord:9002": {"deny_bots": ["sub-a"]}
		}
	}`)
	if err := os.WriteFile(rulesPath, sameSized, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(rulesPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if !IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected unchanged mtime+size to reuse cached isolation rules")
	}

	// Advancing mtime invalidates cache and loads the updated rule.
	newer := info.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(rulesPath, newer, newer); err != nil {
		t.Fatal(err)
	}
	if IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) || !IsChatDeniedForBot(dir, "sub-a", "discord:9002", nil) {
		t.Fatal("expected updated mtime to invalidate isolation rules cache")
	}

	// Legacy v0 workspace state is migrated through loadTeamWorkspacesLocked.
	legacyWS := `{
		"parents": {"discord:9002": [{"name": "工作区9", "id": "9901"}]},
		"handoffs": {
			"discord:9901": [
				{"chat": "discord:9901", "at": "` + time.Now().UTC().Add(-5*time.Minute).Format(time.RFC3339) + `", "board": 201}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, teamWorkspaceFile), []byte(legacyWS), 0o644); err != nil {
		t.Fatal(err)
	}
	teamWorkspaceStore.mu.Lock()
	delete(teamWorkspaceStore.cache, teamWorkspacePath(dir))
	teamWorkspaceStore.mu.Unlock()

	iso := LoadChannelIsolator(dir)
	if owner := iso.OwnerChat("discord:9901", nil); owner != "discord:9002" {
		t.Fatalf("expected migrated workspace owner discord:9002, got %q", owner)
	}
	if !iso.IsDenied("sub-a", "discord:9901", nil) {
		t.Fatal("expected migrated workspace handoff to deny sub-a")
	}
}

func TestDispatchMessageBlocksHeldMessageAfterIsolationEnabled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{
		"channels": {"discord:9001": {"deny_bots": ["sub-a"]}}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	e, a, p := newMidTurnEngine(t)
	e.name = "sub-a"
	e.dataDir = dir
	e.SetChannelIsolationEnabled(false)
	// Dead gate port + fallback "reply" forces Mentioned messages onto the mid-turn inject path if not blocked.
	e.SetGate("http://127.0.0.1:1/decide", 50, "reply")
	e.SetGateBurstWindow(60_000)
	a.can.Store(true)
	running := &midTurnSession{imgCaptureSession: newImgCaptureSession()}
	key := "discord:9001:user-1"
	e.interactiveMu.Lock()
	e.interactiveStates[key] = &interactiveState{agentSession: running}
	e.interactiveMu.Unlock()
	s := e.sessions.GetOrCreateActive(key)
	s.TryLock() // busy running turn

	// Inbound message enters while isolation is disabled and is held for the burst window.
	msg := &Message{
		SessionKey: key,
		Platform:   "discord",
		ChannelID:  "9001",
		MessageID:  "301",
		UserID:     "u1",
		UserName:   "u1",
		Mentioned:  true,
		Content:    "follow-up while held",
	}
	e.handleMessage(p, msg)
	g := e.gate.Load()
	g.mu.Lock()
	heldCount := len(g.held)
	g.mu.Unlock()
	if heldCount != 1 {
		t.Fatalf("expected held message while busy, got %d", heldCount)
	}

	// Enable isolation while the message is waiting in the burst timer.
	e.SetChannelIsolationEnabled(true)

	merged := releaseHeld(t, e, key)
	e.releaseHeldMessage(p, merged)

	running.mu.Lock()
	mid := len(running.mid)
	running.mu.Unlock()
	if _, prompts := running.sent(); mid != 0 || len(prompts) != 0 {
		t.Fatalf("expected held message not to inject into running turn after isolation enabled, mid=%d sent=%+v", mid, prompts)
	}
	if sent := p.getSent(); len(sent) != 0 {
		t.Fatalf("expected no platform reply/notice after isolation enabled, got %+v", sent)
	}
}

func TestChannelIsolationOwnerChatGuardAndBacklogCount(t *testing.T) {
	dir := setupIsolationFixture(t)
	// A workspace channel in parents must not act as owner for another workspace.
	wsNested := `{
		"parents": {
			"discord:9901": [{"name": "nested", "id": "9902"}],
			"discord:9001": [{"name": "ws9", "id": "9901"}]
		},
		"handoffs": {}
	}`
	if err := os.WriteFile(filepath.Join(dir, teamWorkspaceFile), []byte(wsNested), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]},
			"discord:9901": {"deny_bots": ["sub-a"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	teamWorkspaceStore.mu.Lock()
	delete(teamWorkspaceStore.cache, teamWorkspacePath(dir))
	teamWorkspaceStore.mu.Unlock()

	iso := LoadChannelIsolator(dir)
	if owner := iso.OwnerChat("discord:9902", nil); owner != "" {
		t.Fatalf("expected workspace parent 9901 not to own 9902, got %q", owner)
	}

	// Workspace with no handoffs (v4 state) inherits its isolated parent at a timestamp,
	// and exact handoff interval match beats a newer handoff's -1s grace window at a tight boundary.
	dirTS := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirTS, "channel_isolation.json"), []byte(`{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	wsV4 := `{
		"version": 4,
		"parents": {
			"discord:9001": [{"name": "ws9", "id": "9901"}, {"name": "ws10", "id": "9903"}]
		},
		"handoffs": {
			"discord:9903": [
				{"chat": "discord:9001", "at": "` + now.Add(-10*time.Minute).Format(time.RFC3339) + `", "closed": "` + now.Add(-5*time.Minute).Format(time.RFC3339) + `", "board": 401},
				{"chat": "discord:8001", "at": "` + now.Add(-5*time.Minute).Format(time.RFC3339) + `", "board": 402}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dirTS, teamWorkspaceFile), []byte(wsV4), 0o644); err != nil {
		t.Fatal(err)
	}
	isoTS := LoadChannelIsolator(dirTS)
	if owner := isoTS.OwnerChat("discord:9901", &now); owner != "discord:9001" {
		t.Fatalf("expected v4 workspace with no handoffs to inherit isolated parent at timestamp, got %q", owner)
	}
	justBeforeClose := now.Add(-5*time.Minute - 500*time.Millisecond)
	if owner := isoTS.OwnerChat("discord:9903", &justBeforeClose); owner != "discord:9001" {
		t.Fatalf("expected timestamp inside isolated handoff not to be stolen by next handoff grace window, got %q", owner)
	}

	items := []teamTaskBoardItem{
		{ID: 1, Chat: "discord:9001", Backlog: "later", own: "discord:9001"},
		{ID: 2, Chat: "discord:9001", SK: "discord:9901", Backlog: "later", own: "discord:9901", parent: "discord:9001"},
		{ID: 3, Chat: "discord:8001", Backlog: "later", own: "discord:8001"},
		{ID: 4, Chat: "discord:8001", WS: "discord:9901", Backlog: "later", own: "discord:9901", parent: "discord:8001"},
	}
	if got := teamTaskBoardBacklogCountFor(items, "discord:9001", "sub-a", iso); got != 0 {
		t.Fatalf("denied bot backlog count on isolated chat = %d, want 0", got)
	}
	if got := teamTaskBoardBacklogCountFor(items, "discord:9001", "lead-b", iso); got != 2 {
		t.Fatalf("allowed bot backlog count on isolated chat = %d, want 2", got)
	}
	if got := teamTaskBoardBacklogCountFor(items, "discord:9901", "lead-b", iso); got != 1 {
		t.Fatalf("pooled workspace backlog count = %d, want 1 (historic SK isolated item excluded)", got)
	}
}

func TestChannelIsolationResolveHistoryOwner(t *testing.T) {
	dir := t.TempDir()
	installTestIsolationLookup(t, func(string) (bool, bool) { return true, true })
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	wsJSON := `{
		"version": 4,
		"parents": {
			"discord:9001": [{"name": "ws-parent-only", "id": "9901"}, {"name": "ws-reassigned", "id": "9902"}],
			"discord:8001": [{"name": "ws-public-only", "id": "9903"}]
		},
		"handoffs": {
			"discord:9902": [
				{"chat": "discord:9001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "closed": "` + now.Add(-1*time.Hour).Format(time.RFC3339) + `", "board": 501},
				{"chat": "discord:8001", "at": "` + now.Add(-30*time.Minute).Format(time.RFC3339) + `", "board": 502}
			],
			"discord:9903": [
				{"chat": "discord:8001", "at": "` + now.Add(-2*time.Hour).Format(time.RFC3339) + `", "board": 503}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, teamWorkspaceFile), []byte(wsJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	teamWorkspaceStore.mu.Lock()
	delete(teamWorkspaceStore.cache, teamWorkspacePath(dir))
	teamWorkspaceStore.mu.Unlock()

	iso := LoadChannelIsolator(dir)

	// Reassigned workspace (isolated -> public): zero timestamp is indeterminate (fail closed).
	if owner, ok := iso.ResolveHistoryOwner("discord:9902", time.Time{}); ok || owner != "" {
		t.Fatalf("reassigned workspace zero-time = (%q, %v), want (\"\", false)", owner, ok)
	}
	if owner, ok := iso.ResolveHistoryOwner("9902", time.Time{}); ok || owner != "" {
		t.Fatalf("bare reassigned workspace zero-time = (%q, %v), want (\"\", false)", owner, ok)
	}
	// Non-zero timestamps resolve to their historical phase.
	if owner, ok := iso.ResolveHistoryOwner("discord:9902", now.Add(-90*time.Minute)); !ok || owner != "discord:9001" {
		t.Fatalf("reassigned workspace isolated-phase time = (%q, %v), want (\"discord:9001\", true)", owner, ok)
	}
	if owner, ok := iso.ResolveHistoryOwner("discord:9902", now.Add(-10*time.Minute)); !ok || owner != "" {
		t.Fatalf("reassigned workspace public-phase time = (%q, %v), want (\"\", true)", owner, ok)
	}

	// Workspace with isolated parent only (no handoffs): zero timestamp fails closed.
	if owner, ok := iso.ResolveHistoryOwner("discord:9901", time.Time{}); ok || owner != "" {
		t.Fatalf("parent-only isolated workspace zero-time = (%q, %v), want (\"\", false)", owner, ok)
	}

	// Direct isolated channel has constant ownership even with zero timestamp.
	if owner, ok := iso.ResolveHistoryOwner("discord:9001", time.Time{}); !ok || owner != "discord:9001" {
		t.Fatalf("direct isolated channel zero-time = (%q, %v), want (\"discord:9001\", true)", owner, ok)
	}

	// Pure public channel and pure public workspace preserve zero-timestamp messages.
	if owner, ok := iso.ResolveHistoryOwner("discord:8001", time.Time{}); !ok || owner != "" {
		t.Fatalf("pure public channel zero-time = (%q, %v), want (\"\", true)", owner, ok)
	}
	if owner, ok := iso.ResolveHistoryOwner("discord:9903", time.Time{}); !ok || owner != "" {
		t.Fatalf("pure public workspace zero-time = (%q, %v), want (\"\", true)", owner, ok)
	}

	// Corrupted workspace state file fails closed for zero-timestamp messages when isolation is active.
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, "channel_isolation.json"), []byte(`{
		"channels": {"discord:9001": {"deny_bots": ["sub-a"]}}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, teamWorkspaceFile), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	badIso := LoadChannelIsolator(badDir)
	if owner, ok := badIso.ResolveHistoryOwner("discord:8001", time.Time{}); ok || owner != "" {
		t.Fatalf("corrupt workspace state zero-time = (%q, %v), want (\"\", false)", owner, ok)
	}
}
