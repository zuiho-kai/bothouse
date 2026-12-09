package opencode

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// TestProviderEnv_NoActiveProvider ensures nothing is injected without an
// active provider.
func TestProviderEnv_NoActiveProvider(t *testing.T) {
	a := &Agent{providers: []core.ProviderConfig{{Name: "p", APIKey: "k"}}, activeIdx: -1}
	a.mu.Lock()
	env := a.providerEnvLocked()
	a.mu.Unlock()
	if env != nil {
		t.Fatalf("providerEnv without active provider = %v, want nil", env)
	}
}

// TestProviderEnv_KeyAndCustomEnv pins the variable names used for the API key
// and verifies custom env is passed through verbatim.
func TestProviderEnv_KeyAndCustomEnv(t *testing.T) {
	a := &Agent{providers: []core.ProviderConfig{{
		Name:   "p",
		APIKey: "secret-key",
		Env:    map[string]string{"EXTRA_VAR": "extra"},
	}}, activeIdx: 0}
	a.mu.Lock()
	got := envSliceToMap(a.providerEnvLocked())
	a.mu.Unlock()

	if got["ANTHROPIC_API_KEY"] != "secret-key" {
		t.Fatalf("ANTHROPIC_API_KEY = %q, want secret-key", got["ANTHROPIC_API_KEY"])
	}
	if got["EXTRA_VAR"] != "extra" {
		t.Fatalf("EXTRA_VAR = %q, want extra", got["EXTRA_VAR"])
	}
}

// TestProviderEnv_BaseURLPropagated verifies that a provider BaseURL reaches
// the OpenCode child process as OPENAI_BASE_URL.
func TestProviderEnv_BaseURLPropagated(t *testing.T) {
	const url = "https://api.example.com/v1"
	a := &Agent{providers: []core.ProviderConfig{{
		Name:    "p",
		APIKey:  "k",
		BaseURL: url,
	}}, activeIdx: 0}
	a.mu.Lock()
	env := a.providerEnvLocked()
	a.mu.Unlock()

	got := envSliceToMap(env)
	if got["OPENAI_BASE_URL"] != url {
		t.Fatalf("OPENAI_BASE_URL = %q, want %q (env keys: %v)", got["OPENAI_BASE_URL"], url, envKeys(env))
	}
}

// TestProviderEnv_CustomEnvOverridesBaseURL ensures an explicit OPENAI_BASE_URL
// in provider Env still wins over the BaseURL-derived value.
func TestProviderEnv_CustomEnvOverridesBaseURL(t *testing.T) {
	a := &Agent{providers: []core.ProviderConfig{{
		Name:    "p",
		BaseURL: "https://from-baseurl.example.com/v1",
		Env:     map[string]string{"OPENAI_BASE_URL": "https://override.example.com/v1"},
	}}, activeIdx: 0}
	a.mu.Lock()
	got := envSliceToMap(a.providerEnvLocked())
	a.mu.Unlock()
	if got["OPENAI_BASE_URL"] != "https://override.example.com/v1" {
		t.Fatalf("OPENAI_BASE_URL = %q, want override", got["OPENAI_BASE_URL"])
	}
}

func cutEnv(kv string) (string, string, bool) {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i], kv[i+1:], true
		}
	}
	return "", "", false
}

// envKeys returns only variable names so failure output never prints secrets.
func envKeys(env []string) []string {
	keys := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, ok := cutEnv(kv); ok {
			keys = append(keys, k)
		}
	}
	return keys
}
