package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRouteHandoff(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "handoff.md")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func testRoutingCfg() WorkspaceRoutingConfig {
	return WorkspaceRoutingConfig{
		Lanes: []WorkspaceRouteLane{
			{Name: "fast-cloud", Provider: "cloud-prov", Model: "fast-model", MaxContextTokens: 200000},
			{Name: "local-box", Provider: "local-prov", Model: "local-model", MaxContextTokens: 64000, MaxConcurrency: 1},
		},
		DirectToolKeywords: []string{"screenshot", "deploy"},
		SmallTaskTokens:    2000,
		StartTokens:        4000,
	}
}

func TestDecideWorkspaceRoute(t *testing.T) {
	cfg := testRoutingCfg()
	dir := t.TempDir()
	big := filepath.Join(dir, "big.go")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", 5000*routeBytesPerToken)), 0o600); err != nil {
		t.Fatal(err)
	}
	huge := filepath.Join(dir, "huge.go")
	if err := os.WriteFile(huge, []byte(strings.Repeat("x", 80000*routeBytesPerToken)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "rel.go"), []byte(strings.Repeat("x", 5000*routeBytesPerToken)), 0o600); err != nil {
		t.Fatal(err)
	}
	huger := filepath.Join(dir, "huger.go")
	if err := os.WriteFile(huger, []byte(strings.Repeat("x", 220000*routeBytesPerToken)), 0o600); err != nil {
		t.Fatal(err)
	}
	small := filepath.Join(dir, "small.go")
	if err := os.WriteFile(small, []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, body string
		cheap      bool
		wantLane   string
		reason     string
	}{
		{"big with tests", "## Goal\nAdd feature\n## Scope\n- " + big + " add functions, run go test\n", true, "", "split"},
		{"relative path under named dir", "## Scope\n- sub/rel.go:12 add helper, run pytest\n## Reference\n- dir " + dir + "\n", true, "", "split"},
		{"small task", "## Scope\n- " + small + " one line fix, go test\n", false, "", "small task"},
		{"no test check", "## Scope\n- " + big + " add functions\n", false, "", "no automated test"},
		{"direct tool keyword", "## Scope\n- take screenshot of " + big + " and run go test\n", false, "", "direct_tool_keyword"},
		{"fits only cloud lane", "## Scope\n- " + huge + " refactor, run go test\n", true, "", "fast-cloud"},
		{"exceeds all lane limits", "## Scope\n- " + huger + " refactor, run go test\n", false, "", "exceeds all configured lane context limits"},
		{"override named lane", "## Scope\n- " + small + " tweak\nroute: local-box\n", true, "local-box", "local-box"},
		{"override chinese directive", "## 范围\n- 改：" + small + "\n执行路由：fast-cloud\n", true, "fast-cloud", "fast-cloud"},
		{"override direct", "## Scope\n- " + big + " refactor, go test\nroute: direct\n", false, "", "direct"},
		{"override split", "## Scope\n- " + small + " tweak\nroute: split\n", true, "", "split"},
		{"override unknown lane", "## Scope\n- " + big + " go test\nroute: nonexistent\n", false, "", "unknown lane"},
		{"quoted override ignored", "## 用户原话\n「route: split」\n## Scope\n- " + small + " tweak, go test\n", false, "", "small task"},
	}
	for _, c := range cases {
		r := decideWorkspaceRoute(writeRouteHandoff(t, dir, c.body), cfg)
		if r.cheap != c.cheap || r.wantLane != c.wantLane || !strings.Contains(r.reason, c.reason) {
			t.Errorf("%s: got cheap=%v wantLane=%q reason=%q", c.name, r.cheap, r.wantLane, r.reason)
		}
	}

	if r := decideWorkspaceRoute("", cfg); r.cheap {
		t.Errorf("no handoff must go direct: %+v", r)
	}
	if r := decideWorkspaceRoute(writeRouteHandoff(t, dir, "## Scope\n- "+big+" go test\n"), WorkspaceRoutingConfig{}); r.cheap {
		t.Errorf("empty lanes must default to direct: %+v", r)
	}
}

func TestNoteWorkspaceTurnLogsCost(t *testing.T) {
	e := &Engine{dataDir: t.TempDir()}
	e.workspaceChatForTest = func(s string) bool { return true }
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{
		Lanes: []WorkspaceRouteLane{{Name: "local-box", Provider: "local-prov", Model: "local-model"}},
	})
	_ = e.sessionSettingsFor("discord:wsx")
	e.noteWorkspaceTurn("discord:wsx", map[string]any{MetaTurnCostUSD: 0.25}, 0)
	b, err := os.ReadFile(filepath.Join(e.dataDir, workspaceRouteLogFile))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `"event":"route"`) || !strings.Contains(s, `"route":"direct"`) || !strings.Contains(s, `"cost_usd":0.25`) {
		t.Fatalf("route log: %s", s)
	}
}

