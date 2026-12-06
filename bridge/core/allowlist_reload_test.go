package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

type fakeLiveAllowPlatform struct {
	name      string
	mu        sync.RWMutex
	allowFrom string
	reloads   int
}

func (p *fakeLiveAllowPlatform) Name() string { return p.name }

type fakeCustomNamedCloudWeb struct {
	fakeLiveAllowPlatform
}

func (p *fakeCustomNamedCloudWeb) PlatformType() string     { return "cloud_web" }
func (p *fakeLiveAllowPlatform) Start(MessageHandler) error { return nil }
func (p *fakeLiveAllowPlatform) Reply(context.Context, any, string) error {
	return nil
}
func (p *fakeLiveAllowPlatform) Send(context.Context, any, string) error {
	return nil
}
func (p *fakeLiveAllowPlatform) Stop() error { return nil }

func (p *fakeLiveAllowPlatform) SetAllowFrom(allowFrom string) {
	WriteLiveString(&p.mu, &p.allowFrom, allowFrom)
}

func (p *fakeLiveAllowPlatform) AllowFrom() string {
	return ReadLiveString(&p.mu, &p.allowFrom)
}

func (p *fakeLiveAllowPlatform) ReloadOptions(opts map[string]any) []string {
	p.reloads++
	v, _ := opts["allow_from"].(string)
	p.SetAllowFrom(v)
	return nil
}

func TestChangedOptionKeysAndReloadAllowFrom(t *testing.T) {
	start := map[string]any{
		"token":       "t1",
		"allow_from":  "u1",
		"cc_project":  "p1",
		"cc_data_dir": "/d",
		"old_key":     "x",
	}
	next := map[string]any{
		"token":      "t1",
		"allow_from": "u1,u2",
		"new_key":    "y",
	}
	var mu sync.RWMutex
	allowFrom := "u1"
	restart := ReloadAllowFromOption(&mu, &allowFrom, start, next)
	if allowFrom != "u1,u2" {
		t.Fatalf("allowFrom = %q, want u1,u2", allowFrom)
	}
	want := []string{"new_key", "old_key"}
	if !reflect.DeepEqual(restart, want) {
		t.Fatalf("restart = %v, want %v", restart, want)
	}

	// Non-string allow_from must retain the previous restriction instead of clearing to "".
	_ = ReloadAllowFromOption(&mu, &allowFrom, start, map[string]any{"token": "t1", "allow_from": []string{"u1"}})
	if allowFrom != "u1,u2" {
		t.Fatalf("non-string allow_from cleared allowFrom to %q, want u1,u2", allowFrom)
	}

	// Custom-named cloud_web platform matches config key "cloud_web" via PlatformType().
	cw := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "desk", allowFrom: "u1"}}
	e := &Engine{platforms: []Platform{cw}}
	setPlatformAllowFrom(e, map[string]string{"cloud_web": "u1,u2"})
	if cw.AllowFrom() != "u1,u2" {
		t.Fatalf("custom-named cloud_web AllowFrom = %q, want u1,u2", cw.AllowFrom())
	}
	cw.ReloadOptions(map[string]any{"allow_from": "u3"})
	if cw.AllowFrom() != "u3" {
		t.Fatalf("custom-named cloud_web ReloadOptions = %q, want u3", cw.AllowFrom())
	}
}

