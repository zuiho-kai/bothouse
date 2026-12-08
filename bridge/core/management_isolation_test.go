package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestIsolationEndpointGetAndSave(t *testing.T) {
	m, _, e := testManagementServer(t, "tok")
	dir := t.TempDir()
	m.SetWizard(nil, dir)
	e.sessions = NewSessionManager(filepath.Join(dir, "sessions", "lead.json"))
	e.sessions.GetOrCreateActive("discord:9001:user-1")
	e.sessions.UpdateUserMeta("discord:9001:user-1", "User One", "Private Room")
	m.RegisterEngine("role-a", e)
	e2 := &Engine{name: "role-b", dataDir: dir}
	m.RegisterEngine("role-b", e2)

	ts := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	t.Cleanup(ts.Close)

	reloads := 0
	featureOn := false
	e.SetConfigReloadFunc(func() (*ConfigReloadResult, error) {
		reloads++
		e.SetChannelIsolationEnabled(featureOn)
		return &ConfigReloadResult{}, nil
	})
	m.SetFeatureFuncs(
		func() (FeatureList, error) {
			return FeatureList{
				Features: []map[string]any{
					{"key": "channel_isolation.enabled", "on": featureOn},
				},
			}, nil
		},
		func(project, key string, on bool) (bool, error) {
			if project == "" && key == "channel_isolation.enabled" {
				featureOn = on
			}
			return false, nil
		},
	)

	r := mgmtGet(t, ts.URL+"/api/v1/isolation", "tok")
	var got IsolationSettingsResp
	if !r.OK || json.Unmarshal(r.Data, &got) != nil {
		t.Fatalf("GET /isolation failed: ok=%v err=%s data=%s", r.OK, r.Error, r.Data)
	}
	if got.Enabled || len(got.Rules) != 0 {
		t.Fatalf("expected default disabled & empty rules, got %+v", got)
	}
	if len(got.Roles) < 2 || len(got.Channels) != 1 || got.Channels[0].Key != "discord:9001" || got.Channels[0].Name != "Private Room" {
		t.Fatalf("unexpected roles/channels: %+v", got)
	}

	wantOn := true
	r = mgmtPost(t, ts.URL+"/api/v1/isolation", "tok", isolationSaveReq{
		Enabled: &wantOn,
		Rules: []ChannelIsolationRule{
			{Channel: "discord:9001", DenyBots: []string{"dsh:role-b", "role-b"}},
		},
	})
	if !r.OK || json.Unmarshal(r.Data, &got) != nil {
		t.Fatalf("POST /isolation failed: ok=%v err=%s data=%s", r.OK, r.Error, r.Data)
	}
	if !got.Enabled || len(got.Rules) != 1 || got.Rules[0].Channel != "discord:9001" {
		t.Fatalf("unexpected saved state: %+v", got)
	}
	if len(got.Rules[0].DenyBots) != 1 || got.Rules[0].DenyBots[0] != "role-b" {
		t.Fatalf("expected normalized deny_bots, got %+v", got.Rules[0].DenyBots)
	}
	if reloads < 1 {
		t.Fatalf("expected reload after toggling enabled, got %d", reloads)
	}
	if _, err := os.Stat(filepath.Join(dir, "channel_isolation.json")); err != nil {
		t.Fatalf("expected channel_isolation.json to be written: %v", err)
	}

	// Reject invalid rule with empty deny_bots.
	bad := mgmtPost(t, ts.URL+"/api/v1/isolation", "tok", isolationSaveReq{
		Rules: []ChannelIsolationRule{{Channel: "discord:9001", DenyBots: nil}},
	})
	if bad.OK {
		t.Fatal("expected invalid rule with empty deny_bots to fail")
	}
}
