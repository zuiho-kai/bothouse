package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dshStoredKey gives the test a DSH_HOME whose credentials file holds DEEPSEEK_API_KEY (as DSH's Models page
// writes it), so a DSH role with no third-party API has a key.
func dshStoredKey(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("DSH_HOME", home)
	t.Setenv("DEEPSEEK_API_KEY", "")
	if err := os.WriteFile(filepath.Join(home, ".credentials.yaml"), []byte("version: 1\nrefs:\n  DEEPSEEK_API_KEY: sk-stored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func dshTestBridge(t *testing.T) {
	t.Helper()
	old := npmInstall
	npmInstall = func(_ context.Context, dir, _ string) error {
		e := filepath.Join(dir, "node_modules", "@deepseek-ai", "dsh-hooks-claude-code", "lib", "index.js")
		if err := os.MkdirAll(filepath.Dir(e), 0o755); err != nil {
			return err
		}
		return os.WriteFile(e, []byte("export {}\n"), 0o644)
	}
	t.Cleanup(func() { npmInstall = old })
}

// a relay (custom: base_url + key + model) for a DSH role: the overlay points llm-deepseek at it and makes the
// model the default and the acp model; the key is in the role's env and its 0600 env file.
func TestApplyWizardDSHRelay(t *testing.T) {
	useRepoHooks(t)
	noLocalGate(t)
	fakeDiscord(t, map[string]string{fakeToken("333"): "Whale"})
	dsh, _, _ := fakeDSH(t)
	t.Setenv("DSH_HOME", t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "")
	dshTestBridge(t)
	data := t.TempDir()
	store := newMemStore()
	clis := []LocalCLI{{AgentType: "dsh", Path: dsh, InPath: true, Supported: true, Login: "not_logged_in"}}
	res := ApplyWizard(context.Background(), WizardEnv{Store: store, DataDir: data, CLIs: clis},
		dshWizardReq(&WizardProvider{Vendor: "custom", BaseURL: "https://relay.example/", APIKey: "sk-relay", Model: "deepseek-v4.1-flash"}))
	if !res.Saved {
		t.Fatalf("apply: %+v", res)
	}
	p := store.projects["whale"]
	if p.Provider != nil || p.AgentEnv[DSHKeyEnv] != "sk-relay" {
		t.Fatalf("project = %+v", p)
	}
	b, _ := os.ReadFile(DSHPatchPath(data, "whale"))
	// #1498: no max_tokens in the request → the overlay still caps the output (DSH's own default 256000 is
	// what relays answer with 503), see dshDefaultMaxTokens.
	for _, want := range []string{"- id: llm-deepseek\n  config:\n    baseURL: \"https://relay.example\"\n    apiKeyEnv: " + DSHKeyEnv + "\n    maxTokens: 128000\n    models:\n      - id: \"deepseek-v4.1-flash\"\n        inputModalities: [text, image]\n",
		"- id: agent-default-model\n  config:\n    provider: deepseek-official\n    model: \"deepseek-v4.1-flash\"\n",
		"- id: acp\n  config:\n    provider: deepseek-official\n    model: \"deepseek-v4.1-flash\"\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("overlay lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "sk-relay") {
		t.Fatal("the key must not be in the overlay")
	}
	if e, err := os.ReadFile(DSHEnvPath(data, "whale")); err != nil || string(e) != DSHKeyEnv+"=sk-relay\n" {
		t.Fatalf("env file = %q %v", e, err)
	}
	if r := res.Roles[0]; r.ProviderVia != "native" || !strings.HasSuffix(r.Provider, "https://relay.example") {
		t.Fatalf("report = %q %q", r.Provider, r.ProviderVia)
	}
	// a relay with no model is refused (custom has no default model)
	res = ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: t.TempDir(), CLIs: clis},
		dshWizardReq(&WizardProvider{Vendor: "custom", BaseURL: "https://relay.example", APIKey: "sk-relay"}))
	if res.Saved || !strings.Contains(res.Error, "model") {
		t.Fatalf("no model: %+v", res)
	}
}

// #1498: the output cap typed in the wizard is what the overlay writes, and a negative one is refused.
func TestApplyWizardDSHMaxTokens(t *testing.T) {
	useRepoHooks(t)
	noLocalGate(t)
	fakeDiscord(t, map[string]string{fakeToken("333"): "Whale"})
	dsh, _, _ := fakeDSH(t)
	t.Setenv("DSH_HOME", t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "")
	dshTestBridge(t)
	clis := []LocalCLI{{AgentType: "dsh", Path: dsh, InPath: true, Supported: true, Login: "not_logged_in"}}
	data := t.TempDir()
	res := ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: data, CLIs: clis},
		dshWizardReq(&WizardProvider{Vendor: "custom", BaseURL: "https://relay.example", APIKey: "sk-relay",
			Model: "claude-fable-5-1", MaxTokens: 64000}))
	if !res.Saved {
		t.Fatalf("apply: %+v", res)
	}
	b, _ := os.ReadFile(DSHPatchPath(data, "whale"))
	if !strings.Contains(string(b), "    apiKeyEnv: "+DSHKeyEnv+"\n    maxTokens: 64000\n") {
		t.Fatalf("overlay does not carry the typed cap:\n%s", b)
	}
	if strings.Contains(string(b), "maxTokens: 128000") || strings.Contains(string(b), "maxTokens: 256000") {
		t.Fatalf("the typed cap must win over the wizard default:\n%s", b)
	}
	res = ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: t.TempDir(), CLIs: clis},
		dshWizardReq(&WizardProvider{Vendor: "custom", BaseURL: "https://relay.example", APIKey: "sk-relay",
			Model: "m", MaxTokens: -1}))
	if res.Saved || !strings.Contains(res.Error, "max_tokens") {
		t.Fatalf("negative cap: %+v", res)
	}
}