func TestMgmt_PatchProjectUpdatesPlatformAllowFromLive(t *testing.T) {
	m, _, e := testManagementServer(t, "tok")
	plat := &fakeLiveAllowPlatform{name: "telegram", allowFrom: "u1"}
	e.platforms = []Platform{plat}

	var saved ProjectSettingsUpdate
	saveErr := error(nil)
	m.SetSaveProjectSettings(func(_ string, u ProjectSettingsUpdate) error {
		saved = u
		return saveErr
	})

	ts := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	t.Cleanup(ts.Close)

	// Persist succeeds: admin_from and platform_allow_from apply live without restart_required.
	r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]any{
		"admin_from":          "a1,a2",
		"platform_allow_from": map[string]string{"Telegram": " u1,u2 "},
	})
	if !r.OK {
		t.Fatalf("PATCH failed: %s", r.Error)
	}
	var resp struct {
		RestartRequired bool `json:"restart_required"`
	}
	if err := json.Unmarshal(r.Data, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.RestartRequired {
		t.Fatal("restart_required = true, want false for allowlist update")
	}
	if plat.AllowFrom() != "u1,u2" {
		t.Fatalf("live allowFrom = %q, want u1,u2", plat.AllowFrom())
	}
	if !e.isAdmin("a2") {
		t.Fatal("expected a2 to become admin immediately")
	}
	if saved.PlatformAllowFrom["telegram"] != "u1,u2" {
		t.Fatalf("saved PlatformAllowFrom = %v", saved.PlatformAllowFrom)
	}

	// Failed save must not mutate running platform allowFrom.
	saveErr = errors.New("disk full")
	r = mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]any{
		"platform_allow_from": map[string]string{"telegram": "u3"},
	})
	if r.OK {
		t.Fatal("expected error when save fails")
	}
	if plat.AllowFrom() != "u1,u2" {
		t.Fatalf("live allowFrom changed on failed save: %q", plat.AllowFrom())
	}
}

func TestMgmt_PatchQQAndQQBotSettingsReloadLive(t *testing.T) {
	m, _, e := testManagementServer(t, "tok")
	qqPlat := &fakeLiveAllowPlatform{name: "qq", allowFrom: "100"}
	e.platforms = []Platform{qqPlat}
	savedCmdAllow := "100"
	e.SetConfigReloadFunc(func() (*ConfigReloadResult, error) {
		restart := e.ReloadPlatformOptions(map[string]map[string]any{
			"qq": {"allow_from": savedCmdAllow},
		}, nil)
		return &ConfigReloadResult{RestartKeys: restart}, nil
	})

	m.SetQQSettingsFuncs(
		func(string) (*QQSettings, error) {
			return &QQSettings{Configured: true, CommandAllowFrom: savedCmdAllow}, nil
		},
		func(_ string, u QQSettingsUpdate) ([]string, error) {
			if u.CommandAllowFrom != nil {
				savedCmdAllow = *u.CommandAllowFrom
				return []string{"command_allow_from"}, nil
			}
			return nil, nil
		},
	)
	m.SetQQBotSettingsFuncs(
		func(string) (*QQBotSettings, error) { return &QQBotSettings{Configured: true, AllowFrom: "bot1"}, nil },
		func(_ string, u QQBotSettingsUpdate) ([]string, error) {
			if u.AllowFrom != nil {
				return nil, fmt.Errorf("%w: allow_from is saved through PATCH /projects/test-project", ErrInvalidQQBotSettings)
			}
			if u.MarkdownSupport != nil {
				return []string{"markdown_support"}, nil
			}
			return nil, nil
		},
	)

	ts := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	t.Cleanup(ts.Close)

	r, status := qqRequest(t, http.MethodPatch, ts.URL+"/api/v1/projects/test-project/qq/settings", "tok", map[string]any{
		"command_allow_from": "100,200",
	})
	if status != http.StatusOK || !r.OK {
		t.Fatalf("PATCH qq/settings failed: status=%d err=%s", status, r.Error)
	}
	var out struct {
		RestartRequired bool `json:"restart_required"`
	}
	if err := json.Unmarshal(r.Data, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.RestartRequired {
		t.Fatal("qq/settings returned restart_required=true, want false for live command_allow_from")
	}
	if qqPlat.reloads != 1 || qqPlat.AllowFrom() != "100,200" {
		t.Fatalf("qq reloads=%d allowFrom=%q", qqPlat.reloads, qqPlat.AllowFrom())
	}

	// QQBot rejects allow_from on /qqbot/settings (must use PATCH /projects/{name}).
	_, status = qqRequest(t, http.MethodPatch, ts.URL+"/api/v1/projects/test-project/qqbot/settings", "tok", map[string]any{
		"allow_from": "bot1,bot2",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("qqbot allow_from status = %d, want 400", status)
	}

	// Stopped/absent platform still reports restart_required=true when a setting changed.
	r, status = qqRequest(t, http.MethodPatch, ts.URL+"/api/v1/projects/test-project/qqbot/settings", "tok", map[string]any{
		"markdown_support": true,
	})
	if status != http.StatusOK || !r.OK {
		t.Fatalf("PATCH qqbot/settings failed: status=%d err=%s", status, r.Error)
	}
	var qqbotOut struct {
		RestartRequired bool `json:"restart_required"`
	}
	if err := json.Unmarshal(r.Data, &qqbotOut); err != nil {
		t.Fatalf("decode qqbot: %v", err)
	}
	if !qqbotOut.RestartRequired {
		t.Fatal("stopped qqbot settings change reported restart_required=false, want true")
	}
}

func TestReloadPlatformOptions_CustomNamedInstances(t *testing.T) {
	deskA := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "deskA", allowFrom: "u1"}}
	deskB := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "deskB", allowFrom: "u2"}}
	e := NewEngine("demo", &stubAgent{}, []Platform{deskA, deskB}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	// Keyed by instance name: each custom-named instance receives its own options.
	e.ReloadPlatformOptions(map[string]map[string]any{
		"deskA": {"allow_from": "u1,u3"},
		"deskB": {"allow_from": "u2,u4"},
	}, nil)
	if deskA.AllowFrom() != "u1,u3" || deskB.AllowFrom() != "u2,u4" {
		t.Fatalf("custom-named reload mismatch: deskA=%q deskB=%q", deskA.AllowFrom(), deskB.AllowFrom())
	}

	// Single custom-named instance still falls back to platform type key when caller provides it.
	single := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "deskSingle", allowFrom: "u1"}}
	e2 := NewEngine("single", &stubAgent{}, []Platform{single}, "", LangEnglish)
	t.Cleanup(func() { _ = e2.Stop() })
	e2.ReloadPlatformOptions(map[string]map[string]any{
		"cloud_web": {"allow_from": "u9"},
	}, nil)
	if single.AllowFrom() != "u9" {
		t.Fatalf("single custom-named fallback = %q, want u9", single.AllowFrom())
	}
}

