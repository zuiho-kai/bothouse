package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/core"
)

// BalanceProvider reads the configured CLI home, provider and environment.
func (a *Agent) BalanceProvider() *core.ProviderConfig {
	home, err := a.usageCodexHome()
	if err != nil {
		return nil
	}
	var cfg struct {
		Provider  string `toml:"model_provider"`
		Providers map[string]struct {
			BaseURL string `toml:"base_url"`
			EnvKey  string `toml:"env_key"`
			Key     string `toml:"experimental_bearer_token"`
		} `toml:"model_providers"`
	}
	_, _ = toml.DecodeFile(filepath.Join(home, "config.toml"), &cfg)
	p := cfg.Providers[cfg.Provider]
	a.mu.RLock()
	env := append(os.Environ(), a.configEnv...)
	var active *core.ProviderConfig
	if a.activeIdx >= 0 && a.activeIdx < len(a.providers) {
		// Query the upstream account, not the local protocol converter.
		provider := a.providers[a.activeIdx]
		active = &provider
		if provider.APIKey != "" {
			env = append(env, "OPENAI_API_KEY="+provider.APIKey)
		}
		if provider.BaseURL != "" {
			env = append(env, "OPENAI_BASE_URL="+provider.BaseURL)
		}
		for k, v := range provider.Env {
			env = append(env, k+"="+v)
		}
	}
	env = append(env, a.sessionEnv...)
	a.mu.RUnlock()
	values := map[string]string{}
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			values[k] = v
		}
	}
	if active != nil {
		key, base := values["OPENAI_API_KEY"], values["OPENAI_BASE_URL"]
		if key == "" && base == "" {
			return nil
		}
		return &core.ProviderConfig{Name: active.Name, APIKey: key, BaseURL: base}
	}
	key := p.Key
	if p.EnvKey != "" {
		key = values[p.EnvKey]
	}
	if key == "" {
		key = values["OPENAI_API_KEY"]
	}
	if p.BaseURL == "" {
		p.BaseURL = values["OPENAI_BASE_URL"]
	}
	var auth struct {
		Key string `json:"OPENAI_API_KEY"`
	}
	if raw, err := os.ReadFile(filepath.Join(home, "auth.json")); err == nil {
		_ = json.Unmarshal(raw, &auth)
	}
	if key == "" {
		key = auth.Key
	}
	if key == "" && (cfg.Provider == "" || cfg.Provider == "openai") && p.BaseURL == "" {
		return nil
	}
	return &core.ProviderConfig{Name: cfg.Provider, APIKey: key, BaseURL: p.BaseURL}
}
