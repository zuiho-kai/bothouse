package core

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// stubDSHAgent stands in for agent/dsh: no providers, a key variable from its model setup.
type stubDSHAgent struct {
	stubAgent
	mu     sync.Mutex
	target DSHKeyTarget
	env    map[string]string
}

func (a *stubDSHAgent) Name() string               { return "dsh" }
func (a *stubDSHAgent) DSHKeyTarget() DSHKeyTarget { return a.target }
func (a *stubDSHAgent) SetEnvVar(k, v string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.env == nil {
		a.env = map[string]string{}
	}
	a.env[k] = v
}
func (a *stubDSHAgent) envVar(k string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.env[k]
}

func newDSHKeyReqHarness(t *testing.T) (*keyReqHarness, *stubDSHAgent, string) {
	t.Helper()
	h := &keyReqHarness{}
	ag := &stubDSHAgent{target: DSHKeyTarget{Env: "RELAY_API_KEY", BaseURL: "http://127.0.0.1:3425", Model: "deepseek-v4.1-flash"}}
	e := NewEngine("jingyu", ag, nil, "", LangEnglish)
	mgmt := NewManagementServer(0, "tok", nil)
	mgmt.RegisterEngine("jingyu", e)
	dataDir := t.TempDir()
	mgmt.SetWizard(nil, dataDir)
	mgmt.SetKeyRequestOpener(func(path string) {
		h.mu.Lock()
		h.opened = append(h.opened, path)
		h.mu.Unlock()
	})
	mgmt.SetSaveProviderAPIKey(func(project, provider, key string) error {
		t.Errorf("a DSH role's key went to provider %s", provider)
		return nil
	})
	mgmt.SetSaveAgentEnv(func(project, k, v string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.failOn {
			return errors.New("disk full")
		}
		h.saved = append(h.saved, project+"/env/"+k+"="+v)
		return nil
	})
	h.ts = httptest.NewServer(mgmt.buildHandler(http.NewServeMux()))
	t.Cleanup(h.ts.Close)
	return h, ag, dataDir
}

