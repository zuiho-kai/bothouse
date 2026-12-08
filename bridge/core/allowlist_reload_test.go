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
	"time"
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
	cwPadded := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: " desk ", allowFrom: "u1"}}
	ePadded := &Engine{platforms: []Platform{cwPadded}}
	setPlatformAllowFrom(ePadded, map[string]string{"desk": "u1,u9"})
	if cwPadded.AllowFrom() != "u1,u9" {
		t.Fatalf("trimmed custom-named cloud_web AllowFrom = %q, want u1,u9", cwPadded.AllowFrom())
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
		restart := ReloadPlatformEntries(e, []PlatformReloadEntry{
			{Type: "qq", Options: map[string]any{"allow_from": savedCmdAllow}},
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

func TestReloadPlatformEntries_CustomNamedInstances(t *testing.T) {
	deskA := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "deskA", allowFrom: "u1"}}
	deskB := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "deskB", allowFrom: "u2"}}
	e := NewEngine("demo", &stubAgent{}, []Platform{deskA, deskB}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	// Keyed by instance name: each custom-named instance receives its own options.
	ReloadPlatformEntries(e, []PlatformReloadEntry{
		{Type: "cloud_web", Options: map[string]any{"name": "deskA", "allow_from": "u1,u3"}},
		{Type: "cloud_web", Options: map[string]any{"name": "deskB", "allow_from": "u2,u4"}},
	}, nil)
	if deskA.AllowFrom() != "u1,u3" || deskB.AllowFrom() != "u2,u4" {
		t.Fatalf("custom-named reload mismatch: deskA=%q deskB=%q", deskA.AllowFrom(), deskB.AllowFrom())
	}

	// Single custom-named instance without StartOptionsProvider matches its named entry
	// and does not silently adopt an unnamed/renamed entry.
	single := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "deskSingle", allowFrom: "u1"}}
	e2 := NewEngine("single", &stubAgent{}, []Platform{single}, "", LangEnglish)
	t.Cleanup(func() { _ = e2.Stop() })
	if rk := ReloadPlatformEntries(e2, []PlatformReloadEntry{
		{Type: "cloud_web", Options: map[string]any{"allow_from": "u8"}},
	}, nil); len(rk) == 0 {
		t.Fatal("expected restart key when custom-named instance receives unnamed entry")
	}
	if single.AllowFrom() != "u1" {
		t.Fatalf("custom-named instance changed on unnamed entry: %q", single.AllowFrom())
	}
	ReloadPlatformEntries(e2, []PlatformReloadEntry{
		{Type: "cloud_web", Options: map[string]any{"name": "deskSingle", "allow_from": "u9"}},
	}, nil)
	if single.AllowFrom() != "u9" {
		t.Fatalf("single custom-named match = %q, want u9", single.AllowFrom())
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
func (p *fakeStartOptsPlatform) ReloadOptions(opts map[string]any) []string {
	p.reloads++
	return ReloadAllowFromOption(&p.mu, &p.allowFrom, p.startOpts, opts)
}

func TestReloadPlatformEntries_SameTypeMultipleInstances(t *testing.T) {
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

	ReloadPlatformEntries(e, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "tok-a", "allow_from": "u1,u3"}},
		{Type: "discord", Options: map[string]any{"token": "tok-b", "allow_from": "u2,u4"}},
	}, nil)
	if p1.AllowFrom() != "u1,u3" || p2.AllowFrom() != "u2,u4" {
		t.Fatalf("same-type reload mismatch: p1=%q p2=%q", p1.AllowFrom(), p2.AllowFrom())
	}

	// Disabling the first instance on disk must not overwrite it with the second.
	ReloadPlatformEntries(e, []PlatformReloadEntry{
		{Type: "discord", Disabled: true, Options: map[string]any{"token": "tok-a", "allow_from": "u1,u3"}},
		{Type: "discord", Options: map[string]any{"token": "tok-b", "allow_from": "u2,u5"}},
	}, nil)
	if p1.AllowFrom() != "u1,u3" || p2.AllowFrom() != "u2,u5" {
		t.Fatalf("disabled first instance overwritten: p1=%q p2=%q", p1.AllowFrom(), p2.AllowFrom())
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
	ReloadPlatformEntries(eDup, []PlatformReloadEntry{
		{Type: "telegram", Options: map[string]any{"token": "same", "allow_from": "t1,t3"}},
		{Type: "telegram", Options: map[string]any{"token": "same", "allow_from": "t2,t4"}},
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
	ReloadPlatformEntries(eSingle, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "tok-new", "allow_from": "u9"}},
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

func TestMgmt_PatchProjectUsers_PersistsAndDoesNotMutateOnSaveFailure(t *testing.T) {
	m, ts, e := testManagementServer(t, "tok")

	var saved ProjectSettingsUpdate
	var saveErr error
	m.SetSaveProjectSettings(func(_ string, u ProjectSettingsUpdate) error {
		saved = u
		return saveErr
	})

	r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project/users", "tok", map[string]any{
		"default_role": "guest",
		"roles": map[string]any{
			"guest": map[string]any{
				"user_ids":          []string{"u1"},
				"disabled_commands": []string{"shell"},
				"rate_limit": map[string]any{
					"max_messages": 5,
					"window_secs":  30,
				},
			},
		},
	})
	if !r.OK {
		t.Fatalf("PATCH users failed: %s", r.Error)
	}
	if saved.Users == nil || saved.Users.DefaultRole != "guest" || len(saved.Users.Roles) != 1 {
		t.Fatalf("saved Users = %#v", saved.Users)
	}
	if snap := EngineUserRolesSnapshot(e); snap["default_role"] != "guest" {
		t.Fatalf("live userRoles default_role = %v, want guest", snap["default_role"])
	}

	// Omitted window_secs defaults to 60s instead of 0s (which would disable rate limiting).
	r = mgmtPatch(t, ts.URL+"/api/v1/projects/test-project/users", "tok", map[string]any{
		"default_role": "guest",
		"roles": map[string]any{
			"guest": map[string]any{
				"user_ids":   []string{"u1"},
				"rate_limit": map[string]any{"max_messages": 7},
			},
		},
	})
	if !r.OK {
		t.Fatalf("PATCH users without window_secs failed: %s", r.Error)
	}
	if len(saved.Users.Roles) != 1 || saved.Users.Roles[0].RateLimit == nil || saved.Users.Roles[0].RateLimit.Window != 60*time.Second {
		t.Fatalf("saved RateLimit = %#v, want 60s default window", saved.Users.Roles)
	}

	// Failed save must not mutate live userRoles.
	saveErr = errors.New("disk full")
	r = mgmtPatch(t, ts.URL+"/api/v1/projects/test-project/users", "tok", map[string]any{
		"default_role": "admin",
		"roles": map[string]any{
			"admin": map[string]any{"user_ids": []string{"u2"}},
		},
	})
	if r.OK {
		t.Fatal("expected error when save fails")
	}
	if snap := EngineUserRolesSnapshot(e); snap["default_role"] != "guest" {
		t.Fatalf("failed PATCH mutated live userRoles: %v", snap)
	}
}

