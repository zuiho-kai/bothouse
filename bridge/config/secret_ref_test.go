package config

import (
	"os"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestLoad_ResolvesSecretRefsAndKeepsThemInTheFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := core.PutSecret(core.SecretStorePath(dir), "feishu_app_secret", core.SecretEntry{Value: "typed-in-popup"}); err != nil {
		t.Fatal(err)
	}
	configPath := writeConfigFixture(t, `
 data_dir = "`+dir+`"

 [[projects]]
 name = "demo"

 [projects.agent]
 type = "codex"

 [projects.agent.options.env]
 FEISHU_APP_SECRET = "${secret:feishu_app_secret}"
 GONE = "x-${secret:not_stored}"

 [[projects.platforms]]
 type = "feishu"

 [projects.platforms.options]
 app_id = "cli_1"
 app_secret = "${secret:feishu_app_secret}"
 `)
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	env, _ := cfg.Projects[0].Agent.Options["env"].(map[string]any)
	if env["FEISHU_APP_SECRET"] != "typed-in-popup" || env["GONE"] != "x-" {
		t.Fatalf("agent env = %v", env)
	}
	if got := stringMapValue(cfg.Projects[0].Platforms[0].Options, "app_secret"); got != "typed-in-popup" {
		t.Fatalf("platform app_secret = %q", got)
	}
	raw, _ := os.ReadFile(configPath)
	if strings.Contains(string(raw), "typed-in-popup") {
		t.Fatal("config file holds the value")
	}
}

func TestSaveAgentEnv_WritesSecretReference(t *testing.T) {
	dir := t.TempDir()
	if _, err := core.PutSecret(core.SecretStorePath(dir), "tok", core.SecretEntry{Value: "v-123"}); err != nil {
		t.Fatal(err)
	}
	configPath := writeConfigFixture(t, `
 data_dir = "`+dir+`"

 [[projects]]
 name = "demo"

 [projects.agent]
 type = "codex"

 [projects.agent.options]
 work_dir = "/tmp"

 [[projects.platforms]]
 type = "telegram"

 [projects.platforms.options]
 token = "t"
 `)
	ConfigPath = configPath
	t.Cleanup(func() { ConfigPath = "" })
	if err := SaveAgentEnv("demo", "TOK", core.SecretRef("tok")); err != nil {
		t.Fatalf("SaveAgentEnv: %v", err)
	}
	raw, _ := os.ReadFile(configPath)
	if !strings.Contains(string(raw), `${secret:tok}`) || strings.Contains(string(raw), "v-123") {
		t.Fatalf("config file:\n%s", raw)
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if env, _ := cfg.Projects[0].Agent.Options["env"].(map[string]any); env["TOK"] != "v-123" {
		t.Fatalf("loaded env = %v", env)
	}
}
