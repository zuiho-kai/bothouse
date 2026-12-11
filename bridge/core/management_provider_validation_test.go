package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func newProviderValidationServer(t *testing.T, agent *stubProviderAgent) (*ManagementServer, *httptest.Server) {
	t.Helper()
	e := NewEngine("proj", agent, nil, "", LangEnglish)
	mgmt := NewManagementServer(0, "tok", nil)
	mgmt.RegisterEngine("proj", e)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/projects/", mgmt.wrap(mgmt.handleProjectRoutes))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return mgmt, ts
}

func requireProviderMissingFields(t *testing.T, missing []string) {
	t.Helper()
	for _, field := range []string{"api_key", "base_url", "model"} {
		if !slices.Contains(missing, field) {
			t.Fatalf("missing field %q absent in %+v", field, missing)
		}
	}
}

func TestMgmt_GlobalProviders_RejectsIncompleteProvider(t *testing.T) {
	mgmt, ts, _ := testManagementServer(t, "tok")
	called := false
	mgmt.SetAddGlobalProvider(func(info GlobalProviderInfo) error {
		called = true
		return nil
	})

	r := mgmtPost(t, ts.URL+"/api/v1/providers", "tok", map[string]string{"name": "empty"})
	if r.OK {
		t.Fatal("name-only global provider was accepted")
	}
	if called {
		t.Fatal("addGlobalProvider was called for an incomplete provider")
	}
	if !strings.Contains(r.Error, "incomplete") {
		t.Fatalf("error = %q, want an incomplete-provider explanation", r.Error)
	}
}

func TestMgmt_GlobalProviders_RejectsIncompleteUpdate(t *testing.T) {
	mgmt, ts, _ := testManagementServer(t, "tok")
	called := false
	mgmt.SetUpdateGlobalProvider(func(name string, info GlobalProviderInfo) error {
		called = true
		return nil
	})

	r := mgmtPut(t, ts.URL+"/api/v1/providers/empty", "tok", map[string]string{"name": "empty"})
	if r.OK {
		t.Fatal("name-only global provider update was accepted")
	}
	if called {
		t.Fatal("updateGlobalProvider was called for an incomplete provider")
	}
	if !strings.Contains(r.Error, "incomplete") {
		t.Fatalf("error = %q, want an incomplete-provider explanation", r.Error)
	}
}