func TestMgmt_PatchProject_InvalidPlatformAllowFromDoesNotMutateRuntime(t *testing.T) {
	m, ts, e := testManagementServer(t, "tok")
	m.SetSaveProjectSettings(func(_ string, _ ProjectSettingsUpdate) error {
		t.Fatal("saveProjectSettings must not run on invalid payload")
		return nil
	})

	r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]any{
		"disabled_commands":   []string{"shell"},
		"platform_allow_from": map[string]string{"": "u1"},
	})
	if r.OK {
		t.Fatal("expected 400 for empty platform_allow_from key")
	}
	if cmds := e.GetDisabledCommands(); len(cmds) != 0 {
		t.Fatalf("rejected PATCH mutated disabled_commands in memory: %v", cmds)
	}
}

func TestReloadPlatformEntries_DisabledAndEditedInstances(t *testing.T) {
	// 1. Disabling first of three duplicate-token instances keeps ordinal alignment intact.
	dupOpts := func(af string) map[string]any {
		return map[string]any{"token": "same-tok", "allow_from": af}
	}
	d0 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"}, platType: "discord", startOpts: dupOpts("u1")}
	d1 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u2"}, platType: "discord", startOpts: dupOpts("u2")}
	d2 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u3"}, platType: "discord", startOpts: dupOpts("u3")}
	eDup3 := NewEngine("dup3", &stubAgent{}, []Platform{d0, d1, d2}, "", LangEnglish)
	t.Cleanup(func() { _ = eDup3.Stop() })

	started3 := []PlatformReloadEntry{
		{Type: "discord", Options: dupOpts("u1")},
		{Type: "discord", Options: dupOpts("u2")},
		{Type: "discord", Options: dupOpts("u3")},
	}
	next3 := []PlatformReloadEntry{
		{Type: "discord", Disabled: true, Options: dupOpts("u1")},
		{Type: "discord", Options: dupOpts("u20")},
		{Type: "discord", Options: dupOpts("u30")},
	}
	if rk := ReloadPlatformEntries(eDup3, next3, started3); len(rk) != 0 {
		t.Fatalf("unexpected restart keys on allow_from reload: %v", rk)
	}
	if d0.AllowFrom() != "u1" || d1.AllowFrom() != "u20" || d2.AllowFrom() != "u30" {
		t.Fatalf("3-dup disabled-first mismatch: (%q, %q, %q)", d0.AllowFrom(), d1.AllowFrom(), d2.AllowFrom())
	}

	// 2. Disabling first of two duplicate-token instances keeps the disabled one untouched and updates second.
	p0 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"}, platType: "discord", startOpts: dupOpts("u1")}
	p1 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u2"}, platType: "discord", startOpts: dupOpts("u2")}
	eDup2 := NewEngine("dup2", &stubAgent{}, []Platform{p0, p1}, "", LangEnglish)
	t.Cleanup(func() { _ = eDup2.Stop() })
	started2 := []PlatformReloadEntry{
		{Type: "discord", Options: dupOpts("u1")},
		{Type: "discord", Options: dupOpts("u2")},
	}
	next2 := []PlatformReloadEntry{
		{Type: "discord", Disabled: true, Options: dupOpts("u1")},
		{Type: "discord", Options: dupOpts("u22")},
	}
	ReloadPlatformEntries(eDup2, next2, started2)
	if p0.AllowFrom() != "u1" || p1.AllowFrom() != "u22" {
		t.Fatalf("2-dup disabled-first mismatch: (%q, %q)", p0.AllowFrom(), p1.AllowFrom())
	}

	// 3. Disabling sole running instance while adding a second instance must NOT let disabled take new policy.
	sole := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"},
		platType:              "discord",
		startOpts:             map[string]any{"token": "tok-old", "allow_from": "u1"},
	}
	eSole := NewEngine("sole", &stubAgent{}, []Platform{sole}, "", LangEnglish)
	t.Cleanup(func() { _ = eSole.Stop() })
	rkSole := ReloadPlatformEntries(eSole, []PlatformReloadEntry{
		{Type: "discord", Disabled: true, Options: map[string]any{"token": "tok-old", "allow_from": "u1"}},
		{Type: "discord", Options: map[string]any{"token": "tok-new", "allow_from": "*"}},
	}, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "tok-old", "allow_from": "u1"}},
	})
	if sole.AllowFrom() != "u1" {
		t.Fatalf("disabled sole instance adopted new instance policy: %q", sole.AllowFrom())
	}
	if len(rkSole) == 0 {
		t.Fatal("expected restart key for new unmatched active discord instance")
	}

	// 4. Editing token on one of two unnamed same-type instances updates its allow_from and reports restart.
	m0 := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"},
		platType:              "discord",
		startOpts:             map[string]any{"token": "tok-a", "allow_from": "u1"},
	}
	m1 := &fakeStartOptsPlatform{
		fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u2"},
		platType:              "discord",
		startOpts:             map[string]any{"token": "tok-b", "allow_from": "u2"},
	}
	eMulti := NewEngine("multi-edit", &stubAgent{}, []Platform{m0, m1}, "", LangEnglish)
	t.Cleanup(func() { _ = eMulti.Stop() })
	rkEdit := ReloadPlatformEntries(eMulti, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "tok-a-edited", "allow_from": "u3"}},
		{Type: "discord", Options: map[string]any{"token": "tok-b", "allow_from": "u2"}},
	}, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "tok-a", "allow_from": "u1"}},
		{Type: "discord", Options: map[string]any{"token": "tok-b", "allow_from": "u2"}},
	})
	if m0.AllowFrom() != "u3" || m1.AllowFrom() != "u2" {
		t.Fatalf("edited multi-instance mismatch: m0=%q m1=%q", m0.AllowFrom(), m1.AllowFrom())
	}
	if len(rkEdit) == 0 {
		t.Fatal("expected restart key when token changed on one of two same-type instances")
	}

	// 5. Cross-type custom name collision: disabled cloud_web "desk" must not match active discord "desk".
	cwDesk := &fakeCustomNamedCloudWeb{fakeLiveAllowPlatform{name: "desk", allowFrom: "u1"}}
	eCross := NewEngine("cross", &stubAgent{}, []Platform{cwDesk}, "", LangEnglish)
	t.Cleanup(func() { _ = eCross.Stop() })
	rkCross := ReloadPlatformEntries(eCross, []PlatformReloadEntry{
		{Type: "cloud_web", Disabled: true, Options: map[string]any{"name": "desk", "allow_from": "u1"}},
		{Type: "discord", Options: map[string]any{"name": "desk", "allow_from": "*"}},
	}, []PlatformReloadEntry{
		{Type: "cloud_web", Options: map[string]any{"name": "desk", "allow_from": "u1"}},
	})
	if cwDesk.AllowFrom() != "u1" {
		t.Fatalf("cloud_web desk matched discord desk: %q", cwDesk.AllowFrom())
	}
	if len(rkCross) == 0 {
		t.Fatal("expected restart key for new discord desk entry")
	}

	// 6. Duplicate group membership shift: editing first duplicate token must NOT shift ordinal 1 -> 0.
	s0 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"}, platType: "discord", startOpts: dupOpts("u1")}
	s1 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u2"}, platType: "discord", startOpts: dupOpts("u2")}
	eShift := NewEngine("dup-shift", &stubAgent{}, []Platform{s0, s1}, "", LangEnglish)
	t.Cleanup(func() { _ = eShift.Stop() })
	rkShift := ReloadPlatformEntries(eShift, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "new-tok", "allow_from": "u10"}},
		{Type: "discord", Options: dupOpts("u20")},
	}, []PlatformReloadEntry{
		{Type: "discord", Options: dupOpts("u1")},
		{Type: "discord", Options: dupOpts("u2")},
	})
	if s0.AllowFrom() != "u1" || s1.AllowFrom() != "u2" {
		t.Fatalf("shifted duplicate ordinal applied wrong policies: (%q, %q), want (u1, u2)", s0.AllowFrom(), s1.AllowFrom())
	}
	if len(rkShift) < 2 {
		t.Fatalf("expected restart keys for ambiguous duplicate group, got %v", rkShift)
	}

	// 7. Simultaneous multi-instance token edit + reorder must NOT swap policies by position.
	sw0 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u1"}, platType: "discord", startOpts: map[string]any{"token": "tok-a", "allow_from": "u1"}}
	sw1 := &fakeStartOptsPlatform{fakeLiveAllowPlatform: fakeLiveAllowPlatform{name: "discord", allowFrom: "u2"}, platType: "discord", startOpts: map[string]any{"token": "tok-b", "allow_from": "u2"}}
	eSwap := NewEngine("swap", &stubAgent{}, []Platform{sw0, sw1}, "", LangEnglish)
	t.Cleanup(func() { _ = eSwap.Stop() })
	rkSwap := ReloadPlatformEntries(eSwap, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "tok-b2", "allow_from": "u20"}},
		{Type: "discord", Options: map[string]any{"token": "tok-a2", "allow_from": "u10"}},
	}, []PlatformReloadEntry{
		{Type: "discord", Options: map[string]any{"token": "tok-a", "allow_from": "u1"}},
		{Type: "discord", Options: map[string]any{"token": "tok-b", "allow_from": "u2"}},
	})
	if sw0.AllowFrom() != "u1" || sw1.AllowFrom() != "u2" {
		t.Fatalf("positional fallback swapped policies: (%q, %q), want (u1, u2)", sw0.AllowFrom(), sw1.AllowFrom())
	}
	if len(rkSwap) < 2 {
		t.Fatalf("expected restart keys for reordered edited instances, got %v", rkSwap)
	}
}
