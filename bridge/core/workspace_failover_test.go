package core

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	teampkg "github.com/chenhg5/cc-connect/core/team"
)

func routeTestEngine(t *testing.T, items []teamTaskBoardItem) *Engine {
	t.Helper()
	workspaceRouteCache.Lock()
	workspaceRouteCache.m = map[string]routeCacheEntry{}
	workspaceRouteCache.Unlock()
	workspaceRouteForced.Lock()
	workspaceRouteForced.m = map[int]string{}
	workspaceRouteForced.Unlock()
	team := filepath.Join(t.TempDir(), "team")
	if err := os.MkdirAll(team, 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, it := range items {
		line, _ := json.Marshal(it)
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(team, teampkg.TaskBoardFile), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Engine{dataDir: t.TempDir(), team: &teamState{dir: team}}
	e.workspaceChatForTest = func(string) bool { return true }
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{
		Lanes: []WorkspaceRouteLane{
			{Name: "local-box", Provider: "local-prov", Model: "local-model", MaxContextTokens: 64000, MaxConcurrency: 1, LocalOnly: true},
		},
		SmallTaskTokens: 2000,
		StartTokens:     4000,
	})
	return e
}

func bigRouteFile(t *testing.T, dir string) string {
	t.Helper()
	big := filepath.Join(dir, "big.go")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", 5000*routeBytesPerToken)), 0o600); err != nil {
		t.Fatal(err)
	}
	return big
}

func stubRouteProbe(t *testing.T, up bool) {
	old := routeProbe
	routeProbe = func(ProviderConfig, string) bool { return up }
	t.Cleanup(func() { routeProbe = old })
}