func TestKeyRequest_DSHSavesIntoRoleEnv(t *testing.T) {
	h, ag, dataDir := newDSHKeyReqHarness(t)
	envFile := DSHEnvPath(dataDir, "jingyu")
	if err := os.MkdirAll(filepath.Dir(envFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("OTHER=1\nRELAY_API_KEY=old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, res := h.start(t, map[string]any{"project": "jingyu"})

	_, list := h.do(t, http.MethodGet, "/key-requests", nil)
	for _, want := range []string{`"env":"RELAY_API_KEY"`, `"agent":"dsh"`, `"base_url":"http://127.0.0.1:3425"`, `"model":"deepseek-v4.1-flash"`, `"provider":""`} {
		if !strings.Contains(list, want) {
			t.Fatalf("pending list %s lacks %s", list, want)
		}
	}
	code, out := h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": testSecretKey})
	if code != http.StatusOK || strings.Contains(out, testSecretKey) {
		t.Fatalf("submit = %d %s", code, out)
	}
	got := waitResult(t, res)
	if !strings.Contains(got, `"status":"saved"`) || !strings.Contains(got, `"provider":""`) || strings.Contains(got, testSecretKey) {
		t.Fatalf("ask result = %s", got)
	}
	if saved, _ := h.snapshot(); len(saved) != 1 || saved[0] != "jingyu/env/RELAY_API_KEY="+testSecretKey {
		t.Fatalf("saved = %v", saved)
	}
	if ag.envVar("RELAY_API_KEY") != testSecretKey {
		t.Fatal("running agent did not get the new key")
	}
	b, _ := os.ReadFile(envFile)
	if string(b) != "OTHER=1\nRELAY_API_KEY="+testSecretKey+"\n" {
		t.Fatalf("key file = %q", b)
	}
	if fi, _ := os.Stat(envFile); fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v", fi.Mode())
	}
}

func TestKeyRequest_DSHCancelTimeoutAndFailureLeaveConfig(t *testing.T) {
	h, ag, dataDir := newDSHKeyReqHarness(t)
	id, res := h.start(t, map[string]any{"project": "jingyu"})
	if code, _ := h.do(t, http.MethodPost, "/key-requests/"+id+"/cancel", nil); code != http.StatusOK {
		t.Fatalf("cancel = %d", code)
	}
	if got := waitResult(t, res); !strings.Contains(got, `"status":"cancelled"`) {
		t.Fatalf("ask result = %s", got)
	}
	if _, out := h.do(t, http.MethodPost, "/key-requests", map[string]any{"project": "jingyu", "timeout_sec": 1}); !strings.Contains(out, `"status":"timeout"`) {
		t.Fatalf("timeout result = %s", out)
	}
	h.mu.Lock()
	h.failOn = true
	h.mu.Unlock()
	id, res = h.start(t, map[string]any{"project": "jingyu"})
	if code, out := h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": testSecretKey}); code != http.StatusInternalServerError || strings.Contains(out, testSecretKey) {
		t.Fatalf("failed submit = %d %s", code, out)
	}
	h.do(t, http.MethodPost, "/key-requests/"+id+"/cancel", nil)
	waitResult(t, res)
	if saved, _ := h.snapshot(); len(saved) != 0 {
		t.Fatalf("saved = %v", saved)
	}
	if ag.envVar("RELAY_API_KEY") != "" {
		t.Fatal("running agent changed although nothing was saved")
	}
	if _, err := os.Stat(DSHEnvPath(dataDir, "jingyu")); !os.IsNotExist(err) {
		t.Fatalf("a key file was created: %v", err)
	}
}

func TestKeyRequest_DSHRefusesProviderName(t *testing.T) {
	h, _, _ := newDSHKeyReqHarness(t)
	code, out := h.do(t, http.MethodPost, "/key-requests", map[string]any{"project": "jingyu", "provider": "relay"})
	if code != http.StatusBadRequest || !strings.Contains(out, "leave out --name") {
		t.Fatalf("= %d %s", code, out)
	}
	if _, opened := h.snapshot(); len(opened) != 0 {
		t.Fatalf("refused request opened a window: %v", opened)
	}
}

func TestKeyRequest_NonDSHAgentWithoutProvidersRefused(t *testing.T) {
	e := NewEngine("plain", &stubAgent{}, nil, "", LangEnglish)
	mgmt := NewManagementServer(0, "tok", nil)
	mgmt.RegisterEngine("plain", e)
	mgmt.SetSaveProviderAPIKey(func(string, string, string) error { return nil })
	mgmt.SetSaveAgentEnv(func(string, string, string) error { return nil })
	ts := httptest.NewServer(mgmt.buildHandler(http.NewServeMux()))
	defer ts.Close()
	h := &keyReqHarness{ts: ts}
	code, out := h.do(t, http.MethodPost, "/key-requests", map[string]any{"project": "plain"})
	if code != http.StatusBadRequest || !strings.Contains(out, "has no providers") {
		t.Fatalf("= %d %s", code, out)
	}
}

func TestResolveDSHKeyTarget(t *testing.T) {
	home := t.TempDir()
	write := func(p, s string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// nothing set anywhere: DSH's own default variable
	if got := ResolveDSHKeyTarget([]string{"--profile", "acp"}, home); got != (DSHKeyTarget{Env: dshDefaultKeyEnv}) {
		t.Fatalf("empty = %+v", got)
	}
	write(filepath.Join(home, "profiles", "acp", "cordis.patch.yml"),
		"- id: llm-deepseek\n  config:\n    baseURL: https://home.example\n    apiKeyEnv: HOME_KEY\n    models:\n      - id: home-model\n")
	if got := ResolveDSHKeyTarget([]string{"--profile", "acp"}, home); got != (DSHKeyTarget{Env: "HOME_KEY", BaseURL: "https://home.example", Model: "home-model"}) {
		t.Fatalf("home layer = %+v", got)
	}
	role := write(filepath.Join(t.TempDir(), "jingyu.patch.yml"),
		"- id: llm-deepseek\n  config:\n    baseURL: http://127.0.0.1:3425\n    apiKeyEnv: RELAY_API_KEY\n    models:\n      - id: listed\n"+
			"- id: agent-default-model\n  config:\n    model: default-m\n- id: acp\n  config:\n    provider: deepseek-official\n    model: acp-m\n")
	noCompact := write(filepath.Join(t.TempDir(), "no-auto-compact.patch.yml"), "- id: compact\n  config:\n    auto: false\n")
	got := ResolveDSHKeyTarget([]string{"--profile", "acp", "--patch", noCompact, "--patch", role}, home)
	if got != (DSHKeyTarget{Env: "RELAY_API_KEY", BaseURL: "http://127.0.0.1:3425", Model: "acp-m"}) {
		t.Fatalf("role patch = %+v", got)
	}
	// a role patch without apiKeyEnv replaces the whole entry: DSH's default variable again
	bare := write(filepath.Join(t.TempDir(), "bare.patch.yml"), "- id: llm-deepseek\n  config:\n    baseURL: https://api.deepseek.com/anthropic\n")
	if got := ResolveDSHKeyTarget([]string{"--patch", bare}, home); got.Env != dshDefaultKeyEnv || got.BaseURL != "https://api.deepseek.com/anthropic" {
		t.Fatalf("bare = %+v", got)
	}
}
