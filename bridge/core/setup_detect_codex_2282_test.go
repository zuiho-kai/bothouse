package core

import (
	"os"
	"path/filepath"
	"testing"
)

// #2282 (#2278 Windows case B2): codex on a relay provider in config.toml, no auth.json, answers in the terminal;
// bothouse must not call it 没登录.
func TestCodexLoginFromConfig2282(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("RELAY_KEY_2282", "")
	cases := []struct{ name, toml, want string }{
		{"no config", "", "not_logged_in"},
		{"relay without key var", "model_provider = \"ccswitch\"\n[model_providers.ccswitch]\nbase_url = \"http://127.0.0.1:15721/v1\"\n", "logged_in"},
		{"relay key var not in env", "model_provider = \"r\"\n[model_providers.r]\nenv_key = \"RELAY_KEY_2282\"\n", "unknown"},
		{"profile picks relay", "profile = \"p\"\n[profiles.p]\nmodel_provider = \"r\"\n[model_providers.r]\nbase_url = \"x\"\n", "logged_in"},
		{"openai needs its login", "model_provider = \"openai\"\n", "not_logged_in"},
		{"relay wants openai auth", "model_provider = \"r\"\n[model_providers.r]\nrequires_openai_auth = true\n", "not_logged_in"},
		{"broken file", "model_provider = [\n", "unknown"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CODEX_HOME", dir)
			if c.toml != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(c.toml), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := codexLogin(t.TempDir()); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
	t.Run("key var set", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("CODEX_HOME", dir)
		t.Setenv("RELAY_KEY_2282", "k")
		_ = os.WriteFile(filepath.Join(dir, "config.toml"), []byte("model_provider = \"r\"\n[model_providers.r]\nenv_key = \"RELAY_KEY_2282\"\n"), 0o600)
		if got := codexLogin(t.TempDir()); got != "logged_in" {
			t.Fatalf("got %s", got)
		}
	})
}