func TestMgmt_GlobalProviders_ListMarksIncompleteProvider(t *testing.T) {
	mgmt, ts, _ := testManagementServer(t, "tok")
	mgmt.SetListGlobalProviders(func() ([]GlobalProviderInfo, error) {
		return []GlobalProviderInfo{{Name: "empty"}}, nil
	})

	r := mgmtGet(t, ts.URL+"/api/v1/providers", "tok")
	if !r.OK {
		t.Fatalf("list global providers failed: %s", r.Error)
	}
	var data struct {
		Providers []struct {
			Name       string   `json:"name"`
			Incomplete bool     `json:"incomplete"`
			Missing    []string `json:"missing"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(r.Data, &data); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(data.Providers) != 1 || !data.Providers[0].Incomplete {
		t.Fatalf("incomplete marker missing: %+v", data.Providers)
	}
	requireProviderMissingFields(t, data.Providers[0].Missing)
}

func TestMgmt_GlobalProviders_KeyOnlyProviderRemainsValid(t *testing.T) {
	mgmt, ts, _ := testManagementServer(t, "tok")
	called := false
	mgmt.SetAddGlobalProvider(func(info GlobalProviderInfo) error {
		called = true
		return nil
	})

	r := mgmtPost(t, ts.URL+"/api/v1/providers", "tok", map[string]string{"name": "official", "api_key": "sk-test"})
	if !r.OK {
		t.Fatalf("key-only provider should remain valid for CLI default endpoints: %s", r.Error)
	}
	if !called {
		t.Fatal("addGlobalProvider was not called for a valid key-only provider")
	}
}

func TestMgmt_GlobalProviders_PartialProvidersRemainValid(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
	}{
		{name: "keyless-local", body: map[string]any{"name": "keyless-local", "base_url": "http://127.0.0.1:4000/v1"}},
		{name: "model-only", body: map[string]any{"name": "model-only", "model": "gpt-5"}},
		{name: "env-only", body: map[string]any{"name": "env-only", "env": map[string]string{"CLAUDE_CODE_USE_BEDROCK": "1"}}},
		{name: "agent-endpoint-only", body: map[string]any{"name": "agent-endpoint-only", "endpoints": map[string]string{"codex": "http://127.0.0.1:4000/v1"}}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			mgmt, ts, _ := testManagementServer(t, "tok")
			called := false
			mgmt.SetAddGlobalProvider(func(info GlobalProviderInfo) error {
				called = true
				return nil
			})
			r := mgmtPost(t, ts.URL+"/api/v1/providers", "tok", tt.body)
			if !r.OK {
				t.Fatalf("partial provider should remain valid: %s", r.Error)
			}
			if !called {
				t.Fatal("addGlobalProvider was not called for a valid partial provider")
			}
		})
	}
}

func TestMgmt_ProjectProviders_RejectsIncompleteProvider(t *testing.T) {
	agent := &stubProviderAgent{providers: []ProviderConfig{{Name: "good", APIKey: "sk-test"}}}
	_, ts := newProviderValidationServer(t, agent)

	r := mgmtPost(t, ts.URL+"/api/v1/projects/proj/providers", "tok", map[string]string{"name": "empty"})
	if r.OK {
		t.Fatal("name-only project provider was accepted")
	}
	if len(agent.providers) != 1 {
		t.Fatalf("providers = %d, want the incomplete provider rejected", len(agent.providers))
	}
	if !strings.Contains(r.Error, "incomplete") {
		t.Fatalf("error = %q, want an incomplete-provider explanation", r.Error)
	}
}

func TestMgmt_ProjectProviders_RejectsIncompleteActivation(t *testing.T) {
	agent := &stubProviderAgent{
		providers: []ProviderConfig{{Name: "good", APIKey: "sk-test"}, {Name: "empty"}},
		active:    "good",
	}
	_, ts := newProviderValidationServer(t, agent)

	r := mgmtPost(t, ts.URL+"/api/v1/projects/proj/providers/empty/activate", "tok", nil)
	if r.OK {
		t.Fatal("incomplete provider was activated")
	}
	if agent.active != "good" {
		t.Fatalf("active = %q, want the incomplete activation rejected", agent.active)
	}
	if !strings.Contains(r.Error, "incomplete") {
		t.Fatalf("error = %q, want an incomplete-provider explanation", r.Error)
	}
}

func TestMgmt_ProjectProviders_ListMarksIncompleteProvider(t *testing.T) {
	agent := &stubProviderAgent{providers: []ProviderConfig{{Name: "empty"}}}
	_, ts := newProviderValidationServer(t, agent)

	r := mgmtGet(t, ts.URL+"/api/v1/projects/proj/providers", "tok")
	if !r.OK {
		t.Fatalf("list providers failed: %s", r.Error)
	}
	var data struct {
		Providers []struct {
			Name       string   `json:"name"`
			Incomplete bool     `json:"incomplete"`
			Missing    []string `json:"missing"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(r.Data, &data); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(data.Providers) != 1 || !data.Providers[0].Incomplete {
		t.Fatalf("incomplete marker missing: %+v", data.Providers)
	}
	requireProviderMissingFields(t, data.Providers[0].Missing)
}

func TestMgmt_CCSwitchProviders_SkipsIncompleteImport(t *testing.T) {
	mgmt, ts, _ := testManagementServer(t, "tok")
	mgmt.SetListCCSwitchProviders(func() ([]CCSwitchProviderInfo, error) {
		return []CCSwitchProviderInfo{
			{Name: "empty"},
			{Name: "valid", APIKey: "sk-test"},
		}, nil
	})
	var added []string
	mgmt.SetAddGlobalProvider(func(info GlobalProviderInfo) error {
		added = append(added, info.Name)
		return nil
	})

	r := mgmtPost(t, ts.URL+"/api/v1/providers/cc-switch", "tok", map[string]any{
		"names": []string{"empty", "valid"},
	})
	if !r.OK {
		t.Fatalf("cc-switch import failed: %s", r.Error)
	}
	if !slices.Equal(added, []string{"valid"}) {
		t.Fatalf("added = %v, want only the effective provider", added)
	}
	var data struct {
		Imported []string `json:"imported"`
		Skipped  []string `json:"skipped"`
	}
	if err := json.Unmarshal(r.Data, &data); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !slices.Equal(data.Imported, []string{"valid"}) || !slices.Equal(data.Skipped, []string{"empty"}) {
		t.Fatalf("imported/skipped = %+v", data)
	}
}

func TestMgmt_ProjectProviderRefs_RejectsIncompleteProvider(t *testing.T) {
	agent := &stubProviderAgent{providers: []ProviderConfig{{Name: "local", APIKey: "sk-test"}}}
	mgmt, ts := newProviderValidationServer(t, agent)
	mgmt.SetListGlobalProviders(func() ([]GlobalProviderInfo, error) {
		return []GlobalProviderInfo{{Name: "empty"}, {Name: "valid", APIKey: "sk-test"}}, nil
	})
	saveCalled := false
	mgmt.SetSaveProviderRefs(func(proj string, refs []string) error {
		saveCalled = true
		return nil
	})

	r := mgmtPut(t, ts.URL+"/api/v1/projects/proj/provider-refs", "tok", map[string]any{
		"provider_refs": []string{"empty"},
	})
	if r.OK {
		t.Fatal("incomplete global provider ref was accepted")
	}
	if saveCalled {
		t.Fatal("saveProviderRefs was called for an incomplete provider ref")
	}
	if !strings.Contains(r.Error, "incomplete") {
		t.Fatalf("error = %q, want an incomplete-provider explanation", r.Error)
	}
}

func TestMgmt_ProjectProviderRefs_ValidAndRemovalStillSave(t *testing.T) {
	cases := []struct {
		name  string
		valid GlobalProviderInfo
		refs  []string
	}{
		{name: "key-only", valid: GlobalProviderInfo{Name: "valid", APIKey: "sk-test"}, refs: []string{"valid"}},
		{name: "keyless-local", valid: GlobalProviderInfo{Name: "valid", BaseURL: "http://127.0.0.1:4000/v1"}, refs: []string{"valid"}},
		{name: "env-only", valid: GlobalProviderInfo{Name: "valid", Env: map[string]string{"CLAUDE_CODE_USE_BEDROCK": "1"}}, refs: []string{"valid"}},
		{name: "remove-all", valid: GlobalProviderInfo{Name: "valid", APIKey: "sk-test"}, refs: []string{}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			agent := &stubProviderAgent{providers: []ProviderConfig{{Name: "local", APIKey: "sk-test"}}}
			mgmt, ts := newProviderValidationServer(t, agent)
			mgmt.SetListGlobalProviders(func() ([]GlobalProviderInfo, error) {
				return []GlobalProviderInfo{{Name: "empty"}, tt.valid}, nil
			})
			var saved []string
			saveCalled := false
			mgmt.SetSaveProviderRefs(func(proj string, refs []string) error {
				saveCalled = true
				saved = append([]string(nil), refs...)
				return nil
			})

			r := mgmtPut(t, ts.URL+"/api/v1/projects/proj/provider-refs", "tok", map[string]any{
				"provider_refs": tt.refs,
			})
			if !r.OK {
				t.Fatalf("valid provider refs update failed: %s", r.Error)
			}
			if !saveCalled || !slices.Equal(saved, tt.refs) {
				t.Fatalf("saveCalled=%v saved=%v, want %v", saveCalled, saved, tt.refs)
			}
		})
	}
}

func TestMgmt_ProjectProviderRefs_LegacyIncompleteRefDoesNotBlockValidUpdates(t *testing.T) {
	cases := []struct {
		name    string
		current []string
		refs    []string
	}{
		{name: "remove-valid", current: []string{"empty", "valid"}, refs: []string{"empty"}},
		{name: "add-valid", current: []string{"empty"}, refs: []string{"empty", "valid"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			agent := &stubProviderAgent{providers: []ProviderConfig{{Name: "local", APIKey: "sk-test"}}}
			mgmt, ts := newProviderValidationServer(t, agent)
			mgmt.SetGetProjectConfig(func(projectName string) map[string]any {
				return map[string]any{"provider_refs": tt.current}
			})
			mgmt.SetListGlobalProviders(func() ([]GlobalProviderInfo, error) {
				return []GlobalProviderInfo{{Name: "empty"}, {Name: "valid", APIKey: "sk-test"}}, nil
			})
			var saved []string
			mgmt.SetSaveProviderRefs(func(proj string, refs []string) error {
				saved = append([]string(nil), refs...)
				return nil
			})

			r := mgmtPut(t, ts.URL+"/api/v1/projects/proj/provider-refs", "tok", map[string]any{
				"provider_refs": tt.refs,
			})
			if !r.OK {
				t.Fatalf("provider refs update failed: %s", r.Error)
			}
			if !slices.Equal(saved, tt.refs) {
				t.Fatalf("saved=%v, want %v", saved, tt.refs)
			}
		})
	}
}
