//go:build !no_twitch

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func TestTwitchModuleSetupKeepsCredentialsPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	configPath := config.ConfigPath
	t.Cleanup(func() { config.ConfigPath = configPath })
	config.ConfigPath = path
	const fixture = `
[[projects]]
name = "pet"
[projects.agent]
type = "codex"
[[projects.platforms]]
type = "twitch"
disabled = true
[projects.platforms.options]
client_id = "fixtureclient"
user_id = "7"
broadcaster_id = "42"
refresh_token = "fixturerefresh"
access_token = "${secret:missing-access}"
allow_from = "all"
queue_capacity = 12

[[projects]]
name = "other"
[projects.agent]
type = "claudecode"
[[projects.platforms]]
type = "twitch"
disabled = true
[projects.platforms.options]
client_id = "otherapp"
`
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := core.PutSecret(core.SecretStorePath(dir), "fixture-secret", core.SecretEntry{Value: "fixtureclientsecret"}); err != nil {
		t.Fatal(err)
	}
	req, missing := moduleAddRequest("twitch", moduleFlags{
		project: "pet", clientSecretName: "fixture-secret", allowFrom: "123", dryRun: true,
	}, dir)
	if len(missing) > 0 || req.Twitch == nil || req.Roles[0].ReuseProject != "pet" || req.AppendOnly {
		t.Fatalf("module request: %#v, missing: %#v", req, missing)
	}
	env := core.WizardEnv{Store: configWizardStore{}, DataDir: dir}
	res := core.ApplyWizard(t.Context(), env, req)
	if !res.OK || res.Saved || res.Twitch == nil || res.Twitch.Code != "settings_ready" {
		t.Fatalf("dry run: %+v", res)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != fixture {
		t.Fatal("Twitch dry run changed config")
	}

	req.AppendOnly = true
	if res := core.ApplyWizard(t.Context(), env, req); res.OK || res.Saved {
		t.Fatalf("append-only update of existing role was accepted: %+v", res)
	}
	req.AppendOnly, req.DryRun = false, false
	res = core.ApplyWizard(t.Context(), env, req)
	if !res.OK || !res.Saved || !res.RestartRequired {
		t.Fatalf("apply: %+v", res)
	}
	report, err := json.Marshal(res)
	if err != nil || bytes.Contains(report, []byte("fixturerefresh")) || bytes.Contains(report, []byte("fixtureclientsecret")) {
		t.Fatal("Twitch setup response contained a credential")
	}
	var actual config.Config
	if _, err := toml.DecodeFile(path, &actual); err != nil {
		t.Fatal(err)
	}
	pet := actual.Projects[0].Platforms[0]
	if pet.Disabled || pet.Options["client_secret"] != core.SecretRef("fixture-secret") ||
		pet.Options["refresh_token"] != "fixturerefresh" || pet.Options["allow_from"] != "123" || pet.Options["queue_capacity"] != int64(12) {
		t.Fatal("Twitch setup did not enable the role and preserve its room or credential configuration")
	}
	other := actual.Projects[1].Platforms[0]
	if !other.Disabled || other.Options["client_id"] != "otherapp" || len(other.Options) != 1 {
		t.Fatal("Twitch setup changed another role")
	}
}
