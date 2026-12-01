package core

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func clearGeminiEnv(t *testing.T) {
	for _, k := range []string{"GEMINI_CLI_HOME", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENAI_USE_GCA",
		"GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GEMINI_BASE_URL", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION",
		"GOOGLE_APPLICATION_CREDENTIALS", "GEMINI_FORCE_ENCRYPTED_FILE_STORAGE", "CLOUD_SHELL", "GEMINI_CLI_USE_COMPUTE_ADC"} {
		t.Setenv(k, "")
	}
	old := geminiKeychainHas
	geminiKeychainHas = func(string, string) bool { return false }
	t.Cleanup(func() { geminiKeychainHas = old })
}

// #2190 第 5 条: the ways Gemini CLI itself accepts a login (geminiLogin).
func TestGeminiLoginSources(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string // relative to home
		env   map[string]string
		chain bool // keychain has the item
		want  string
	}{
		{name: "nothing", want: "not_logged_in"},
		{name: "home .gemini/.env key + selectedType", files: map[string]string{
			".gemini/.env":          "GOOGLE_GEMINI_BASE_URL=https://relay.example\nGEMINI_API_KEY=k\n",
			".gemini/settings.json": `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
		}, want: "logged_in"},
		{name: "~/.env key, no settings", files: map[string]string{".env": "export GEMINI_API_KEY='k'\n"}, want: "logged_in"},
		{name: "api-key selected, key missing", files: map[string]string{
			".gemini/settings.json": `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
		}, want: "not_logged_in"},
		{name: "api-key in keychain", files: map[string]string{
			".gemini/settings.json": `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
		}, chain: true, want: "logged_in"},
		{name: "vertex env, project+location", env: map[string]string{
			"GOOGLE_GENAI_USE_VERTEXAI": "true", "GOOGLE_CLOUD_PROJECT": "p", "GOOGLE_CLOUD_LOCATION": "us-central1",
		}, want: "logged_in"},
		{name: "vertex express GOOGLE_API_KEY in .env", files: map[string]string{
			".gemini/.env": "GOOGLE_GENAI_USE_VERTEXAI=true\nGOOGLE_API_KEY=k\n",
		}, want: "logged_in"},
		{name: "vertex, project only", env: map[string]string{"GOOGLE_GENAI_USE_VERTEXAI": "true", "GOOGLE_CLOUD_PROJECT": "p"}, want: "not_logged_in"},
		{name: "oauth file", files: map[string]string{".gemini/oauth_creds.json": "{}"}, want: "logged_in"},
		{name: "legacy selectedAuthType oauth, no file", files: map[string]string{
			".gemini/settings.json": `{"selectedAuthType":"oauth-personal"}`,
		}, want: "not_logged_in"},
		{name: "oauth in keychain (encrypted storage)", files: map[string]string{
			".gemini/settings.json": `{"security":{"auth":{"selectedType":"oauth-personal"}}}`,
		}, env: map[string]string{"GEMINI_FORCE_ENCRYPTED_FILE_STORAGE": "true"}, chain: true, want: "logged_in"},
		{name: "oauth selected, keychain item but not encrypted mode", files: map[string]string{
			".gemini/settings.json": `{"security":{"auth":{"selectedType":"oauth-personal"}}}`,
		}, chain: true, want: "not_logged_in"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clearGeminiEnv(t)
			home := t.TempDir()
			for rel, body := range c.files {
				writeTestFile(t, filepath.Join(home, rel), body)
			}
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			geminiKeychainHas = func(string, string) bool { return c.chain }
			if got := geminiLogin(home); got != c.want {
				t.Fatalf("geminiLogin = %q, want %q", got, c.want)
			}
		})
	}
}

// #2190 第 6 条: ANTHROPIC_AUTH_TOKEN, the settings.json env block, CLAUDE_CONFIG_DIR.
func TestClaudeLoginMoreSources(t *testing.T) {
	login := claudeLoginFunc(t)
	clear := func(t *testing.T) {
		for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR"} {
			t.Setenv(k, "")
		}
	}
	t.Run("ANTHROPIC_AUTH_TOKEN", func(t *testing.T) {
		clear(t)
		t.Setenv("ANTHROPIC_AUTH_TOKEN", "x")
		if got := login(t.TempDir()); got != "logged_in" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("settings env block", func(t *testing.T) {
		clear(t)
		home := t.TempDir()
		writeTestFile(t, filepath.Join(home, ".claude", "settings.json"), `{"env":{"ANTHROPIC_BASE_URL":"https://relay","ANTHROPIC_AUTH_TOKEN":"x"}}`)
		if got := login(home); got != "logged_in" {
			t.Fatalf("got %q", got)
		}
		if loginEnvOnly("claudecode", "logged_in", home) {
			t.Fatal("settings.json login reaches a daemon-started claude: not env-only")
		}
	})
	t.Run("settings env block without key", func(t *testing.T) {
		clear(t)
		home := t.TempDir()
		writeTestFile(t, filepath.Join(home, ".claude", "settings.json"), `{"env":{"ANTHROPIC_BASE_URL":"https://relay","ANTHROPIC_API_KEY":""}}`)
		if got := login(home); got != "not_logged_in" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("CLAUDE_CONFIG_DIR", func(t *testing.T) {
		for name, rel := range map[string]string{"credentials": ".credentials.json", "global": ".claude.json", "settings": "settings.json"} {
			t.Run(name, func(t *testing.T) {
				clear(t)
				cfg := t.TempDir()
				body := map[string]string{".credentials.json": "{}", ".claude.json": `{"oauthAccount":{}}`, "settings.json": `{"env":{"ANTHROPIC_API_KEY":"x"}}`}[rel]
				writeTestFile(t, filepath.Join(cfg, rel), body)
				t.Setenv("CLAUDE_CONFIG_DIR", cfg)
				if got := login(t.TempDir()); got != "logged_in" {
					t.Fatalf("got %q", got)
				}
			})
		}
	})
}