// the user's own relay set up in DSH_HOME: its llm-deepseek / agent-default-model / acp entries go into the role's
// overlay, and the key its apiKeyEnv names is carried into the role's env when only this shell has it.
func TestApplyWizardDSHCarriesHomeModel(t *testing.T) {
	useRepoHooks(t)
	noLocalGate(t)
	fakeDiscord(t, map[string]string{fakeToken("333"): "Whale"})
	dsh, _, _ := fakeDSH(t)
	home := t.TempDir()
	t.Setenv("DSH_HOME", home)
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("RELAY_API_KEY", "")
	dshTestBridge(t)
	_ = os.MkdirAll(filepath.Join(home, "profiles", "acp"), 0o755)
	_ = os.WriteFile(filepath.Join(home, "profiles", "acp", "cordis.patch.yml"), []byte(
		"- id: llm-deepseek\n  config:\n    baseURL: https://relay.example\n    apiKeyEnv: RELAY_API_KEY\n    models:\n      - id: m1\n"+
			"- id: agent-default-model\n  config: {provider: deepseek-official, model: m1}\n"+
			"- id: acp\n  config: {provider: deepseek-official, model: m0}\n"), 0o644)
	// the home layer comes after the profile's: its acp wins
	_ = os.WriteFile(filepath.Join(home, "cordis.patch.yml"), []byte("- id: acp\n  config: {provider: deepseek-official, model: m1}\n"), 0o644)
	clis := []LocalCLI{{AgentType: "dsh", Path: dsh, InPath: true, Supported: true, Login: "logged_in"}}

	// the key is nowhere: refused, naming the variable
	data := t.TempDir()
	res := ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: data, CLIs: clis}, dshWizardReq(nil))
	if res.Saved || !strings.Contains(res.Error, "RELAY_API_KEY") {
		t.Fatalf("no key: %+v", res)
	}

	t.Setenv("RELAY_API_KEY", "sk-shell")
	store := newMemStore()
	res = ApplyWizard(context.Background(), WizardEnv{Store: store, DataDir: data, CLIs: clis}, dshWizardReq(nil))
	if !res.Saved {
		t.Fatalf("apply: %+v", res)
	}
	p := store.projects["whale"]
	if p.AgentEnv["RELAY_API_KEY"] != "sk-shell" || p.AgentEnv[DSHKeyEnv] != "" {
		t.Fatalf("env = %v", p.AgentEnv)
	}
	b, _ := os.ReadFile(DSHPatchPath(data, "whale"))
	for _, want := range []string{"- id: llm-deepseek\n  config:\n    baseURL: https://relay.example\n    apiKeyEnv: RELAY_API_KEY\n    models:\n      - id: m1\n",
		"- id: agent-default-model\n  config: {provider: deepseek-official, model: m1}\n",
		"- id: acp\n  config: {provider: deepseek-official, model: m1}\n", "maxImageDimension: 65535"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("overlay lacks %q:\n%s", want, b)
		}
	}
	if e, _ := os.ReadFile(DSHEnvPath(data, "whale")); string(e) != "RELAY_API_KEY=sk-shell\n" {
		t.Fatalf("env file = %q", e)
	}

	// the key stored in DSH's credentials (or $DSH_HOME/.env): DSH finds it itself, nothing copied
	t.Setenv("RELAY_API_KEY", "")
	for _, f := range []struct{ name, body string }{{".credentials.yaml", "version: 1\nrefs:\n  RELAY_API_KEY: sk-file\n"}, {".env", "RELAY_API_KEY=sk-file\n"}} {
		path := filepath.Join(home, f.name)
		_ = os.WriteFile(path, []byte(f.body), 0o600)
		env, err := dshModelSetup("en", "whale", "", nil)
		if err != nil || len(env) != 0 {
			t.Fatalf("%s: env=%v err=%v", f.name, env, err)
		}
		_ = os.Remove(path)
	}
}