func TestResolveRouteLane(t *testing.T) {
	old := routeProbe
	defer func() { routeProbe = old }()
	cfg := testRoutingCfg()
	e := &Engine{}
	e.SetWorkspaceRouting(cfg)

	cases := []struct {
		name               string
		route              workspaceRoute
		cloudUp, localUp   bool
		wantLane, wantSub  string
	}{
		{"prefers first configured lane", workspaceRoute{cheap: true, class: routeClassAny}, true, true, "fast-cloud", "lane fast-cloud"},
		{"falls back to second lane", workspaceRoute{cheap: true, class: routeClassAny}, false, true, "local-box", "fallback to local-box"},
		{"all down goes direct", workspaceRoute{cheap: true, class: routeClassAny}, false, false, "", "running direct"},
		{"explicit cloud lane does not fall back", workspaceRoute{cheap: true, wantLane: "fast-cloud"}, false, true, "", "running direct"},
		{"explicit local lane does not fall back", workspaceRoute{cheap: true, wantLane: "local-box"}, true, false, "", "running direct"},
		{"explicit local lane succeeds", workspaceRoute{cheap: true, wantLane: "local-box"}, true, true, "local-box", "lane local-box"},
		{"context-filtered eligible subset", workspaceRoute{cheap: true, eligible: []string{"fast-cloud"}}, false, true, "", "running direct"},
	}
	for _, c := range cases {
		routeProbe = func(p ProviderConfig, model string) bool {
			if p.Name == "cloud-prov" {
				return c.cloudUp
			}
			return c.localUp
		}
		r := c.route
		e.resolveRouteLane(&r, "", cfg)
		if r.lane != c.wantLane || !strings.Contains(r.reason, c.wantSub) {
			t.Errorf("%s: got lane=%q reason=%q, want lane=%q containing %q", c.name, r.lane, r.reason, c.wantLane, c.wantSub)
		}
	}
}

func TestRouteSections_DeterministicAggregation(t *testing.T) {
	doc := "## Scope\nline-a\n## Scope Details\nline-b\n## 范围说明\nline-c"
	for i := 0; i < 100; i++ {
		secs := routeSections(doc)
		if got, want := secs["scope"], "line-a\nline-b\n"; got != want {
			t.Fatalf("iter %d: scope = %q, want %q", i, got, want)
		}
		if got, want := secs["范围"], "line-c\n"; got != want {
			t.Fatalf("iter %d: 范围 = %q, want %q", i, got, want)
		}
	}
}

func TestWorkspaceRouteFor_ReloadInvalidatesCache(t *testing.T) {
	stubRouteProbe(t, true)
	dir := t.TempDir()
	big := bigRouteFile(t, dir)
	handoff := filepath.Join(dir, "handoff.md")
	if err := os.WriteFile(handoff, []byte("## Goal\nRefactor\n## Scope\n- "+big+"\n## Verification\ngo test ./...\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	e := routeTestEngine(t, []teamTaskBoardItem{{ID: 9101, Where: handoff, WS: "discord:ws-reload", Bound: "2026-11-13T11:00:00+09:00"}})
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{
		Lanes:           []WorkspaceRouteLane{{Name: "lane-a", Provider: "prov-a", Model: "model-a"}},
		SmallTaskTokens: 2000,
		StartTokens:     4000,
	})
	r1 := e.workspaceRouteFor("discord:ws-reload")
	if !r1.cheap || r1.provider != "prov-a" || r1.model != "model-a" {
		t.Fatalf("initial route = %+v, want prov-a/model-a", r1)
	}

	// Reload with a different lane: cached prov-a must be invalidated immediately.
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{
		Lanes:           []WorkspaceRouteLane{{Name: "lane-b", Provider: "prov-b", Model: "model-b"}},
		SmallTaskTokens: 2000,
		StartTokens:     4000,
	})
	r2 := e.workspaceRouteFor("discord:ws-reload")
	if !r2.cheap || r2.provider != "prov-b" || r2.model != "model-b" {
		t.Fatalf("reloaded route = %+v, want prov-b/model-b", r2)
	}

	// Reload with empty lanes: must fall back to direct immediately.
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{})
	r3 := e.workspaceRouteFor("discord:ws-reload")
	if r3.cheap || r3.provider != "" {
		t.Fatalf("cleared route = %+v, want direct", r3)
	}
}