func TestMgmt_PatchProjectRejectsConflictingAllowFromAliases(t *testing.T) {
	m, ts, e := testManagementServer(t, "tok")
	plat := &fakeLiveAllowPlatform{name: "telegram", allowFrom: "u1"}
	e.platforms = []Platform{plat}
	savedCalled := false
	m.SetSaveProjectSettings(func(_ string, _ ProjectSettingsUpdate) error {
		savedCalled = true
		return nil
	})

	r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]any{
		"platform_allow_from": map[string]string{
			"telegram": "u1",
			"Telegram": "u2",
		},
	})
	if r.OK {
		t.Fatal("expected conflicting alias rejection")
	}
	if savedCalled || plat.AllowFrom() != "u1" {
		t.Fatalf("conflicting alias mutated state: saved=%v allowFrom=%q", savedCalled, plat.AllowFrom())
	}
}

type fakeStartOptsPlatform struct {
	fakeLiveAllowPlatform
	platType  string
	startOpts map[string]any
}

func (p *fakeStartOptsPlatform) PlatformType() string          { return p.platType }
func (p *fakeStartOptsPlatform) StartOptions() map[string]any  { return maps.Clone(p.startOpts) }

func TestReloadPlatformOptions_SameTypeMultipleInstances(t *testing.T) {
	p1 := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"},
		platType:              "discord",
		startOpts:             map[string]any{"token": "tok-a", "allow_from": "u1"},
	}
	p2 := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u2"},
		platType:              "discord",
		startOpts:             map[string]any{"token": "tok-b", "allow_from": "u2"},
	}
	e := NewEngine("demo", &stubAgent{}, []Platform{p1, p2}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	key1 := PlatformInstanceBaseKey("discord", p1.startOpts)
	key2 := PlatformInstanceBaseKey("discord", p2.startOpts)
	if key1 == key2 {
		t.Fatalf("distinct tokens produced identical keys: %q", key1)
	}

	e.ReloadPlatformOptions(map[string]map[string]any{
		key1: {"token": "tok-a", "allow_from": "u1,u3"},
		key2: {"token": "tok-b", "allow_from": "u2,u4"},
	}, nil)
	if p1.AllowFrom() != "u1,u3" || p2.AllowFrom() != "u2,u4" {
		t.Fatalf("same-type reload mismatch: p1=%q p2=%q", p1.AllowFrom(), p2.AllowFrom())
	}

	// Omitting the first instance (e.g. disabled on disk) must not overwrite it with the second.
	e.ReloadPlatformOptions(map[string]map[string]any{
		key2: {"token": "tok-b", "allow_from": "u2,u5"},
	}, nil)
	if p1.AllowFrom() != "u1,u3" || p2.AllowFrom() != "u2,u5" {
		t.Fatalf("omitted first instance overwritten: p1=%q p2=%q", p1.AllowFrom(), p2.AllowFrom())
	}

	// Identical base keys fall back to ordinal disambiguation (#0, #1).
	dup1 := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "telegram", allowFrom: "t1"},
		platType:              "telegram",
		startOpts:             map[string]any{"token": "same"},
	}
	dup2 := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "telegram", allowFrom: "t2"},
		platType:              "telegram",
		startOpts:             map[string]any{"token": "same"},
	}
	eDup := NewEngine("dup", &stubAgent{}, []Platform{dup1, dup2}, "", LangEnglish)
	t.Cleanup(func() { _ = eDup.Stop() })
	dupBase := PlatformInstanceBaseKey("telegram", dup1.startOpts)
	eDup.ReloadPlatformOptions(map[string]map[string]any{
		dupBase + "#0": {"token": "same", "allow_from": "t1,t3"},
		dupBase + "#1": {"token": "same", "allow_from": "t2,t4"},
	}, nil)
	if dup1.AllowFrom() != "t1,t3" || dup2.AllowFrom() != "t2,t4" {
		t.Fatalf("duplicate-key ordinal reload mismatch: dup1=%q dup2=%q", dup1.AllowFrom(), dup2.AllowFrom())
	}

	// Single instance whose identifying token changed still matches the lone entry of its type.
	single := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"},
		platType:              "discord",
		startOpts:             map[string]any{"token": "tok-old"},
	}
	eSingle := NewEngine("single", &stubAgent{}, []Platform{single}, "", LangEnglish)
	t.Cleanup(func() { _ = eSingle.Stop() })
	newKey := PlatformInstanceBaseKey("discord", map[string]any{"token": "tok-new"})
	eSingle.ReloadPlatformOptions(map[string]map[string]any{
		newKey: {"token": "tok-new", "allow_from": "u9"},
	}, nil)
	if single.AllowFrom() != "u9" {
		t.Fatalf("single instance token-change fallback = %q, want u9", single.AllowFrom())
	}
}

func TestEngine_AdminFromAndUserRolesSnapshot(t *testing.T) {
	e := NewEngine("demo", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	e.SetAdminFrom(" a1 , a2 ")
	if got := EngineAdminFrom(e); got != "a1 , a2" {
		t.Fatalf("EngineAdminFrom = %q, want %q", got, "a1 , a2")
	}

	emptySnap := EngineUserRolesSnapshot(e)
	if emptySnap["configured"] != false {
		t.Fatalf("initial EngineUserRolesSnapshot = %v, want configured=false", emptySnap)
	}

	roles := []RoleInput{
		{Name: "guest", UserIDs: []string{"U2", "u1"}, DisabledCommands: []string{"shell"}},
	}
	urm := NewUserRoleManager()
	urm.Configure("guest", roles)
	e.SetUserRoles(urm)

	want := SnapshotRoleInputs("guest", roles)
	if !reflect.DeepEqual(EngineUserRolesSnapshot(e), want) {
		t.Fatalf("EngineUserRolesSnapshot = %v, want %v", EngineUserRolesSnapshot(e), want)
	}
}
