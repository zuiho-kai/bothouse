package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// M2: the first-run config enables the web admin on this machine only, with a token.
func TestBootstrapSetupConfigLoopbackWithToken(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := bootstrapSetupConfig(p); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForSetup(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Management.Enabled == nil || !*cfg.Management.Enabled || cfg.Management.Host != "127.0.0.1" || len(cfg.Management.Token) < 16 {
		t.Fatalf("management = %+v", cfg.Management)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("config perm = %v", fi.Mode().Perm())
	}
}

func TestWizardStorePersistsLanguageAndPreservesItOnConnectionUpdates(t *testing.T) {
	previous := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = previous })
	if err := os.WriteFile(config.ConfigPath, []byte("language = \"en\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := configWizardStore{}
	_, err := store.ApplyProjects(func(core.WizardSnapshot) ([]core.WizardProjectWrite, error) {
		return []core.WizardProjectWrite{{Name: "coder", AgentType: "codex", Language: "zh", AgentOptions: map[string]any{"mode": "suggest"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForSetup(config.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Language != "zh" || cfg.Projects[0].Agent.Options["mode"] != "suggest" {
		t.Fatalf("language=%q mode=%v", cfg.Language, cfg.Projects[0].Agent.Options["mode"])
	}
	_, err = store.ApplyProjects(func(core.WizardSnapshot) ([]core.WizardProjectWrite, error) {
		return []core.WizardProjectWrite{{Name: "coder", PlatformType: "cloud_web", Options: map[string]any{"name": "Coder"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = config.LoadForSetup(config.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Language != "zh" {
		t.Fatalf("connection update changed language to %q", cfg.Language)
	}
}
