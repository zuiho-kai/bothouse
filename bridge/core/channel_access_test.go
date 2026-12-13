package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type accessAgent struct {
	stubAgent
	name, mode string
}

func (a *accessAgent) Name() string    { return a.name }
func (a *accessAgent) GetMode() string { return a.mode }

func TestDefaultAgentMode(t *testing.T) {
	data, err := os.ReadFile("testdata/permission-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	var defaults map[string]string
	if err := json.Unmarshal(data, &defaults); err != nil {
		t.Fatal(err)
	}
	for agent, want := range defaults {
		if got := DefaultAgentMode(agent); got != want {
			t.Errorf("%s default = %q, want %q", agent, got, want)
		}
	}
}

func TestAccessModeTables(t *testing.T) {
	cc := &accessAgent{name: "claudecode", mode: "bypassPermissions"}
	cx := &accessAgent{name: "codex", mode: "yolo"}
	dsh := &accessAgent{name: "dsh", mode: "workspace-write"}
	other := &accessAgent{name: "unknown", mode: "yolo"}
	cases := []struct {
		a           Agent
		level, want string
	}{
		{cc, "full", "bypassPermissions"}, {cc, "edit", "acceptEdits"}, {cc, "ask", "default"}, {cc, "readonly", "plan"},
		{cx, "full", "yolo"}, {cx, "edit", "full-auto"}, {cx, "ask", "suggest"}, {cx, "readonly", "suggest"},
		{dsh, "full", "danger-full-access"}, {dsh, "edit", ""}, {dsh, "ask", "workspace-write"}, {dsh, "readonly", "read-only"},
		{other, "ask", ""}, {cc, "bogus", ""},
	}
	for _, c := range cases {
		if got := AccessModeFor(c.a, c.level); got != c.want {
			t.Errorf("%s/%s = %q, want %q", c.a.Name(), c.level, got, c.want)
		}
	}
	for mode, want := range map[string]string{"bypassPermissions": "full", "acceptEdits": "edit", "plan": "readonly",
		"default": "ask", "suggest": "ask", "full-auto": "edit", "workspace-write": "ask", "danger-full-access": "full", "read-only": "readonly", "weird": "unknown"} {
		if got := AccessLevelOfMode(mode); got != want {
			t.Errorf("AccessLevelOfMode(%q) = %q, want %q", mode, got, want)
		}
	}
	if AccessSupported(other) || !AccessSupported(cc) || !AccessSupported(dsh) {
		t.Error("AccessSupported wrong")
	}
}

func TestChannelAccessProjectState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	ps := NewProjectStateStore(path)
	if !ps.SetChannelAccess("k", "ask") || ps.SetChannelAccess("k", "ask") {
		t.Fatal("set must report a change once")
	}
	ps.Save()
	if got := NewProjectStateStore(path).ChannelAccess("k"); got != "ask" {
		t.Fatalf("after reload = %q, want ask", got)
	}
	if !ps.SetChannelAccess("k", "") || ps.SetChannelAccess("k", "") || ps.ChannelAccess("k") != "" {
		t.Fatal("clearing must report a change once")
	}
}

func TestChannelAccessFrameToSettingsAndApproval(t *testing.T) {
	agent := &accessAgent{name: "claudecode", mode: "bypassPermissions"}
	e := NewEngine("test", agent, nil, filepath.Join(t.TempDir(), "s.json"), LangEnglish)
	t.Cleanup(func() { e.Stop() })
	e.projectState = NewProjectStateStore(filepath.Join(t.TempDir(), "p.json"))
	key := "cloud_web:room:user"
	say := func(level *string) { routeChannelAccess(e, &Message{SessionKey: key, Access: level}) }
	ptr := func(s string) *string { return &s }

	if got := e.sessionSettingsFor(key).Mode; got != "" {
		t.Fatalf("no level picked: mode %q, want none", got)
	}
	say(ptr("ask"))
	st := e.sessionSettingsFor(key)
	if st.Mode != "default" {
		t.Fatalf("ask: mode %q, want default", st.Mode)
	}
	if startApproveAll(agent, st) {
		t.Fatal("a member that is full access by itself must not auto-approve once the channel says ask")
	}
	say(nil) // says nothing: keeps
	if e.sessionSettingsFor(key).Mode != "default" {
		t.Fatal("a message that states nothing must keep the level")
	}
	say(ptr("full")) // same as own mode: no override, so no needless recycle
	st = e.sessionSettingsFor(key)
	if st.Mode != "" || !startApproveAll(agent, st) {
		t.Fatalf("full: mode %q approve %v, want own mode and auto-approve", st.Mode, startApproveAll(agent, st))
	}
	say(ptr("edit"))
	say(ptr("")) // stated but empty: cleared
	if e.projectState.ChannelAccess(key) != "" {
		t.Fatal("an empty level must clear")
	}
	// A different level than the running state's recycles it.
	if (SessionSettings{Mode: "default"}) == (SessionSettings{}) {
		t.Fatal("settings must differ so the session recycles")
	}
	// A member that is on ask by itself and the channel says full.
	askAgent := &accessAgent{name: "claudecode", mode: "default"}
	if !startApproveAll(askAgent, SessionSettings{Mode: "bypassPermissions"}) || startApproveAll(askAgent, SessionSettings{}) {
		t.Fatal("approval must follow the session's mode")
	}
}

func TestManagementAccess(t *testing.T) {
	fence := AccessFenceLevel
	AccessFenceLevel = func(cli, roleDir, mode string) string {
		if AccessLevelOfMode(mode) == "full" {
			return "off"
		}
		return "full"
	}
	t.Cleanup(func() { AccessFenceLevel = fence })
	mgmt := NewManagementServer(0, "tok", nil)
	for name, a := range map[string]Agent{
		"cc": &accessAgent{name: "claudecode", mode: "bypassPermissions"},
		"ds": &accessAgent{name: "dsh", mode: "workspace-write"},
		"tm": &accessAgent{name: "tmux", mode: "yolo"},
	} {
		e := NewEngine(name, a, nil, "", LangEnglish)
		t.Cleanup(func() { e.Stop() })
		mgmt.RegisterEngine(name, e)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/access", nil).WithContext(context.Background())
	mgmt.handleAccess(rec, req)
	var env struct {
		Data struct {
			Projects []AccessProject `json:"projects"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || len(env.Data.Projects) != 3 {
		t.Fatalf("body %s err %v", rec.Body.String(), err)
	}
	t.Log(rec.Body.String())
	cc, ds, tm := env.Data.Projects[0], env.Data.Projects[1], env.Data.Projects[2]
	if cc.Project != "cc" || cc.Own.Level != "full" || cc.Own.Fence != "off" || cc.Levels["ask"].Mode != "default" || cc.Levels["ask"].Fence != "full" {
		t.Fatalf("cc = %+v", cc)
	}
	if ds.Project != "ds" || ds.Own.Mode != "workspace-write" || ds.Levels["full"].Mode != "danger-full-access" || ds.Levels["ask"].Mode != "workspace-write" || ds.Levels["readonly"].Mode != "read-only" {
		t.Fatalf("ds = %+v", ds)
	}
	if tm.Levels != nil || tm.Own.Mode != "yolo" {
		t.Fatalf("an unsupported CLI must list no levels: %+v", tm)
	}
}
