package claudecode

import (
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// BalanceProvider resolves upstream credentials without starting CLI proxies.
func (a *Agent) BalanceProvider() *core.ProviderConfig {
	a.mu.Lock()
	env := append(os.Environ(), a.configEnv...)
	var provider core.ProviderConfig
	if a.activeIdx >= 0 && a.activeIdx < len(a.providers) {
		// Query the upstream account without starting the protocol converter.
		provider = a.providers[a.activeIdx]
		if provider.BaseURL != "" {
			env = append(env, "ANTHROPIC_BASE_URL="+provider.BaseURL)
		}
		if provider.APIKey != "" {
			if provider.BaseURL != "" {
				env = append(env, "ANTHROPIC_AUTH_TOKEN="+provider.APIKey, "ANTHROPIC_API_KEY=")
			} else {
				env = append(env, "ANTHROPIC_API_KEY="+provider.APIKey)
			}
		}
		for k, v := range provider.Env {
			env = append(env, k+"="+v)
		}
	}
	env = append(env, a.sessionEnv...)
	a.mu.Unlock()
	values := map[string]string{}
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			values[k] = v
		}
	}
	key := values["ANTHROPIC_AUTH_TOKEN"]
	if key == "" {
		key = values["ANTHROPIC_API_KEY"]
	}
	base := values["ANTHROPIC_BASE_URL"]
	if key == "" && base == "" && detectEnvOnlyProviderType(provider.Env) == "" {
		return nil
	}
	return &core.ProviderConfig{Name: provider.Name, APIKey: key, BaseURL: base}
}