func TestWorkspaceRouteRecomputedWhenHandoffEdited(t *testing.T) {
	stubRouteProbe(t, true)
	dir := t.TempDir()
	big := bigRouteFile(t, dir)
	handoff := filepath.Join(dir, "h.md")
	body := "## Scope\n- " + big + " refactor and run go test\n"
	if err := os.WriteFile(handoff, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	e := routeTestEngine(t, []teamTaskBoardItem{{ID: 7, Where: handoff, WS: "discord:ws1", Bound: "2026-11-13T11:00:00+09:00"}})
	if r := e.workspaceRouteFor("discord:ws1"); !r.cheap || r.lane != "local-box" {
		t.Fatalf("first route: %+v", r)
	}
	if err := os.WriteFile(handoff, []byte(body+"route: direct\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.workspaceRouteFor("discord:ws1"); r.cheap || !strings.Contains(r.reason, "direct") {
		t.Fatalf("edited handoff kept the old route: %+v", r)
	}
}

func TestLaneMaxConcurrencyDirectFallback(t *testing.T) {
	stubRouteProbe(t, true)
	dir := t.TempDir()
	big := bigRouteFile(t, dir)
	h1, h2 := filepath.Join(dir, "a.md"), filepath.Join(dir, "b.md")
	for _, h := range []string{h1, h2} {
		if err := os.WriteFile(h, []byte("## Scope\n- "+big+" refactor and run go test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := routeTestEngine(t, []teamTaskBoardItem{
		{ID: 1, Where: h1, WS: "discord:ws1", Bound: "2026-11-13T09:54:00+09:00"},
		{ID: 2, Where: h2, WS: "discord:ws2", Bound: "2026-11-13T10:02:00+09:00"},
	})
	if r := e.workspaceRouteFor("discord:ws1"); r.lane != "local-box" {
		t.Fatalf("ws1: %+v", r)
	}
	r := e.workspaceRouteFor("discord:ws2")
	if r.cheap || !strings.Contains(r.reason, "busy") {
		t.Fatalf("ws2 should go direct while ws1 holds exclusive lane: %+v", r)
	}
}

func TestRouteRespectsLaneMaxContextTokens(t *testing.T) {
	dir := t.TempDir()
	mid := filepath.Join(dir, "mid.go")
	if err := os.WriteFile(mid, []byte(strings.Repeat("x", 70000*routeBytesPerToken)), 0o600); err != nil {
		t.Fatal(err)
	}
	h := filepath.Join(dir, "h.md")
	if err := os.WriteFile(h, []byte("## Scope\n- "+mid+" refactor and run go test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testRoutingCfg()
	r := decideWorkspaceRoute(h, cfg)
	if !r.cheap || len(r.eligible) != 1 || r.eligible[0] != "fast-cloud" {
		t.Fatalf("expected only fast-cloud eligible, got %+v", r)
	}
}

func TestFailedTurnIsNotWatchProgress(t *testing.T) {
	since := time.Now().Add(-time.Second)
	end := beginTeamTurn(teamTurnFact{Chat: "discord:wsfail"})
	noteTeamTurnFailed("discord:wsfail")
	end()
	if teamTurnEndedSince("discord:wsfail", since) {
		t.Fatal("failed turn counted as progress")
	}
	end = beginTeamTurn(teamTurnFact{Chat: "discord:wsfail"})
	end()
	if !teamTurnEndedSince("discord:wsfail", since) {
		t.Fatal("normal turn end not counted")
	}
}

func TestSystemFoldProxyStopsSecondContextExceeded(t *testing.T) {
	fail := true
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(500)
			_, _ = io.WriteString(w, `{"code":500,"message":"Context size has been exceeded.","type":"server_error"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer up.Close()
	pp, local, err := NewSystemFoldProxy(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer pp.Close()
	post := func() (int, string) {
		resp, err := http.Post(local+"/v1/messages", "application/json", strings.NewReader(`{"messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := post(); code != 500 {
		t.Fatalf("first: %d", code)
	}
	code, body := post()
	if code != 413 || !IsLocalContextExceededError(body) {
		t.Fatalf("second: %d %s", code, body)
	}
	fail = false
	if code, _ := post(); code != 200 {
		t.Fatalf("success: %d", code)
	}
	fail = true
	if code, _ := post(); code != 500 {
		t.Fatalf("a success resets the count: %d", code)
	}
}

func TestTakeCheapLaneFailure(t *testing.T) {
	e := routeTestEngine(t, nil)
	ev := Event{Type: EventResult, Done: true, Content: "API Error: 400 " + LocalContextExceededText, Metadata: map[string]any{MetaResultIsError: true}}
	workspaceRouteCache.Lock()
	workspaceRouteCache.m["discord:ws1"] = routeCacheEntry{task: 9, route: workspaceRoute{cheap: true, lane: "local-box", task: 9}}
	workspaceRouteCache.m["discord:ws2"] = routeCacheEntry{task: 10, route: workspaceRoute{task: 10}}
	workspaceRouteCache.Unlock()
	st := &interactiveState{}
	if !e.takeCheapLaneFailure(st, nil, ev, nil, "discord:ws1") {
		t.Fatal("split lane failure not taken")
	}
	if msg, _ := st.takeCheapFailed(); !IsLocalContextExceededError(msg) || cheapFailureLabel(msg) != "上下文超限" {
		t.Fatalf("recorded %q", msg)
	}
	if e.takeCheapLaneFailure(&interactiveState{}, nil, ev, nil, "discord:ws2") {
		t.Fatal("direct route taken")
	}
	ok := Event{Type: EventResult, Done: true, Content: "done"}
	if e.takeCheapLaneFailure(&interactiveState{}, nil, ok, nil, "discord:ws1") {
		t.Fatal("normal result taken")
	}
	forceWorkspaceRouteDirect(9, "moved")
	if e.takeCheapLaneFailure(&interactiveState{}, nil, ev, nil, "discord:ws1") {
		t.Fatal("second failure of a moved task taken")
	}
	tooLarge := Event{Type: EventResult, Done: true, Content: "Request too large (max 32MB). Accumulated images", Metadata: map[string]any{MetaResultIsError: true}}
	if !isAPIErrorResult(tooLarge) || cheapFailureLabel(tooLarge.Content) != "上下文超限" {
		t.Fatal("CLI 413 wording not taken as the context stop")
	}
	if why, ok := forcedWorkspaceRoute(9); !ok || why != "moved" {
		t.Fatal("not forced")
	}
	e.noteWorkspaceTurnOutcome("discord:ws1", ev)
	if workspaceLastTurnError("discord:ws1") == "" {
		t.Fatal("failure not remembered")
	}
	e.noteWorkspaceTurnOutcome("discord:ws1", ok)
	if workspaceLastTurnError("discord:ws1") != "" {
		t.Fatal("success did not clear it")
	}
	if got := sessionOfInteractiveKey("/tmp/work:discord:ws1"); got != "discord:ws1" {
		t.Fatalf("interactive key: %q", got)
	}
}

func TestCheapLaneFailoverRerunsOnLeadModel(t *testing.T) {
	stubRouteProbe(t, true)
	dir := t.TempDir()
	big := bigRouteFile(t, dir)
	handoff := filepath.Join(dir, "h.md")
	if err := os.WriteFile(handoff, []byte("## Scope\n- "+big+" refactor and run go test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &stubPlatformEngine{n: "test"}
	e, a := newTooLongEngine(t, p, "toolarge", "second")
	tmp := routeTestEngine(t, []teamTaskBoardItem{{ID: 42, Short: "refactor routing", Where: handoff, WS: "test:c1", Chat: "test:main", Bound: "2026-11-13T09:54:00+09:00"}})
	e.team, e.dataDir = &teamState{dir: tmp.team.dir, seen: map[string]*teamSession{}}, tmp.dataDir
	e.workspaceChatForTest = func(s string) bool { return teamChatKey(s) == "test:c1" }
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{
		Lanes: []WorkspaceRouteLane{
			{Name: "local-box", Provider: "local-prov", Model: "local-model", MaxContextTokens: 64000, MaxConcurrency: 1},
		},
		SmallTaskTokens: 2000,
	})

	e.handleMessage(p, &Message{SessionKey: "test:c1", Platform: "test", UserID: "u", UserName: "u", Content: "start", ReplyCtx: "ctx"})
	waitFor(t, "re-run reply", func() bool { return strings.Contains(joined(p), "reply:second") })

	sent, by, starts := a.snapshot()
	if len(sent) != 2 || by[0] != "s1" || by[1] != "s2" || starts[1] != "" {
		t.Fatalf("sends %q on %q starts %q", sent, by, starts)
	}
	a.mu.Lock()
	settings := append([]SessionSettings(nil), a.settings...)
	a.mu.Unlock()
	if len(settings) != 2 || settings[0].Provider != "local-prov" || settings[1].Provider != "" {
		t.Fatalf("providers per start: %+v, want local-prov then primary model", settings)
	}
	if !strings.Contains(sent[1], handoff) || !strings.HasSuffix(sent[1], "start") || strings.Contains(sent[1], handoffHead) {
		t.Fatalf("re-run prompt must carry the handoff file and the message, no old-session handoff:\n%s", sent[1])
	}
	out := joined(p)
	if !strings.Contains(out, "local-box上上下文超限") || !strings.Contains(out, "#42") {
		t.Fatalf("no visible failover notice:\n%s", out)
	}
	if r, _ := cachedWorkspaceRoute("test:c1"); r.cheap {
		t.Fatalf("task still routed cheap: %+v", r)
	}
}
