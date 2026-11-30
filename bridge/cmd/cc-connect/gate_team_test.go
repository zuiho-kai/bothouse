package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func TestGateRosterFollowsConfiguredProjects(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gate-team.json")
	stale := []byte(`{"lead":{"name":"Lead","aliases":["Original"],"id":"1001"},"subs":{"grok":{"name":"Removed","id":"1009"},"dsh-native":{"name":"Web","id":"native","kind":"dsh"}},"workspace":"keep"}`)
	if err := os.WriteFile(path, stale, 0o600); err != nil {
		t.Fatal(err)
	}
	project := func(key, name, id string) config.ProjectConfig {
		return config.ProjectConfig{Name: key, TeamName: name, GateURL: "http://127.0.0.1:9930/decide?bot=" + key,
			Platforms: []config.PlatformConfig{{Type: "discord", Options: map[string]any{
				"token": base64.RawStdEncoding.EncodeToString([]byte(id)) + ".fixture.invalid",
			}}}}
	}
	cfg := &config.Config{DataDir: dir, Projects: []config.ProjectConfig{
		project("lead", "Lead", "1001"), project("added", "Added", "1002"),
	}}
	// No service process is needed to test startup's actual roster boundary.
	savedFS := core.GateScriptFS
	core.GateScriptFS = nil
	t.Cleanup(func() { core.GateScriptFS = savedFS })
	sup, err := startGate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sup.Stop(); core.SetActiveGateSupervisor(nil) })
	read := func() map[string]any {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var team map[string]any
		if err := json.Unmarshal(data, &team); err != nil {
			t.Fatal(err)
		}
		return team
	}
	team := read()
	subs := team["subs"].(map[string]any)
	if subs["added"] == nil || subs["grok"] != nil {
		t.Fatalf("startup used stale roster: %s", mustJSON(team))
	}
	if subs["added"].(map[string]any)["id"] != "1002" {
		t.Fatal("new member ID was not derived from configured platform identity")
	}
	lead := team["lead"].(map[string]any)
	if !coreAliasesContain(lead, "Original") || !coreAliasesContain(lead, "lead") ||
		team["workspace"] != "keep" || subs["dsh-native"] == nil {
		t.Fatalf("metadata lost: %s", mustJSON(team))
	}
	// Reload once unchanged, then remove a member and rotate the other's ID.
	if err := syncConfiguredGateTeam(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Projects = []config.ProjectConfig{project("lead", "Lead", "1003")}
	if err := syncConfiguredGateTeam(cfg); err != nil {
		t.Fatal(err)
	}
	team = read()
	if team["subs"].(map[string]any)["added"] != nil || team["lead"].(map[string]any)["id"] != "1003" {
		t.Fatalf("reload retained stale identities: %s", mustJSON(team))
	}
}

func coreAliasesContain(member map[string]any, wanted string) bool {
	for _, alias := range member["aliases"].([]any) {
		if alias == wanted {
			return true
		}
	}
	return false
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
