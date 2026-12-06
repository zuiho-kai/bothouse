//go:build !no_discord

package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func TestConfigAccessWatcher_KeepsSameTypeInstancesSeparate(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	initial := `[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "fake-token-a"
allow_from = "u1"
allow_guilds = "g1"
allow_bots = "b1"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "fake-token-b"
allow_from = "u2"
allow_guilds = "g2"
allow_bots = "b2"
`
	writeUpdatedConfig(t, cfgPath, initial)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	var platforms []core.Platform
	for _, pc := range cfg.Projects[0].Platforms {
		p, err := core.CreatePlatform(pc.Type, pc.Options)
		if err != nil {
			t.Fatal(err)
		}
		platforms = append(platforms, p)
	}
	eng := core.NewEngine("demo", &stubMainAgent{}, platforms, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })

	type discordInspector interface {
		OwnerUserID() string
		BotAllowed(string) bool
	}
	d0 := platforms[0].(discordInspector)
	d1 := platforms[1].(discordInspector)
	if d0.OwnerUserID() != "u1" || d1.OwnerUserID() != "u2" {
		t.Fatalf("initial owners = (%q, %q), want (u1, u2)", d0.OwnerUserID(), d1.OwnerUserID())
	}

	w := newConfigAccessWatcher(cfgPath, func() map[string]*core.Engine {
		return map[string]*core.Engine{"demo": eng}
	}, cfg)

	// Initial watcher tick must keep each Discord instance's own policy intact.
	w.step()
	if d0.OwnerUserID() != "u1" || d1.OwnerUserID() != "u2" {
		t.Fatalf("owners after initial step = (%q, %q), want (u1, u2)", d0.OwnerUserID(), d1.OwnerUserID())
	}
	if !d0.BotAllowed("b1") || d0.BotAllowed("b2") || !d1.BotAllowed("b2") || d1.BotAllowed("b1") {
		t.Fatalf("allow_bots bled across instances after initial step")
	}

	// Updating both instances independently reloads each without cross-talk.
	updated := strings.Replace(initial, `allow_from = "u1"`, `allow_from = "u10"`, 1)
	updated = strings.Replace(updated, `allow_from = "u2"`, `allow_from = "u20"`, 1)
	writeUpdatedConfig(t, cfgPath, updated)
	w.step()
	if d0.OwnerUserID() != "u10" || d1.OwnerUserID() != "u20" {
		t.Fatalf("owners after update = (%q, %q), want (u10, u20)", d0.OwnerUserID(), d1.OwnerUserID())
	}

	// Disabling the first instance on disk must not cause the second to overwrite it.
	disabledFirst := `[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
disabled = true
[projects.platforms.options]
token = "fake-token-a"
allow_from = "u10"
allow_guilds = "g1"
allow_bots = "b1"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "fake-token-b"
allow_from = "u21"
allow_guilds = "g2"
allow_bots = "b2"
`
	writeUpdatedConfig(t, cfgPath, disabledFirst)
	w.step()
	if d0.OwnerUserID() != "u10" || d1.OwnerUserID() != "u21" {
		t.Fatalf("owners after disabling first = (%q, %q), want (u10, u21)", d0.OwnerUserID(), d1.OwnerUserID())
	}

	// Editing token + allow_from on one of two active instances updates that instance live.
	editedToken := `[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "fake-token-a-edited"
allow_from = "u11"
allow_guilds = "g1"
allow_bots = "b1"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "fake-token-b"
allow_from = "u22"
allow_guilds = "g2"
allow_bots = "b2"
`
	writeUpdatedConfig(t, cfgPath, editedToken)
	w.step()
	if d0.OwnerUserID() != "u11" || d1.OwnerUserID() != "u22" {
		t.Fatalf("owners after token edit = (%q, %q), want (u11, u22)", d0.OwnerUserID(), d1.OwnerUserID())
	}
}

func TestConfigAccessWatcher_DisabledSoleInstanceDoesNotAdoptNewInstancePolicy(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	initial := `[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "fake-token-1"
allow_from = "u1"
`
	writeUpdatedConfig(t, cfgPath, initial)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	p0, err := core.CreatePlatform("discord", cfg.Projects[0].Platforms[0].Options)
	if err != nil {
		t.Fatal(err)
	}
	eng := core.NewEngine("demo", &stubMainAgent{}, []core.Platform{p0}, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })

	d0 := p0.(interface{ OwnerUserID() string })
	w := newConfigAccessWatcher(cfgPath, func() map[string]*core.Engine {
		return map[string]*core.Engine{"demo": eng}
	}, cfg)
	w.step()

	replaced := `[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
disabled = true
[projects.platforms.options]
token = "fake-token-1"
allow_from = "u1"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "fake-token-2"
allow_from = "*"
`
	writeUpdatedConfig(t, cfgPath, replaced)
	w.step()
	if d0.OwnerUserID() != "u1" {
		t.Fatalf("disabled sole instance adopted new instance allow_from: %q, want u1", d0.OwnerUserID())
	}
}

func TestConfigAccessWatcher_UsesHotLoadedEngineStartupEntries(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	bootDisabled := `[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
disabled = true
[projects.platforms.options]
token = "shared-tok"
allow_from = "u1"

[[projects.platforms]]
type = "discord"
disabled = true
[projects.platforms.options]
token = "shared-tok"
allow_from = "u2"
`
	writeUpdatedConfig(t, cfgPath, bootDisabled)
	bootCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Later, only the second duplicate entry is enabled and the project is hot-loaded.
	hotLoadedTOML := strings.Replace(bootDisabled, "disabled = true\n[projects.platforms.options]\ntoken = \"shared-tok\"\nallow_from = \"u2\"", "[projects.platforms.options]\ntoken = \"shared-tok\"\nallow_from = \"u2\"", 1)
	writeUpdatedConfig(t, cfgPath, hotLoadedTOML)
	hotCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := core.CreatePlatform("discord", hotCfg.Projects[0].Platforms[1].Options)
	if err != nil {
		t.Fatal(err)
	}
	eng := core.NewEngine("demo", &stubMainAgent{}, []core.Platform{p1}, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })

	rt := newProjectRuntime(cfgPath, rootCLIOptions{})
	rt.addRunning("demo", eng)
	rt.setEngineStartedPlatforms(eng, hotCfg.Projects[0].Platforms)

	w := newConfigAccessWatcher(cfgPath, rt.runningEnginesByName, bootCfg, withStartedEntriesLookup(rt.startedEntriesForEngine))
	w.step()

	// Revoking u2 on the second entry must update the hot-loaded engine rather than reading disabled entry #0.
	revokedTOML := strings.Replace(hotLoadedTOML, `allow_from = "u2"`, `allow_from = "u20"`, 1)
	writeUpdatedConfig(t, cfgPath, revokedTOML)
	w.step()

	d1 := p1.(interface{ OwnerUserID() string })
	if d1.OwnerUserID() != "u20" {
		t.Fatalf("hot-loaded engine allow_from = %q, want u20", d1.OwnerUserID())
	}
}
