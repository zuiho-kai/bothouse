package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func TestGateRosterPreservesDisplayNames(t *testing.T) {
	for _, tc := range []struct {
		name, configured, wizard, old, want string
	}{
		{"configured", "New name", "Wizard name", "Old name", "New name"},
		{"wizard", "", "G哥", "Previous", "G哥"},
		{"old roster", "", "", "G哥", "G哥"},
		{"project key", "", "", "", "gge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "gate-team.json")
			stale := fmt.Sprintf(`{"lead":{"name":"橘","id":"1001"},"subs":{"gge":{"name":%q,"aliases":["Original"],"id":"1002"}}}`, tc.old)
			if err := os.WriteFile(path, []byte(stale), 0o600); err != nil {
				t.Fatal(err)
			}
			state := fmt.Sprintf(`{"fallback_role":"main","team":[{"project":"main","name":"橘"},{"project":"gge","name":%q}]}`, tc.wizard)
			if err := os.WriteFile(filepath.Join(dir, "conest-setup.json"), []byte(state), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := &config.Config{DataDir: dir, Projects: []config.ProjectConfig{
				{Name: "main", GateURL: "http://127.0.0.1:9930/decide"},
				{Name: "gge", TeamName: tc.configured, GateURL: "http://127.0.0.1:9930/decide?bot=gge"},
			}}
			if err := syncConfiguredGateTeam(cfg); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var team map[string]any
			if err := json.Unmarshal(b, &team); err != nil {
				t.Fatal(err)
			}
			lead := team["lead"].(map[string]any)
			sub := team["subs"].(map[string]any)["gge"].(map[string]any)
			if lead["name"] != "橘" || sub["name"] != tc.want {
				t.Fatalf("display names lost: %s", b)
			}
			if sub["id"] != "1002" || !coreAliasesContain(sub, "Original") || !coreAliasesContain(sub, "gge") ||
				tc.old != "" && tc.old != tc.want && !coreAliasesContain(sub, tc.old) {
				t.Fatalf("historical identity lost: %s", b)
			}
		})
	}
}

func TestGateRosterPromotedSubKeepsIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gate-team.json")
	stale := []byte(`{"lead":{"name":"Alice","id":"1001","aliases":["alice","Former lead"],"wt":"alice-worktree"},"subs":{"bob":{"name":"Bob","id":"1002","aliases":["bob","Original Bob"],"wt":"bob-worktree"}}}`)
	if err := os.WriteFile(path, stale, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: dir, Projects: []config.ProjectConfig{
		{Name: "bob", TeamName: "Bob", GateURL: "http://127.0.0.1:9930/decide"},
	}}
	if err := syncConfiguredGateTeam(cfg); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var team map[string]any
	if err := json.Unmarshal(b, &team); err != nil {
		t.Fatal(err)
	}
	lead := team["lead"].(map[string]any)
	if lead["name"] != "Bob" || lead["id"] != "1002" || lead["wt"] != "bob-worktree" ||
		!coreAliasesContain(lead, "bob") || !coreAliasesContain(lead, "Original Bob") ||
		coreAliasesContain(lead, "alice") || coreAliasesContain(lead, "Former lead") || coreAliasesContain(lead, "Alice") {
		t.Fatalf("promoted member inherited removed lead identity: %s", b)
	}
	if len(team["subs"].(map[string]any)) != 0 {
		t.Fatalf("removed lead or promoted member remains in subs: %s", b)
	}
}

func TestGateRosterCorruptStartup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gate-team.json")
	broken := []byte(`{"lead":`)
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: dir, Projects: []config.ProjectConfig{{Name: "main", GateURL: "http://127.0.0.1:9930/decide"}}}
	sup, err := startGate(cfg)
	if sup == nil {
		t.Fatalf("corrupt roster prevents bridge startup: %v", err)
	}
	t.Cleanup(func() { sup.Stop(); core.SetActiveGateSupervisor(nil) })
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("missing actionable roster diagnostic: %v", err)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(broken) {
		t.Fatalf("corrupt roster was overwritten: %q, %v", after, err)
	}
}

// The real wizard startup used to os.Exit after serving its HTTP socket. Run it in a child
// so that regression reports a failure instead of terminating the entire test runner.
func TestGateRosterCorruptWizardStartup(t *testing.T) {
	const childEnv = "BOTHOUSE_TEST_CORRUPT_GATE_WIZARD"
	if dir := os.Getenv(childEnv); dir != "" {
		cfg := &config.Config{DataDir: dir, Projects: []config.ProjectConfig{{Name: "main", GateURL: "http://127.0.0.1:9930/decide"}}}
		cfg.Management.Port = core.PickFreePort(0)
		cfg.Management.Token = "isolated-test-token"
		cfg.Management.Host = "127.0.0.1"
		cfg.Gate.Port = core.PickFreePort(0)
		config.ConfigPath = filepath.Join(dir, "config.toml")
		core.GateScriptFS = nil
		startChannelPageFn = func(string) (core.ChannelPage, error) {
			close(desktopShutdown)
			return core.ChannelPage{}, errChannelPageNotFresh
		}
		openBrowserFn = func(string) error { return nil }
		runSetupOnly(cfg, config.ConfigPath, func() {})
		fmt.Println("WIZARD_CONTINUED_AND_STOPPED")
		return
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "gate-team.json")
	broken := []byte(`{"lead":`)
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGateRosterCorruptWizardStartup$")
	// No inherited bridge context or live data paths enter the isolated child.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), childEnv + "=" + dir, "CC_LOG_FILE=isolated"}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "WIZARD_CONTINUED_AND_STOPPED") ||
		!strings.Contains(string(out), "gate team synchronization failed") || !strings.Contains(string(out), path) {
		t.Fatalf("wizard did not survive roster failure: %v\n%s", err, out)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(broken) {
		t.Fatalf("wizard overwrote corrupt roster: %q, %v", after, err)
	}
}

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