// A DSH home using only llm-pi-ai (no llm-deepseek, no acp) must carry the custom provider definitions,
// synthesize the acp model selection from agent-default-model, and validate only the selected provider's apiKeyEnv.
func TestApplyWizardDSHOwnCustomProviderPiAI(t *testing.T) {
	useRepoHooks(t)
	noLocalGate(t)
	fakeDiscord(t, map[string]string{fakeToken("333"): "Whale"})
	dsh, _, _ := fakeDSH(t)
	home := t.TempDir()
	t.Setenv("DSH_HOME", home)
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("FIXTURE_GW_KEY", "")
	t.Setenv("ALT_GW_KEY", "")
	dshTestBridge(t)
	if err := os.WriteFile(filepath.Join(home, "cordis.patch.yml"), []byte(
		"- id: llm-pi-ai\n"+
			"  config:\n"+
			"    providers:\n"+
			"      fixture-gw:\n"+
			"        api: openai-completions\n"+
			"        baseURL: https://gw.example/v1\n"+
			"        apiKeyEnv: FIXTURE_GW_KEY\n"+
			"      alt-gw:\n"+
			"        api: openai-completions\n"+
			"        baseURL: https://alt.example/v1\n"+
			"        apiKeyEnv: ALT_GW_KEY\n"+
			"- id: agent-default-model\n"+
			"  config:\n"+
			"    provider: fixture-gw\n"+
			"    model: fixture-model\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clis := []LocalCLI{{AgentType: "dsh", Path: dsh, InPath: true, Supported: true, Login: "logged_in"}}

	// Missing custom key must fail naming FIXTURE_GW_KEY even if deepseek-account or DEEPSEEK_API_KEY exists.
	credPath := filepath.Join(home, ".credentials.yaml")
	if err := os.WriteFile(credPath, []byte(
		"version: 1\nrefs:\n  DEEPSEEK_API_KEY: sk-official\nrecords:\n  deepseek-account-platform/default:\n    kind: grant\n    payload: {version: 1, token: fixture-token}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	res := ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: data, CLIs: clis}, dshWizardReq(nil))
	if res.Saved || !strings.Contains(res.Error, "FIXTURE_GW_KEY") {
		t.Fatalf("missing custom key: got %+v, want error mentioning FIXTURE_GW_KEY", res)
	}

	// Stored custom key passes without copying into the role env, and writes llm-pi-ai + agent-default-model + acp.
	if err := os.WriteFile(credPath, []byte("version: 1\nrefs:\n  FIXTURE_GW_KEY: sk-gw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch, keyEnv, err := dshOwnModelPatch("")
	if err != nil {
		t.Fatalf("dshOwnModelPatch: %v", err)
	}
	if keyEnv != "FIXTURE_GW_KEY" {
		t.Fatalf("keyEnv = %q, want FIXTURE_GW_KEY", keyEnv)
	}
	for _, want := range []string{"id: llm-pi-ai", "fixture-gw:", "https://gw.example/v1", "id: agent-default-model", "id: acp", "provider: fixture-gw", "model: fixture-model"} {
		if !strings.Contains(patch, want) {
			t.Errorf("patch lacks %q:\n%s", want, patch)
		}
	}
	store := newMemStore()
	res = ApplyWizard(context.Background(), WizardEnv{Store: store, DataDir: data, CLIs: clis}, dshWizardReq(nil))
	if !res.Saved {
		t.Fatalf("apply with stored custom key: %+v", res)
	}
	if store.projects["whale"].AgentEnv["FIXTURE_GW_KEY"] != "" {
		t.Fatalf("unexpected copied key in env: %v", store.projects["whale"].AgentEnv)
	}
	b, _ := os.ReadFile(DSHPatchPath(data, "whale"))
	for _, want := range []string{"id: llm-pi-ai", "fixture-gw:", "id: acp", "provider: fixture-gw", "model: fixture-model"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("overlay lacks %q:\n%s", want, b)
		}
	}

	// Key only in process env is forwarded to the role env.
	_ = os.Remove(credPath)
	t.Setenv("FIXTURE_GW_KEY", "sk-env-gw")
	env, err := dshModelSetup("en", "whale", "", nil)
	if err != nil || env["FIXTURE_GW_KEY"] != "sk-env-gw" {
		t.Fatalf("env key: env=%v err=%v", env, err)
	}
	t.Setenv("FIXTURE_GW_KEY", "")

	// An explicit acp entry overrides agent-default-model when selecting the provider whose key is checked.
	if err := os.MkdirAll(filepath.Join(home, "profiles", "acp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "profiles", "acp", "cordis.patch.yml"), []byte(
		"- id: acp\n  config:\n    provider: alt-gw\n    model: alt-model\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credPath, []byte("version: 1\nrefs:\n  FIXTURE_GW_KEY: sk-gw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dshModelSetup("en", "whale", "", nil); err == nil || !strings.Contains(err.Error(), "ALT_GW_KEY") {
		t.Fatalf("acp override missing ALT_GW_KEY: err=%v", err)
	}

	// Custom provider missing from llm-pi-ai must fail naming the provider instead of falling back to DEEPSEEK_API_KEY.
	missingHome := t.TempDir()
	t.Setenv("DSH_HOME", missingHome)
	if err := os.WriteFile(filepath.Join(missingHome, "cordis.patch.yml"), []byte(
		"- id: agent-default-model\n  config:\n    provider: ghost-gw\n    model: ghost-model\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(missingHome, ".credentials.yaml"), []byte(
		"version: 1\nrecords:\n  deepseek-account-platform/default:\n    kind: grant\n    payload: {version: 1, token: fixture-token}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dshModelSetup("en", "whale", "", nil); err == nil || !strings.Contains(err.Error(), "ghost-gw") {
		t.Fatalf("undefined custom provider: err=%v, want error mentioning ghost-gw", err)
	}
}
