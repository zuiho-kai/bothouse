package claudecode

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestBalanceProvider(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	a := &Agent{activeIdx: -1}
	if a.BalanceProvider() != nil {
		t.Fatal("subscription classified as API")
	}
	a.providers = []core.ProviderConfig{{Env: map[string]string{"HTTPS_PROXY": "http://proxy.invalid"}}}
	a.activeIdx = 0
	if a.BalanceProvider() != nil {
		t.Fatal("proxy-only settings classified as API")
	}
	a.configEnv = []string{"ANTHROPIC_API_KEY=config", "ANTHROPIC_BASE_URL=https://config.invalid"}
	a.providers = []core.ProviderConfig{{Name: "relay", APIKey: "provider", BaseURL: "https://provider.invalid"}}
	a.activeIdx = 0
	p := a.BalanceProvider()
	if p.APIKey != "provider" || p.BaseURL != "https://provider.invalid" {
		t.Fatal("active provider ignored")
	}
	a.sessionEnv = []string{"ANTHROPIC_AUTH_TOKEN=session", "ANTHROPIC_BASE_URL=https://session.invalid"}
	p = a.BalanceProvider()
	if p.APIKey != "session" || p.BaseURL != "https://session.invalid" {
		t.Fatal("runtime override ignored")
	}
	a.sessionEnv = nil
	a.providers[0] = core.ProviderConfig{Env: map[string]string{"ANTHROPIC_AUTH_TOKEN": "env", "ANTHROPIC_BASE_URL": "https://env.invalid"}}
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
