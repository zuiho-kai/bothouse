package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateTOML_ValidConfigPasses(t *testing.T) {
	raw := `
language = "en"
attachment_send = "on"

[log]
level = "info"

[management]
enabled = true
port = 9820

[relay]
timeout_secs = 60
visibility = "summary"

[relay.bot_loop_protection]
enabled = true
max_rounds = 10
window_secs = 120

[[providers]]
name = "primary"
api_key = "test-key"
base_url = "https://api.example.com/v1"

[[projects]]
name = "alpha"
dispatch_mode = "mixed"

[projects.agent]
type = "claudecode"
provider_refs = ["primary"]

[projects.agent.options]
work_dir = "/tmp/work-alpha"
provider = "primary"

[[projects.platforms]]
type = "discord"
`
	cfg, err := ValidateTOML([]byte(raw), false)
	if err != nil {
		t.Fatalf("expected valid config to pass schema validation, got: %v", err)
	}
	if cfg == nil || len(cfg.Projects) != 1 || cfg.Projects[0].Name != "alpha" {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
}

func TestValidateTOML_RejectsInvalidEnumsPortsRefsAndPaths(t *testing.T) {
	raw := `
language = "klingon"
attachment_send = "maybe"

[log]
level = "verbose"

[management]
port = 70000

[gate]
vector = true
vector_url = "not-a-url"

[cron]
session_mode = "invalid_mode"

[relay]
visibility = "secret"

[relay.bot_loop_protection]
max_rounds = -1
window_secs = -5

[[providers]]
name = "dup"
base_url = "ftp://bad.example.com"

[[providers]]
name = "dup"
base_url = "https://good.example.com"

[[projects]]
name = "p1"
mode = "bogus-mode"
dispatch_mode = "chaos"
gate_url = "://bad-gate"

[projects.agent]
type = "claudecode"
provider_refs = ["missing-provider"]

[projects.agent.options]
provider = "unknown-active"

[[projects.platforms]]
type = "discord"

[[projects]]
name = "p1"

[projects.agent]
type = "codex"

[[projects.platforms]]
type = "discord"
`
	_, err := ValidateTOML([]byte(raw), false)
	if err == nil {
		t.Fatal("expected schema validation error, got nil")
	}
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) {
		t.Fatalf("expected *SchemaError, got %T: %v", err, err)
	}

	wantFields := []string{
		"language",
		"attachment_send",
		"log.level",
		"management.port",
		"gate.vector_url",
		"cron.session_mode",
		"relay.visibility",
		"relay.bot_loop_protection.max_rounds",
		"relay.bot_loop_protection.window_secs",
		"providers[0].base_url",
		"providers[1].name",
		"projects[0].mode",
		"projects[0].dispatch_mode",
		"projects[0].gate_url",
		"projects[0].agent.provider_refs[0]",
		"projects[0].agent.options.provider",
		"projects[1].name",
	}
	gotFields := make(map[string]bool, len(schemaErr.Issues))
	for _, iss := range schemaErr.Issues {
		gotFields[iss.Field] = true
	}
	for _, wf := range wantFields {
		if !gotFields[wf] {
			t.Errorf("missing expected field error %q; got issues: %v", wf, schemaErr.Error())
		}
	}
}

func TestSaveGlobalSettings_RejectsInvalidSchemaAndPreservesDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	initial := `language = "en"

[log]
level = "info"

[[projects]]
name = "demo"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := ConfigPath
	ConfigPath = path
	t.Cleanup(func() { ConfigPath = prev })

	badLang := "invalid-lang"
	err := SaveGlobalSettings(GlobalSettingsUpdate{Language: &badLang})
	if err == nil {
		t.Fatal("expected SaveGlobalSettings to reject invalid language")
	}
	if !strings.Contains(err.Error(), "language") {
		t.Fatalf("expected field-level error mentioning language, got: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != initial {
		t.Fatalf("config on disk was modified despite schema error:\ngot:\n%s\nwant:\n%s", string(after), initial)
	}
}

func TestValidateTOML_ResolvesEnvPlaceholdersAndLegacyLanguageAliases(t *testing.T) {
	t.Setenv("TEST_SCHEMA_PROVIDER_URL", "https://api.example.com/v1")
	for _, alias := range []string{"chinese", "english", "zh_TW", "zhtw", "japanese", "spanish"} {
		raw := `language = "` + alias + `"

[[providers]]
name = "envprov"
base_url = "${TEST_SCHEMA_PROVIDER_URL}"

[[projects]]
name = "demo"

[projects.agent]
type = "claudecode"
provider_refs = ["envprov"]

[[projects.platforms]]
type = "discord"
`
		if _, err := ValidateTOML([]byte(raw), false); err != nil {
			t.Fatalf("ValidateTOML rejected valid alias %q with env placeholder: %v", alias, err)
		}
	}
}

func TestValidateTOML_URLErrorDoesNotLeakCredentials(t *testing.T) {
	sampleCred := strings.Join([]string{"example", "cred", "val"}, "-")
	sampleQuery := strings.Join([]string{"example", "query", "val"}, "-")
	raw := `
[[providers]]
name = "badprov"
base_url = "ftp://example-user:` + sampleCred + `@example.com/v1?api_key=` + sampleQuery + `"

[[projects]]
name = "demo"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
`
	_, err := ValidateTOML([]byte(raw), false)
	if err == nil {
		t.Fatal("expected URL validation failure for ftp scheme")
	}
	msg := err.Error()
	if strings.Contains(msg, sampleCred) || strings.Contains(msg, sampleQuery) {
		t.Fatalf("URL validation error leaked sensitive credential material: %s", msg)
	}
}

func TestValidateTOML_ProviderRefMayNameInlineProvider(t *testing.T) {
	raw := `
[[projects]]
name = "demo"

[projects.agent]
type = "claudecode"
provider_refs = ["inline-prov"]

[[projects.agent.providers]]
name = "inline-prov"
base_url = "https://api.example.com/v1"

[[projects.platforms]]
type = "discord"
`
	if _, err := ValidateTOML([]byte(raw), false); err != nil {
		t.Fatalf("provider_refs naming an inline provider must pass (ResolveProviderRefs gives inline precedence): %v", err)
	}
}
