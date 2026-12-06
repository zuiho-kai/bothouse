package core

import (
	"context"
	"encoding/json"
	"errors"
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

func (p *fakeLiveAllowPlatform) Name() string               { return p.name }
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
	if saved.PlatformAllowFrom["Telegram"] != " u1,u2 " {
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
	qqbotPlat := &fakeLiveAllowPlatform{name: "qqbot", allowFrom: "bot1"}
	e.platforms = []Platform{qqPlat, qqbotPlat}
	reloads := 0
	e.SetConfigReloadFunc(func() (*ConfigReloadResult, error) {
		reloads++
		return &ConfigReloadResult{}, nil
	})

	m.SetQQSettingsFuncs(
		func(string) (*QQSettings, error) { return &QQSettings{Configured: true, AllowFrom: "100,200"}, nil },
		func(string, QQSettingsUpdate) ([]string, error) { return []string{"allow_from"}, nil },
	)
	m.SetQQBotSettingsFuncs(
		func(string) (*QQBotSettings, error) {
			return &QQBotSettings{Configured: true, AllowFrom: "bot1,bot2"}, nil
		},
		func(string, QQBotSettingsUpdate) ([]string, error) { return []string{"allow_from"}, nil },
	)

	ts := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	t.Cleanup(ts.Close)

	for _, tc := range []struct {
		url  string
		body map[string]any
	}{
		{ts.URL + "/api/v1/projects/test-project/qq/settings", map[string]any{"allow_from": "100,200"}},
		{ts.URL + "/api/v1/projects/test-project/qqbot/settings", map[string]any{"allow_from": "bot1,bot2"}},
	} {
		r, status := qqRequest(t, http.MethodPatch, tc.url, "tok", tc.body)
		if status != http.StatusOK || !r.OK {
			t.Fatalf("PATCH %s failed: status=%d err=%s", tc.url, status, r.Error)
		}
		var out struct {
			RestartRequired bool `json:"restart_required"`
		}
		if err := json.Unmarshal(r.Data, &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if out.RestartRequired {
			t.Fatalf("%s returned restart_required=true, want false", tc.url)
		}
	}
	if qqPlat.AllowFrom() != "100,200" || qqbotPlat.AllowFrom() != "bot1,bot2" || reloads != 2 {
		t.Fatalf("qq=%q qqbot=%q reloads=%d", qqPlat.AllowFrom(), qqbotPlat.AllowFrom(), reloads)
	}
}
