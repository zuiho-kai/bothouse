package discord

import "testing"

func TestGuildAllowed(t *testing.T) {
	p := &Platform{}
	if !p.guildAllowed("g1") || !p.guildAllowed("") {
		t.Fatal("empty allow_guilds must serve every server and DMs")
	}
	p.allowGuilds = parseAllowGuilds(map[string]any{"allow_guilds": " g1, g2 "})
	if !p.guildAllowed("g1") || !p.guildAllowed("g2") || p.guildAllowed("g3") || !p.guildAllowed("") {
		t.Fatalf("string list: %v", p.allowGuilds)
	}
	p.allowGuilds = parseAllowGuilds(map[string]any{"allow_guilds": []any{"g1", "dm"}})
	if !p.guildAllowed("") || p.guildAllowed("g2") {
		t.Fatalf("array list with dm: %v", p.allowGuilds)
	}
	if got := p.commandGuilds(); len(got) != 1 || got[0] != "g1" {
		t.Fatalf("commandGuilds = %v", got)
	}
	two := &Platform{guildID: "g1", allowGuilds: parseAllowGuilds(map[string]any{"allow_guilds": "g1,g2,dm"})}
	if got := two.commandGuilds(); len(got) != 2 || got[0] != "g1" || got[1] != "g2" {
		t.Fatalf("guild_id plus allow_guilds: commandGuilds = %v", got)
	}
	p.allowGuilds = parseAllowGuilds(map[string]any{"allow_guilds": "g1,-dm"})
	if p.guildAllowed("") || !p.guildAllowed("g1") || p.guildAllowed("g2") {
		t.Fatalf("-dm turns DMs off: %v", p.allowGuilds)
	}
	p.allowGuilds = parseAllowGuilds(map[string]any{"allow_guilds": "nodm"})
	if p.guildAllowed("") || !p.guildAllowed("g9") {
		t.Fatalf("only nodm: every server, no DMs: %v", p.allowGuilds)
	}
}

func TestGuildAllowedDMOncePerToken(t *testing.T) {
	a := &Platform{botID: "dupbot"}
	b := &Platform{botID: "dupbot"}
	teamPlatforms.Store("dupbot", a)
	t.Cleanup(func() { teamPlatforms.Delete("dupbot") })
	if !a.guildAllowed("") || b.guildAllowed("") {
		t.Fatal("two instances of one token: only the registered one answers a DM")
	}
	if !b.guildAllowed("g1") {
		t.Fatal("servers are not deduped here")
	}
}

// #2964: unquoted TOML numbers used to read as "unset" — every server served, no DM blocked.
func TestNew_RejectsNonStringAllowGuildsAndDMDenyFrom(t *testing.T) {
	for name, opts := range map[string]map[string]any{
		"allow_guilds int array": {"allow_guilds": []any{int64(123456789012345678)}},
		"allow_guilds int":       {"allow_guilds": int64(123456789012345678)},
		"dm_deny_from array":     {"dm_deny_from": []any{"111"}},
		"dm_deny_from int":       {"dm_deny_from": int64(111)},
	} {
		opts["token"] = "t"
		if _, err := New(opts); err == nil {
			t.Errorf("%s: New must reject it, got no error", name)
		}
	}
	pAny, err := New(map[string]any{"token": "t", "allow_guilds": "g1,-dm", "dm_deny_from": "u1"})
	if err != nil {
		t.Fatalf("string form: %v", err)
	}
	p := pAny.(*progressPlatform).Platform
	if !p.guildAllowed("g1") || p.guildAllowed("g2") || !p.dmDenied("", "u1") {
		t.Fatalf("string form not applied: %v %v", p.allowGuilds, p.dmDenyFrom)
	}
}
