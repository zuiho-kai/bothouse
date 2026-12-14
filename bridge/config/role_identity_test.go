package config

import (
	"github.com/chenhg5/cc-connect/core"
	"os"
	"path/filepath"
	"testing"
)

func TestRoleIdentitySwitchPreservesCustomNameAndPersona(t *testing.T) {
	for _, tc := range []struct {
		name       string
		customized *bool
		want       string
	}{
		{"automatic", boolValue(false), "Claude Code-2"},
		{"custom", boolValue(true), "小码"},
		{"legacy", nil, "小码"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			old := ConfigPath
			ConfigPath = filepath.Join(dir, "config.toml")
			t.Cleanup(func() { ConfigPath = old })
			if err := os.WriteFile(ConfigPath, []byte("[log]\nlevel='info'\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			work := filepath.Join(dir, "work")
			if err := os.MkdirAll(work, 0o755); err != nil {
				t.Fatal(err)
			}
			persona := "# Custom instructions\nKeep this speaking style and responsibility.\n"
			if err := os.WriteFile(core.PersonaFilePath("codex", work), []byte(persona), 0o600); err != nil {
				t.Fatal(err)
			}
			initial := "小码"
			if tc.customized != nil && !*tc.customized {
				initial = "Codex"
			}
			if err := UpsertWizardProject(WizardProjectOptions{Name: "coder", AgentType: "codex", AgentOptions: map[string]any{"mode": "yolo"}, WorkDir: work, DisplayName: initial, NameCustomized: tc.customized, PlatformType: "cloud_web", Options: map[string]any{"ws_url": "ws://localhost/cloud-web/ws?name=Codex"}}); err != nil {
				t.Fatal(err)
			}
			if err := UpsertWizardProject(WizardProjectOptions{Name: "taken", AgentType: "claudecode", DisplayName: "Claude Code"}); err != nil {
				t.Fatal(err)
			}
			backend := "claudecode"
			if err := SaveProjectSettings("coder", ProjectSettingsUpdate{AgentType: &backend}); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadPermissive(ConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.Projects[0]
			if mode := got.Agent.Options["mode"]; mode != "default" {
				t.Fatalf("mode after switching to %s = %v, want default", backend, mode)
			}
			if got.TeamName != tc.want || got.Agent.Type != backend {
				t.Fatalf("name=%s backend=%s", got.TeamName, got.Agent.Type)
			}
			b, err := os.ReadFile(core.PersonaFilePath("claudecode", work))
			if err != nil || string(b) != persona {
				t.Fatalf("persona not preserved for %s: %q err=%v", tc.name, b, err)
			}
			details := GetProjectConfigDetails("coder")
			if tc.customized == nil {
				if _, ok := details["name_customized"]; ok {
					t.Fatal("legacy metadata introduced")
				}
			} else if details["name_customized"] != *tc.customized {
				t.Fatal(details)
			}
		})
	}
}
func boolValue(v bool) *bool { return &v }

func TestRoleIdentitySwitchRenamesPersonaIdentity(t *testing.T) {
	dir := t.TempDir()
	old := ConfigPath
	ConfigPath = filepath.Join(dir, "config.toml")
	t.Cleanup(func() { ConfigPath = old })
	if err := os.WriteFile(ConfigPath, []byte("[log]\nlevel='info'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	persona := "# 角色：Codex\n\n你是「Codex」——橘色长发、白橘黑礼裙。\n"
	if err := os.WriteFile(core.PersonaFilePath("codex", work), []byte(persona), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertWizardProject(WizardProjectOptions{Name: "coder", AgentType: "codex", WorkDir: work, DisplayName: "Codex", NameCustomized: boolValue(false)}); err != nil {
		t.Fatal(err)
	}
	if err := UpsertWizardProject(WizardProjectOptions{Name: "taken", AgentType: "claudecode", DisplayName: "Claude Code"}); err != nil {
		t.Fatal(err)
	}
	backend := "claudecode"
	if err := SaveProjectSettings("coder", ProjectSettingsUpdate{AgentType: &backend}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(core.PersonaFilePath("claudecode", work))
	if err != nil {
		t.Fatal(err)
	}
	want := "# 角色：Claude Code-2\n\n你是「Claude Code-2」——橘色长发、白橘黑礼裙。\n"
	if string(b) != want {
		t.Fatalf("persona identity not renamed:\n%s", b)
	}
}

func TestSaveProjectSettings_RollsBackOnIdentityRefreshError(t *testing.T) {
	dir := t.TempDir()
	old := ConfigPath
	ConfigPath = filepath.Join(dir, "config.toml")
	t.Cleanup(func() { ConfigPath = old })

	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origCfg := "data_dir = \"" + filepath.ToSlash(dataDir) + "\"\n\n[[projects]]\nname = \"coder\"\nadmin_from = \"a1\"\n[projects.agent]\ntype = \"codex\"\n[[projects.platforms]]\ntype = \"telegram\"\n[projects.platforms.options]\nallow_from = \"u1\"\n"
	if err := os.WriteFile(ConfigPath, []byte(origCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// Corrupt conest-setup.json so RefreshSetupRoleIdentity fails when display_name changes.
	if err := os.WriteFile(filepath.Join(dataDir, "conest-setup.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	display := "New Name"
	admin := "a2"
	err := SaveProjectSettings("coder", ProjectSettingsUpdate{
		DisplayName:       &display,
		AdminFrom:         &admin,
		PlatformAllowFrom: map[string]string{"telegram": "u2"},
	})
	if err == nil {
		t.Fatal("expected error when conest-setup.json is invalid")
	}
	after, err := os.ReadFile(ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != origCfg {
		t.Fatalf("config.toml was not rolled back after failure:\n%s", string(after))
	}
}
