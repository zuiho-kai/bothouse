package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestBalanceProvider(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "")
	home := t.TempDir()
	a := &Agent{codexHome: home, activeIdx: -1}
	if a.BalanceProvider() != nil {
		t.Fatal("subscription classified as API")
	}
	cfg := `model_provider = 'relay'
[model_providers.relay]
base_url = 'https://relay.invalid/v1'
env_key = 'BALANCE_FIXTURE_KEY'
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	a.configEnv = []string{"BALANCE_FIXTURE_KEY=native"}
	p := a.BalanceProvider()
	if p == nil || p.APIKey != "native" || p.BaseURL != "https://relay.invalid/v1" {
		t.Fatal("native selected provider ignored")
	}
	a.providers = []core.ProviderConfig{{Name: "saved", APIKey: "provider", BaseURL: "https://provider.invalid"}}
	a.activeIdx = 0
	a.sessionEnv = []string{"OPENAI_API_KEY=session", "OPENAI_BASE_URL=https://session.invalid"}
	p = a.BalanceProvider()
	if p.APIKey != "session" || p.BaseURL != "https://session.invalid" {
		t.Fatal("runtime overrides ignored")
	}
	a.sessionEnv = nil
	a.providers[0] = core.ProviderConfig{Env: map[string]string{"OPENAI_API_KEY": "env", "OPENAI_BASE_URL": "https://env.invalid"}}
	p = a.BalanceProvider()
	if p.APIKey != "env" || p.BaseURL != "https://env.invalid" {
		t.Fatal("provider environment ignored")
	}
	a.providers[0] = core.ProviderConfig{APIKey: "upstream", BaseURL: "https://upstream.invalid", APIFormat: core.APIFormatOpenAIChat}
	p = a.BalanceProvider()
	if p.APIKey != "upstream" || p.BaseURL != "https://upstream.invalid" {
		t.Fatal("balance query used protocol converter credentials")
	}
}
